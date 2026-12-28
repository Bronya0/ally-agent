// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"testing"
	"time"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSubagentReceiptsKeepDetailedReportsOutOfRestoredAndLiveChat(t *testing.T) {
	messages := []map[string]any{
		{"role": "user", "content": "visible prompt"},
		{"role": "tool_call", "name": "subagent", "toolCallId": "spawn", "status": "success", "args": "{\"task\":\"hidden spawn detail\",\"role\":\"Restored reviewer\"}"},
		{"role": "subagent", "subId": "A", "parentToolCallId": "spawn", "status": "completed", "description": "Restored agent", "steps": 3, "maxSteps": 40, "summary": "Restored report", "writeFiles": []any{"obsolete grant.txt"}},
		{"role": "tool_call", "toolName": "subagent", "toolCallId": "status", "args": "{\"action\":\"status\",\"id\":\"A\"}", "status": "error", "error": "hidden former status error"},
		{"role": "tool_call", "name": "subagent", "toolCallId": "wait", "args": "{\"action\":\"wait\",\"id\":\"A\"}", "status": "error", "error": "hidden former wait error"},
		{"role": "tool_call", "name": "read", "toolCallId": "read", "status": "success", "args": "{\"path\":\"a.go\"}", "result": map[string]any{"content": "x"}},
		{"role": "assistant", "content": "visible reply"},
	}
	a := &desktop{prefs: defaultPrefs()}
	chat := a.conversationFromSnapshot(backend.SessionSnapshot{ID: "chat", Workspace: t.TempDir(), Messages: messages})
	a.tabs = []*conversation{chat}
	for _, message := range chat.Messages {
		if isToolRecord(message) {
			normalizeToolMessage(message) // Same ingestion as finishSessionOpen.
		}
	}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Current().DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			a.chatMessages(chat, 0)
			a.composer(chat)
		})
	}, 780, 760)
	defer tt.Close()
	if got := chat.blockStarts(); !slices.Equal(got, []int{0, 1, 3, 5, 6, 7}) {
		t.Fatalf("delegate record opened an empty feed row: %v", got)
	}
	if len(chat.Messages) != 7 || len(list(chat.Messages[2], "writeFiles")) != 1 {
		t.Fatal("filtering changed the stored transcript")
	}
	panel := locales.Text("子代理")
	reply, okReply := tt.Find("visible reply")
	header, okHeader := tt.Find(panel)
	input, okInput := tt.Find(locales.Text("消息输入框"))
	if !okReply || !okHeader || !okInput || !(reply.Y < header.Y && header.Y+header.H <= input.Y) {
		t.Fatalf("status card is not between history and composer: reply=%v header=%v input=%v", reply, header, input)
	}
	if !tt.HasExactText(locales.Text("工具目的 ")+"read") || !tt.HasText("a.go") {
		t.Fatalf("restoring delegate receipts lost the adjacent file read: %v", tt.Texts())
	}
	for _, want := range []string{"Subagent · Spawn", "Restored reviewer", "Subagent · Status"} {
		if !tt.HasText(want) {
			t.Fatalf("missing compact tool receipt %q: %v", want, tt.Texts())
		}
	}
	for _, bad := range []string{"失败", "hidden spawn detail", "hidden former status error", "hidden former wait error", "Restored agent", "Restored report"} {
		if tt.HasText(bad) {
			t.Fatalf("collapsed status card leaked %q into the main feed: %v", bad, tt.Texts())
		}
	}
	a.applyEvent("tool:start", map[string]any{"sessionId": chat.ID, "toolCallId": "live", "name": "subagent", "args": "{\"task\":\"hidden live spawn\",\"role\":\"Live reviewer\"}"})
	a.applyEvent("sub:spawn", map[string]any{"sessionId": chat.ID, "toolCallId": "live", "id": "B", "role": "Reviewer", "task": "Live agent", "status": "running"})
	a.applyEvent("sub:tool:start", map[string]any{"sessionId": chat.ID, "toolCallId": "b-read", "id": "B", "name": "read", "purpose": "hidden child activity"})
	// Wait for the newly started batch to finish opening before clicking its rows.
	tt.Advance(time.Second)
	if got := chat.blockStarts(); !slices.Equal(got, []int{0, 1, 3, 5, 6, 7, 9}) {
		t.Fatalf("live delegate record opened an empty feed row: %v", got)
	}
	if !tt.HasText("Live reviewer") {
		t.Fatalf("live launch receipt missing: %v", tt.Texts())
	}
	latestTool, hasTool := tt.Find(describeTool("read").label + " · hidden child activity")
	cardHeader, hasHeader := tt.Find(panel)
	if tt.HasText("hidden live spawn") || !hasTool || !hasHeader || latestTool.Y < cardHeader.Y+cardHeader.H {
		t.Fatalf("live child detail is not confined to the status card: %v", tt.Texts())
	}
	for _, target := range []string{locales.Text("子代理详情") + " A", locales.Text("结果")} {
		if err := tt.Click(target); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	for _, want := range []string{"Restored report", "3/40 步"} {
		if !tt.HasText(want) {
			t.Fatalf("status card lost %q: %v", want, tt.Texts())
		}
	}
	if tt.HasText("obsolete grant.txt") {
		t.Fatal("obsolete grant was exposed in the current status card")
	}
	if !tt.HasText(describeTool("read").label + " · hidden child activity") {
		t.Fatal("another child's compact summary lost its latest tool")
	}
	if err := tt.Click(locales.Text("子代理详情") + " B"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(describeTool("read").label+" · hidden child activity") || tt.HasText("Restored report") {
		t.Fatalf("live details did not replace restored details: %v", tt.Texts())
	}
}

func TestSubagentReceiptsNameOperationsWithoutDetails(t *testing.T) {
	chat := &conversation{ID: "chat"}
	chat.uiState().agents.publish(map[string]any{"subId": "worker", "subagentRole": "Reviewer", "subagentName": "agent-1", "status": "completed"})
	for _, tc := range []struct{ action, label string }{
		{"send", "Send"}, {"status", "Status"}, {"result", "Result"}, {"cancel", "Cancel"},
	} {
		operation, summary := subagentToolReceipt(chat, map[string]any{"id": "worker", "task": "raw instruction"}, map[string]any{"summary": "raw result"}, tc.action)
		if operation != "Subagent · "+tc.label || summary != "Reviewer" {
			t.Fatalf("%s: unexpected receipt %q %q", tc.action, operation, summary)
		}
	}
}

func TestSubagentReceiptDoesNotExposeInternalID(t *testing.T) {
	tab := &conversation{}
	args := map[string]any{"id": "f4f67b0d7ace193c"}
	_, summary := subagentToolReceipt(tab, args, map[string]any{"role": "Reviewer"}, "result")
	if summary != "Reviewer" {
		t.Fatalf("summary = %q, want role from archived result", summary)
	}
	_, summary = subagentToolReceipt(tab, args, nil, "cancel")
	if summary != "" {
		t.Fatalf("unknown worker exposes an internal ID in summary: %q", summary)
	}
}
