// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/http/httpproxy"
)

const (
	proxyModeOff    = "off"
	proxyModeSystem = "system"
	proxyModeManual = "manual"

	proxyAuthRequired = "代理要求身份验证（HTTP 407）"
)

type ProxyStatus struct {
	Mode           string `json:"mode"`
	Enabled        bool   `json:"enabled"`
	Source         string `json:"source,omitempty"`
	HTTPProxy      string `json:"httpProxy,omitempty"`
	HTTPSProxy     string `json:"httpsProxy,omitempty"`
	NoProxy        string `json:"noProxy,omitempty"`
	PACURL         string `json:"pacUrl,omitempty"`
	PACUnsupported bool   `json:"pacUnsupported,omitempty"`
	Error          string `json:"error,omitempty"`
	direct         bool   // Platform confirmed proxying is off, not a detection failure.
}

type ProxyTestRequest struct {
	Mode      string `json:"mode"`
	URL       string `json:"url,omitempty"`
	NoProxy   string `json:"noProxy,omitempty"`
	TargetURL string `json:"targetUrl,omitempty"`
}

type ProxyTestResult struct {
	OK         bool   `json:"ok"`
	TargetURL  string `json:"targetUrl"`
	Proxy      string `json:"proxy,omitempty"`
	StatusCode int    `json:"statusCode,omitempty"`
	DurationMS int64  `json:"durationMs"`
	Error      string `json:"error,omitempty"`
}

type resolvedProxy struct {
	status        ProxyStatus
	windowsBypass string // Native Windows patterns have different semantics from NO_PROXY.
}

// proxyFailure identifies failures before the model endpoint is reached. Keep
// the cause for errors.As, but don't show proxy credentials or response bodies.
type proxyFailure struct {
	reason string
	cause  error
}

func (e *proxyFailure) Error() string {
	return e.reason + "。请确认代理服务已启动，或在「设置 → 网络」检查代理配置。"
}

func (e *proxyFailure) Unwrap() error { return e.cause }

func asProxyFailure(err error) *proxyFailure {
	var failure *proxyFailure
	if errors.As(err, &failure) {
		return failure
	}
	var op *net.OpError
	if errors.As(err, &op) {
		switch op.Op {
		case "proxyconnect":
			reason := "无法连接代理"
			var dial *net.OpError
			if errors.As(op.Err, &dial) && dial.Addr != nil {
				reason += " " + dial.Addr.String()
			}
			return &proxyFailure{reason: reason, cause: err}
		case "socks connect":
			return &proxyFailure{reason: "SOCKS 代理未能建立连接", cause: err}
		}
	}
	if status, ok := providerHTTPStatusCode(err); ok && status == http.StatusProxyAuthRequired {
		return &proxyFailure{reason: proxyAuthRequired, cause: err}
	}
	return nil
}

// net/http otherwise discards the CONNECT status and returns just its text.
func checkProxyConnectResponse(_ context.Context, _ *url.URL, _ *http.Request, resp *http.Response) error {
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	if resp.StatusCode == http.StatusProxyAuthRequired {
		return &proxyFailure{reason: proxyAuthRequired}
	}
	return &proxyFailure{reason: fmt.Sprintf("代理未能建立连接（HTTP %d）", resp.StatusCode)}
}

func normalizeProxyMode(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case proxyModeSystem:
		return proxyModeSystem
	case proxyModeManual:
		return proxyModeManual
	default:
		return proxyModeOff
	}
}

func cachedSystemProxyStatus() ProxyStatus {
	proxyTransportCache.Lock()
	generation := proxyTransportCache.generation
	proxyTransportCache.Unlock()
	status, _ := systemProxyCache.get(generation, detectPlatformProxy)
	return status
}

func (a *App) DetectSystemProxy() ProxyStatus {
	systemProxyCache.expire(systemProxyCache.revision.Load())
	status := cachedSystemProxyStatus()
	status.Mode = proxyModeSystem
	return sanitizeProxyStatus(status)
}

func (a *App) TestProxy(req ProxyTestRequest) ProxyTestResult {
	cfg := a.effectiveConfig(ConfigState{})
	cfg.ProxyMode = normalizeProxyMode(req.Mode)
	cfg.ProxyURL = strings.TrimSpace(req.URL)
	cfg.ProxyNoProxy = strings.TrimSpace(req.NoProxy)
	target := strings.TrimSpace(req.TargetURL)
	if target == "" {
		target = strings.TrimSpace(cfg.BaseURL)
	}
	if target == "" {
		target = "https://api.openai.com"
	}
	parsed, err := url.Parse(target)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ProxyTestResult{TargetURL: target, Error: "invalid target URL"}
	}
	if cfg.ProxyMode == proxyModeSystem {
		systemProxyCache.expire(systemProxyCache.revision.Load())
	}
	client := proxyHTTPClient(cfg, true, 15*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	httpReq, _ := http.NewRequestWithContext(ctx, http.MethodHead, parsed.String(), nil)
	started := time.Now()
	resp, err := client.Do(httpReq)
	result := ProxyTestResult{TargetURL: parsed.String(), DurationMS: time.Since(started).Milliseconds()}
	if proxyURL, proxyErr := proxyForConfig(cfg, httpReq); proxyErr == nil && proxyURL != nil {
		result.Proxy = redactProxyURL(proxyURL.String())
	}
	if err != nil {
		if failure := asProxyFailure(err); failure != nil {
			err = failure
		}
		result.Error = err.Error()
		return result
	}
	defer resp.Body.Close()
	result.StatusCode = resp.StatusCode
	if resp.StatusCode == http.StatusProxyAuthRequired {
		result.Error = proxyAuthRequired
		return result
	}
	result.OK = true
	return result
}

func resolveProxy(cfg ConfigState) resolvedProxy {
	mode := normalizeProxyMode(cfg.ProxyMode)
	status := ProxyStatus{Mode: mode}
	switch mode {
	case proxyModeManual:
		proxyURL := normalizeProxyURL(cfg.ProxyURL, "http")
		if proxyURL == "" {
			status.Error = "manual proxy URL is required"
			return resolvedProxy{status: status}
		}
		status.Enabled = true
		status.Source = "manual"
		status.HTTPProxy = proxyURL
		status.HTTPSProxy = proxyURL
		status.NoProxy = cfg.ProxyNoProxy
	case proxyModeSystem:
		return resolveDetectedSystemProxy(cachedSystemProxyStatus(), cfg.ProxyNoProxy)
	}
	return resolvedProxy{status: status}
}

func resolveDetectedSystemProxy(status ProxyStatus, extraNoProxy string) resolvedProxy {
	resolved := resolvedProxy{status: status}
	resolved.status.Mode = proxyModeSystem
	if status.Source == "windows" {
		// Do not feed Windows rules into httpproxy: <local> and arbitrary
		// wildcards are unsupported, and a plain host there also matches its
		// subdomains. Keep native rules separate from the user's NO_PROXY list.
		resolved.windowsBypass = status.NoProxy
		resolved.status.NoProxy = extraNoProxy
	} else {
		resolved.status.NoProxy = strings.Join([]string{status.NoProxy, extraNoProxy}, ",")
	}
	if !status.Enabled {
		if status.PACURL != "" || status.PACUnsupported {
			resolved.status.Error = "PAC/WPAD proxy detected but automatic PAC evaluation is not supported yet"
		} else if status.Error == "" && status.direct {
			resolved.status.Mode = proxyModeOff
		} else if status.Error == "" {
			resolved.status.Error = "no fixed system proxy was detected"
		}
	}
	return resolved
}

func proxyForConfig(cfg ConfigState, req *http.Request) (*url.URL, error) {
	return proxyForResolved(resolveProxy(cfg), req.URL)
}

func proxyForResolved(resolved resolvedProxy, target *url.URL) (*url.URL, error) {
	return proxyMatcher(resolved)(target)
}

func proxyMatcher(resolved resolvedProxy) func(*url.URL) (*url.URL, error) {
	proxyCfg := &httpproxy.Config{
		HTTPProxy:  resolved.status.HTTPProxy,
		HTTPSProxy: resolved.status.HTTPSProxy,
		NoProxy:    mergeNoProxy(resolved.status.NoProxy),
	}
	match := proxyCfg.ProxyFunc()
	return func(target *url.URL) (*url.URL, error) {
		if resolved.status.Mode == proxyModeOff {
			return nil, nil
		}
		if resolved.status.Error != "" || !resolved.status.Enabled {
			return nil, &proxyFailure{reason: "代理配置不可用：" + resolved.status.Error}
		}
		if matchesWindowsProxyBypass(target.Hostname(), resolved.windowsBypass) {
			return nil, nil
		}
		return match(target)
	}
}

func proxyHTTPClient(cfg ConfigState, allowPrivate bool, timeout time.Duration) *http.Client {
	return proxyHTTPClientWithHeaderTimeout(cfg, allowPrivate, timeout, defaultStreamIdleTimeout)
}

// MCP owns its handshake and per-call deadlines (including response headers).
// Its persistent GET stream must not inherit the model's header budget.
func proxyHTTPClientWithHeaderTimeout(cfg ConfigState, allowPrivate bool, timeout, headerTimeout time.Duration) *http.Client {
	var transport http.RoundTripper
	if normalizeProxyMode(cfg.ProxyMode) == proxyModeSystem {
		// MCP and other long-lived clients must pick up refreshed system settings
		// too. Each request selects one immutable routing/guard snapshot.
		networkConfig := ConfigState{ProxyMode: proxyModeSystem, ProxyNoProxy: cfg.ProxyNoProxy}
		transport = &refreshingProxyTransport{current: func() *http.Transport {
			return proxyHTTPTransportWithHeaderTimeout(networkConfig, allowPrivate, headerTimeout)
		}}
	} else {
		transport = proxyHTTPTransportWithHeaderTimeout(cfg, allowPrivate, headerTimeout)
	}
	return &http.Client{Transport: transport, Timeout: timeout}
}

type refreshingProxyTransport struct {
	current func() *http.Transport
}

func (t *refreshingProxyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	current := t.current()
	revision := systemProxyCache.revision.Load()
	resp, err := current.RoundTrip(req)
	// Only proxy setup failures prove that no application request was sent.
	// Never replay a received response, a stream failure or a canceled request.
	if err == nil || resp != nil || req.Context().Err() != nil || asProxyFailure(err) == nil {
		return resp, err
	}
	systemProxyCache.expire(revision)
	next := t.current()
	if next == current || req.Context().Err() != nil {
		return nil, err
	}
	before, beforeErr := current.Proxy(req)
	after, afterErr := next.Proxy(req)
	if afterErr != nil {
		return nil, afterErr
	}
	// An unrelated bypass rule or a change for the other scheme is not a
	// reason to try the same failed proxy again.
	if beforeErr == nil && (before == after || (before != nil && after != nil && before.String() == after.String())) {
		return nil, err
	}
	retry := req.Clone(req.Context())
	if req.Body != nil && req.Body != http.NoBody {
		if req.GetBody == nil {
			return nil, err
		}
		body, bodyErr := req.GetBody()
		if bodyErr != nil {
			return nil, err
		}
		retry.Body = body
	}
	return next.RoundTrip(retry)
}

func (t *refreshingProxyTransport) CloseIdleConnections() {
	t.current().CloseIdleConnections()
}

// Credential-bearing API requests may follow same-origin redirects, but not
// cross-origin redirects. In particular SDK transports must not reattach
// custom credentials to a redirected request.
func restrictProviderRedirects(client *http.Client) {
	previous := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if len(via) > 0 && !sameHTTPOrigin(via[0].URL, req.URL) {
			return errors.New("refusing cross-origin provider redirect; configure the final endpoint directly")
		}
		if previous != nil {
			return previous(req, via)
		}
		return nil
	}
}

func providerHTTPClient(cfg ConfigState, allowPrivate bool, timeout time.Duration) *http.Client {
	client := proxyHTTPClient(cfg, allowPrivate, timeout)
	restrictProviderRedirects(client)
	return client
}

// modelHTTPClient returns the HTTP client used for model API requests: the
// shared proxy-aware transport with model headers applied after SDK defaults.
// Model-specific headers take precedence over the global User-Agent.
func modelHTTPClient(cfg ConfigState, allowPrivate bool, timeout time.Duration) *http.Client {
	base := providerHTTPClient(cfg, allowPrivate, timeout)
	var rt http.RoundTripper = &modelHeadersTransport{base: base.Transport, headers: modelRequestHeaders(cfg)}
	rt = &streamIdleTimeoutTransport{base: rt, timeout: defaultStreamIdleTimeout}
	rt = &retryAfterCaptureTransport{base: rt}
	base.Transport = withModelBodyOverrides(rt, cfg.CustomBody)
	return base
}

// retryAfterCaptureKey 从请求 ctx 里取回本次调用的 Retry-After 捕获槽。只有
// 显式携带它的调用（Chat 兼容适配器）会被捕获，其余调用方零开销透传。
type retryAfterCaptureKey struct{}

// retryAfterCapture 记录一次模型调用内服务端响应头里的 Retry-After 建议。
// 同一 http.Client 可能被并发使用，槽本身并发安全；多次响应取最大值，
// 并在每次重试尝试前由调用方 reset，避免上一轮的值污染下一轮。
type retryAfterCapture struct {
	mu sync.Mutex
	d  time.Duration
}

func (c *retryAfterCapture) set(d time.Duration) {
	if d <= 0 {
		return
	}
	c.mu.Lock()
	if d > c.d {
		c.d = d
	}
	c.mu.Unlock()
}

func (c *retryAfterCapture) get() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.d
}

func (c *retryAfterCapture) reset() {
	c.mu.Lock()
	c.d = 0
	c.mu.Unlock()
}

// retryAfterCaptureTransport 在传输层捕获错误响应（>=400）的 Retry-After
// 头。sashabaranov/go-openai 的 RequestError 不携带响应头，Chat 兼容路径的
// 重试退避拿不到服务端建议；适配器把本捕获槽放进请求 ctx，这里代为记录，
// 失败后经 retryAfterError 附到错误上（见 llmRetryDelayForError）。请求
// ctx 里没有捕获槽时本层完全透明。
type retryAfterCaptureTransport struct {
	base http.RoundTripper
}

func (t *retryAfterCaptureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	cap, _ := req.Context().Value(retryAfterCaptureKey{}).(*retryAfterCapture)
	if cap == nil {
		return base.RoundTrip(req)
	}
	resp, err := base.RoundTrip(req)
	if resp != nil && resp.StatusCode >= 400 {
		cap.set(parseRetryAfterHeader(resp.Header))
	}
	return resp, err
}

// defaultStreamIdleTimeout is the idle timeout for streamed SSE responses.
// Set to 180s (3 minutes) to accommodate models with prolonged thinking phases
// before the first token (e.g. o3-mini high, DeepSeek-R1, Claude 3.7 extended thinking),
// while still recovering from dead/hung TCP connections.
const defaultStreamIdleTimeout = 180 * time.Second

const (
	modelErrorBodyTimeout   = 15 * time.Second
	completedSSETailTimeout = 50 * time.Millisecond
	maxCompletedSSETail     = 32 << 10
)

var errStreamIdleTimeout = errors.New("stream stalled: no data received within timeout")

// A streaming model call can return a mislabeled stream or an error response.
// Success bodies get a sliding idle budget; unsuccessful bodies get a shorter
// absolute budget so even slow-dripping error pages cannot stall a run.
type streamIdleTimeoutTransport struct {
	base    http.RoundTripper
	timeout time.Duration
}

func (t *streamIdleTimeoutTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	resp.Body = modelResponseBody(resp, t.timeout)
	return resp, nil
}

func modelResponseBody(resp *http.Response, idle time.Duration) io.ReadCloser {
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return newTimedBodyReader(resp.Body, modelErrorBodyTimeout, false)
	}
	return newIdleTimeoutReader(resp.Body, idle)
}

type idleTimeoutReader struct {
	rc        io.ReadCloser
	timeout   time.Duration
	timer     *time.Timer
	deadline  time.Time
	mu        sync.Mutex
	closed    bool
	timedOut  bool
	readEnded bool
}

func newIdleTimeoutReader(rc io.ReadCloser, timeout time.Duration) io.ReadCloser {
	return newTimedBodyReader(rc, timeout, true)
}

func newTimedBodyReader(rc io.ReadCloser, timeout time.Duration, sliding bool) io.ReadCloser {
	if timeout <= 0 || rc == nil {
		return rc
	}
	r := &idleTimeoutReader{rc: rc, deadline: time.Now().Add(timeout)}
	if sliding {
		r.timeout = timeout
	}
	r.mu.Lock() // Publish the timer before its callback can acquire the lock.
	r.timer = time.AfterFunc(timeout, r.onTimeout)
	r.mu.Unlock()
	return r
}

func (r *idleTimeoutReader) onTimeout() {
	r.mu.Lock()
	if r.closed || r.readEnded || r.timedOut {
		r.mu.Unlock()
		return
	}
	// An already-dispatched callback may acquire the lock after a successful
	// read extended the deadline. Honor the active deadline, not the old timer.
	if remaining := time.Until(r.deadline); remaining > 0 {
		r.timer.Reset(remaining)
		r.mu.Unlock()
		return
	}
	r.timedOut = true
	r.mu.Unlock()
	_ = r.rc.Close()
}

func (r *idleTimeoutReader) Read(p []byte) (int, error) {
	n, err := r.rc.Read(p)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.timedOut {
		return n, errStreamIdleTimeout
	}
	if err != nil {
		r.readEnded = true
		r.timer.Stop()
	} else if !r.closed && r.timeout > 0 && n > 0 {
		r.deadline = time.Now().Add(r.timeout)
		r.timer.Reset(r.timeout)
	}
	return n, err
}

// reusableSSETail identifies streams whose body must reach EOF before
// net/http can pool the connection. HTTP/2 can close an individual stream
// without giving up the connection, and Connection: close can't be salvaged.
func reusableSSETail(resp *http.Response) *idleTimeoutReader {
	if resp.ProtoMajor != 1 || resp.Close {
		return nil
	}
	body, _ := resp.Body.(*idleTimeoutReader)
	return body
}

// drainCompletedTail runs only after the adapter accepts the terminal event,
// with no other body reader. A short, non-renewing deadline keeps a slow relay
// from holding up the next step. Tail errors do not invalidate the result;
// the caller still closes the body on every path.
func (r *idleTimeoutReader) drainCompletedTail() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.closed || r.timedOut || r.readEnded || r.timeout == 0 {
		r.mu.Unlock()
		return
	}
	r.timeout = 0 // Don't extend the deadline as more tail bytes arrive.
	r.deadline = time.Now().Add(completedSSETailTimeout)
	r.timer.Reset(completedSSETailTimeout)
	r.mu.Unlock()
	_, _ = io.Copy(io.Discard, io.LimitReader(r, maxCompletedSSETail))
}

func (r *idleTimeoutReader) Close() error {
	r.mu.Lock()
	r.closed = true
	if r.timer != nil {
		r.timer.Stop()
	}
	r.mu.Unlock()
	return r.rc.Close()
}

// modelRequestHeaders is shared by SDK transports and direct request builders
// (Responses and model listing). Explicit per-model headers win over defaults.
func modelRequestHeaders(cfg ConfigState) map[string]string {
	headers := normalizeCustomHeaders(cfg.CustomHeaders)
	if headers == nil {
		headers = make(map[string]string, 1)
	}
	if _, ok := headers["User-Agent"]; !ok {
		headers["User-Agent"] = effectiveUserAgent(cfg)
	}
	return headers
}

func applyModelHeaders(req *http.Request, cfg ConfigState) {
	for key, value := range modelRequestHeaders(cfg) {
		req.Header.Set(key, value)
	}
}

// Apply after the SDK has set its headers, without mutating its request.
type modelHeadersTransport struct {
	base    http.RoundTripper
	headers map[string]string
}

func (t *modelHeadersTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	for key, value := range t.headers {
		clone.Header.Set(key, value)
	}
	return t.base.RoundTrip(clone)
}

// Cache both the proxy snapshot and its transport. Routing and dial exemptions
// must use the same snapshot when the system proxy changes.
const maxProxyTransports = 8
const systemProxyRefreshInterval = time.Minute

type proxyTransportEntry struct {
	transport *http.Transport
	checked   time.Time
	used      time.Time
	resolved  resolvedProxy
}

var proxyTransportCache = struct {
	sync.Mutex
	entries    map[proxyTransportKey]proxyTransportEntry
	generation uint64
}{entries: map[proxyTransportKey]proxyTransportEntry{}}

type systemProxySnapshot struct {
	sync.Mutex
	revision   atomic.Uint64
	status     ProxyStatus
	checked    time.Time
	generation uint64
}

var systemProxyCache systemProxySnapshot

// Don't expire a newer detection published while a failed dial was in flight.
func (s *systemProxySnapshot) expire(revision uint64) {
	s.Lock()
	defer s.Unlock()
	if s.revision.Load() == revision {
		s.checked = time.Time{}
	}
}

// Coalesce platform detection across transport keys. macOS may invoke scutil,
// so this lock must never be acquired while the transport pool is locked.
func (s *systemProxySnapshot) get(generation uint64, detect func() ProxyStatus) (ProxyStatus, time.Time) {
	s.Lock()
	defer s.Unlock()
	// An obsolete waiter cannot replace a snapshot from a newer config generation.
	if generation >= s.generation && (s.generation != generation || s.checked.IsZero() || time.Since(s.checked) >= systemProxyRefreshInterval) {
		s.status = detect()
		s.checked = time.Now()
		s.generation = generation
		s.revision.Add(1)
	}
	return s.status, s.checked
}

type proxyTransportKey struct {
	mode          string
	proxyURL      string
	proxyNoProxy  string
	allowPrivate  bool
	headerTimeout time.Duration
}

func proxyHTTPTransport(cfg ConfigState, allowPrivate bool) *http.Transport {
	return proxyHTTPTransportWithHeaderTimeout(cfg, allowPrivate, defaultStreamIdleTimeout)
}

func proxyHTTPTransportWithHeaderTimeout(cfg ConfigState, allowPrivate bool, headerTimeout time.Duration) *http.Transport {
	key := proxyTransportKey{normalizeProxyMode(cfg.ProxyMode), strings.TrimSpace(cfg.ProxyURL), strings.TrimSpace(cfg.ProxyNoProxy), allowPrivate, headerTimeout}
	for {
		proxyTransportCache.Lock()
		now := time.Now()
		entry, exists := proxyTransportCache.entries[key]
		// System transports must see forced refreshes from other clients too.
		if exists && key.mode != proxyModeSystem {
			entry.used = now
			proxyTransportCache.entries[key] = entry
			proxyTransportCache.Unlock()
			return entry.transport
		}
		generation := proxyTransportCache.generation
		proxyTransportCache.Unlock()

		var resolved resolvedProxy
		checked := time.Now()
		if key.mode == proxyModeSystem {
			status, at := systemProxyCache.get(generation, detectPlatformProxy)
			checked = at
			resolved = resolveDetectedSystemProxy(status, cfg.ProxyNoProxy)
		} else {
			resolved = resolveProxy(cfg)
		}

		proxyTransportCache.Lock()
		if generation != proxyTransportCache.generation {
			proxyTransportCache.Unlock()
			continue // A configuration save invalidated the snapshot during detection.
		}
		now = time.Now()
		entry, exists = proxyTransportCache.entries[key]
		if exists && (entry.checked.After(checked) || entry.resolved == resolved) {
			if checked.After(entry.checked) {
				entry.checked = checked
			}
			entry.used = now
			proxyTransportCache.entries[key] = entry
			proxyTransportCache.Unlock()
			return entry.transport
		}
		var retired *http.Transport
		if exists {
			retired = entry.transport
		} else if len(proxyTransportCache.entries) >= maxProxyTransports {
			var oldest proxyTransportKey
			var oldestTime time.Time
			for k, e := range proxyTransportCache.entries {
				if oldestTime.IsZero() || e.used.Before(oldestTime) {
					oldest, oldestTime = k, e.used
				}
			}
			retired = proxyTransportCache.entries[oldest].transport
			delete(proxyTransportCache.entries, oldest)
		}
		transport := newResolvedProxyHTTPTransportWithHeaderTimeout(resolved, allowPrivate, headerTimeout)
		proxyTransportCache.entries[key] = proxyTransportEntry{transport, checked, now, resolved}
		proxyTransportCache.Unlock()
		if retired != nil {
			retired.CloseIdleConnections()
		}
		return transport
	}
}

// invalidateProxyTransportCache closes and drops every cached *http.Transport.
// Called by SaveConfig when the user changes proxy-related config fields so
// that idle connections through the old proxy are released immediately
// instead of lingering up to IdleConnTimeout (90s). Safe to call from any
// goroutine; callers that already hold a Transport reference may continue
// using it — the Transport remains valid until its last reference is gone.
func invalidateProxyTransportCache() {
	proxyTransportCache.Lock()
	old := proxyTransportCache.entries
	proxyTransportCache.entries = map[proxyTransportKey]proxyTransportEntry{}
	proxyTransportCache.generation++
	proxyTransportCache.Unlock()
	for _, t := range old {
		t.transport.CloseIdleConnections()
	}
}

func newProxyHTTPTransport(cfg ConfigState, allowPrivate bool) *http.Transport {
	return newResolvedProxyHTTPTransport(resolveProxy(cfg), allowPrivate)
}

func newResolvedProxyHTTPTransport(resolved resolvedProxy, allowPrivate bool) *http.Transport {
	return newResolvedProxyHTTPTransportWithHeaderTimeout(resolved, allowPrivate, defaultStreamIdleTimeout)
}

func newResolvedProxyHTTPTransportWithHeaderTimeout(resolved resolvedProxy, allowPrivate bool, headerTimeout time.Duration) *http.Transport {
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	match := proxyMatcher(resolved)
	transport := &http.Transport{
		Proxy:                  func(req *http.Request) (*url.URL, error) { return match(req.URL) },
		OnProxyConnectResponse: checkProxyConnectResponse,
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           100,
		MaxIdleConnsPerHost:    10,
		IdleConnTimeout:        90 * time.Second,
		TLSHandshakeTimeout:    10 * time.Second,
		ExpectContinueTimeout:  time.Second,
		ResponseHeaderTimeout:  headerTimeout,
	}
	// Apply the private-network guard on every dial path, including the
	// NO_PROXY direct-connection path when a proxy is configured. Without
	// this, hosts matched by NO_PROXY were dialed directly with a bare
	// Dialer, bypassing the allowPrivateNetwork=false restriction (SSRF).
	// The user-configured proxy server itself is always reachable.
	transport.DialContext = guardedDialContext(dialer, allowPrivate, resolvedProxyHosts(resolved))
	return transport
}

func resolvedProxyHosts(resolved resolvedProxy) map[string]struct{} {
	hosts := map[string]struct{}{}
	if !resolved.status.Enabled || resolved.status.Error != "" {
		return hosts
	}
	for _, raw := range []string{resolved.status.HTTPProxy, resolved.status.HTTPSProxy} {
		if u, err := url.Parse(raw); err == nil && u.Hostname() != "" {
			hosts[strings.ToLower(u.Hostname())] = struct{}{}
		}
	}
	return hosts
}

func guardedDialContext(dialer *net.Dialer, allowPrivate bool, allowHosts map[string]struct{}) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		// Include DNS and every address attempt in the same dial budget.
		if dialer.Timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, dialer.Timeout)
			defer cancel()
		}
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if _, ok := allowHosts[strings.ToLower(host)]; ok || allowPrivate {
			return dialer.DialContext(ctx, network, address)
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for i, ipAddr := range ips {
			if !allowPrivate && isPrivateHTTPAddress(ipAddr.IP) {
				lastErr = fmt.Errorf("refusing private or local network address %s for host %s", ipAddr.IP, host)
				continue
			}
			attemptCtx := ctx
			cancel := func() {}
			if deadline, ok := ctx.Deadline(); ok {
				attemptCtx, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(len(ips)-i))
			}
			conn, dialErr := dialer.DialContext(attemptCtx, network, net.JoinHostPort(ipAddr.String(), port))
			cancel()
			if dialErr == nil {
				return conn, nil
			} else {
				lastErr = dialErr
			}
		}
		if lastErr == nil {
			lastErr = fmt.Errorf("resolve %s: no addresses", host)
		}
		return nil, lastErr
	}
}

func proxyEnvironment(cfg ConfigState, base []string) []string {
	env := removeEnvKeys(base, "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy")
	resolved := resolveProxy(cfg)
	if !resolved.status.Enabled || resolved.status.Error != "" {
		return env
	}
	if resolved.status.HTTPProxy != "" {
		env = append(env, "HTTP_PROXY="+resolved.status.HTTPProxy, "http_proxy="+resolved.status.HTTPProxy)
	}
	if resolved.status.HTTPSProxy != "" {
		env = append(env, "HTTPS_PROXY="+resolved.status.HTTPSProxy, "https_proxy="+resolved.status.HTTPSProxy)
	}
	if strings.HasPrefix(strings.ToLower(resolved.status.HTTPProxy), "socks") {
		env = append(env, "ALL_PROXY="+resolved.status.HTTPProxy, "all_proxy="+resolved.status.HTTPProxy)
	}
	// Export portable IPv4 wildcard rules as CIDRs for child processes.
	// Arbitrary Windows globs and <local> have no universal NO_PROXY equivalent.
	noProxy := mergeNoProxy(strings.Join([]string{resolved.windowsBypass, resolved.status.NoProxy}, ","))
	env = append(env, "NO_PROXY="+noProxy, "no_proxy="+noProxy)
	return env
}

func removeEnvKeys(env []string, keys ...string) []string {
	blocked := map[string]bool{}
	for _, key := range keys {
		blocked[strings.ToLower(key)] = true
	}
	out := make([]string, 0, len(env))
	for _, item := range env {
		key, _, _ := strings.Cut(item, "=")
		if !blocked[strings.ToLower(key)] {
			out = append(out, item)
		}
	}
	return out
}

func detectEnvironmentProxy() ProxyStatus {
	rawHTTP := firstEnv("HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy")
	rawHTTPS := firstEnv("HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy")
	httpProxy := normalizeProxyURL(rawHTTP, "http")
	httpsProxy := normalizeProxyURL(rawHTTPS, "http")
	status := ProxyStatus{Source: "environment", HTTPProxy: httpProxy, HTTPSProxy: httpsProxy, NoProxy: firstEnv("NO_PROXY", "no_proxy")}
	status.direct = rawHTTP == "" && rawHTTPS == ""
	status.Enabled = httpProxy != "" || httpsProxy != ""
	return status
}

func firstEnv(keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return ""
}

func normalizeProxyURL(value, defaultScheme string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if !strings.Contains(value, "://") {
		value = defaultScheme + "://" + value
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" {
		return ""
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return ""
	}
	return parsed.String()
}

func mergeNoProxy(value string) string {
	parts := []string{"localhost", "127.0.0.1", "::1"}
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ';' }) {
		part = strings.TrimSpace(part)
		if part != "" && part != "<local>" {
			parts = append(parts, proxyIPv4WildcardCIDR(part))
		}
	}
	return strings.Join(parts, ",")
}

func sanitizeProxyStatus(status ProxyStatus) ProxyStatus {
	status.HTTPProxy = redactProxyURL(status.HTTPProxy)
	status.HTTPSProxy = redactProxyURL(status.HTTPSProxy)
	return status
}

func redactProxyURL(value string) string {
	parsed, err := url.Parse(value)
	if err != nil || parsed.User == nil {
		return value
	}
	parsed.User = url.UserPassword(parsed.User.Username(), "***")
	return parsed.String()
}
