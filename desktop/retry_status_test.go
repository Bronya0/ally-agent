// SPDX-License-Identifier: GPL-3.0-only
package desktop

import "testing"

func TestRetryEventStatusReplacedWithEachAttempt(t *testing.T) {
	conv := &conversation{ID: "retry", Busy: true}
	a := &desktop{tabs: []*conversation{conv}}
	a.applyEvent("run:retry", map[string]any{"sessionId": conv.ID, "attempt": 1, "maxAttempts": 2, "httpStatus": 429, "error": "rate limit"})
	if got := conv.uiState().Retry; got == nil || got.HTTPStatus != 429 {
		t.Fatalf("retry status = %+v, want 429", got)
	}
	a.applyEvent("run:retry", map[string]any{"sessionId": conv.ID, "attempt": 2, "maxAttempts": 2, "error": "connection reset"})
	if got := conv.uiState().Retry; got == nil || got.HTTPStatus != 0 {
		t.Fatalf("retry status = %+v, want no HTTP status", got)
	}
}

func TestInterruptedResponseDiscardKeepsCommittedRowsAndQueuedInput(t *testing.T) {
	conv := &conversation{ID: "retry", Messages: []map[string]any{{"role": "user", "content": "question"}}}
	a := &desktop{tabs: []*conversation{conv}, sessionDeleting: map[string]bool{conv.ID: true}}
	emit := func(name string, p map[string]any) {
		p["sessionId"], p["runId"] = conv.ID, "r"
		a.applyEvent(name, p)
	}
	emit("run:start", map[string]any{})
	emit("run:attempt", map[string]any{})
	emit("run:stream", map[string]any{"content": "checking"})
	emit("tool:start", map[string]any{"name": "read", "toolCallId": "done", "argsStreaming": true})
	emit("tool:result", map[string]any{"name": "read", "toolCallId": "done", "result": map[string]any{"ok": true}})
	emit("run:attempt", map[string]any{})
	emit("run:stream", map[string]any{"content": "partial "})
	// An injection is appended locally as soon as it is accepted, before
	// run:inject acknowledges consumption by the next model step.
	conv.Messages = append(conv.Messages, map[string]any{"role": "user", "content": "follow-up"})
	emit("run:stream", map[string]any{"content": "unfinished"})
	emit("tool:start", map[string]any{"name": "read", "toolCallId": "preview", "argsStreaming": true})
	if conv.toolCallIndex("preview") < 0 {
		t.Fatal("missing provisional card")
	}
	conv.chatTimeline()
	a.applyEvent("run:retry", map[string]any{"sessionId": conv.ID, "runId": "old", "discardCurrentResponse": true})
	if len(conv.Messages) != 7 || conv.UI.Retry != nil {
		t.Fatal("a stale retry changed the active response")
	}
	emit("run:retry", map[string]any{"attempt": 1, "maxAttempts": 2, "discardCurrentResponse": true})
	if len(conv.Messages) != 4 || str(conv.Messages[1], "content") != "checking" || conv.toolCallIndex("done") != 2 || str(conv.Messages[3], "content") != "follow-up" || conv.toolCallIndex("preview") >= 0 || conv.UI.Stream != nil || conv.UI.Retry == nil {
		t.Fatalf("replayed attempt left stale output or discarded committed input: %#v", conv.Messages)
	}
	emit("run:attempt", map[string]any{})
	emit("run:stream", map[string]any{"content": "complete"})
	emit("run:done", map[string]any{})
	if len(conv.Messages) != 5 || str(conv.Messages[4], "content") != "complete" || conv.Busy {
		t.Fatalf("retried output: %#v", conv.Messages)
	}
}

func TestInterruptedResponseDiscardNeverConcatenatesAttempts(t *testing.T) {
	conv := &conversation{ID: "retry", Busy: true, RunID: "r"}
	a := &desktop{tabs: []*conversation{conv}}
	a.applyEvent("run:attempt", map[string]any{"sessionId": conv.ID, "runId": "r"})
	a.applyEvent("run:stream", map[string]any{"sessionId": conv.ID, "runId": "r", "content": "partial"})
	a.applyEvent("run:retry", map[string]any{"sessionId": conv.ID, "runId": "r"})
	if len(conv.Messages) != 1 || str(conv.Messages[0], "content") != "partial" {
		t.Fatal("ordinary retry discarded output")
	}
	a.applyEvent("run:retry", map[string]any{"sessionId": conv.ID, "runId": "r", "discardCurrentResponse": true})
	a.applyEvent("run:attempt", map[string]any{"sessionId": conv.ID, "runId": "r"})
	a.applyEvent("run:stream", map[string]any{"sessionId": conv.ID, "runId": "r", "content": "full answer"})
	if len(conv.Messages) != 1 || str(conv.Messages[0], "content") != "full answer" {
		t.Fatalf("mixed failed and retried text: %#v", conv.Messages)
	}
}

func TestRetryPlanCheckPreservesPreviousAnswer(t *testing.T) {
	conv := &conversation{ID: "retry", Busy: true, RunID: "r"}
	a := &desktop{tabs: []*conversation{conv}}
	for _, body := range []string{"committed", "discard", "follow-up"} {
		a.applyEvent("run:attempt", map[string]any{"sessionId": conv.ID, "runId": "r"})
		a.applyEvent("run:stream", map[string]any{"sessionId": conv.ID, "runId": "r", "content": body})
		if body == "discard" {
			a.applyEvent("run:retry", map[string]any{"sessionId": conv.ID, "runId": "r", "discardCurrentResponse": true})
		}
	}
	if len(conv.Messages) != 2 || str(conv.Messages[0], "content") != "committed" || str(conv.Messages[1], "content") != "follow-up" {
		t.Fatalf("previous step was mixed with plan check: %#v", conv.Messages)
	}
}

func TestRetryDiscardNeedsBoundaryAndRetiresPreviewImage(t *testing.T) {
	conv := &conversation{ID: "retry", Busy: true, RunID: "r", Messages: []map[string]any{
		{"role": "assistant", "content": "saved response"},
	}}
	a := &desktop{tabs: []*conversation{conv}}
	discard := map[string]any{"sessionId": conv.ID, "runId": "r", "discardCurrentResponse": true}
	// Mid-run attachment and older emitters have no trustworthy cut point.
	a.applyEvent("run:retry", discard)
	if len(conv.Messages) != 1 {
		t.Fatal("discard without a boundary removed saved history")
	}
	a.applyEvent("run:attempt", map[string]any{"sessionId": conv.ID, "runId": "r"})
	a.applyEvent("run:image", map[string]any{"sessionId": conv.ID, "runId": "r", "id": "preview", "partial": true})
	if len(conv.Messages) != 2 {
		t.Fatal("preview was attached to the previous answer")
	}
	version := conv.beginThumbnail("preview", "ref", "")
	cancel := conv.attachmentDecodes["preview"].cancel
	a.applyEvent("run:retry", discard)
	if len(conv.Messages) != 1 || str(conv.Messages[0], "content") != "saved response" || conv.AttachmentImageVersions["preview"] == version || len(conv.attachmentDecodes) != 0 {
		t.Fatal("discard did not retire the preview and its decode")
	}
	select {
	case <-cancel:
	default:
		t.Fatal("discard left old thumbnail waiting to decode")
	}
}

func TestAttemptToolSlotProtectsCompletedCardUntilFinalID(t *testing.T) {
	conv := &conversation{ID: "retry", Busy: true, RunID: "r", Messages: []map[string]any{
		{"role": "tool_call", "name": "read", "toolCallId": "reused", "args": "old", "status": "success"},
	}}
	a := &desktop{tabs: []*conversation{conv}}
	st := conv.uiState()
	st.ToolOpen["reused"] = true
	st.CommandDetails = map[string]*commandDetail{"reused": {Index: 0}}
	emit := func(event, id, args string, streaming bool) {
		a.applyEvent(event, map[string]any{"sessionId": conv.ID, "runId": "r", "toolBatchId": "2", "toolCallIndex": 0, "name": "read", "toolCallId": id, "args": args, "argsStreaming": streaming, "discardCurrentResponse": true})
	}
	emit("run:attempt", "", "", false)
	emit("tool:start", "reused", "incomplete", true)
	emit("tool:update", "reused", "partial", true)
	emit("run:retry", "", "", false)
	if len(conv.Messages) != 1 || str(conv.Messages[0], "args") != "old" || toolState(conv.Messages[0]) != "success" || !st.ToolOpen["reused"] {
		t.Fatalf("the aborted preview mutated the previous tool: %#v", conv.Messages)
	}
	emit("run:attempt", "", "", false)
	emit("tool:start", "reused", "partial", true)
	emit("tool:update", "final", "complete", false)
	emit("tool:result", "final", "complete", false)
	if len(conv.Messages) != 2 || conv.toolCallIndex("reused") != 0 || conv.toolCallIndex("final") != 1 || str(conv.Messages[0], "args") != "old" || toolState(conv.Messages[1]) != "success" {
		t.Fatalf("the final ID did not bind to the same preview: %#v", conv.Messages)
	}
}
