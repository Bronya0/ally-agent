package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestModelBodyOverrideOnAllThreeWires(t *testing.T) {
	for _, format := range []string{apiFormatOpenAIChat, apiFormatOpenAIResponses, apiFormatAnthropicMessages} {
		t.Run(format, func(t *testing.T) {
			cfg := ConfigState{
				APIFormat: format, APIKeys: []string{"test"}, MaxTokens: 8192, ReasoningEffort: "high",
				CustomBody: map[string]json.RawMessage{
					"precision_probe":  json.RawMessage(`9007199254740993`),
					"temperature":      json.RawMessage(`0.25`),
					"stream_options":   json.RawMessage(`null`),
					"reasoning_effort": json.RawMessage(`"ultra"`),
					"thinking":         json.RawMessage(`null`),
					"reasoning":        json.RawMessage(`null`),
				},
			}
			var body map[string]json.RawMessage
			cfg.BaseURL = offlineEndpoint(t, &cfg, func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				switch format {
				case apiFormatOpenAIChat:
					fmt.Fprint(w, sseChatChunk("ok"), sseChatFinishChunk("stop"), sseDone)
				case apiFormatOpenAIResponses:
					fmt.Fprint(w, responsesSSEEvent(`{"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"delta":"ok"}`), responsesSSEEvent(`{"type":"response.completed","response":{"id":"resp_1","usage":{"input_tokens":1,"output_tokens":1}}}`))
				case apiFormatAnthropicMessages:
					for _, event := range []string{
						`{"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":10,"output_tokens":1}}}`,
						`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
						`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
						`{"type":"content_block_stop","index":0}`,
						`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`,
						`{"type":"message_stop"}`,
					} {
						var v struct {
							Type string `json:"type"`
						}
						_ = json.Unmarshal([]byte(event), &v)
						fmt.Fprintf(w, "event: %s\ndata: %s\n\n", v.Type, event)
					}
				}
			})
			result, err := newModelTestApp(t).streamModelResponse(context.Background(), cfg, "fixture-model", []openai.ChatCompletionMessage{{Role: "user", Content: "hi"}}, nil, nil)
			if err != nil || result == nil || result.Content != "ok" {
				t.Fatalf("stream result=%+v err=%v", result, err)
			}
			for key, want := range map[string]string{"model": `"fixture-model"`, "stream": "true", "precision_probe": "9007199254740993", "temperature": "0.25", "reasoning_effort": `"ultra"`} {
				if got := string(body[key]); got != want {
					t.Errorf("%s=%s want %s", key, got, want)
				}
			}
			for _, key := range []string{"stream_options", "thinking", "reasoning"} {
				if _, found := body[key]; found {
					t.Errorf("removed %s still present", key)
				}
			}
		})
	}
}

func TestModelOverridesValidationAndSnapshot(t *testing.T) {
	for _, body := range []map[string]json.RawMessage{
		{"messages": json.RawMessage(`[]`)},
		{"STREAM": json.RawMessage(`false`)},
		{"max_tokens": json.RawMessage(`6`)},
	} {
		if err := ValidateModelOverrides(ModelConfig{CustomBody: body}); err == nil {
			t.Fatalf("protected override accepted: %v", body)
		}
	}
	if err := ValidateModelOverrides(ModelConfig{APIFormat: apiFormatAnthropicMessages, TokenField: "omit"}); err == nil {
		t.Fatal("Messages cap cannot be omitted")
	}
	m := ModelConfig{ProviderName: "relay", Model: "m", BaseURL: "https://relay.example/v1", TokenField: "max_completion_tokens", CustomBody: map[string]json.RawMessage{"reasoning_effort": json.RawMessage(`"ultra"`)}}
	cfg := ConfigState{}.WithChatModel(m)
	frozen := sessionModelConfigFrom(cfg)
	cfg.CustomBody["reasoning_effort"][1] = 'X'
	got := frozen.apply(ConfigState{})
	if got.TokenField != m.TokenField || !reflect.DeepEqual(got.CustomBody, m.CustomBody) {
		t.Fatalf("snapshot drifted: %+v", got.CustomBody)
	}
	next := mergeConfig(got, ConfigState{}.WithChatModel(ModelConfig{ProviderName: "other", Model: "other"}))
	if next.TokenField != "" || len(next.CustomBody) > 0 {
		t.Fatal("previous model leaked overrides")
	}
}
