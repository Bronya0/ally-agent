// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"weak"

	openai "github.com/sashabaranov/go-openai"
)

type chatRequestRetentionTransport struct {
	t       *testing.T
	encoded weak.Pointer[byte]
	base    http.RoundTripper
}

// WriterTo passes the SDK's actual backing bytes here without copying them.
// A weak reference tests the payload's lifetime, not only the request object.
func (tr *chatRequestRetentionTransport) Write(data []byte) (int, error) {
	if len(data) > 0 {
		tr.encoded = weak.Make(&data[0])
	}
	return len(data), nil
}

func (tr *chatRequestRetentionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tr.t.Helper()
	if req.GetBody == nil {
		tr.t.Fatal("request lost replay before HTTP completed")
	}
	replay, err := req.GetBody()
	if err != nil {
		tr.t.Fatal(err)
	}
	source, ok := replay.(io.WriterTo)
	if !ok {
		tr.t.Fatal("SDK replay no longer exposes borrowed bytes; retention fixture needs updating")
	}
	n, err := source.WriteTo(tr)
	_ = replay.Close()
	if err != nil || n < 512<<10 {
		tr.t.Fatal("request replay was incomplete")
	}
	return tr.base.RoundTrip(req)
}

func newChatRequestRetentionStream(t *testing.T, mode string) (*openai.ChatCompletionStream, *chatRequestRetentionTransport) {
	t.Helper()
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Messages       []struct{ Content string }
			Temperature    float64
			PromptCacheKey string `json:"prompt_cache_key"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload.Messages) != 1 || payload.Messages[0].Content != strings.Repeat("x", 512<<10) {
			t.Error("server did not receive the complete request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if mode != "plain" && payload.PromptCacheKey != "retention-test" || mode == "custom" && payload.Temperature != 0.5 {
			t.Error("request did not traverse the configured body rewrites")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sseChatChunk("answer")+sseChatFinishChunk("stop")+sseDone)
		w.(http.Flusher).Flush()
		<-release // Keep a real HTTP response open across the GC boundary.
	}))
	t.Cleanup(func() { close(release); server.Close() })
	tr := &chatRequestRetentionTransport{t: t, base: server.Client().Transport}
	cfg := openai.DefaultConfig("test")
	cfg.BaseURL = server.URL
	var transport http.RoundTripper = tr
	if mode == "custom" {
		transport = withModelBodyOverrides(transport, map[string]json.RawMessage{"temperature": json.RawMessage("0.5")})
	}
	if mode != "plain" {
		transport = &chatRequestRewriteTransport{base: transport, promptCacheKey: "retention-test"}
	}
	cfg.HTTPClient = chatHTTPClient{&http.Client{Transport: transport}}
	stream, err := openai.NewClientWithConfig(cfg).CreateChatCompletionStream(context.Background(), openai.ChatCompletionRequest{
		Model: "gpt-5", Messages: []openai.ChatCompletionMessage{{Role: "user", Content: strings.Repeat("x", 512<<10)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return stream, tr
}

func TestChatStreamReleasesSentRequestWhileReadingResponse(t *testing.T) {
	for _, mode := range []string{"plain", "rewrite", "custom"} {
		t.Run(mode, func(t *testing.T) {
			stream, tr := newChatRequestRetentionStream(t, mode)
			defer stream.Close()
			runtime.GC()
			if tr.encoded.Value() != nil {
				t.Fatal("open response retains the sent request and its replay body")
			}
			chunk, err := stream.Recv()
			if err != nil || len(chunk.Choices) != 1 || chunk.Choices[0].Delta.Content != "answer" {
				t.Fatalf("response after request release: %+v, err=%v", chunk, err)
			}
			if err := stream.Close(); err != nil {
				t.Fatal("response did not close")
			}
		})
	}
}

func TestChatHTTPClientPreservesRedirectReplay(t *testing.T) {
	const payload = "redirect replay"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != payload || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("redirect lost request payload, method, or authentication")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/stream", http.StatusTemporaryRedirect)
			return
		}
		_, _ = io.WriteString(w, "response")
	}))
	defer server.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+"/start", strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer test")
	resp, err := (chatHTTPClient{server.Client()}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || string(data) != "response" || requests.Load() != 2 || resp.StatusCode != http.StatusOK {
		t.Fatalf("redirected response = %q, requests=%d, err=%v", data, requests.Load(), err)
	}
	if req.GetBody == nil || resp.Request.URL.Path != "/stream" || resp.Request.Header.Get("Authorization") != "Bearer test" {
		t.Fatal("request release modified the original request or lost final metadata")
	}
}
