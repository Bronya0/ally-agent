package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestOutputLimitOmission(t *testing.T) {
	for _, tc := range []struct{ param, field string }{{"omit", ""}, {"auto", "max_tokens"}, {"max_completion_tokens", "max_completion_tokens"}} {
		t.Run(tc.param, func(t *testing.T) {
			bodies := make(chan map[string]any, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				bodies <- body
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\ndata: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			defer server.Close()
			cfg := ConfigState{APIFormat: apiFormatOpenAIChat, BaseURL: server.URL, APIKeys: []string{"test"}, TokenParam: tc.param, MaxTokens: 1234}
			_, err := newModelTestApp(t).streamModelResponse(context.Background(), cfg, "test-model", []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			body := <-bodies
			for _, field := range []string{"max_tokens", "max_completion_tokens"} {
				v, present := body[field]
				if present != (field == tc.field) || (present && v != float64(1234)) {
					t.Fatalf("%s: unexpected %s=%v (present %v)", tc.param, field, v, present)
				}
			}
		})
	}
	for _, param := range []string{"omit", "auto"} {
		body := marshalResponsesRequest(t, buildOpenAIResponsesRequest(ConfigState{TokenParam: param, MaxTokens: 1234}, "model", nil, nil, nil))
		value, present := body["max_output_tokens"]
		if present != (param == "auto") || (present && value != float64(1234)) {
			t.Fatalf("%s: max_output_tokens=%v present=%v", param, value, present)
		}
	}
	if got := NormalizeImportedModel(ModelConfig{TokenParam: "omit"}).TokenParam; got != "omit" {
		t.Fatalf("imported tokenParam=%q", got)
	}
}
