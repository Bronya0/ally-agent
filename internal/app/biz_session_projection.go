// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"maps"
	"strings"
	"unicode/utf8"

	toolshared "ally-dev/internal/tools/shared"

	openai "github.com/sashabaranov/go-openai"
)

const sessionHistoryTextRef = "_allyHistoryTextV1"

type sessionSharedText struct {
	role string
	text string
}

// References use a derived, deterministic text table from this record's history.
// They share bytes, not message identities: repeated prompts still have their
// own UI rows, attachments, timing and position. A body that differs is kept
// as a UI-only row; never guess an alignment by index between the two views.
func sessionHistoryMessages(payload json.RawMessage) []openai.ChatCompletionMessage {
	if len(payload) == 0 {
		return nil
	}
	var messages []openai.ChatCompletionMessage
	if json.Unmarshal(payload, &messages) != nil {
		return nil
	}
	return messages
}

func sessionSharedTexts(payload json.RawMessage) []sessionSharedText {
	return sessionSharedTextsFromMessages(sessionHistoryMessages(payload))
}

func sessionSharedTextsFromMessages(messages []openai.ChatCompletionMessage) []sessionSharedText {
	if len(messages) == 0 {
		return nil
	}
	texts := make([]sessionSharedText, 0, len(messages))
	for entry := range historyTranscriptEntries(messages) {
		if entry.Role != "user" && entry.Role != "assistant" {
			continue
		}
		texts = append(texts, sessionSharedText{entry.Role, entry.Content})
		if entry.Role == "user" {
			if prompt, first := splitHistoryAttachments(entry.Content); first != "" && prompt != "" {
				texts = append(texts, sessionSharedText{entry.Role, prompt})
			}
		}
	}
	return texts
}

func projectSessionSnapshotForStorage(snapshot SessionSnapshot, historyPayload json.RawMessage) SessionSnapshot {
	return projectSessionSnapshotWithTexts(snapshot, sessionSharedTexts(historyPayload))
}

func projectSessionSnapshotWithTexts(snapshot SessionSnapshot, texts []sessionSharedText) SessionSnapshot {
	refs := make(map[sessionSharedText]int, len(texts))
	for i, text := range texts {
		if _, found := refs[text]; !found {
			refs[text] = i + 1
		}
	}
	if snapshot.Messages == nil {
		return snapshot
	}
	// Derived list metadata does not need another copy of the first message.
	if _, first, _ := summarizeSessionMessages(snapshot.Messages); first == snapshot.FirstPrompt {
		snapshot.FirstPrompt = ""
	}
	rows := make([]map[string]any, len(snapshot.Messages))
	for i, row := range snapshot.Messages {
		rows[i] = row
		role, _ := row["role"].(string)
		switch role {
		case "user", "assistant":
			text, _ := row["content"].(string)
			if ref, found := refs[sessionSharedText{role, text}]; found && text != "" {
				copy := maps.Clone(row)
				delete(copy, "content")
				copy[sessionHistoryTextRef] = ref
				rows[i] = copy
			}
		case "tool", "tool_call":
			rows[i] = sessionToolDisplayReceipt(row)
		}
	}
	snapshot.Messages = rows
	return snapshot
}

func restoreSessionSnapshotFromStorage(snapshot SessionSnapshot, historyPayload json.RawMessage) SessionSnapshot {
	return restoreSessionSnapshotWithTexts(snapshot, func() []sessionSharedText { return sessionSharedTexts(historyPayload) })
}

func restoreSessionSnapshotWithTexts(snapshot SessionSnapshot, loadTexts func() []sessionSharedText) SessionSnapshot {
	var texts []sessionSharedText
	var out []map[string]any
	for i, row := range snapshot.Messages {
		raw, hasRef := row[sessionHistoryTextRef]
		if !hasRef {
			continue
		}
		if out == nil {
			out = append([]map[string]any(nil), snapshot.Messages...)
			texts = loadTexts()
		}
		ref := 0
		switch value := raw.(type) {
		case float64:
			if value >= 1 && value <= float64(len(texts)) && value == float64(int(value)) {
				ref = int(value)
			}
		case int:
			ref = value
		}
		copy := maps.Clone(row)
		delete(copy, sessionHistoryTextRef)
		if ref >= 1 && ref <= len(texts) && texts[ref-1].role == row["role"] {
			copy["content"] = texts[ref-1].text
		}
		out[i] = copy
	}
	if out != nil {
		snapshot.Messages = out
	}
	if snapshot.FirstPrompt == "" {
		_, snapshot.FirstPrompt, _ = summarizeSessionMessages(snapshot.Messages)
	}
	return snapshot
}

// Only bounded display receipts persist. The desktop has the full tool
// response in memory, and the canonical model record separately maintains
// protocol call/result pairing with its own placeholders.
func sessionToolDisplayReceipt(row map[string]any) map[string]any {
	out := maps.Clone(row)
	delete(out, "content")
	if body, ok := out["body"].(string); !ok || out["fastCompacted"] != true {
		delete(out, "body")
	} else {
		out["body"] = utf8Prefix(body, 4096)
	}
	name := strings.TrimSpace(stringValue(row["name"]))
	if name == "" {
		name = strings.TrimSpace(stringValue(row["toolName"]))
	}
	if args, ok := out["args"].(string); ok && len(args) > 64*1024 {
		// The generated HTML is the presentation itself, not an external
		// observation. The tool's character limit can legitimately exceed the
		// generic byte cap (for example a Chinese document).
		if strings.EqualFold(name, "render_html") {
			if bounded := sessionRenderHTMLArgs(args); bounded != "" {
				out["args"] = bounded
			} else {
				delete(out, "args")
			}
		} else {
			delete(out, "args")
		}
	}
	if problem, ok := out["error"].(string); ok {
		out["error"] = utf8Prefix(problem, 1024)
	}
	result, _ := row["result"].(map[string]any)
	if result == nil {
		delete(out, "result")
		return out
	}
	receipt := sessionToolScalars(result)
	if data, ok := result["data"].(map[string]any); ok {
		for key, value := range sessionToolScalars(data) {
			if _, present := receipt[key]; !present {
				receipt[key] = value
			}
		}
	}
	if out["fastCompacted"] == true {
		if excerpt, ok := result["_text"].(string); ok {
			receipt["_text"] = utf8Prefix(excerpt, 4096)
		}
	}
	for _, key := range []string{"files", "missing"} {
		list, _ := result[key].([]any)
		if len(list) == 0 {
			continue
		}
		items := make([]any, 0, min(128, len(list)))
		for _, item := range list[:min(128, len(list))] {
			if fields, ok := item.(map[string]any); ok {
				items = append(items, sessionToolScalars(fields))
			}
		}
		receipt[key] = items
	}
	if strings.EqualFold(name, "suggest") {
		// Suggestions are generated user actions, not stale tool data. Keep
		// the same bounded, normalized items the tool actually returned.
		source := result
		if data, ok := result["data"].(map[string]any); ok {
			source = data
		}
		var items []string
		switch raw := source["items"].(type) {
		case []string:
			items = raw
		case []any:
			for _, value := range raw {
				if item, ok := value.(string); ok {
					items = append(items, item)
				}
			}
		}
		if normalized, _ := normalizeSuggestItems(items); len(normalized) > 0 {
			receipt["items"] = normalized
		}
	}
	// A user's answer is not a stale observation. Keep small resolved answer
	// records, without raw attached images, in the display receipt.
	if strings.EqualFold(name, "ask") {
		if source, ok := result["data"].(map[string]any); ok {
			result = source
		}
		if encoded, err := json.Marshal(result["answers"]); err == nil && len(encoded) <= 64*1024 {
			var answers []AskResolvedAnswer
			if json.Unmarshal(encoded, &answers) == nil && len(answers) > 0 {
				receipt["answers"] = answers
			}
		}
	}
	receipt["resultOmitted"] = true
	out["result"] = receipt
	return out
}

// Decode only the generated presentation fields, enforcing the tool's own
// limits instead of retaining an arbitrarily large raw argument envelope.
func sessionRenderHTMLArgs(raw string) string {
	// Even escaped supplementary Unicode characters take at most 12 bytes
	// each in JSON. Bound the input before unmarshalling an oversized receipt.
	if len(raw) > 12*(toolshared.MaxRenderHTMLCharacters+toolshared.MaxRenderHTMLTitleChars)+4096 {
		return ""
	}
	var args struct {
		HTML  string `json:"html"`
		Title string `json:"title,omitempty"`
	}
	if json.Unmarshal([]byte(raw), &args) != nil || strings.TrimSpace(args.HTML) == "" ||
		utf8.RuneCountInString(args.HTML) > toolshared.MaxRenderHTMLCharacters ||
		utf8.RuneCountInString(args.Title) > toolshared.MaxRenderHTMLTitleChars {
		return ""
	}
	encoded, err := json.Marshal(args)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func sessionToolScalars(row map[string]any) map[string]any {
	kept := map[string]any{}
	for _, key := range [...]string{
		"ok", "outcome", "errorCode", "status", "exitCode", "exitSignal", "remoteExitUnconfirmed", "cancelled", "timedOut",
		"durationMs", "elapsedMs", "count", "hits", "startLine", "endLine", "totalLines", "emptyRange", "path", "truncated", "error",
	} {
		switch value := row[key].(type) {
		case bool, int, int64, float32, float64, json.Number:
			kept[key] = value
		case string:
			kept[key] = utf8Prefix(value, 1024)
		}
	}
	return kept
}
