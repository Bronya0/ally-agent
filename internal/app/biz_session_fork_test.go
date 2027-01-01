// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestSessionDatabaseForkAndAttachments(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	source := "source"
	image, err := a.saveGeneratedImage(imageTestPNG(t), GeneratedImage{SessionID: source, SourceOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	initial := []openai.ChatCompletionMessage{
		{Role: "user", Content: "first " + image.Ref + "\nAttached text contents: durable fixture"},
		{Role: "assistant", Content: "working", ToolCalls: []openai.ToolCall{{ID: "call-1", Type: "function", Function: openai.FunctionCall{Name: "calculate", Arguments: `{"expression":"2+2"}`}}}},
		{Role: "tool", ToolCallID: "call-1", Content: "4"},
		{Role: "assistant", Content: "same answer", ReasoningContent: "native replay must not carry over"},
		{Role: noticeRole, Content: turnNoticeMarker("run-status") + "Previous run usage"},
		{Role: "user", Content: "later question"},
		{Role: "assistant", Content: "same answer"},
	}
	if err = a.saveHistory(source, initial); err != nil {
		t.Fatal(err)
	}
	before := a.loadSessionHistoryCopy(source)
	presentation := SessionSnapshot{ID: source, Title: "Old title", Workspace: a.config.Workspace,
		CreatedAt: 1, UpdatedAt: 2, ContextTokens: 200000, Draft: "old draft",
		ToolMode: ChatMode, ToolOverrides: map[string]bool{"read": false},
		Messages: []map[string]any{
			{"role": "user", "content": "first", "attachments": []any{map[string]any{"imageRef": image.Ref, "url": image.URL}, map[string]any{"name": "note.txt", "filePath": "/original/user/note.txt", "kind": "text", "text": "durable fixture"}}},
			{"role": "assistant", "content": "working", "runId": "old-run"},
			{"role": "tool_call", "toolCallId": "call-1", "name": "calculate", "runId": "old-run", "status": "success"},
			{"role": "assistant", "content": "same answer", "runId": "old-run", "roundStats": map[string]any{"inputTokens": 1000}},
		}, DetachedSubagents: []map[string]any{{"role": "subagent", "subId": "old-agent", "status": "running"}}}
	branch, err := a.ForkSession(ForkSessionRequest{SourceID: source, AssistantTurnsFromEnd: 2, ExpectedContent: "same answer", Presentation: presentation})
	if err != nil {
		t.Fatal(err)
	}
	if branch.ID == source || branch.ID == "" || branch.CreatedAt <= 2 || branch.Title == presentation.Title || branch.Draft != "" ||
		branch.ContextTokens == presentation.ContextTokens || branch.ToolMode != ChatMode || branch.ToolOverrides["read"] != false || len(branch.DetachedSubagents) != 0 {
		t.Fatalf("bad independent metadata: %+v", branch)
	}
	if len(branch.Messages) != 5 || branch.Messages[4]["forkBoundary"] != true || branch.Messages[3]["inheritedReply"] != true ||
		branch.Messages[3]["roundStats"] != nil || branch.Messages[1]["runId"] != nil || branch.Messages[2]["status"] != "success" {
		t.Fatalf("bad presentation: %+v", branch.Messages)
	}
	got := a.loadSessionHistoryCopy(branch.ID)
	if len(got) != 5 || got[1].ToolCalls[0].ID != got[2].ToolCallID || got[3].Content != "same answer" || got[3].ReasoningContent != "" || !isRunStatusNotice(got[4]) {
		t.Fatalf("bad model prefix: %+v", got)
	}
	if !strings.Contains(got[0].Content, "durable fixture") {
		t.Fatal("inherited text attachment content lost")
	}
	if strings.Contains(got[0].Content, image.Ref) || strings.Contains(got[4].Content, "Previous run usage") {
		t.Fatal("old ownership/status retained")
	}
	att := branch.Messages[0]["attachments"].([]any)[0].(map[string]any)
	ref := att["imageRef"].(string)
	if ref == image.Ref || !strings.Contains(got[0].Content, ref) {
		t.Fatal("image refs not rebased together")
	}
	data, meta, err := a.readGeneratedImage(ref)
	if err != nil || meta.SessionID != branch.ID || !bytes.Equal(data, imageTestPNG(t)) {
		t.Fatalf("branch image not independent: %+v %v", meta, err)
	}
	if !reflect.DeepEqual(before, a.loadSessionHistoryCopy(source)) || presentation.Messages[3]["roundStats"] == nil {
		t.Fatal("source was changed")
	}
	if _, err = a.ForkSession(ForkSessionRequest{SourceID: source, AssistantTurnsFromEnd: 1, ExpectedContent: "different", Presentation: presentation}); err == nil {
		t.Fatal("stale selection accepted")
	}
	if err = a.DeleteSession(source); err != nil {
		t.Fatal(err)
	}
	if err = a.ReleaseSession(branch.ID); err != nil {
		t.Fatal(err)
	}
	restored, err := a.LoadSession(branch.ID)
	if err != nil || len(restored.Messages) != 5 || restored.Messages[4]["forkBoundary"] != true {
		t.Fatalf("reload branch: %+v %v", restored, err)
	}
	if _, meta, err := a.readGeneratedImage(ref); err != nil || meta.SessionID != branch.ID {
		t.Fatalf("source deletion affected inherited image: %v", err)
	}
	if got = a.loadSessionHistoryCopy(branch.ID); len(got) < 4 || got[1].ToolCalls[0].ID != got[2].ToolCallID || got[3].Content != "same answer" {
		t.Fatalf("persisted model history lost pairing: %+v", got)
	}
}

func TestForkHistoryPrefixCutsCompactedRecord(t *testing.T) {
	entries := []fastCompactEntry{
		{Role: "user", Content: "first"}, {Role: "assistant", Content: "repeat"}, {Role: "tool_call", Name: "read", Content: "historical receipt"},
		{Role: "user", Content: "second"}, {Role: "assistant", Content: "repeat"},
	}
	h := []openai.ChatCompletionMessage{encodeFastCompactHistory(entries), {Role: "user", Content: "third"}, {Role: "assistant", Content: "last"}}
	i, j := locateForkHistoryAnswer(h, 3, "repeat")
	if i != 0 || j != 1 {
		t.Fatalf("wrong repeated answer: %d,%d", i, j)
	}
	got := forkHistoryPrefix(h, i, j)
	projected, ok := decodeFastCompactHistory(got[0])
	if len(got) != 1 || !ok || !reflect.DeepEqual(projected, entries[:3]) {
		t.Fatalf("bad compacted prefix: %+v", got)
	}
}
