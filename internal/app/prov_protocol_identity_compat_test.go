// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestChatToolCallAccumulatorPreservesRawIdentityAfterRemapping(t *testing.T) {
	for _, tc := range []struct {
		name, firstID, wireID, wantID string
	}{
		{"repeated ID already in history", "call_0", "call_0", "call_0__2"},
		{"late ID already in history", "", "call_0", "call_0__2"},
		{"late ID matches its own minted ID", "", "call_1", "call_1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			acc := newToolCallAccumulator(nil)
			acc.seedConversation([]openai.ChatCompletionMessage{
				{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{{ID: "call_0"}}},
				{Role: openai.ChatMessageRoleTool, ToolCallID: "call_0", Content: "previous result"},
			})
			acc.merge([]openai.ToolCall{toolCallFragment(0, tc.firstID, "get_weather", "{\"city\":")})
			acc.merge([]openai.ToolCall{toolCallFragment(0, tc.wireID, "", "\"Paris\"")})
			got := acc.merge([]openai.ToolCall{toolCallFragment(0, tc.wireID, "", "}")})
			if len(got) != 1 || got[0].ID != tc.wantID || got[0].Function.Name != "get_weather" ||
				got[0].Function.Arguments != "{\"city\":\"Paris\"}" {
				t.Fatalf("want one complete, uniquely identified call (%s), got %+v", tc.wantID, got)
			}
		})
	}
}

func TestProtocolExplicitFailuresDoNotBecomeSuccessWithPartialContent(t *testing.T) {
	for _, tc := range []struct{ format, reason string }{
		{apiFormatOpenAIChat, "error"},
		{apiFormatOpenAIResponses, "incomplete"},
	} {
		t.Run(tc.format, func(t *testing.T) {
			cfg := ConfigState{APIFormat: tc.format}
			if err := modelResponseStopError(cfg, &modelStreamResult{Content: "partial", StopReason: tc.reason}); err == nil {
				t.Fatalf("partial output must not turn %q into success", tc.reason)
			}
			if err := modelResponseStopError(cfg, &modelStreamResult{Content: "done", StopReason: "custom_done"}); err != nil {
				t.Fatalf("existing compatible completion reason was rejected: %v", err)
			}
		})
	}
}

// Two named streams can already have been split even though a relay reused ID.
// Their indexes must still resolve the correct call when both send that ID again.
func TestChatToolCallAccumulatorDisambiguatesReusedWireIDs(t *testing.T) {
	acc := newToolCallAccumulator(nil)
	acc.merge([]openai.ToolCall{toolCallFragment(0, "call_0", "read", "{\"path\":")})
	acc.merge([]openai.ToolCall{toolCallFragment(1, "call_0", "list_files", "{}")})
	got := acc.merge([]openai.ToolCall{toolCallFragment(0, "call_0", "", "\"example.txt\"}")})
	if len(got) != 2 || got[0].ID != "call_0" || got[0].Function.Arguments != "{\"path\":\"example.txt\"}" ||
		got[1].ID != "call_0__2" || got[1].Function.Arguments != "{}" {
		t.Fatalf("a continuation was associated with the wrong call: %+v", got)
	}
}

func TestResponsesEmptyTerminalUsageIsCountedByItsCaller(t *testing.T) {
	for _, tc := range []struct {
		kind       string
		wantBefore int
	}{
		{"response.completed", 3},
		{"response.incomplete", 0},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "data: {\"type\":%q,\"response\":{\"usage\":{\"input_tokens\":3,\"output_tokens\":2}}}\n\n", tc.kind)
			}))
			t.Cleanup(server.Close)
			a := &App{reasoningStash: newReasoningStash()}
			cfg := protocolConfig(server.URL, apiFormatOpenAIResponses)
			resp, err := a.streamModelResponse(t.Context(), cfg, cfg.Model, nil, nil, nil)
			if err != nil || resp == nil || resp.Usage == nil {
				t.Fatalf("got response=%+v, err=%v", resp, err)
			}
			if got := a.GetWorkspaceTokenUsage(cfg.Workspace); got.InputTokens != tc.wantBefore {
				t.Fatalf("input tokens recorded before caller: got %d, want %d", got.InputTokens, tc.wantBefore)
			}
			if tc.kind == "response.incomplete" {
				if modelResponseStopError(cfg, resp) == nil {
					t.Fatal("incomplete response was not marked terminal")
				}
				a.recordLLMUsageContext(t.Context(), cfg.Model, cfg.Workspace, resp.Usage, 0)
			}
			if got := a.GetWorkspaceTokenUsage(cfg.Workspace); got.InputTokens != 3 || got.OutputTokens != 2 {
				t.Fatalf("expected one debit, got %+v", got)
			}
		})
	}
}
