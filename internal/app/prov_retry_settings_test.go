package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

func TestRetrySettingsPersistZeroAndDefaultMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data, err := json.Marshal(ConfigState{LLMRetries: 0})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := readConfigFile(path)
	if err != nil || effectiveLLMRetries(loaded) != 0 {
		t.Fatalf("saved zero: retries=%d error=%v", loaded.LLMRetries, err)
	}
	if err := os.WriteFile(path, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err = readConfigFile(path)
	if err != nil || effectiveLLMRetries(loaded) != defaultLLMRetries {
		t.Fatalf("missing field: retries=%d error=%v", loaded.LLMRetries, err)
	}
}

func TestModelHTTPFailuresRespectRetrySettings(t *testing.T) {
	for _, status := range []int{400, 401, 402, 403, 404, 503} {
		for _, retries := range []int{0, 1} {
			t.Run(fmt.Sprintf("%d/retries=%d", status, retries), func(t *testing.T) {
				calls := 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls++
					if calls == 1 {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(status)
						fmt.Fprint(w, `{"error":{"message":"provider error"}}`)
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, sseChatChunk("recovered"), sseChatFinishChunk("stop"), sseDone)
				}))
				defer server.Close()
				a := newModelTestApp(t)
				a.retryWait = func(context.Context, time.Duration) error { return nil }
				cfg := ConfigState{APIFormat: apiFormatOpenAIChat, BaseURL: server.URL, APIKey: "key", LLMRetries: retries}
				result, err := a.streamModelResponse(context.Background(), cfg, "test-model", []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}, nil, nil)
				if calls != 1+retries {
					t.Fatalf("calls = %d, want %d", calls, 1+retries)
				}
				if retries == 0 && err == nil {
					t.Fatal("expected initial error")
				}
				if retries == 1 && (err != nil || result == nil || result.Content != "recovered") {
					t.Fatalf("retry did not recover: result=%+v err=%v", result, err)
				}
			})
		}
	}
}

func TestDisabledRetriesStopAfterEmptyOrOverflowResponse(t *testing.T) {
	for _, kind := range []string{"empty", "overflow"} {
		t.Run(kind, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if kind == "overflow" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, overflowLengthError)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, sseChatFinishChunk("stop"), sseDone)
			}))
			defer server.Close()
			a := newIsolatedChatTestApp(t)
			cfg := defaultConfigState()
			cfg.APIFormat, cfg.BaseURL, cfg.APIKey, cfg.Model = apiFormatOpenAIChat, server.URL, "key", "model"
			cfg.LLMRetries, cfg.Workspace = 0, t.TempDir()
			a.runChat(t.Context(), "run", ChatRequest{SessionID: "session", Message: "hello"}, cfg)
			if outcome := a.sessionRunOutcomes["session"]; outcome.Status != "error" || calls != 1 {
				t.Fatalf("outcome=%+v requests=%d; want one failed request", outcome, calls)
			}
		})
	}
}

func TestTurnSharesRetryBudgetAcrossInterruptedAndPreStreamFailures(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 2 {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, sseChatChunk("partial"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprint(w, `{"error":{"message":"unavailable"}}`)
	}))
	defer server.Close()
	a := newIsolatedChatTestApp(t)
	cfg := defaultConfigState()
	cfg.APIFormat, cfg.BaseURL, cfg.APIKey, cfg.Model = apiFormatOpenAIChat, server.URL, "key", "model"
	cfg.LLMRetries, cfg.Workspace = 2, t.TempDir()
	a.runChat(t.Context(), "run", ChatRequest{SessionID: "session", Message: "hello"}, cfg)
	if outcome := a.sessionRunOutcomes["session"]; outcome.Status != "error" || calls != 3 {
		t.Fatalf("outcome=%+v requests=%d; want initial request plus two retries", outcome, calls)
	}
}

func TestStreamOptionsFallbackUsesRetryBudget(t *testing.T) {
	for _, retries := range []int{0, 1, 2} {
		t.Run(fmt.Sprint(retries), func(t *testing.T) {
			calls, withOptions := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				if _, ok := body["stream_options"]; ok {
					withOptions++
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"error":{"message":"stream_options unsupported"}}`)
			}))
			defer server.Close()
			a := newModelTestApp(t)
			cfg := ConfigState{APIFormat: apiFormatOpenAIChat, BaseURL: server.URL, APIKey: "key", LLMRetries: retries}
			_, _ = a.streamModelResponse(context.Background(), cfg, "test-model", []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}, nil, nil)
			if calls != 1+retries || withOptions != 1 {
				t.Fatalf("calls=%d with options=%d; want %d and 1", calls, withOptions, 1+retries)
			}
		})
	}
}

func TestRecoverable400ReservesRetryForHistoryRepair(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"message":"invalid history"}}`)
	}))
	defer server.Close()
	a := newModelTestApp(t)
	cfg := ConfigState{APIFormat: apiFormatOpenAIChat, BaseURL: server.URL, APIKey: "key", LLMRetries: 1}
	ctx := withModelRetryBudget(context.Background(), cfg)
	ctx = context.WithValue(ctx, modelRetryRecoveryKey{}, func() bool { return true })
	_, err := a.streamModelResponse(ctx, cfg, "test-model", []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}, nil, nil)
	if err == nil || calls != 1 || !hasModelRetry(ctx) {
		t.Fatalf("calls=%d err=%v remaining=%v; expected one request and budget for repair", calls, err, hasModelRetry(ctx))
	}
}
