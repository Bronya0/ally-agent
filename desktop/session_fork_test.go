// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"

	"github.com/egoist/mygo/ui"
)

func TestForkReplyActionAndExactRequest(t *testing.T) {
	a := &desktop{}
	tab := &conversation{
		ID: "source", Title: "Original", Workspace: t.TempDir(), ToolMode: backend.ChatMode,
		ToolOverrides: map[string]bool{"command": true},
		Messages: []map[string]any{
			{"role": "user", "content": "first"},
			{"role": "assistant", "content": "repeat", "roundStats": map[string]any{"inputTokens": 23}},
			{"role": "user", "content": "next"},
			{"role": "assistant", "content": "repeat", "roundStats": map[string]any{"inputTokens": 50}},
		},
	}
	restoreRoundStats(tab)
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Current().DisableAnimations()
		a.chatMessages(tab, 740)
	}, 740, 480)
	defer tt.Close()
	if _, ok := tt.Find(locales.Text("在新对话中分支")); !ok {
		t.Fatalf("completed reply lacks fork action: %v", tt.Texts())
	}
	req, err := makeForkRequest(tab, 1)
	if err != nil || req.AssistantTurnsFromEnd != 2 || req.ExpectedContent != "repeat" || len(req.Presentation.Messages) != 2 ||
		req.Presentation.ToolMode != backend.ChatMode || !req.Presentation.ToolOverrides["command"] || req.Presentation.Workspace != tab.Workspace {
		t.Fatalf("wrong fork request: %+v %v", req, err)
	}
	req.Presentation.Messages[1]["content"] = "modified copy"
	req.Presentation.ToolOverrides["command"] = false
	if str(tab.Messages[1], "content") != "repeat" || !tab.ToolOverrides["command"] {
		t.Fatal("fork shares mutable source state")
	}
}

func TestForkActionFollowsMovedRoundFooter(t *testing.T) {
	a := &desktop{}
	tab := &conversation{ID: "source", Messages: []map[string]any{
		{"role": "user", "content": "question"},
		{"role": "assistant", "content": "answer", "runOutcome": "done", "roundStats": map[string]any{"inputTokens": 23}},
		{"role": "tool_call", "name": "suggest", "toolCallId": "suggestion"},
	}}
	restoreRoundStats(tab)
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Current().DisableAnimations()
		a.chatMessages(tab, 740)
	}, 740, 480)
	defer tt.Close()
	count := 0
	for _, node := range tt.AccessAll() {
		if node.Name == locales.Text("在新对话中分支") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected one fork action on the round footer, got %d", count)
	}
}

func TestForkTemporaryWorkspaceStaysUntilLastTab(t *testing.T) {
	// The fork carries the same workspace and gets an independent tab slot.
	root := t.TempDir() + "/ally-temp-fork"
	source := &conversation{ID: "source", Workspace: root, Messages: []map[string]any{{"role": "assistant", "content": "done"}}}
	next := &conversation{ID: "new", Workspace: root, Messages: []map[string]any{{"role": "assistant", "content": "done"}, {"role": "notice", "tone": "fork", "forkBoundary": true}}}
	a := &desktop{page: "chat"}
	a.appendWorkspaceTab(source)
	a.appendWorkspaceTab(next)
	a.active = 1
	source.deletingHistory, source.forkingHistory = true, true
	if remove := a.detachWorkspaceTab(0); remove != "" || len(a.tabs) != 2 {
		t.Fatal("source closed while fork was writing")
	}
	source.deletingHistory, source.forkingHistory = false, false
	if remove := a.detachWorkspaceTab(0); remove != "" || len(a.tabs) != 1 || a.current() != next {
		t.Fatal("closing the source retired the fork workspace")
	}
}

func TestForkEligibilityRejectsPartialAndCancelledReplies(t *testing.T) {
	for _, tc := range []struct{ status, event string }{
		{"cancelled", "run:error"}, {"error", "run:error"}, {"done", "run:done"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			tab := &conversation{ID: "terminal-fork", Busy: true, RunID: "active", Messages: []map[string]any{
				{"role": "user", "content": "ask"}, {"role": "assistant", "content": "partial or final"},
			}}
			a := &desktop{tabs: []*conversation{tab}, sessionDeleting: map[string]bool{tab.ID: true}}
			a.applyEvent(tc.event, map[string]any{"sessionId": tab.ID, "runId": "active", "status": tc.status})
			if got := forkReplyEligible(tab, 1); got != (tc.status == "done") {
				t.Fatalf("eligibility=%v for terminal state=%s, row=%+v", got, tc.status, tab.Messages[1])
			}
		})
	}
	tab := &conversation{Messages: []map[string]any{
		{"role": "assistant", "content": "parked", "roundStats": map[string]any{"atReply": true}},
	}}
	if forkReplyEligible(tab, 0) {
		t.Fatal("waiting-child reply was treated as completed")
	}
	tab.Messages[0]["runOutcome"] = "done"
	if !forkReplyEligible(tab, 0) {
		t.Fatal("terminal reply not forkable after child completed")
	}
	tab.Messages[0]["runOutcome"] = "cancelled"
	if forkReplyEligible(tab, 0) {
		t.Fatal("cancelled child reply still forkable")
	}
	for _, m := range []map[string]any{
		{"role": "assistant", "content": "recovered partial", "done": true, "runOutcome": "incomplete"},
		{"role": "assistant", "content": "legacy cancelled", "done": true, "cancelled": true},
	} {
		tab.Messages = []map[string]any{m}
		if forkReplyEligible(tab, 0) {
			t.Fatal("recovered partial reply became forkable")
		}
	}
}
