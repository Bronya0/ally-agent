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

// Numbering tools from zero on each request must not replace the preceding
// turn's thinking entry or change the signature that accompanies it.
func TestAnthropicReusedCallIDKeepsEachSignatureAndInput(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		event := func(name, data string) { fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data) }
		event("message_start", `{"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":10}}}`)
		event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"second","signature":"sig_two"}}`)
		event("content_block_stop", `{"type":"content_block_stop","index":0}`)
		event("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call_0","name":"calculate","input":{"id":9007199254740993}}}`)
		event("content_block_stop", `{"type":"content_block_stop","index":1}`)
		event("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":20}}`)
		event("message_stop", `{"type":"message_stop"}`)
	}))
	defer server.Close()
	a := &App{reasoningStash: newReasoningStash()}
	cfg := protocolConfig(server.URL, apiFormatAnthropicMessages)
	cfg.MaxTokens = 4096
	key := reasoningReplayKey(cfg, cfg.Model)
	a.reasoningStash.appendTurn(key, reasoningTurn{
		callIDs: []string{"call_0"}, anthropic: []anthropicThinkingBlock{{Thinking: "first", Signature: "sig_one"}},
	})
	history := []openai.ChatCompletionMessage{
		{Role: "user", Content: "query"},
		{Role: "assistant", ToolCalls: []openai.ToolCall{{ID: "call_0", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}}}},
		{Role: "tool", ToolCallID: "call_0", Content: "one"},
	}
	r, err := a.streamAnthropicMessages(t.Context(), cfg, cfg.Model, history, nil, nil)
	if err != nil || r == nil || len(r.ToolCalls) != 1 {
		t.Fatalf("stream: %+v, %v", r, err)
	}
	call := r.ToolCalls[0]
	if call.ID == "" || call.ID == "call_0" || call.Function.Arguments != `{"id":9007199254740993}` {
		t.Errorf("wrong live call: %+v", call)
	}
	history = append(history, openai.ChatCompletionMessage{Role: "assistant", ToolCalls: r.ToolCalls}, openai.ChatCompletionMessage{Role: "tool", ToolCallID: call.ID, Content: "two"})
	_, messages := buildAnthropicMessages(history, a.reasoningStash.get(key), true)
	for i, want := range []string{"sig_one", "sig_two"} {
		blocks := messages[1+2*i].Content
		if len(blocks) != 2 || blocks[0].OfThinking == nil || blocks[0].OfThinking.Signature != want ||
			blocks[1].OfToolUse.ID != history[2+2*i].ToolCallID || messages[2+2*i].Content[0].OfToolResult.ToolUseID != blocks[1].OfToolUse.ID {
			t.Fatalf("wrong signature or result pairing at turn %d", i)
		}
	}
}

func TestAnthropicCollidingWireIDsPreserveExistingPairs(t *testing.T) {
	var calls []openai.ToolCall
	for _, id := range []string{"call.0", "call_0", "call_0__2"} {
		calls = append(calls, openai.ToolCall{ID: id, Function: openai.FunctionCall{Name: "read", Arguments: "{}"}})
	}
	history := []openai.ChatCompletionMessage{
		{Role: "assistant", ToolCalls: calls},
		{Role: "tool", ToolCallID: "call_0__2", Content: "three"},
		{Role: "tool", ToolCallID: "call_0", Content: "two"},
		{Role: "tool", ToolCallID: "call.0", Content: "one"},
	}
	_, messages := buildAnthropicMessages(history, nil, true)
	for i, want := range []string{"call_0__3", "call_0", "call_0__2"} {
		use, result := messages[0].Content[i].OfToolUse, messages[1].Content[2-i].OfToolResult
		if use.ID != want || result.ToolUseID != want {
			t.Errorf("pair %d: got %q / %q, want %q", i, use.ID, result.ToolUseID, want)
		}
	}
}

func TestAnthropicUsageTailDoesNotChangeStopReason(t *testing.T) {
	for _, reason := range []string{"end_turn", "max_tokens", ""} {
		t.Run(reason, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "event: content_block_start\ndata: "+`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"answer"}}`+"\n\n")
				if reason != "" {
					fmt.Fprintf(w, "event: message_delta\ndata: "+`{"type":"message_delta","delta":{"stop_reason":%q},"usage":{"output_tokens":20}}`+"\n\n", reason)
				}
				fmt.Fprint(w, "event: message_delta\ndata: "+`{"type":"message_delta","delta":{},"usage":{"output_tokens":21}}`+"\n\n")
				fmt.Fprint(w, "event: message_stop\ndata: "+`{"type":"message_stop"}`+"\n\n")
			}))
			defer server.Close()
			a := &App{reasoningStash: newReasoningStash()}
			cfg := protocolConfig(server.URL, apiFormatAnthropicMessages)
			cfg.MaxTokens = 4096
			r, err := a.streamAnthropicMessages(t.Context(), cfg, cfg.Model, nil, nil, nil)
			if reason == "" {
				if err == nil {
					t.Fatal("usage alone must not complete an interrupted stream")
				}
				return
			}
			if err != nil || r == nil || r.StopReason != reason || r.Content != "answer" || r.Usage == nil || r.Usage.CompletionTokens != 21 {
				t.Fatalf("stream: %+v, %v", r, err)
			}
		})
	}
}

func TestChatReplaysLegacyRepeatedIDsWithoutStealingLaterIDs(t *testing.T) {
	call := func(id string) openai.ToolCall {
		return openai.ToolCall{ID: id, Type: "function", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}}
	}
	history := []openai.ChatCompletionMessage{
		{Role: "user", Content: "check"},
		{Role: "assistant", ToolCalls: []openai.ToolCall{call("call_0"), call("call_0")}},
		{Role: "tool", ToolCallID: "call_0", Content: "first"},
		{Role: "tool", ToolCallID: "call_0", Content: "second"},
		{Role: "assistant", ToolCalls: []openai.ToolCall{call("call_0"), call("call_0__2")}},
		{Role: "tool", ToolCallID: "call_0__2", Content: "reserved"},
		{Role: "tool", ToolCallID: "call_0", Content: "third"},
	}
	reply := sseChatToolCallChunk("call_0", "read", "{}") + sseChatFinishChunk("tool_calls") + sseDone
	h := newSubagentReportHarness(t, reply)
	a := newIsolatedChatTestApp(t)
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	result, err := a.streamModelResponse(t.Context(), cfg, cfg.Model, history, nil, nil)
	if err != nil || result == nil || len(result.ToolCalls) != 1 || result.ToolCalls[0].ID != "call_0__5" {
		t.Fatalf("next stream reused an ID from the repaired history: %+v (%v)", result, err)
	}
	sent := h.recorded()
	if len(sent) != 1 {
		t.Fatalf("expected one request, got %d", len(sent))
	}
	got := sent[0].Messages
	if len(got) != len(history) || len(got[1].ToolCalls) != 2 || len(got[4].ToolCalls) != 2 {
		t.Fatalf("unexpected replay: %+v", got)
	}
	for _, tc := range []struct {
		message, slot, result int
		id                    string
	}{
		{1, 0, 2, "call_0"},
		{1, 1, 3, "call_0__3"},
		{4, 0, 6, "call_0__4"},
		{4, 1, 5, "call_0__2"},
	} {
		if got[tc.message].ToolCalls[tc.slot].ID != tc.id || got[tc.result].ToolCallID != tc.id {
			t.Fatalf("call/result mismatch for %s: %+v", tc.id, got)
		}
	}
	if history[1].ToolCalls[1].ID != "call_0" || history[3].ToolCallID != "call_0" {
		t.Fatal("wire repair mutated stored messages")
	}
	if normal := chatReplayMessages(got); &normal[0] != &got[0] {
		t.Fatal("already unique IDs should pass through unchanged")
	}
}
