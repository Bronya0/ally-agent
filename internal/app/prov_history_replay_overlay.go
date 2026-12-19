// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

// Retain the provider fields, order and opaque replay data. Regular text
// and exact call fields are references to the already-persisted SDK row.
type protectedResponseItem struct {
	Item   json.RawMessage         `json:"item"`
	Role   bool                    `json:"role,omitempty"`
	Call   int                     `json:"call,omitempty"`
	Fields uint8                   `json:"fields,omitempty"`
	Text   []protectedResponseText `json:"text,omitempty"`
}

const (
	protectedResponseCallID uint8 = 1 << iota
	protectedResponseName
	protectedResponseArgs
)

type protectedResponseText struct {
	Part   int    `json:"part"` // -1 for a plain content string
	Start  int    `json:"start"`
	Length int    `json:"length"`
	Prefix string `json:"prefix,omitempty"`
	Suffix string `json:"suffix,omitempty"`
}

func responseObjectString(fields map[string]json.RawMessage, key string) (string, bool) {
	var value string
	raw := fields[key]
	// json.Unmarshal(null, &string) succeeds; null is not a string copy.
	ok := len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &value) == nil
	return value, ok
}

func responseObjectSetString(fields map[string]json.RawMessage, key, value string) bool {
	if _, exists := fields[key]; exists {
		return false
	}
	fields[key], _ = json.Marshal(value)
	return true
}

func responseTextField(fields map[string]json.RawMessage) string {
	switch kind, _ := responseObjectString(fields, "type"); kind {
	case "output_text":
		return "text"
	case "refusal":
		return "refusal"
	}
	return ""
}

func responseTextReference(text, visible string, cursor, part int) (protectedResponseText, bool) {
	ref := protectedResponseText{Part: part}
	if at := strings.Index(visible[cursor:], text); at >= 0 && text != "" {
		ref.Start, ref.Length = cursor+at, len(text)
		return ref, true
	}
	// Accept provider whitespace around ordinary text without copying the
	// ordinary interior. Preserve this whitespace on reconstruction.
	trimmed := strings.TrimSpace(text)
	if at := strings.Index(visible[cursor:], trimmed); at >= 0 && trimmed != "" && trimmed != text {
		offset := strings.Index(text, trimmed)
		ref.Start, ref.Length = cursor+at, len(trimmed)
		ref.Prefix, ref.Suffix = text[:offset], text[offset+len(trimmed):]
		return ref, true
	}
	return ref, false
}

func eligibleProtectedResponseItem(kind string) bool {
	// Replay only provider output. A relay sometimes echoes a request input
	// item; its function result must never make it into the protected overlay.
	return kind != "" && kind != "tool_result" && !strings.HasSuffix(kind, "_call_output")
}

func projectProtectedResponses(output []json.RawMessage, row openai.ChatCompletionMessage) []protectedResponseItem {
	// Use the same validity rule as the wire adapter, but don't store its
	// synthetic fallback text as a provider-native item. The adapter can
	// reconstruct that text from the disk row when the next request is sent.
	if !responsesOutputReplayable(output) || len(responsesOutputForReplay(output, row, nil)) == 0 {
		return nil
	}
	visible, cursor := messageText(row), 0
	patch := make([]protectedResponseItem, 0, len(output))
	for _, raw := range output {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || fields == nil {
			return nil
		}
		kind, _ := responseObjectString(fields, "type")
		if !eligibleProtectedResponseItem(kind) {
			return nil
		}
		var item protectedResponseItem
		switch kind {
		case "message":
			if role, ok := responseObjectString(fields, "role"); ok && role == row.Role {
				item.Role = true
				delete(fields, "role")
			}
			if content, ok := responseObjectString(fields, "content"); ok {
				if ref, found := responseTextReference(content, visible, cursor, -1); found {
					item.Text = append(item.Text, ref)
					cursor = ref.Start + ref.Length
					delete(fields, "content")
				}
				break
			}
			var content []json.RawMessage
			if json.Unmarshal(fields["content"], &content) != nil {
				break
			}
			for i, rawPart := range content {
				var fieldsPart map[string]json.RawMessage
				if json.Unmarshal(rawPart, &fieldsPart) != nil {
					continue
				}
				key := responseTextField(fieldsPart)
				text, ok := responseObjectString(fieldsPart, key)
				if key == "" || !ok {
					continue
				}
				if ref, found := responseTextReference(text, visible, cursor, i); found {
					item.Text = append(item.Text, ref)
					cursor = ref.Start + ref.Length
					delete(fieldsPart, key)
					content[i], _ = json.Marshal(fieldsPart)
				}
			}
			if len(item.Text) > 0 {
				fields["content"], _ = json.Marshal(content)
			}
		case "function_call":
			callID, _ := responseObjectString(fields, "call_id")
			for i, call := range row.ToolCalls {
				if callID != responsesCallID(call) {
					continue
				}
				item.Call, item.Fields = i, protectedResponseCallID
				delete(fields, "call_id")
				if name, ok := responseObjectString(fields, "name"); ok && name == call.Function.Name {
					item.Fields |= protectedResponseName
					delete(fields, "name")
				}
				if args, ok := responseObjectString(fields, "arguments"); ok && args == call.Function.Arguments {
					item.Fields |= protectedResponseArgs
					delete(fields, "arguments")
				}
				break
			}
		}
		item.Item, _ = json.Marshal(fields)
		patch = append(patch, item)
	}
	return patch
}

func restoreProtectedResponses(patch []protectedResponseItem, row openai.ChatCompletionMessage) []json.RawMessage {
	visible := messageText(row)
	output := make([]json.RawMessage, 0, len(patch))
	for _, item := range patch {
		var fields map[string]json.RawMessage
		if json.Unmarshal(item.Item, &fields) != nil || fields == nil {
			return nil
		}
		kind, _ := responseObjectString(fields, "type")
		if !eligibleProtectedResponseItem(kind) {
			return nil
		}
		if item.Role && (kind != "message" || !responseObjectSetString(fields, "role", row.Role)) {
			return nil
		}
		if item.Fields != 0 {
			if kind != "function_call" || item.Fields&^(protectedResponseCallID|protectedResponseName|protectedResponseArgs) != 0 || item.Call < 0 || item.Call >= len(row.ToolCalls) {
				return nil
			}
			call := row.ToolCalls[item.Call]
			if item.Fields&protectedResponseCallID != 0 && !responseObjectSetString(fields, "call_id", responsesCallID(call)) ||
				item.Fields&protectedResponseName != 0 && !responseObjectSetString(fields, "name", call.Function.Name) ||
				item.Fields&protectedResponseArgs != 0 && !responseObjectSetString(fields, "arguments", call.Function.Arguments) {
				return nil
			}
		}
		if len(item.Text) != 0 {
			if kind != "message" || !restoreProtectedResponseText(fields, item.Text, visible) {
				return nil
			}
		}
		replay, _ := json.Marshal(fields)
		output = append(output, replay)
	}
	if !responsesOutputReplayable(output) || len(responsesOutputForReplay(output, row, nil)) == 0 {
		return nil
	}
	return output
}

func restoreProtectedResponseText(fields map[string]json.RawMessage, refs []protectedResponseText, visible string) bool {
	var parts []json.RawMessage
	plain := refs[0].Part == -1
	if !plain && json.Unmarshal(fields["content"], &parts) != nil {
		return false
	}
	for _, ref := range refs {
		if ref.Start < 0 || ref.Length <= 0 || ref.Start > len(visible) || ref.Length > len(visible)-ref.Start {
			return false
		}
		text := ref.Prefix + visible[ref.Start:ref.Start+ref.Length] + ref.Suffix
		if plain {
			return len(refs) == 1 && responseObjectSetString(fields, "content", text)
		}
		if ref.Part < 0 || ref.Part >= len(parts) {
			return false
		}
		var part map[string]json.RawMessage
		if json.Unmarshal(parts[ref.Part], &part) != nil || part == nil {
			return false
		}
		if key := responseTextField(part); key == "" || !responseObjectSetString(part, key, text) {
			return false
		}
		parts[ref.Part], _ = json.Marshal(part)
	}
	fields["content"], _ = json.Marshal(parts)
	return true
}
