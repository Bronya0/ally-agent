// SPDX-License-Identifier: GPL-3.0-only
package desktop

import "testing"

// A cleared result is named by the camelCase fields every tool event uses; the
// tab lookup keys on sessionId, so a PascalCase payload is dropped before the
// card is ever reached.
func TestToolTrimmedEventMarksTheCard(t *testing.T) {
	conv := &conversation{ID: "trim", Messages: []map[string]any{
		{"role": "tool_call", "toolCallId": "call_1", "name": "fetch", "status": "success", "body": "big body"},
	}}
	a := &desktop{tabs: []*conversation{conv}}
	a.applyEvent("tool:trimmed", map[string]any{"sessionId": conv.ID, "trims": []any{
		map[string]any{"toolCallId": "call_1", "reason": "the page had no prices"},
		map[string]any{"toolCallId": "call_missing", "reason": "ignored"},
	}})
	m := conv.Messages[0]
	if got := str(m, "trimmedReason"); got != "the page had no prices" {
		t.Fatalf("trim reason not recorded: %q", got)
	}
	if got := str(m, "body"); got != "" {
		t.Fatalf("trimmed result kept its body: %q", got)
	}
}
