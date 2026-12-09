// SPDX-License-Identifier: GPL-3.0-only
package desktop

import "testing"

func TestToolOutcomeSurvivesDisplayProjection(t *testing.T) {
	for _, name := range []string{"read", "ToolSearch", "ToolExec", "command"} {
		m := map[string]any{"role": "tool_call", "name": name, "status": "success", "result": map[string]any{"ok": true, "outcome": "partial", "data": map[string]any{"outcome": "succeeded", "output": "body"}}}
		if !retainMCPDisplaySummary(m) {
			retainReadDisplaySummary(m)
			retainLocalCommandSummary(m)
		}
		if got := toolState(m); got != "error" {
			t.Fatalf("%s lost authoritative outcome: %s, %+v", name, got, m)
		}
		retainSnapshotToolSummary(m)
		if toolState(m) != "error" {
			t.Fatalf("%s lost outcome on disk", name)
		}
	}
}

func TestCommandExitStatusUsesStructuredOutcome(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "session"}
	a.applyToolEvent(conv, "tool:result", map[string]any{"toolCallId": "cmd", "name": "command", "result": map[string]any{"ok": true, "outcome": "failed", "data": map[string]any{"exitCode": 2}}})
	if got := str(conv.Messages[0], "status"); got != "error" {
		t.Fatalf("nonzero exit reported as %q", got)
	}
}
