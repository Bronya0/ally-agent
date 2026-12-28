// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestManualProxyIsFailClosedAndRedacted(t *testing.T) {
	cfg := ConfigState{ProxyMode: proxyModeManual, ProxyURL: "http://user:secret@127.0.0.1:7890"}
	req, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
	proxyURL, err := proxyForConfig(cfg, req)
	if err != nil {
		t.Fatal(err)
	}
	if proxyURL == nil || proxyURL.Host != "127.0.0.1:7890" {
		t.Fatalf("unexpected proxy: %v", proxyURL)
	}
	if strings.Contains(redactProxyURL(proxyURL.String()), "secret") {
		t.Fatal("proxy password must be redacted")
	}

	_, err = proxyForConfig(ConfigState{ProxyMode: proxyModeManual}, req)
	if err == nil {
		t.Fatal("missing manual proxy must fail instead of falling back to direct")
	}
}

func TestProxyOffIgnoresInheritedEnvironment(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9999")
	req, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
	proxyURL, err := proxyForConfig(ConfigState{ProxyMode: proxyModeOff}, req)
	if err != nil || proxyURL != nil {
		t.Fatalf("proxy off must force direct mode, proxy=%v err=%v", proxyURL, err)
	}
}

func TestProxyEnvironmentReplacesInheritedValues(t *testing.T) {
	env := proxyEnvironment(ConfigState{
		ProxyMode:    proxyModeManual,
		ProxyURL:     "socks5://127.0.0.1:7891",
		ProxyNoProxy: "example.test",
	}, []string{"PATH=test", "HTTP_PROXY=http://old", "NO_PROXY=old"})
	joined := strings.Join(env, "\n")
	for _, expected := range []string{"PATH=test", "HTTP_PROXY=socks5://127.0.0.1:7891", "NO_PROXY=localhost,127.0.0.1,::1,example.test"} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("proxy environment missing %q: %s", expected, joined)
		}
	}
	if strings.Contains(joined, "http://old") {
		t.Fatalf("old proxy should be removed: %s", joined)
	}
}

func TestEnvironmentProxyDetection(t *testing.T) {
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "all_proxy", "no_proxy"} {
		t.Setenv(key, "")
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:8888")
	t.Setenv("NO_PROXY", "localhost")
	status := detectEnvironmentProxy()
	if !status.Enabled || status.HTTPSProxy != "http://127.0.0.1:8888" || status.NoProxy != "localhost" {
		t.Fatalf("unexpected environment status: %#v", status)
	}
}

func TestIdleTimeoutReader(t *testing.T) {
	pr, pw := io.Pipe()
	defer pr.Close()
	reader := newIdleTimeoutReader(pr, 100*time.Millisecond)
	go func() {
		_, _ = pw.Write([]byte("chunk1"))
		time.Sleep(30 * time.Millisecond)
		_, _ = pw.Write([]byte("chunk2"))
		time.Sleep(30 * time.Millisecond)
		_ = pw.Close()
	}()
	buf := make([]byte, 64)
	n, err := reader.Read(buf)
	if err != nil || string(buf[:n]) != "chunk1" {
		t.Fatalf("first read failed: n=%d, err=%v", n, err)
	}
	n, err = reader.Read(buf)
	if err != nil || string(buf[:n]) != "chunk2" {
		t.Fatalf("second read failed: n=%d, err=%v", n, err)
	}
	_ = reader.Close()

	// Stalled read should time out with errStreamIdleTimeout
	pr2, pw2 := io.Pipe()
	defer pw2.Close()
	reader2 := newIdleTimeoutReader(pr2, 40*time.Millisecond)
	defer reader2.Close()
	buf2 := make([]byte, 64)
	_, err2 := reader2.Read(buf2)
	if !errors.Is(err2, errStreamIdleTimeout) {
		t.Fatalf("expected errStreamIdleTimeout, got %v", err2)
	}
}

func TestMislabeledModelStreamStillTimesOut(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-req.Context().Done()
	}))
	defer server.Close()
	client := &http.Client{Transport: &streamIdleTimeoutTransport{base: server.Client().Transport, timeout: 30 * time.Millisecond}, Timeout: time.Second}
	resp, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := resp.Body.Read(make([]byte, 1)); !errors.Is(err, errStreamIdleTimeout) {
		t.Fatalf("mislabeled stream did not time out: %v", err)
	}
}

func TestModelErrorBodyUsesAbsoluteBudget(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	body := modelResponseBody(&http.Response{StatusCode: 503, Body: pr}, time.Hour).(*idleTimeoutReader)
	defer body.Close()
	// Use a millisecond-scale deadline, preserving the actual policy selected for the error.
	body.mu.Lock()
	body.deadline = time.Now().Add(30 * time.Millisecond)
	body.timer.Reset(30 * time.Millisecond)
	deadline := body.deadline
	body.mu.Unlock()
	go func() {
		_, _ = pw.Write([]byte("x"))
	}()
	buf := make([]byte, 1)
	if n, err := body.Read(buf); n != 1 || err != nil {
		t.Fatalf("error body first chunk: n=%d err=%v", n, err)
	}
	body.mu.Lock()
	renewed := body.deadline != deadline
	body.mu.Unlock()
	if renewed {
		t.Fatal("error response extended its absolute deadline")
	}
	if _, err := body.Read(buf); !errors.Is(err, errStreamIdleTimeout) {
		t.Fatalf("stalled error response: %v", err)
	}
}
