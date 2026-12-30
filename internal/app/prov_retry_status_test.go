// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

func TestRetryEventCarriesHTTPStatus(t *testing.T) {
	for _, format := range []string{apiFormatOpenAIChat, apiFormatOpenAIResponses, apiFormatAnthropicMessages} {
		for _, keys := range [][]string{{"one"}, {"one", "two"}} {
			t.Run(fmt.Sprintf("%s/keys=%d", format, len(keys)), func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusTooManyRequests)
					fmt.Fprint(w, `{"error":{"message":"temporary error 503","type":"rate_limit_error"}}`)
				}))
				defer server.Close()
				a := newModelTestApp(t)
				a.retryWait = func(context.Context, time.Duration) error { return nil }
				cfg := ConfigState{APIFormat: format, BaseURL: server.URL, APIKeys: keys, LLMRetries: 1}
				var retries []modelRetryInfo
				_, _ = a.streamModelResponse(context.Background(), cfg, "test-model", []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}, nil, func(event modelStreamEvent) {
					if event.Retry != nil {
						retries = append(retries, *event.Retry)
					}
				})
				if len(retries) != 1 || retries[0].HTTPStatus != http.StatusTooManyRequests {
					t.Fatalf("retry events = %+v; want HTTP 429", retries)
				}
			})
		}
	}
}

func TestProxyFailureStopsModelRetries(t *testing.T) {
	var calls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer proxy.Close()
	for _, format := range []string{apiFormatOpenAIChat, apiFormatOpenAIResponses, apiFormatAnthropicMessages} {
		for _, scheme := range []string{"https", "http"} {
			t.Run(format+"/"+scheme, func(t *testing.T) {
				calls.Store(0)
				a := newModelTestApp(t)
				a.retryWait = func(context.Context, time.Duration) error { return nil }
				cfg := ConfigState{APIFormat: format, BaseURL: scheme + "://model.invalid", ProxyMode: proxyModeManual, ProxyURL: proxy.URL, LLMRetries: 2}
				for _, keys := range [][]string{{"one"}, {"one", "two"}} {
					cfg.APIKeys = keys
					before := calls.Load()
					_, err := a.streamModelResponse(context.Background(), cfg, "test-model", []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}, nil, func(e modelStreamEvent) {
						if e.Retry != nil {
							t.Errorf("unexpected proxy retry: %+v", e.Retry)
						}
					})
					if err == nil || isUpstreamError(err) || calls.Load()-before != 1 || a.isKeyCoolingDown(cfg, keys[0]) {
						t.Fatalf("keys=%d: calls=%d, err=%v; want one proxy failure without key cooldown", len(keys), calls.Load()-before, err)
					}
				}
			})
		}
	}
}

func TestProxyCheckRejectsAuthChallenge(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer proxy.Close()
	a := newModelTestApp(t)
	for _, target := range []string{"http://model.invalid", "https://model.invalid"} {
		result := a.TestProxy(ProxyTestRequest{Mode: proxyModeManual, URL: proxy.URL, TargetURL: target})
		if result.OK || result.Error == "" || result.Proxy != proxy.URL {
			t.Errorf("expected proxy authentication failure, got %+v", result)
		}
	}
}

func TestProxyDialFailureDoesNotRetryDirectDialStillRetries(t *testing.T) {
	target, _ := url.Parse("https://model.invalid")
	_, missing := proxyForResolved(resolveDetectedSystemProxy(ProxyStatus{}, ""), target)
	dial := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	for _, cause := range []error{
		missing,
		&net.OpError{Op: "proxyconnect", Net: "tcp", Err: dial},
		&net.OpError{Op: "socks connect", Net: "tcp", Err: dial},
	} {
		err := &url.Error{Op: "Post", URL: target.String(), Err: cause}
		if shouldFailoverKey(err) || retryModelTurn(err, true) || isUpstreamError(markUpstreamError(err)) {
			t.Errorf("proxy failure treated as provider failure: %v", err)
		}
	}
	if !shouldRetryLLMError(dial) {
		t.Fatal("direct dial failure must keep the model retry policy")
	}
}

func TestRetryEventDoesNotGuessHTTPStatus(t *testing.T) {
	var got *modelRetryInfo
	emitLLMRetryEvent(func(event modelStreamEvent) { got = event.Retry }, 1, 1, errors.New("connection reset after 429 bytes"), 0)
	if got == nil || got.HTTPStatus != 0 {
		t.Fatalf("retry event = %+v; want no HTTP status", got)
	}
}

func TestProviderStatusTakesPrecedenceOverErrorText(t *testing.T) {
	for _, err := range []error{
		&openai.APIError{HTTPStatusCode: http.StatusUnauthorized, Message: "rate limit"},
		&responseHTTPError{inner: errors.New("rate limit"), status: http.StatusUnauthorized},
	} {
		if got := classifyLLMError(err); got != llmErrorKindAuth {
			t.Fatalf("classify %v = %v, want auth", err, got)
		}
	}
}

func TestChatGPTRetriesHTTPFailuresButKeepsAccountErrorsPermanent(t *testing.T) {
	for _, status := range []int{400, 401, 403} {
		err := &chatGPTRequestError{status: status, message: fmt.Sprintf("HTTP %d", status)}
		if !shouldRetryLLMError(err) {
			t.Fatalf("HTTP %d should be retried", status)
		}
	}
	if shouldRetryLLMError(&chatGPTRequestError{status: 403, code: "subscription_sharing_user_not_eligible", message: "not eligible"}) {
		t.Fatal("account ineligibility should remain permanent")
	}
}

func TestMultiKeyRetryEventBeforeWait(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"invalid api key"}}`)
	}))
	defer server.Close()
	a := newModelTestApp(t)
	var retries int
	a.retryWait = func(context.Context, time.Duration) error {
		if retries != 1 {
			t.Errorf("retry event count during wait = %d, want 1", retries)
		}
		return nil
	}
	cfg := ConfigState{APIFormat: apiFormatOpenAIChat, BaseURL: server.URL, APIKeys: []string{"one", "two"}, LLMRetries: 1}
	_, _ = a.streamModelResponse(context.Background(), cfg, "test-model", []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}, nil, func(event modelStreamEvent) {
		if event.Retry != nil {
			retries++
		}
	})
	if retries != 1 {
		t.Fatalf("retry events = %d, want 1", retries)
	}
}
