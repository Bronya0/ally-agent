// SPDX-License-Identifier: GPL-3.0-only
package desktop

import "testing"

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
	apply("run:attempt", map[string]any{"delegateUpdateCount": 2})
	apply("run:stream", map[string]any{"content": "discard me"})
	apply("run:retry", map[string]any{"discardCurrentResponse": true})
	apply("run:attempt", map[string]any{})
	apply("run:stream", map[string]any{"content": "child results are in"})
	app.applyEvent("run:delegate_received", map[string]any{"sessionId": tab.ID, "runId": "older", "delegateUpdateCount": 1})
	if len(tab.Messages) != 1 || str(tab.Messages[0], "content") != "child results are in" {
		t.Fatalf("a retry or stale confirmation inserted a delivery notice: %#v", tab.Messages)
	}
	apply("run:delegate_received", map[string]any{"delegateUpdateCount": 2})
	if len(tab.Messages) != 2 || str(tab.Messages[1], "tone") != "subagent" || str(tab.Messages[1], "content") == "" {
		t.Fatalf("a confirmed delivery did not append its notice: %#v", tab.Messages)
	}
}

func TestWaitingForChildrenKeepsStatsWithEachReply(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	tab := &conversation{ID: "delegated", RunID: "current", Busy: true}
	a.tabs = []*conversation{tab}
	t.Cleanup(func() {
		if a.persistTail != nil {
			waitExtraRootsWrites(t, a)
		}
	})
	apply := func(event string, fields map[string]any) {
		fields["sessionId"], fields["runId"] = tab.ID, "current"
		a.applyEvent(event, fields)
	}
	reply := func(content string, tokens int) {
		apply("run:attempt", map[string]any{})
		apply("run:stream", map[string]any{"content": content})
		apply("run:delegate_received", map[string]any{"delegateUpdateCount": 1})
		apply("run:waiting_children", map[string]any{
			"completedAt": "2026-12-20T12:55:39+08:00", "durationMs": 1500,
			"inputTokens": tokens, "outputTokens": 20,
		})
	}
	reply("First update", 100)
	if !tab.Busy || tab.RunID != "current" {
		t.Fatal("publishing reply stats ended the active run")
	}
	reply("Second update", 200)
	apply("run:attempt", map[string]any{})
	apply("run:stream", map[string]any{"content": "Final answer"})
	apply("run:delegate_received", map[string]any{"delegateUpdateCount": 1})
	apply("run:done", map[string]any{"inputTokens": 300})

	check := func(conv *conversation) {
		t.Helper()
		conv.chatRows()
		st := conv.uiState()
		for i, index := range []int{0, 2, 4} {
			placed, ok := st.RoundAt[index]
			if stat := st.Round[index]; stat == nil || stat.InputTokens != (i+1)*100 || !ok || placed != index {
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
