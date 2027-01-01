// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestComposerHidesRunIndicatorWhileWaitingForChildren(t *testing.T) {
	tab := &conversation{ID: "session", RunID: "current", Busy: true}
	app := &desktop{tabs: []*conversation{tab}}
	view := tab.activityValue()
	apply := func(event, run string) {
		app.applyEvent(event, map[string]any{"sessionId": tab.ID, "runId": run})
	}
	if !view.Peek().showStatus() {
		t.Fatal("the main run should initially show its indicator")
	}
	apply("run:waiting_children", "older")
	if !view.Peek().showStatus() {
		t.Fatal("stale wait hid the current run indicator")
	}
	apply("run:waiting_children", "current")
	if view.Peek().showStatus() || !view.Peek().busy || tab.RunID != "current" {
		t.Fatal("waiting should hide only the indicator, not end the cancellable run")
	}
	app.applyEvent("run:waiting_children", map[string]any{"sessionId": tab.ID, "runId": "current", "parentInterrupted": true})
	if v := view.Peek(); !v.showStatus() || !v.waitingChildren || !v.parentInterrupted {
		t.Fatal("interrupting only the parent should show a static second-press hint")
	}
	apply("run:attempt", "current")
	if !view.Peek().showStatus() || view.Peek().parentInterrupted {
		t.Fatal("the next main model request should restore the indicator")
	}
}

func TestSubagentDeliveryNoticeRequiresConfirmationAfterRetry(t *testing.T) {
	tab := &conversation{ID: "session", RunID: "current", Busy: true}
	app := &desktop{tabs: []*conversation{tab}}
	apply := func(event string, fields map[string]any) {
		fields["sessionId"], fields["runId"] = tab.ID, tab.RunID
		app.applyEvent(event, fields)
	}
	updates := []map[string]any{{"id": "a1", "role": "build-auditor", "status": "completed"},
		{"id": "a2", "role": "docs-auditor", "status": "failed"},
		{"id": "a3", "role": "test-auditor", "status": "waiting"}}
	apply("run:attempt", map[string]any{"delegateUpdates": updates})
	apply("run:stream", map[string]any{"content": "discard me"})
	apply("run:retry", map[string]any{"discardCurrentResponse": true})
	if len(tab.Messages) != 0 {
		t.Fatalf("retry left a stale delivery notice or reply: %#v", tab.Messages)
	}
	apply("run:attempt", map[string]any{"delegateUpdates": updates})
	apply("run:stream", map[string]any{"content": "child results are in"})
	if len(tab.Messages) != 4 || !boolOf(tab.Messages[0], "delegatePending") ||
		str(tab.Messages[0], "content") != delegateNoticeText(updates[0]) ||
		str(tab.Messages[1], "content") != delegateNoticeText(updates[1]) ||
		str(tab.Messages[2], "content") != delegateNoticeText(updates[2]) ||
		str(tab.Messages[3], "content") != "child results are in" {
		t.Fatalf("pending notice wasn't visible ahead of streaming: %#v", tab.Messages)
	}
	if saved := snapshot(tab); len(saved.Messages) != 1 || str(saved.Messages[0], "content") != "child results are in" {
		t.Fatalf("pending notice escaped into saved history: %#v", saved.Messages)
	}
	app.applyEvent("run:delegate_received", map[string]any{"sessionId": tab.ID, "runId": "older", "delegateUpdateCount": 1})
	if !boolOf(tab.Messages[0], "delegatePending") {
		t.Fatal("stale confirmation changed the current attempt")
	}
	apply("run:delegate_received", map[string]any{"delegateUpdateCount": 3})
	if len(tab.Messages) != 4 || str(tab.Messages[0], "tone") != "subagent" ||
		boolOf(tab.Messages[0], "delegatePending") || boolOf(tab.Messages[1], "delegatePending") ||
		boolOf(tab.Messages[2], "delegatePending") || str(tab.Messages[3], "content") != "child results are in" {
		t.Fatalf("confirmation didn't update the notice in place: %#v", tab.Messages)
	}
	if saved := snapshot(tab); len(saved.Messages) != 4 || str(saved.Messages[0], "tone") != "subagent" {
		t.Fatalf("confirmed notice wasn't saved with its reply: %#v", saved.Messages)
	}
}

func TestSubagentDeliveryNoticeIsRemovedOnCancellation(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	tab := &conversation{ID: "cancelled-delivery", RunID: "current", Busy: true}
	a.tabs = []*conversation{tab}
	t.Cleanup(func() { waitExtraRootsWrites(t, a) })
	apply := func(event string, p map[string]any) {
		p["sessionId"], p["runId"] = tab.ID, tab.RunID
		a.applyEvent(event, p)
	}
	apply("run:attempt", map[string]any{"delegateUpdates": []map[string]any{{"role": "Build", "status": "completed"}, {"role": "Review", "status": "completed"}}})
	apply("run:retry", map[string]any{"attempt": 1, "maxAttempts": 2})
	apply("run:stream", map[string]any{"content": "partial reply"})
	apply("run:error", map[string]any{"status": "cancelled"})
	if len(tab.Messages) != 1 || str(tab.Messages[0], "content") != "partial reply" {
		t.Fatalf("cancellation left a delivery notice or lost the partial reply: %#v", tab.Messages)
	}
}

func TestWaitingForChildrenKeepsStatsWithEachReply(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	tab := &conversation{ID: "delegated", RunID: "current", Busy: true}
	a.tabs = []*conversation{tab}
	t.Cleanup(func() {
		if len(a.persistTails) != 0 {
			waitExtraRootsWrites(t, a)
		}
	})
	apply := func(event string, fields map[string]any) {
		fields["sessionId"], fields["runId"] = tab.ID, "current"
		a.applyEvent(event, fields)
	}
	reply := func(content string, tokens int) {
		apply("run:attempt", map[string]any{"delegateUpdates": []map[string]any{{"role": "Build", "status": "completed"}}})
		apply("run:stream", map[string]any{"content": content})
		apply("run:delegate_received", map[string]any{"delegateUpdateCount": 1})
		apply("run:waiting_children", map[string]any{
			"completedAt": "2026-12-20T12:55:39+08:00", "durationMs": 1500,
			"inputTokens": tokens, "outputTokens": 20, "steps": tokens/100 + 1,
		})
	}
	reply("First update", 100)
	if !tab.Busy || tab.RunID != "current" {
		t.Fatal("publishing reply stats ended the active run")
	}
	reply("Second update", 200)
	apply("run:attempt", map[string]any{"delegateUpdates": []map[string]any{{"role": "Build", "status": "completed"}}})
	apply("run:stream", map[string]any{"content": "Final answer"})
	apply("run:delegate_received", map[string]any{"delegateUpdateCount": 1})
	apply("run:done", map[string]any{"inputTokens": 300, "steps": 4})

	check := func(conv *conversation) {
		t.Helper()
		conv.chatRows()
		st := conv.uiState()
		for i, index := range []int{1, 3, 5} {
			placed, ok := st.RoundAt[index]
			if stat := st.Round[index]; stat == nil || stat.InputTokens != (i+1)*100 || stat.Steps == nil || *stat.Steps != i+2 || !ok || placed != index {
				t.Fatalf("reply %d lost its stats: stat=%+v, placement=%v", index, stat, st.RoundAt)
			}
		}
	}
	check(tab)
	waitExtraRootsWrites(t, a)
	saved, err := a.core.LoadSession(tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	reopened := a.conversationFromSnapshot(saved)
	restoreRoundStats(reopened)
	check(reopened)
}

func TestSubagentDeliveryNoticeSurvivesAdapterRetry(t *testing.T) {
	tab := &conversation{ID: "session", RunID: "current", Busy: true}
	a := &desktop{tabs: []*conversation{tab}}
	apply := func(event string, fields map[string]any) {
		fields["sessionId"], fields["runId"] = tab.ID, tab.RunID
		a.applyEvent(event, fields)
	}

	apply("run:attempt", map[string]any{"delegateUpdates": []map[string]any{
		{"id": "a1", "role": "review", "status": "completed"},
	}})
	apply("run:retry", map[string]any{"attempt": 1, "maxAttempts": 2, "httpStatus": 429, "keyIndex": 1})
	if len(tab.Messages) != 1 || !pendingDelegateNotice(tab.Messages[0]) {
		t.Fatalf("adapter retry discarded an in-flight notice: %#v", tab.Messages)
	}
	if saved := snapshot(tab); len(saved.Messages) != 0 {
		t.Fatalf("retry saved an unconfirmed notice: %#v", saved.Messages)
	}

	// The adapter succeeds without another run:attempt.
	apply("run:stream", map[string]any{"content": "review received"})
	apply("run:delegate_received", map[string]any{"delegateUpdateCount": 1})
	if saved := snapshot(tab); len(saved.Messages) != 2 ||
		str(saved.Messages[0], "tone") != "subagent" || pendingDelegateNotice(saved.Messages[0]) ||
		str(saved.Messages[1], "content") != "review received" {
		t.Fatalf("confirmed notice wasn't saved with the response: %#v", saved.Messages)
	}
}

func TestSubagentDeliveryNoticeStatusSurvivesReload(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	tab := &conversation{ID: "notice-status", Workspace: t.TempDir(), RunID: "current", Busy: true,
		Messages: []map[string]any{{"role": "notice", "tone": "subagent", "content": "legacy · Done"}}}
	a.tabs = []*conversation{tab}
	apply := func(event string, fields map[string]any) {
		fields["sessionId"], fields["runId"] = tab.ID, tab.RunID
		a.applyEvent(event, fields)
	}
	apply("run:attempt", map[string]any{"delegateUpdates": []map[string]any{
		{"role": "review", "status": "completed", "stopReason": "step_limit"},
		{"role": "build", "status": "waiting"},
	}})
	apply("run:delegate_received", map[string]any{"delegateUpdateCount": 2})
	if err := a.core.SaveSession(snapshot(tab)); err != nil {
		t.Fatal(err)
	}
	saved, err := a.core.LoadSession(tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	restored := a.conversationFromSnapshot(saved)
	if len(restored.Messages) != 3 {
		t.Fatalf("notice history lost: %#v", restored.Messages)
	}
	if status, label := delegateNoticeState(restored.Messages[0]); status != "" || label != "" {
		t.Fatal("legacy text-only notice acquired a guessed status")
	}
	if status, label := delegateNoticeState(restored.Messages[1]); status != "partial" || label != "Limit" || agentDotTone(status) != pillWarn {
		t.Fatalf("lost restored limit: %q %q", status, label)
	}
	if status, label := delegateNoticeState(restored.Messages[2]); status != "waiting" || label != "Wait" || agentDotTone(status) != pillWarn {
		t.Fatalf("lost restored waiting state: %q %q", status, label)
	}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Column().Style(s.Width(s.Fill), s.Padding(16, 0, 0, 16)).Children(func() {
			for i, m := range restored.Messages {
				a.messageBody(restored, i, m, "notice")
			}
		})
	}, 640, 140)
	defer tt.Close()
	tt.Frame()
	for _, entry := range []struct{ name, label string }{{"Subagent · Limit (review)", "Limit"}, {"Subagent · Wait (build)", "Wait"}} {
		if node, ok := tt.AccessNamed(entry.name); !ok || node.Description != entry.label {
			t.Fatalf("restored notice missing accessible state %q: %+v", entry.label, node)
		}
		if _, ok := tt.AccessNamed(entry.label); ok {
			t.Fatalf("notice contains a redundant standalone indicator %q", entry.label)
		}
	}
	if node, ok := tt.AccessNamed("Subagent (legacy · Done)"); !ok || node.Description != "" {
		t.Fatal("legacy notice unexpectedly gained a guessed state")
	}
}
