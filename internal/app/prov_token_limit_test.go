package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestOutputLimitFieldOnWire(t *testing.T) {
	for _, tc := range []struct{ model, override, field string }{{"deepseek-v4", "", "max_tokens"}, {"kimi-k3", "", "max_completion_tokens"}, {"test-model", "", "max_tokens"}, {"deepseek-v4", "max_completion_tokens", "max_completion_tokens"}, {"kimi-k3", "max_tokens", "max_tokens"}, {"kimi-k3", "omit", ""}} {
		t.Run(tc.model+"/"+tc.override, func(t *testing.T) {
			bodies := make(chan map[string]any, 1)
			cfg := ConfigState{APIFormat: apiFormatOpenAIChat, APIKeys: []string{"test"}, MaxTokens: 1234, TokenField: tc.override}
			cfg.BaseURL = offlineEndpoint(t, &cfg, func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				bodies <- body
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\ndata: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			})
			_, err := newModelTestApp(t).streamModelResponse(context.Background(), cfg, tc.model, []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			body := <-bodies
			for _, field := range []string{"max_tokens", "max_completion_tokens"} {
				v, present := body[field]
				if present != (field == tc.field) || (present && v != float64(1234)) {
					t.Fatalf("%s: unexpected %s=%v (present %v)", tc.model, field, v, present)
				}
			}
		})
	}
	body := marshalResponsesRequest(t, buildOpenAIResponsesRequest(ConfigState{MaxTokens: 1234}, "model", nil, nil, nil))
	if body["max_output_tokens"] != float64(1234) {
		t.Fatalf("Responses output cap absent: %v", body)
	}
}
