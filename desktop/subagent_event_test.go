// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"
	"testing"
)

// A tool error inside a sub-agent is the sub-agent's own business: it sees the
// failure, works around it and keeps going. Copying that message onto the run
// row marked a healthy run failed mid-flight and lit up its report button.
func TestSubagentToolFailureDoesNotFailTheRun(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "sess"}
	a.tabs = []*conversation{conv}
	a.applySubagentEvent("sub:spawn", map[string]any{
		"id": "sub-1", "sessionId": "sess", "model": "worker", "providerName": "alternate",
		"reasoningEffort": "high", "independentModel": true,
	})
	a.applySubagentEvent("sub:tool:error", map[string]any{
		"id": "sub-1", "sessionId": "sess", "toolCallId": "call-1", "name": "read",
		"error": "boom", "errorCode": "E_READ",
	})
	row := conv.Messages[0]
	if got := str(row, "status"); got != "running" {
		t.Fatalf("tool failure changed the run status to %q", got)
	}
	if got := str(row, "error"); got != "" {
		t.Fatalf("tool error leaked onto the run row: %q", got)
	}
	if _, exists := row["toolCalls"]; exists {
		t.Fatal("desktop should not duplicate subagent tool records")
	}
	a.applySubagentEvent("sub:done", map[string]any{"id": "sub-1", "sessionId": "sess", "status": "completed", "summary": "done"})
	if got := str(conv.Messages[0], "status"); got != "success" {
		t.Fatalf("clean finish reads %q", got)
	}
	stored := snapshot(conv).Messages[0]
	if str(stored, "model") != "worker" || str(stored, "providerName") != "alternate" || str(stored, "reasoningEffort") != "high" || !boolOf(stored, "independentModel") {
		t.Fatalf("saved card lost the run model: %+v", stored)
	}
}

func TestSubagentLatestActivityTracksStartsNotOutcomes(t *testing.T) {
	conv := &conversation{ID: "sess"}
	a := &desktop{tabs: []*conversation{conv}}
	emit := func(name string, fields map[string]any) {
		fields["id"], fields["sessionId"] = "worker", conv.ID
		a.applySubagentEvent(name, fields)
	}
	emit("sub:spawn", map[string]any{})
	row := conv.Messages[0]
	emit("sub:tool:start", map[string]any{"toolCallId": "old", "name": "read", "purpose": "核对配置"})
	first := str(row, "latestTool")
	if !strings.Contains(first, "核对配置") {
		t.Fatalf("the activity line lost the tool purpose: %q", first)
	}
	emit("sub:tool:start", map[string]any{"toolCallId": "new", "name": "command"})
	latest := str(row, "latestTool")
	if latest == "" || latest == first {
		t.Fatalf("the latest call without a purpose must still replace the previous activity: %q", latest)
	}
	emit("sub:tool:result", map[string]any{"toolCallId": "old", "name": "read"})
	emit("sub:tool:error", map[string]any{"toolCallId": "skipped", "name": "edit", "errorCode": "E_DUPLICATE_TOOL_CALL"})
	emit("sub:compact", map[string]any{})
	if !boolOf(row, "compacting") || str(row, "status") != "running" || str(row, "latestTool") != latest {
		t.Fatalf("compaction or an older outcome corrupted the active row: %#v", row)
	}
	emit("sub:compacted", map[string]any{"contextTokens": 120})
	if boolOf(row, "compacting") || num(row, "contextTokens") != 120 {
		t.Fatalf("compaction did not clear the live state and update context: %#v", row)
	}
}

func TestSubagentTerminalCardAndDeliveryAgree(t *testing.T) {
	tests := []struct {
		name, event, status, reason, err, wantCard, wantLabel string
		bucket                                                agentCount
		tone                                                  pillTone
	}{
		{"completed", "sub:done", "completed", "", "", "success", "Done", agentCountFinished, pillOK},
		{"step limit report", "sub:done", "completed", "step_limit", "", "partial", "Limit", agentCountLimit, pillWarn},
		{"step limit no report", "sub:done", "timed_out", "step_limit", "no report", "timed_out", "Timeout", agentCountTimeout, pillDanger},
		{"timeout error", "sub:error", "timed_out", "", "deadline", "timed_out", "Timeout", agentCountTimeout, pillDanger},
		{"failed", "sub:error", "failed", "", "error", "error", "Fail", agentCountFailed, pillDanger},
		{"cancelled", "sub:error", "cancelled", "", "cancelled", "cancelled", "Cancel", agentCountCancelled, pillNeutral},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tab := &conversation{ID: "session", RunID: "current", Busy: true}
			a := &desktop{tabs: []*conversation{tab}}
			apply := func(event string, fields map[string]any) {
				fields["sessionId"], fields["runId"] = tab.ID, tab.RunID
				a.applyEvent(event, fields)
			}
			apply("sub:spawn", map[string]any{"id": "a1", "role": "review"})
			apply(tt.event, map[string]any{"id": "a1", "role": "review", "status": tt.status, "stopReason": tt.reason, "error": tt.err})
			item := tab.uiState().agents.item("a1")
			if item == nil {
				t.Fatal("missing terminal card")
			}
			row := item.data.peek()
			status, label := agentStatus(row)
			if str(row, "status") != tt.wantCard || label != tt.wantLabel || agentCountBucket(row) != tt.bucket {
				t.Fatalf("terminal status=%q label=%q bucket=%v", str(row, "status"), label, agentCountBucket(row))
			}
			apply("run:attempt", map[string]any{"delegateUpdates": []map[string]any{
				{"id": "a1", "role": "review", "status": tt.status, "stopReason": tt.reason},
			}})
			notice := tab.Messages[len(tab.Messages)-1]
			noticeStatus, noticeLabel := delegateNoticeState(notice)
			if !pendingDelegateNotice(notice) || str(notice, "content") != "review · "+label || noticeStatus != status || noticeLabel != label || agentDotTone(noticeStatus) != tt.tone {
				t.Fatalf("notice disagrees with the card: %#v (label=%q)", notice, label)
			}
		})
	}
}
