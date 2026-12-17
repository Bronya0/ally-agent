// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"strings"
	"testing"
)

func TestSubagentTerminalSnapshotOnlyUpdatesItsOwnRun(t *testing.T) {
	conv := &conversation{ID: "session"}
	a := &desktop{tabs: []*conversation{conv}}
	for _, id := range []string{"A", "B"} {
		a.applySubagentEvent("sub:spawn", map[string]any{"sessionId": conv.ID, "id": id})
	}
	a.applySubagentEvent("sub:step", map[string]any{"sessionId": conv.ID, "id": "A", "step": 1})
	if num(conv.Messages[0], "steps") != 1 {
		t.Fatal("the running card lost its progress")
	}
	a.applySubagentEvent("sub:done", map[string]any{"sessionId": conv.ID, "id": "A", "steps": 2, "summary": "A"})
	if num(conv.Messages[0], "steps") != 2 {
		t.Fatal("the final report turn was not counted before the snapshot arrived")
	}
	// A's refresh captured B in flight, but reaches the UI after B's report.
	runs := []*backend.SubagentRun{
		{SessionID: conv.ID, ID: "A", Status: "completed", Steps: 2, Summary: "full A", BlackboardSent: 1},
		{SessionID: conv.ID, ID: "B", Status: "running"},
	}
	a.applySubagentEvent("sub:done", map[string]any{"sessionId": conv.ID, "id": "B", "steps": 3, "summary": "full B"})
	a.applySubagentSnapshot(conv, conv.ID, "A", runs)
	if row := conv.Messages[0]; str(row, "summary") != "full A" || num(row, "blackboardSent") != 1 {
		t.Fatalf("the requested report was not merged: %#v", row)
	}
	if row := conv.Messages[1]; str(row, "status") != "success" || str(row, "summary") != "full B" || num(row, "steps") != 3 {
		t.Fatalf("a late sibling snapshot overwrote a finished run: %#v", row)
	}
}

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
	tools, _ := row["toolCalls"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tool entry missing: %#v", row["toolCalls"])
	}
	entry, _ := tools[0].(map[string]any)
	if got := str(entry, "error"); got != "boom" {
		t.Fatalf("the tool entry lost its own error: %q", got)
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
	emit("sub:tool:start", map[string]any{"toolCallId": "new", "name": "grep"})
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
