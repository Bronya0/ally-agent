// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"ally-dev/internal/tools/toolcall"
	openai "github.com/sashabaranov/go-openai"
)

// Native Responses artifacts never enter the agent/UI message representation.
// Match against both the assistant ordinal and its visible projection. Identical
// answers in different turns stay distinct; rewritten histories cannot borrow a
// different turn's opaque state. System and ephemeral plan-check messages do not
// affect the ordinal. History rewrites already clear this session's stash.
func responsesMessageKey(ordinal int, m openai.ChatCompletionMessage) string {
	projection := struct {
		Ordinal int
		Content string
		Calls   []openai.ToolCall
	}{ordinal, messageText(m), normalizeToolCalls(m.ToolCalls)}
	b, _ := json.Marshal(projection)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (p *sessionReasoningPayload) nativeResponses(ordinal int, m openai.ChatCompletionMessage) []json.RawMessage {
	if p == nil {
		return nil
	}
	return p.responsesNative[responsesMessageKey(ordinal, m)]
}

func (s *reasoningStash) appendResponses(key, messageKey string, output []json.RawMessage) {
	if s == nil || len(output) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.entries[key]
	if entry == nil {
		if s.entries == nil {
			s.entries = make(map[string]*reasoningStashEntry)
		}
		s.evictLocked(key)
		entry = &reasoningStashEntry{}
		s.entries[key] = entry
	}
	next := &sessionReasoningPayload{responsesNative: make(map[string][]json.RawMessage)}
	if entry.payload != nil {
		next.turns = entry.payload.turns
		for k, v := range entry.payload.responsesNative {
			next.responsesNative[k] = v
		}
	}
	next.responsesNative[messageKey] = output
	s.clock++
	entry.lastUsed = s.clock
	entry.payload = next
}

func (a *App) captureResponsesOutput(cfg ConfigState, model string, messages []openai.ChatCompletionMessage, result *modelStreamResult) {
	if result == nil || result.StopReason != "stop" || len(result.responsesOutput) == 0 || reasoningReplayScope(cfg) == "" {
		return
	}
	ordinal := 0
	for _, m := range messages {
		if m.Role == openai.ChatMessageRoleAssistant {
			ordinal++
		}
	}
	m := openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, Content: result.Content, ToolCalls: result.ToolCalls}
	if strings.TrimSpace(m.Content) == "" && len(m.ToolCalls) == 0 {
		return
	}
	output := responsesOutputForReplay(result.responsesOutput, m, nil)
	if len(output) == 0 || !responsesOutputReplayable(output) {
		return
	}
	a.reasoningStash.appendResponses(reasoningReplayKey(cfg, model), responsesMessageKey(ordinal, m), output)
}

// Bind each native function item to the exact slot found during stream
// reconciliation (item ID first, output index only when needed). The slice of
// executed calls is in arrival order, not necessarily native output order.
func bindResponsesOutputCalls(output []json.RawMessage, slots map[int]int, calls []openai.ToolCall) {
	for i, slot := range slots {
		call := calls[slot]
		var item map[string]json.RawMessage
		if json.Unmarshal(output[i], &item) != nil {
			continue
		}
		item["call_id"], _ = json.Marshal(call.ID)
		item["name"], _ = json.Marshal(call.Function.Name)
		item["arguments"], _ = json.Marshal(call.Function.Arguments)
		output[i], _ = json.Marshal(item)
	}
}

func appendResponsesMessageText(dst *strings.Builder, raw json.RawMessage) {
	var message struct {
		Content json.RawMessage
	}
	if json.Unmarshal(raw, &message) != nil || len(message.Content) == 0 {
		return
	}
	if message.Content[0] == '"' {
		// Synthetic history uses the normal plain assistant-message shape.
		var text string
		if json.Unmarshal(message.Content, &text) == nil {
			dst.WriteString(text)
		}
		return
	}
	var parts []struct{ Type, Text, Refusal string }
	if json.Unmarshal(message.Content, &parts) != nil {
		return
	}
	for _, part := range parts {
		switch part.Type {
		case "output_text":
			dst.WriteString(part.Text)
		case "refusal":
			dst.WriteString(part.Refusal)
		}
	}
}

// An encrypted reasoning item needs its original following item's id. Relays
// sometimes omit it; keep the legacy all-or-nothing fallback for those turns.
func responsesOutputReplayable(output []json.RawMessage) bool {
	for i, raw := range output {
		var item struct{ Type, ID string }
		if json.Unmarshal(raw, &item) != nil {
			return false
		}
		if item.ID != "" && !toolcall.IsSafeResponsesItemID(item.ID) {
			return false
		}
		if item.Type != "reasoning" {
			continue
		}
		if !toolcall.IsSafeResponsesItemID(item.ID) || i+1 >= len(output) {
			return false
		}
		var follower struct{ ID string }
		if json.Unmarshal(output[i+1], &follower) != nil || !toolcall.IsSafeResponsesItemID(follower.ID) {
			return false
		}
	}
	return true
}

// Check that native output represents the visible turn and all its calls.
// Some gateways stream text deltas without sending a native message. Preserve
// the opaque reasoning/follower pair and prepend the missing plain text. This
// also repairs native-only snapshots from before the text was retained.
func responsesOutputForReplay(output []json.RawMessage, m openai.ChatCompletionMessage, wireIDs []string) []json.RawMessage {
	if len(output) == 0 {
		return nil
	}
	byID := make(map[string]int, len(m.ToolCalls))
	for i, call := range m.ToolCalls {
		id := responsesCallID(call)
		if _, exists := byID[id]; exists {
			// Old snapshots with ambiguous canonical IDs cannot be repaired
			// without the original stream's item-to-call mapping.
			return nil
		}
		byID[id] = i
	}
	var text strings.Builder
	var edited []json.RawMessage
	for i, raw := range output {
		var item struct {
			Type   string `json:"type"`
			CallID string `json:"call_id"`
		}
		if json.Unmarshal(raw, &item) != nil {
			return nil
		}
		switch item.Type {
		case "message":
			appendResponsesMessageText(&text, raw)
		case "function_call":
			slot, ok := byID[item.CallID]
			if !ok {
				return nil
			}
			delete(byID, item.CallID)
			if wireIDs != nil && wireIDs[slot] != item.CallID {
				// Keep the provider's item ID, namespace and unknown fields.
				var fields map[string]json.RawMessage
				_ = json.Unmarshal(raw, &fields)
				fields["call_id"], _ = json.Marshal(wireIDs[slot])
				if edited == nil {
					edited = append([]json.RawMessage(nil), output...)
				}
				edited[i], _ = json.Marshal(fields)
			}
		}
	}
	if len(byID) != 0 {
		return nil
	}
	if edited != nil {
		output = edited
	}
	visible, captured := messageText(m), text.String()
	if strings.TrimSpace(captured) == strings.TrimSpace(visible) {
		return output
	}
	tail, hasPrefix := strings.CutPrefix(visible, captured)
	head, hasSuffix := strings.CutSuffix(visible, captured)
	var missing string
	atEnd := false
	switch {
	case strings.TrimSpace(captured) == "":
		missing = visible
	case hasPrefix && !hasSuffix:
		missing, atEnd = tail, true
	case hasSuffix && !hasPrefix:
		missing = head
	default:
		// Divergent or ambiguous text has no reliable placement. Let the
		// caller replay the visible turn instead.
		return nil
	}
	message, _ := json.Marshal(openai.ResponseInputMessage{Type: "message", Role: "assistant", Content: missing})
	if atEnd {
		// Do not mutate a shared replay snapshot.
		return append(append([]json.RawMessage(nil), output...), message)
	}
	return append([]json.RawMessage{message}, output...)
}

type responsesOutputCapture struct {
	items   map[string]json.RawMessage
	indexes map[string]int64
	order   []string
}

func (c *responsesOutputCapture) observe(kind string, raw []byte) {
	if kind == "response.completed" || kind == "response.incomplete" {
		var payload struct {
			Response struct {
				Output []json.RawMessage `json:"output"`
			} `json:"response"`
		}
		if json.Unmarshal(raw, &payload) == nil && len(payload.Response.Output) > 0 {
			*c = responsesOutputCapture{}
			for i, item := range payload.Response.Output {
				c.put(int64(i), item)
			}
		}
		return
	}
	if kind != "response.output_item.done" {
		return
	}
	var payload struct {
		Index int64           `json:"output_index"`
		Item  json.RawMessage `json:"item"`
	}
	if json.Unmarshal(raw, &payload) == nil {
		c.put(payload.Index, payload.Item)
	}
}

func (c *responsesOutputCapture) put(index int64, raw json.RawMessage) {
	var item struct{ ID, Type string }
	if json.Unmarshal(raw, &item) != nil || item.Type == "" {
		return
	}
	key := item.ID
	if key == "" {
		key = fmt.Sprintf("index:%d", index)
	}
	if c.items == nil {
		c.items = make(map[string]json.RawMessage)
		c.indexes = make(map[string]int64)
	}
	if _, ok := c.items[key]; !ok {
		c.order = append(c.order, key)
	}
	c.items[key] = append(json.RawMessage(nil), raw...)
	c.indexes[key] = index
}

// Preserve event output_index even when item.done events are missing. The
// compacted slice position is not a locator for an id-less streamed call.
func (c *responsesOutputCapture) indexedOutput() ([]json.RawMessage, []int64) {
	sort.SliceStable(c.order, func(i, j int) bool { return c.indexes[c.order[i]] < c.indexes[c.order[j]] })
	var output []json.RawMessage
	var indexes []int64
	for _, key := range c.order {
		output = append(output, c.items[key])
		indexes = append(indexes, c.indexes[key])
	}
	return output, indexes
}

// Decode the nested response directly. Some SDK stream-union versions lose
// fields of the nested object; final output, failed codes and incomplete reasons
// must be as authoritative as usage, which is already decoded from raw JSON.
func responsesTerminal(raw []byte) openai.CreateResponseResponse {
	var payload struct {
		Response openai.CreateResponseResponse `json:"response"`
	}
	_ = json.Unmarshal(raw, &payload)
	if payload.Response.Error == nil {
		payload.Response.Error = &openai.ResponseError{}
	}
	if payload.Response.IncompleteDetails == nil {
		payload.Response.IncompleteDetails = &openai.ResponseIncompleteDetails{}
	}
	return payload.Response
}
