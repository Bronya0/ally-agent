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

func TestSubagentDeliveryNoticePrecedesReplyAndSurvivesRetry(t *testing.T) {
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
	if len(tab.Messages) != 2 || str(tab.Messages[0], "tone") != "subagent" ||
		str(tab.Messages[0], "content") == "" || str(tab.Messages[1], "content") != "child results are in" {
		t.Fatalf("expected one delivery notice before the retried reply: %#v", tab.Messages)
	}
}
