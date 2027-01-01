// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

// The subscription route rejected both explicit-cache fields with HTTP 400.
// Pin the serialized request, including system instructions and tool steps,
// so a model-generation heuristic cannot silently reintroduce those fields.
func TestResponsesImplicitCacheCompatibility(t *testing.T) {
	const rules, preload, question = "agent rules", "frozen workspace", "read a file"
	for _, tc := range []struct {
		name, model, base, auth string
		developerPrefix         bool
	}{
		{"subscription-sol", "gpt-6.1-sol", openAIOfficialAPIBaseURL, authChatGPTOAuth, false},
		{"subscription-luna", "gpt-6-luna", openAIOfficialAPIBaseURL, authChatGPTOAuth, false},
		{"official-api", "gpt-6.1-sol", openAIOfficialAPIBaseURL, "", false},
		{"older-gpt", "gpt-5.5", openAIOfficialAPIBaseURL, "", false},
		{"unknown-model", "account-model", openAIOfficialAPIBaseURL, authChatGPTOAuth, false},
		{"relay", "gpt-6.1-sol", "https://relay.example.test/v1", "", false},
		{"subscription-astra", "gpt-6.2-astra", openAIOfficialAPIBaseURL, authChatGPTOAuth, true},
		{"astra-relay", "gpt-6.3-astra", "https://relay.example.test/v1", "", true},
		{"routed-sol", "openai/GPT-6.10-sol@eu", openAIOfficialAPIBaseURL, "", true},
		{"next-major", "gpt-7", openAIOfficialAPIBaseURL, "", true},
		{"unrelated", "glm-6.3", "https://relay.example.test/v1", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := ConfigState{APIFormat: apiFormatOpenAIResponses, BaseURL: tc.base, AuthType: tc.auth, ReasoningEffort: "high", responsesPromptCacheKey: "ally:test-prefix"}
			messages := []openai.ChatCompletionMessage{
				{Role: "system", Content: rules},
				newRequestContextMessage(preload),
				{Role: "user", Content: question},
			}
			tools := []openai.Tool{{Type: "function", Function: &openai.FunctionDefinition{Name: "read", Parameters: map[string]any{"type": "object"}}}}
			wire := func(messages []openai.ChatCompletionMessage) map[string]any {
				t.Helper()
				body := marshalResponsesRequest(t, buildOpenAIResponsesRequest(cfg, tc.model, buildModelMessages(messages), tools, nil))
				if tc.auth == authChatGPTOAuth {
					if err := chatGPTResponsesRequest(body); err != nil {
						t.Fatal(err)
					}
				}
				return body
			}
			first := wire(messages)
			raw, _ := json.Marshal(first)
			if strings.Contains(string(raw), "prompt_cache_breakpoint") || first["prompt_cache_options"] != nil {
				t.Fatalf("implicit-cache request changed shape: %s", raw)
			}
			input, _ := first["input"].([]any)
			wantInput := []any{
				map[string]any{"type": "message", "role": "user", "content": question},
			}
			system := rules + promptBlockGap + referenceHeader + preload
			if tc.developerPrefix {
				if _, present := first["instructions"]; present {
					t.Fatal("reusable rules sent as uncached top-level instructions")
				}
				wantInput = append([]any{map[string]any{"type": "message", "role": "developer", "content": system}}, wantInput...)
			} else if first["instructions"] != system {
				t.Fatal("missing top-level instructions")
			}
			if !reflect.DeepEqual(input, wantInput) {
				t.Fatalf("unexpected request prefix: %s", raw)
			}
			second := wire(append(messages,
				openai.ChatCompletionMessage{Role: "assistant", ToolCalls: []openai.ToolCall{{ID: "call_one", Type: "function", Function: openai.FunctionCall{Name: "read", Arguments: `{}`}}}},
				openai.ChatCompletionMessage{Role: "tool", ToolCallID: "call_one", Content: "file contents"},
			))
			nextInput := second["input"].([]any)
			if len(nextInput) != len(input)+2 || first["instructions"] != second["instructions"] || !reflect.DeepEqual(input, nextInput[:len(input)]) || !reflect.DeepEqual(first["tools"], second["tools"]) || !reflect.DeepEqual(first["reasoning"], second["reasoning"]) {
				t.Fatal("tool step changed the frozen prefix, tools or reasoning settings")
			}
			if nextInput[len(nextInput)-1].(map[string]any)["output"] != "file contents" {
				t.Fatal("tool result lost in next request")
			}
		})
	}
}
