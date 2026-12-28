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
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestGuardedDialAllowsProxyHostBypass verifies that the configured proxy
// server itself is exempt from the private-network guard: 127.0.0.1 is
// private, but as the proxy host it must be reachable (the dial fails only
// because the port is closed, not because of the guard).
func TestGuardedDialAllowsProxyHostBypass(t *testing.T) {
	dialer := &net.Dialer{Timeout: time.Second}
	guard := guardedDialContext(dialer, false, map[string]struct{}{"127.0.0.1": {}})
	_, err := guard(context.Background(), "tcp", "127.0.0.1:1")
	if err == nil {
		t.Fatal("expected dial error for closed port")
	}
	if strings.Contains(err.Error(), "refusing private") {
		t.Fatalf("proxy host must not be blocked by private guard: %v", err)
	}
}

func TestProxyTransportCacheBoundedAndReusable(t *testing.T) {
	invalidateProxyTransportCache()
	t.Cleanup(invalidateProxyTransportCache)
	cfg := ConfigState{ProxyMode: proxyModeManual, ProxyURL: "http://127.0.0.1:7890"}
	first := proxyHTTPTransport(cfg, false)
	if proxyHTTPTransport(cfg, false) != first {
		t.Fatal("transport was not reused")
	}
	for i := 0; i < maxProxyTransports+3; i++ {
		cfg.ProxyNoProxy = fmt.Sprintf("host%d.test", i)
		proxyHTTPTransport(cfg, false)
	}
	proxyTransportCache.Lock()
	count := len(proxyTransportCache.entries)
	proxyTransportCache.Unlock()
	if count > maxProxyTransports {
		t.Fatalf("unbounded cache: %d", count)
	}
}

func TestResolvedProxyTransportKeepsSnapshot(t *testing.T) {
	resolved := resolvedProxy{status: ProxyStatus{Mode: proxyModeManual, Enabled: true, HTTPProxy: "http://127.0.0.1:7890", HTTPSProxy: "http://127.0.0.1:7890"}}
	transport := newResolvedProxyHTTPTransport(resolved, false)
	defer transport.CloseIdleConnections()
	resolved.status.HTTPSProxy = "http://127.0.0.2:7891"
	req, _ := http.NewRequest("GET", "https://example.com", nil)
	proxy, err := transport.Proxy(req)
	if err != nil || proxy.Host != "127.0.0.1:7890" {
		t.Fatalf("snapshot changed: %v %v", proxy, err)
	}
	if transport.ResponseHeaderTimeout <= 0 {
		t.Fatal("missing response header timeout")
	}
}

func TestGuardedDialRejectsPrivateAndHonorsCancellation(t *testing.T) {
	guard := guardedDialContext(&net.Dialer{Timeout: time.Second}, false, nil)
	if conn, err := guard(context.Background(), "tcp", "127.0.0.1:80"); err == nil || !strings.Contains(err.Error(), "refusing private") {
		if conn != nil {
			conn.Close()
		}
		t.Fatalf("private address was not rejected: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	guard = guardedDialContext(&net.Dialer{Timeout: time.Second}, true, nil)
	if conn, err := guard(ctx, "tcp", "127.0.0.1:80"); err == nil {
		conn.Close()
		t.Fatal("canceled dial succeeded")
	}
}

func TestLongLivedClientRefreshesProxyTransport(t *testing.T) {
	// Proxy servers answer directly, so this regression test never uses public DNS.
	proxy := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, name)
		}))
	}
	first, second := proxy("first"), proxy("second")
	defer first.Close()
	defer second.Close()
	transport := func(address string) *http.Transport {
		return newProxyHTTPTransport(ConfigState{ProxyMode: proxyModeManual, ProxyURL: address}, true)
	}
	old, next := transport(first.URL), transport(second.URL)
	defer old.CloseIdleConnections()
	defer next.CloseIdleConnections()
	current := old
	client := &http.Client{Transport: &refreshingProxyTransport{current: func() *http.Transport { return current }}, Timeout: time.Second}
	for _, want := range []string{"first", "second"} {
		resp, err := client.Get("http://destination.invalid/resource")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || string(body) != want {
			t.Fatalf("proxy body=%q err=%v, want %q", body, err, want)
		}
		current = next
	}
}

func TestProviderRedirectProtectsCustomCredentials(t *testing.T) {
	var leaked atomic.Int32
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		leaked.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer destination.Close()
	var sameOrigin atomic.Bool
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/same":
			if req.Header.Get("X-Access-Token") == "sentinel" {
				sameOrigin.Store(true)
			}
			w.WriteHeader(http.StatusOK)
		case "/local":
			http.Redirect(w, req, "/same", http.StatusTemporaryRedirect)
		default:
			http.Redirect(w, req, destination.URL, http.StatusTemporaryRedirect)
		}
	}))
	defer origin.Close()
	client := modelHTTPClient(ConfigState{CustomHeaders: map[string]string{"X-Access-Token": "sentinel"}}, true, time.Second)
	resp, err := client.Get(origin.URL + "/local")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !sameOrigin.Load() {
		t.Fatal("same-origin redirect lost credential")
	}
	resp, err = client.Get(origin.URL + "/external")
	if resp != nil {
		resp.Body.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "cross-origin") || leaked.Load() != 0 {
		t.Fatalf("credential-bearing redirect: err=%v destination requests=%d", err, leaked.Load())
	}
}

func TestMCPAndModelHeaderBudgetsAreIndependent(t *testing.T) {
	invalidateProxyTransportCache()
	t.Cleanup(invalidateProxyTransportCache)
	cfg := ConfigState{ProxyMode: proxyModeOff}
	model := proxyHTTPTransport(cfg, true)
	mcp := proxyHTTPTransportWithHeaderTimeout(cfg, true, 0)
	if model == mcp || mcp.ResponseHeaderTimeout != 0 || model.ResponseHeaderTimeout != defaultStreamIdleTimeout {
		t.Fatal("MCP must use its call context instead of the model response-header deadline")
	}
	if proxyHTTPTransportWithHeaderTimeout(cfg, true, 0) != mcp {
		t.Fatal("MCP transport is not reused")
	}
}

func TestSystemProxySnapshotCoalescesAndInvalidates(t *testing.T) {
	var cache systemProxySnapshot
	var calls atomic.Int32
	detect := func() ProxyStatus {
		return ProxyStatus{HTTPProxy: fmt.Sprint(calls.Add(1))}
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Go(func() {
			status, at := cache.get(1, detect)
			if status.HTTPProxy != "1" || at.IsZero() {
				t.Errorf("unexpected snapshot: %#v", status)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("concurrent detection calls=%d", calls.Load())
	}
	status, _ := cache.get(2, detect)
	if status.HTTPProxy != "2" {
		t.Fatalf("invalidation did not refresh: %#v", status)
	}
	status, _ = cache.get(1, detect)
	if status.HTTPProxy != "2" || calls.Load() != 2 {
		t.Fatal("obsolete generation replaced the current snapshot")
	}
}
