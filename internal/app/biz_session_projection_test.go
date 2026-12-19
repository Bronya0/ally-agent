// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestUnifiedProjectionPreservesRowsAndDeduplicatesVisibleText(t *testing.T) {
	prompt := "Repeated question that exceeds the length of a short opening candidate"
	prepared := buildAttachmentTextContext(prompt, []AttachmentInput{{Name: "example.txt", Type: "text/plain", Kind: "file"}})
	history, err := json.Marshal([]openai.ChatCompletionMessage{
		{Role: "user", Content: prompt},
		{Role: "assistant", Content: "First reply"},
		{Role: "user", Content: prepared},
		encodeFastCompactHistory([]fastCompactEntry{{Role: "assistant", Content: "Packed earlier reply"}}),
	})
	if err != nil {
		t.Fatal(err)
	}
	snap := SessionSnapshot{ID: "project", Draft: "unsent", FirstPrompt: prompt, Messages: []map[string]any{
		{"role": "user", "content": prompt, "id": "before"},
		{"role": "assistant", "content": "First reply", "roundStats": map[string]any{"durationMs": 12}},
		{"role": "user", "content": prompt, "attachments": []any{map[string]any{"imageRef": "attachment-object"}}},
		{"role": "assistant", "content": "Packed earlier reply"},
		{"role": "user", "content": "Not yet admitted to the model"},
	}}
	projected := projectSessionSnapshotForStorage(snap, history)
	for i := range 4 {
		if projected.Messages[i]["content"] != nil || projected.Messages[i][sessionHistoryTextRef] == nil {
			t.Fatalf("row %d was not deduplicated: %#v", i, projected.Messages[i])
		}
	}
	if projected.Messages[4]["content"] != snap.Messages[4]["content"] {
		t.Fatal("pending desktop-only row lost")
	}
	if got := restoreSessionSnapshotFromStorage(projected, history); !reflect.DeepEqual(got, snap) {
		t.Fatalf("round trip lost text/row identity: %#v", got)
	}
	for _, row := range snap.Messages {
		if row["content"] == nil || row[sessionHistoryTextRef] != nil {
			t.Fatal("projection mutated live rows")
		}
	}
}

func TestUnifiedSessionOneBodyAndNoRawToolOutput(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	a.modelHistoryCodec = nil
	const id = "single-physical-session"
	const user = "unique persisted question that exceeds the short opening candidate limit"
	const assistant = "unique persisted answer"
	const raw = "LOUD_RAW_TOOL_PAYLOAD"
	history := []openai.ChatCompletionMessage{
		{Role: "user", Content: user},
		{Role: "assistant", ToolCalls: []openai.ToolCall{{ID: "tool-1", Type: "function", Function: openai.FunctionCall{Name: "calculate", Arguments: "{}"}}}},
		{Role: "tool", ToolCallID: "tool-1", Content: raw},
		{Role: "assistant", Content: assistant},
	}
	if err := a.saveHistory(id, history); err != nil {
		t.Fatal(err)
	}
	snap := SessionSnapshot{ID: id, Title: "A title", Draft: "draft stays", Messages: []map[string]any{
		{"role": "user", "content": user},
		{"role": "tool_call", "name": "calculate", "toolCallId": "tool-1", "status": "success", "body": raw, "result": map[string]any{"output": raw, "ok": true}},
		{"role": "assistant", "content": assistant},
	}}
	if err := a.SaveSession(snap); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(a.sessionSnapshotPath(id))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	b, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{user, assistant} {
		if n := bytes.Count(b, []byte(body)); n != 1 {
			t.Fatalf("%q appears %d times in canonical record", body, n)
		}
	}
	if bytes.Contains(b, []byte(raw)) {
		t.Fatal("raw tool result leaked to canonical record")
	}
	for _, doc := range a.historyDiskPaths(id) {
		if _, err := os.Stat(doc); !os.IsNotExist(err) {
			t.Fatalf("unexpected legacy history duplicate %s: %v", doc, err)
		}
	}
	fresh := newIsolatedChatTestApp(t)
	fresh.sessionsDir, fresh.historiesDir = a.sessionsDir, a.historiesDir
	restored, err := fresh.LoadSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Draft != "draft stays" || restored.Messages[0]["content"] != user || restored.Messages[2]["content"] != assistant {
		t.Fatalf("canonical disk replay lost draft or content: %+v", restored)
	}
	if r := restored.Messages[1]["result"].(map[string]any); r["ok"] != true || r["resultOmitted"] != true {
		t.Fatal("minimal status receipt did not survive")
	}
	reloaded := fresh.loadSessionHistoryCopy(id)
	if len(reloaded) != 4 || reloaded[2].ToolCallID != "tool-1" || !strings.Contains(reloaded[2].Content, "tool result omitted") {
		t.Fatal("model history lost its valid tool-call/result pair")
	}
	if live := a.loadSessionHistoryCopy(id); live[2].Content != raw {
		t.Fatal("disk projection stripped live tool results")
	}
}
