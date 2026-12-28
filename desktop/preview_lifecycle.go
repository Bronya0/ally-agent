// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/internal/previewdiag"
	"ally-dev/locales"
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const maxLivePreviews = 4

const previewRetention = 10 * time.Second

type previewRequest struct {
	Key, Kind, Source string
	Dark              bool
}

type previewSurface interface {
	Load(previewRequest)
	Destroy()
	IsDestroyed() bool
	Native() ui.NativeWebView
	Status() (ready bool, err error)
}

type previewEntry struct {
	request     previewRequest
	surface     previewSurface
	err         error
	retainUntil time.Time
}

type previewPool struct{ entries map[string]*previewEntry }

func (e *previewEntry) matches(req previewRequest) bool {
	if e == nil || e.request != req {
		return false
	}
	if e.surface == nil || !e.surface.IsDestroyed() {
		return true
	}
	_, err := e.surface.Status()
	return err != nil // Failed realms stay failed until an explicit retry.
}

// Visible requests arrive in document order. Bound the set before reconciling,
// so a fifth visible block cannot repeatedly evict/recreate another preview.
func previewTargets(requests []previewRequest) []previewRequest {
	targets := make([]previewRequest, 0, maxLivePreviews)
	for _, req := range requests {
		duplicate := false
		for _, target := range targets {
			if target.Key == req.Key {
				duplicate = true
				break
			}
		}
		if !duplicate {
			targets = append(targets, req)
		}
		if len(targets) == maxLivePreviews {
			break
		}
	}
	return targets
}

func previewDeferred(requests []previewRequest, key string) bool {
	for _, req := range previewTargets(requests) {
		if req.Key == key {
			return false
		}
	}
	return true
}

func (p *previewPool) matches(targets []previewRequest, now time.Time) bool {
	for _, req := range targets {
		entry := p.entries[req.Key]
		if !entry.matches(req) || !entry.retainUntil.IsZero() {
			return false
		}
	}
	for key, entry := range p.entries {
		visible := false
		for _, req := range targets {
			if req.Key == key {
				visible = true
				break
			}
		}
		if !visible && (entry.retainUntil.IsZero() || !now.Before(entry.retainUntil)) {
			return false
		}
	}
	return true
}

// Visible previews take priority. Keep recently hidden pages only in unused
// slots; if a new preview needs a slot, reuse the oldest hidden surface.
func (p *previewPool) sync(targets []previewRequest, now time.Time, create func() (previewSurface, error)) time.Time {
	wanted := make(map[string]bool, len(targets))
	for _, req := range targets {
		wanted[req.Key] = true
	}
	var hidden []*previewEntry
	for key, entry := range p.entries {
		if !wanted[key] {
			if entry.retainUntil.IsZero() {
				entry.retainUntil = now.Add(previewRetention)
			}
			hidden = append(hidden, entry)
		}
	}
	sort.Slice(hidden, func(i, j int) bool { return hidden[i].retainUntil.After(hidden[j].retainUntil) })
	next := make(map[string]*previewEntry, maxLivePreviews)
	var spare []previewSurface
	for i, entry := range hidden {
		if i < maxLivePreviews-len(targets) && now.Before(entry.retainUntil) {
			next[entry.request.Key] = entry
		} else if entry.surface != nil && !entry.surface.IsDestroyed() {
			spare = append(spare, entry.surface)
		}
	}
	for _, req := range targets {
		entry := p.entries[req.Key]
		if entry.matches(req) {
			entry.retainUntil = time.Time{}
			next[req.Key] = entry
			continue
		}
		var surface previewSurface
		if entry != nil && entry.surface != nil && !entry.surface.IsDestroyed() {
			surface = entry.surface
		}
		if surface == nil && len(spare) > 0 {
			surface, spare = spare[len(spare)-1], spare[:len(spare)-1]
		}
		var err error
		if surface == nil {
			surface, err = create()
		}
		if surface != nil {
			surface.Load(req)
		}
		next[req.Key] = &previewEntry{request: req, surface: surface, err: err}
	}
	for _, surface := range spare {
		surface.Destroy()
	}
	p.entries = next
	var expiry time.Time
	for _, entry := range next {
		if !entry.retainUntil.IsZero() && (expiry.IsZero() || entry.retainUntil.Before(expiry)) {
			expiry = entry.retainUntil
		}
	}
	return expiry
}

func (p *previewPool) retry(req previewRequest) {
	entry := p.entries[req.Key]
	if entry == nil || entry.request != req {
		return
	}
	if entry.surface != nil && !entry.surface.IsDestroyed() {
		entry.err = nil
		entry.surface.Load(req)
		return
	}
	delete(p.entries, req.Key)
}

func (p *previewPool) release(prefix string) {
	for key, entry := range p.entries {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if entry.surface != nil && !entry.surface.IsDestroyed() {
			entry.surface.Destroy()
		}
		delete(p.entries, key)
	}
}

type previewLoadState struct {
	generation uint64
	ready      bool
	err        error
}

func (s *previewLoadState) begin() string {
	s.generation++
	s.ready, s.err = false, nil
	return fmt.Sprintf("ally-preview-ready:%d", s.generation)
}

func (s *previewLoadState) complete(token string) bool {
	if token != fmt.Sprintf("ally-preview-ready:%d", s.generation) || s.ready || s.err != nil {
		return false
	}
	s.ready = true
	return true
}

// Keep native failure handling testable without creating an OS window.
type previewBrowser interface {
	EvalContext(context.Context, string) (any, error)
	OnDidFailLoad(func(*mygo.LoadError)) func()
	OnRenderProcessGone(func(string)) func()
	OnConsoleMessage(func(mygo.ConsoleMessage)) func()
	LoadURL(string) error
	Destroy()
	IsDestroyed() bool
}

type nativePreviewBrowser struct{ *mygo.WebView }

func (b nativePreviewBrowser) EvalContext(ctx context.Context, code string) (any, error) {
	return b.Page().EvalContext(ctx, code)
}
func (b nativePreviewBrowser) OnDidFailLoad(fn func(*mygo.LoadError)) func() {
	return b.Page().OnDidFailLoad(fn)
}
func (b nativePreviewBrowser) OnRenderProcessGone(fn func(string)) func() {
	return b.Page().OnRenderProcessGone(fn)
}
func (b nativePreviewBrowser) OnConsoleMessage(fn func(mygo.ConsoleMessage)) func() {
	return b.Page().OnConsoleMessage(fn)
}
func (b nativePreviewBrowser) LoadURL(raw string) error { return b.Page().LoadURL(raw) }

type nativePreview struct {
	view          *mygo.WebView
	browser       previewBrowser
	state         previewLoadState
	timer         *time.Timer
	update        func(func())
	offTitle      func()
	offMedia      func()
	offConsole    func()
	offFailure    []func()
	probeCancel   context.CancelFunc
	onFailure     func(error)
	documentURL   string
	mediaToken    string
	imageDocument bool
}

func (p *nativePreview) Native() ui.NativeWebView { return p.view }
func (p *nativePreview) IsDestroyed() bool {
	return p.browser == nil || p.browser.IsDestroyed()
}
func (p *nativePreview) Status() (bool, error) { return p.state.ready, p.state.err }
func (p *nativePreview) LoadFile(path string) error {
	p.retireContent()
	p.state.begin()
	raw := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(path), "/")}).String()
	p.watchConsole("file", raw)
	if err := p.view.Page().LoadFile(path); err != nil {
		p.stopConsole()
		return err
	}
	p.watchPage(raw, true)
	return nil
}
func (p *nativePreview) LoadHTML(source string) {
	p.retireContent()
	p.state.begin()
	p.view.Page().LoadHTML(source, "")
	p.watchPage("about:blank", true)
}

// WebView2's NavigateToString is limited to 2 MB. Office previews use our
// in-process protocol so documents with embedded assets don't hit that limit.
func (p *nativePreview) loadOfficeDocument(source string) error {
	p.retireContent()
	p.state.begin()
	p.documentURL = storePreviewDocument(source)
	p.watchConsole("office", p.documentURL)
	if err := p.browser.LoadURL(p.documentURL); err != nil {
		p.retireContent()
		return err
	}
	p.watchPage(p.documentURL, true)
	return nil
}

func (p *nativePreview) watchConsole(kind, expectedURL string) {
	p.offConsole = previewdiag.Watch(kind, expectedURL, false, p.browser.OnConsoleMessage)
}

func (p *nativePreview) stopConsole() {
	if p.offConsole != nil {
		p.offConsole()
		p.offConsole = nil
	}
}

func (p *nativePreview) watchPage(expectedURL string, readyOnProbe bool) {
	generation, browser, update := p.state.generation, p.browser, p.update
	p.watchFailures(expectedURL)
	// Windows may fail to create its controller after NewWebView returned.
	// A single bounded probe catches this; it is not a polling loop.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	p.probeCancel = cancel
	go func() {
		value, err := browser.EvalContext(ctx, "document.readyState")
		canceled := ctx.Err() == context.Canceled
		cancel()
		if canceled {
			return
		}
		update(func() {
			if p.state.generation != generation || p.IsDestroyed() || p.state.err != nil {
				return
			}
			p.probeCancel = nil
			if err != nil || value == nil {
				if err == nil {
					err = fmt.Errorf("%s", locales.Text("预览健康检查无响应"))
				}
				p.failContent(generation, fmt.Errorf(locales.Text("预览不可用：%w，请重试"), err), true)
			} else if readyOnProbe {
				p.state.ready = true
			}
		})
	}()
}

func (p *nativePreview) watchFailures(expectedURL string) {
	generation, browser, update := p.state.generation, p.browser, p.update
	p.offFailure = append(p.offFailure,
		browser.OnDidFailLoad(func(err *mygo.LoadError) {
			if err == nil || err.URL != "" && err.URL != expectedURL {
				return
			}
			failure := fmt.Errorf(locales.Text("预览加载失败：%s"), err.Description)
			update(func() { p.failContent(generation, failure, false) })
		}),
		browser.OnRenderProcessGone(func(reason string) {
			update(func() {
				p.failContent(generation, fmt.Errorf(locales.Text("预览进程已退出：%s，请重试"), reason), true)
			})
		}),
	)
}

func (p *nativePreview) failContent(generation uint64, err error, broken bool) {
	if p.state.generation != generation || p.IsDestroyed() || p.state.err != nil {
		return
	}
	failed := p.onFailure
	if broken {
		p.Destroy()
	} else {
		p.Reset() // Stop failed content while keeping a healthy native slot.
	}
	p.state.ready, p.state.err = false, err
	if failed != nil {
		failed(err)
	}
}
func (p *nativePreview) retireContent() {
	p.stopConsole()
	if p.probeCancel != nil {
		p.probeCancel()
		p.probeCancel = nil
	}
	for _, off := range p.offFailure {
		off()
	}
	p.offFailure = nil
	p.onFailure = nil
	p.mediaToken = ""
	p.imageDocument = false
	if p.offMedia != nil {
		p.offMedia()
		p.offMedia = nil
	}
	p.state.generation++
	p.state.ready, p.state.err = false, nil
	if p.timer != nil {
		p.timer.Stop()
		p.timer = nil
	}
	releasePreviewDocument(p.documentURL)
	p.documentURL = ""
}

func (p *nativePreview) Reset() {
	p.retireContent()
	if !p.IsDestroyed() {
		// LoadURL also clears MyGo's remembered LoadHTML body, and navigation
		// stops the old media, requests and decoder without rebuilding WebView.
		_ = p.browser.LoadURL("about:blank")
	}
}

func (p *nativePreview) Destroy() {
	p.retireContent()
	if p.offTitle != nil {
		p.offTitle()
		p.offTitle = nil
	}
	if p.browser != nil {
		p.browser.Destroy()
		p.browser = nil
	}
	p.view = nil
}

func (p *nativePreview) Load(req previewRequest) {
	p.retireContent()
	token := p.state.begin()
	generation := p.state.generation
	p.timer = time.AfterFunc(20*time.Second, func() {
		p.update(func() {
			if p.IsDestroyed() || p.state.generation != generation || p.state.ready {
				return
			}
			p.failContent(generation, fmt.Errorf("%s", locales.Text("预览加载超时，请重试")), false)
		})
	})
	document := ""
	if req.Kind == "mermaid" {
		document = mermaidDocument(req.Source, req.Dark)
	} else {
		document = toolHTMLDocument(req.Source)
	}
	p.documentURL = storePreviewDocument(previewReadyDocument(document, token, req.Kind == "mermaid"))
	kind := "html"
	if req.Kind == "mermaid" {
		kind = "mermaid"
	}
	p.watchConsole(kind, p.documentURL)
	if err := p.browser.LoadURL(p.documentURL); err != nil {
		p.failContent(generation, err, false)
		return
	}
	p.watchPage(p.documentURL, false)
}

// The background shows through whatever a document leaves transparent. Tool
// previews author dark documents that paint themselves; a workspace file preview
// shows someone else's page, which expects the white canvas of a browser.
const (
	toolPreviewBackground = "#1b1b1b"
	filePreviewBackground = "#ffffff"
)

func (a *desktop) newPreviewSurface() (previewSurface, error) {
	return a.newNativePreview(false, toolPreviewBackground)
}

func previewAutoplayAllowed(media bool) bool {
	return media || runtime.GOOS == "windows"
}

func (a *desktop) newNativePreview(autoplay bool, background string) (*nativePreview, error) {
	page := mygo.PageOptions{PinchZoom: true, ZoomControl: true, Untrusted: true}
	// WebView2 freezes this policy at its first page, even if that page is
	// not a media preview. Other platforms only allow it for media players.
	if previewAutoplayAllowed(autoplay) {
		page.Autoplay = mygo.AutoplayAllow
	}
	view, err := a.win.NewWebView(mygo.WebViewOptions{BackgroundColor: background, Page: page})
	if err != nil {
		return nil, err
	}
	view.Page().OnWillNavigate(func(e *mygo.NavigateEvent) { e.PreventDefault() })
	view.Page().SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
	p := &nativePreview{view: view, browser: nativePreviewBrowser{view}, update: func(fn func()) { a.win.Update(func() { fn(); a.touchUI("preview") }) }}
	p.offTitle = view.Page().OnPageTitleUpdated(func(e *mygo.TitleEvent) {
		e.PreventDefault()
		token := e.Title
		p.update(func() {
			if !p.IsDestroyed() && p.state.complete(token) && p.timer != nil {
				p.timer.Stop()
				p.timer = nil
			}
		})
	})
	return p, nil
}

func (a *desktop) schedulePreviewSync() {
	if a.win == nil || a.closing || a.mainWindowHidden || a.win.IsMinimized() {
		return
	}
	now := time.Now()
	if !a.previews.matches(previewTargets(a.previewRequests), now) {
		a.schedulePreviewSyncAt(now.Add(120 * time.Millisecond))
	}
}

func (a *desktop) schedulePreviewSyncAt(deadline time.Time) {
	if a.previewTimer != nil {
		if !deadline.Before(a.previewTimerDeadline) {
			return
		}
		a.previewTimer.Stop()
	}
	a.previewTimerDeadline = deadline
	generation, win := a.previewGeneration, a.win
	a.previewTimer = time.AfterFunc(max(time.Until(deadline), 0), func() {
		win.Update(func() {
			if generation != a.previewGeneration || a.closing || a.previewTimerDeadline != deadline {
				return
			}
			a.previewTimer = nil
			a.previewTimerDeadline = time.Time{}
			if a.mainWindowHidden || a.win.IsMinimized() {
				return
			}
			expiry := a.previews.sync(previewTargets(a.previewRequests), time.Now(), a.newPreviewSurface)
			a.touchUI("preview")
			if !expiry.IsZero() {
				a.schedulePreviewSyncAt(expiry)
			}
		})
	})
}

func (a *desktop) previewView(req previewRequest) {
	a.previewViewSized(req, false)
}

func (a *desktop) previewViewSized(req previewRequest, fullscreen bool) {
	box := ui.Column().Key("preview-"+req.Key).Style(style.Width(style.Fill), style.MinWidth(0))
	if fullscreen {
		box.Style(style.Grow(1), style.MinHeight(0))
	} else {
		box.Style(style.Height(420))
	}
	visible := box.InView(ui.InViewOptions{})
	add := func() {
		a.previewRequests = append(a.previewRequests, req)
		a.schedulePreviewSync()
	}
	remove := func() {
		for i, existing := range a.previewRequests {
			if existing == req {
				a.previewRequests = slices.Delete(a.previewRequests, i, i+1)
				a.schedulePreviewSync()
				break
			}
		}
	}
	ui.Watch(func() bool { return fullscreen || visible.Get() }, func(in, prev bool) {
		if in {
			add()
		} else if prev {
			remove()
		}
	})
	ui.OnCleanup(remove)
	box.Children(func() {
		type status struct {
			surface         previewSurface
			ready, deferred bool
			err             string
		}
		ui.DynamicOn(func() status {
			a.viewRevision("preview").Get()
			var state status
			if entry := a.previews.entries[req.Key]; entry != nil && entry.request == req {
				state.surface = entry.surface
				err := entry.err
				if state.surface != nil {
					state.ready, err = state.surface.Status()
					if state.surface.IsDestroyed() {
						state.surface = nil
					}
				}
				if err != nil {
					state.err = err.Error()
				}
			}
			state.deferred = visible.Get() && previewDeferred(a.previewRequests, req.Key)
			return state
		}, func(state status) {
			if state.surface != nil && state.err == "" {
				ui.WebView(state.surface.Native()).Key("surface").Style(style.Width(style.Fill), style.Height(style.Fill), style.Radius(radiusSmall), style.BorderWidth(1), style.BorderColor(style.Palette.Border))
			}
			if state.err != "" {
				notice("error", state.err, a.secondaryInk())
				flat(locales.Text("重试预览")).OnClick(func() { a.previews.retry(req); a.schedulePreviewSync(); a.touchUI("preview") })
			} else if !state.ready {
				if state.deferred {
					ui.Text(locales.Text("同屏最多加载 4 个预览，滚动后自动加载")).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()))
					return
				}
				ui.Column().Key("loading").Style(style.Position(style.Absolute), style.Top(0), style.Left(0), style.Right(0), style.Bottom(0), style.Align(style.Center), style.Justify(style.Center), style.Gap(gapField), style.Background(style.Palette.Surface), style.Radius(radiusSmall), style.BorderWidth(1), style.BorderColor(style.Palette.Border)).Label(locales.Text("正在加载图表预览")).Children(func() {
					ui.Spinner().Key("spinner").Style(style.Width(20), style.Height(20), style.TextColor(style.Palette.Accent))
					ui.Text(locales.Text("正在加载图表…")).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()))
				})
			}
		})
	})
}

func (a *desktop) releaseSessionHTMLPreviews(sessionID string) {
	prefix := sessionID + ":"
	for key := range a.mermaidThemes {
		if strings.HasPrefix(key, prefix) {
			delete(a.mermaidThemes, key)
		}
	}
	if a.mermaidFullscreen != nil && strings.HasPrefix(a.mermaidFullscreen.request.Key, prefix) {
		a.mermaidFullscreen = nil
	}
	a.previews.release(prefix)
	requests := a.previewRequests[:0]
	for _, req := range a.previewRequests {
		if !strings.HasPrefix(req.Key, prefix) {
			requests = append(requests, req)
		}
	}
	clear(a.previewRequests[len(requests):])
	a.previewRequests = requests
}

func (a *desktop) releaseAllHTMLPreviews() {
	a.mermaidFullscreen = nil
	a.mermaidThemes = nil
	a.previewGeneration++
	if a.previewTimer != nil {
		a.previewTimer.Stop()
		a.previewTimer = nil
	}
	a.previewTimerDeadline = time.Time{}
	a.previewRequests = nil
	a.previews.release("")
}
