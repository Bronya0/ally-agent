// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestResponsesReplayCompatItemOrder(t *testing.T) {
	t.Parallel()
	cfg := protocolConfig("https://mock.invalid/v1", apiFormatOpenAIResponses)
	a := &App{reasoningStash: newReasoningStash()}
	history := []openai.ChatCompletionMessage{{Role: "user", Content: "give both values"}}
	body := buildOpenAIResponsesRequest(cfg, cfg.Model, history, nil, nil)
	// The relay streams B first, then supplies the missing A in the terminal
	// output. Replay order is A then B, independent of local arrival order.
	wire := responsesSSEEvent(`{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"fc_b","call_id":"call_b","name":"tool_b","arguments":"{}"}}`)
	wire += nativeReply([]json.RawMessage{
		json.RawMessage(`{"type":"reasoning","id":"rs_a","encrypted_content":"opaque","summary":[]}`),
		json.RawMessage(`{"type":"function_call","id":"fc_a","call_id":"call_a","name":"tool_a","arguments":"{\"value\":1}"}`),
		json.RawMessage(`{"type":"function_call","id":"fc_b","call_id":"call_b","name":"tool_b","arguments":"{\"value\":2}"}`),
	})
	result, _, err := a.consumeOpenAIResponsesStream(cfg, body, auditStream(wire, false), nil)
	if err != nil || len(result.ToolCalls) != 2 {
		t.Fatalf("stream result = %+v, %v", result, err)
	}
	a.captureResponsesOutput(cfg, cfg.Model, history, result)
	history = append(history, openai.ChatCompletionMessage{Role: "assistant", ToolCalls: result.ToolCalls})
	for _, call := range result.ToolCalls {
		history = append(history, openai.ChatCompletionMessage{Role: "tool", ToolCallID: call.ID, Content: call.Function.Name + " result"})
	}
	_, input := buildOpenAIResponsesInput(history, a.reasoningStash.get(reasoningReplayKey(cfg, cfg.Model)))
	if len(input) != 6 || marshalResponsesRequest(t, input[1])["id"] != "rs_a" {
		t.Fatalf("missing native reasoning replay: %v", input)
	}
	for i, name := range []string{"a", "b"} {
		got := marshalResponsesRequest(t, input[2+i])
		value := []string{`{"value":1}`, `{"value":2}`}[i]
		if got["id"] != "fc_"+name || got["call_id"] != "call_"+name || got["name"] != "tool_"+name || got["arguments"] != value {
			t.Fatalf("wrong replay identity and arguments for %s: %v", name, got)
		}
	}
}

func TestResponsesReplayCompatRetainsStreamOnlyText(t *testing.T) {
	t.Parallel()
	cfg := protocolConfig("https://mock.invalid/v1", apiFormatOpenAIResponses)
	a := &App{reasoningStash: newReasoningStash()}
	history := []openai.ChatCompletionMessage{{Role: "user", Content: "read both values"}}
	body := buildOpenAIResponsesRequest(cfg, cfg.Model, history, nil, nil)
	wire := responsesSSEEvent(`{"type":"response.output_text.delta","item_id":"msg_missing_done","output_index":0,"delta":"Reading now"}`)
	wire += responsesSSEEvent(`{"type":"response.output_item.done","output_index":1,"item":{"type":"reasoning","id":"rs_1","encrypted_content":"opaque","summary":[]}}`)
	wire += responsesSSEEvent(`{"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","id":"fc_1","call_id":"call_one","name":"read","arguments":"{}"}}`)
	wire += responsesSSEEvent(`{"type":"response.completed","response":{}}`)
	result, _, err := a.consumeOpenAIResponsesStream(cfg, body, auditStream(wire, false), nil)
	if err != nil || result.Content != "Reading now" || len(result.ToolCalls) != 1 {
		t.Fatalf("stream result = %+v, %v", result, err)
	}
	a.captureResponsesOutput(cfg, cfg.Model, history, result)
	key := reasoningReplayKey(cfg, cfg.Model)
	assistant := openai.ChatCompletionMessage{Role: "assistant", Content: result.Content, ToolCalls: result.ToolCalls}
	history = append(history, assistant, openai.ChatCompletionMessage{Role: "tool", ToolCallID: "call_one", Content: "result"})
	expectText := func(replay *sessionReasoningPayload) {
		t.Helper()
		_, input := buildOpenAIResponsesInput(history, replay)
		if len(input) != 5 {
			t.Fatalf("lost or duplicated the visible message or native output: %v", input)
		}
		if m := marshalResponsesRequest(t, input[1]); m["role"] != "assistant" || m["content"] != "Reading now" || m["id"] != nil || m["phase"] != nil {
			t.Fatalf("expected a plain assistant message: %v", m)
		}
		for i, original := range result.responsesOutput {
			if got, want := marshalResponsesRequest(t, input[2+i]), marshalResponsesRequest(t, original); !reflect.DeepEqual(got, want) {
				t.Fatalf("native item %d changed: %v != %v", i, got, want)
			}
		}
	}
	stashed := a.reasoningStash.get(key)
	expectText(stashed)
	output := stashed.nativeResponses(0, assistant)
	if len(output) != 3 || !responsesOutputReplayable(output) {
		t.Fatalf("protected restart would lose native output: %s", output)
	}
	// On restart only native output survives, not the older tool-turn ledger.
	// Replaying either a new or pre-fix snapshot must not lose text or reasoning.
	for _, snapshot := range [][]json.RawMessage{output, result.responsesOutput} {
		replay := &sessionReasoningPayload{responsesNative: map[string][]json.RawMessage{
			responsesMessageKey(0, assistant): snapshot,
		}}
		expectText(replay)
	}
}

func TestResponsesReplayCompatExtendsUnambiguousText(t *testing.T) {
	t.Parallel()
	native := []json.RawMessage{
		json.RawMessage(`{"type":"reasoning","id":"rs_existing","encrypted_content":"opaque","summary":[]}`),
		json.RawMessage(`{"type":"message","id":"msg_existing","role":"assistant","content":[{"type":"output_text","text":"existing"}]}`),
		json.RawMessage(`{"type":"function_call","id":"fc_existing","call_id":"call_existing","name":"read","arguments":"{}"}`),
	}
	for _, tc := range []struct {
		name, content, missing string
		atEnd                  bool
	}{
		{"prepend", "first existing", "first ", false},
		{"append", "existing last", " last", true},
		{"ambiguous", "existing and existing", "", false},
		{"divergent", "unrelated answer", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := openai.ChatCompletionMessage{Role: "assistant", Content: tc.content, ToolCalls: []openai.ToolCall{
				{ID: "call_existing", Type: "function", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}},
			}}
			got := responsesOutputForReplay(native, m, nil)
			if tc.missing == "" {
				if got != nil {
					t.Fatalf("guessed an ambiguous placement: %s", got)
				}
				return
			}
			if len(got) != len(native)+1 || !responsesOutputReplayable(got) {
				t.Fatalf("missing patch or broken reasoning adjacency: %s", got)
			}
			message, remainder := got[0], got[1:]
			if tc.atEnd {
				message, remainder = got[len(native)], got[:len(native)]
			}
			if m := marshalResponsesRequest(t, message); m["content"] != tc.missing {
				t.Fatalf("missing text = %v, want %q", m, tc.missing)
			}
			if !reflect.DeepEqual(remainder, native) || !reflect.DeepEqual(responsesOutputForReplay(got, m, nil), got) {
				t.Fatalf("existing native items changed or replay was not idempotent: %s", got)
			}
		})
	}
}

func TestResponsesReplayCompatFinalWireIDs(t *testing.T) {
	t.Parallel()
	cfg := protocolConfig("https://mock.invalid/v1", apiFormatOpenAIResponses)
	a := &App{reasoningStash: newReasoningStash()}
	call := func(raw, name string) openai.ToolCall {
		return openai.ToolCall{ID: raw, Type: "function", Function: openai.FunctionCall{Name: name, Arguments: "{}"}}
	}
	before := []openai.ChatCompletionMessage{
		{Role: "user", Content: "give all values"},
		{Role: "assistant", ToolCalls: []openai.ToolCall{call("same:wire|fc_old_a", "old_a"), call("same_wire|fc_old_b", "old_b")}},
		// Results having different raw IDs need not follow declaration order.
		{Role: "tool", ToolCallID: "same_wire|fc_old_b", Content: "old_b"},
		{Role: "tool", ToolCallID: "same:wire|fc_old_a", Content: "old_a"},
	}
	wire := nativeReply([]json.RawMessage{
		json.RawMessage(`{"type":"function_call","id":"fc_new_a","call_id":"same_wire|fc_new_a","name":"new_a","arguments":"{}"}`),
		json.RawMessage(`{"type":"function_call","id":"fc_new_b","call_id":"same_wire__2","name":"new_b","arguments":"{}"}`),
	})
	var sent []map[string]any
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var body struct {
			Input []map[string]any
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			return nil, err
		}
		sent = body.Input
		return &http.Response{
			StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}},
			Body: io.NopCloser(strings.NewReader(wire)), Request: req,
		}, nil
	})}
	body := buildOpenAIResponsesRequest(cfg, cfg.Model, before, nil, nil)
	stream, err := newOpenAIResponsesSSEStreamWithClient(context.Background(), cfg, body, client)
	if err != nil {
		t.Fatal(err)
	}
	result, _, err := a.consumeOpenAIResponsesStream(cfg, body, stream, nil)
	if err != nil || len(result.ToolCalls) != 2 {
		t.Fatalf("stream result = %+v, %v", result, err)
	}
	for _, call := range result.ToolCalls {
		if call.ID == "same_wire" || call.ID == "same_wire__2" || strings.Contains(call.ID, "|") {
			t.Fatalf("current call reused an earlier wire ID: %q", call.ID)
		}
	}
	a.captureResponsesOutput(cfg, cfg.Model, before, result)
	history := append(before, openai.ChatCompletionMessage{Role: "assistant", ToolCalls: result.ToolCalls})
	for _, call := range result.ToolCalls {
		history = append(history, openai.ChatCompletionMessage{Role: "tool", ToolCallID: call.ID, Content: call.Function.Name})
	}
	next := marshalResponsesRequest(t, buildOpenAIResponsesRequest(cfg, cfg.Model, history, nil, a.reasoningStash.get(reasoningReplayKey(cfg, cfg.Model))))
	input := next["input"].([]any)
	if len(input) != len(sent)+4 {
		t.Fatalf("missing replay items: %v", input)
	}
	for i, old := range sent {
		if !reflect.DeepEqual(input[i], old) {
			t.Fatalf("old prefix changed at item %d: %v != %v", i, input[i], old)
		}
	}
	names := map[string]string{}
	results := map[string]bool{}
	for _, raw := range input {
		item := raw.(map[string]any)
		switch item["type"] {
		case "function_call":
			id, _ := item["call_id"].(string)
			if id == "" || names[id] != "" {
				t.Fatalf("duplicate or empty wire call ID: %v", input)
			}
			names[id], _ = item["name"].(string)
		case "function_call_output":
			id, _ := item["call_id"].(string)
			if names[id] == "" || names[id] != item["output"] || results[id] {
				t.Fatalf("result did not follow its original declaration: %v", item)
			}
			results[id] = true
		}
	}
	if len(names) != 4 || len(results) != 4 {
		t.Fatalf("missing paired calls: %v", input)
	}
}
