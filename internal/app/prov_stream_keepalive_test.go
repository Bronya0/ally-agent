// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

// Gate the server's final bytes on the first read after the terminal SSE data.
// If an adapter closes without reading the tail, the connection can't be reused.
type modelSSETailProbe struct {
	io.ReadCloser
	remaining int
	release   chan struct{}
}

func (p *modelSSETailProbe) Read(b []byte) (int, error) {
	if p.remaining <= 0 && p.release != nil {
		close(p.release)
		p.release = nil
	}
	n, err := p.ReadCloser.Read(b)
	p.remaining -= n
	return n, err
}

func TestCompletedModelStreamsReuseHTTP1Connections(t *testing.T) {
	const usage = "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":1,\"total_tokens\":9}}\n\n"
	const completed = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{}}\n\n"
	for _, tc := range []struct{ name, format, terminal, tail string }{
		{"chat_usage", apiFormatOpenAIChat, sseChatChunk("ok") + sseChatFinishChunk("stop") + usage, sseDone},
		{"chat_done", apiFormatOpenAIChat, sseChatChunk("ok") + sseDone, ": trailer\n\n"},
		{"responses", apiFormatOpenAIResponses, completed, ": trailer\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			releases := make(chan chan struct{}, 1)
			var connections atomic.Int32
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				release := <-releases
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, tc.terminal)
				w.(http.Flusher).Flush()
				if tc.tail == "" {
					<-r.Context().Done()
					return
				}
				select {
				case <-release:
					io.WriteString(w, tc.tail)
				case <-r.Context().Done():
				}
			}))
			server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
				if state == http.StateNew {
					connections.Add(1)
				}
			}
			server.Start()
			defer server.Close()
			base := server.Client().Transport
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				release := make(chan struct{})
				select {
				case releases <- release:
				case <-req.Context().Done():
					return nil, req.Context().Err()
				}
				resp, err := base.RoundTrip(req)
				if err == nil {
					resp.Body = &modelSSETailProbe{ReadCloser: resp.Body, remaining: len(tc.terminal), release: release}
				}
				return resp, err
			})}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			a := newModelTestApp(t)
			cfg := protocolConfig(server.URL, tc.format)
			history := []openai.ChatCompletionMessage{{Role: "user", Content: "test"}}
			for i := range 2 {
				var result *modelStreamResult
				var err error
				if tc.format == apiFormatOpenAIChat {
					watcher := &sseDoneWatcher{}
					sdk := openai.DefaultConfig(cfg.APIKey)
					sdk.BaseURL = server.URL
					sdk.HTTPClient = &http.Client{Transport: &chatRequestRewriteTransport{
						base: &streamIdleTimeoutTransport{base: client.Transport, timeout: defaultStreamIdleTimeout}, streamDone: watcher, skipRewrite: true,
					}}
					result, _, err = a.openAIChatStreamAttempt(ctx, cfg, openai.NewClientWithConfig(sdk), openai.ChatCompletionRequest{Model: cfg.Model, Messages: history}, watcher, nil)
				} else {
					body := buildOpenAIResponsesRequest(cfg, cfg.Model, history, nil, nil)
					stream, openErr := newOpenAIResponsesSSEStreamWithClient(ctx, cfg, body, client)
					if openErr != nil {
						t.Fatal(openErr)
					}
					result, _, err = a.consumeOpenAIResponsesStream(cfg, body, stream, nil)
				}
				if err != nil || result == nil || result.Content != "ok" {
					t.Fatalf("request %d: result=%+v, err=%v", i+1, result, err)
				}
			}
			want := int32(1)
			if tc.tail == "" {
				want = 2 // A stalled relay cannot leave a connection fit for reuse.
			}
			if got := connections.Load(); got != want || ctx.Err() != nil {
				t.Fatalf("two completed requests opened %d TCP connections, want %d; request deadline: %v", got, want, ctx.Err())
			}
		})
	}
}

func TestCompletedSSETailHasFixedDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pr, pw := io.Pipe()
		defer pw.Close()
		body := newIdleTimeoutReader(pr, defaultStreamIdleTimeout).(*idleTimeoutReader)
		defer body.Close()
		go func() {
			<-time.After(completedSSETailTimeout / 2)
			_, _ = io.WriteString(pw, ": keepalive\n\n")
		}()
		started := time.Now()
		body.drainCompletedTail()
		if elapsed := time.Since(started); elapsed != completedSSETailTimeout {
			t.Fatalf("a trickling tail delayed completion by %v, want %v", elapsed, completedSSETailTimeout)
		}
	})
}

func TestCompletedSSETailHasByteLimit(t *testing.T) {
	tail := strings.NewReader(strings.Repeat("x", maxCompletedSSETail+1))
	body := newIdleTimeoutReader(io.NopCloser(tail), defaultStreamIdleTimeout).(*idleTimeoutReader)
	defer body.Close()
	body.drainCompletedTail()
	if remaining := tail.Len(); remaining != 1 {
		t.Fatalf("unread bytes = %d, want 1 beyond the tail budget", remaining)
	}
}
