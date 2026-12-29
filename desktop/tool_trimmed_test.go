// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"strings"
	"testing"
)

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

func TestToolTrimmedRegroupsCachedRows(t *testing.T) {
	conv := &conversation{ID: "trim", Messages: []map[string]any{
		{"role": "tool_call", "toolCallId": "read", "name": "read"},
		{"role": "tool_call", "toolCallId": "cmd", "name": "command"},
		{"role": "assistant", "content": " \n"},
		{"role": "tool_call", "toolCallId": "ssh1", "name": "remote_run_command", "args": `{"alias":"one"}`},
		{"role": "tool_call", "toolCallId": "ssh2", "name": "remote_run_command", "args": `{"alias":"one"}`},
		{"role": "assistant", "content": "needle"},
	}}
	a := &desktop{tabs: []*conversation{conv}}
	trim := func(ids ...string) {
		var items []any
		for _, id := range ids {
			items = append(items, map[string]any{"toolCallId": id, "reason": "needle"})
		}
		a.applyEvent("tool:trimmed", map[string]any{"sessionId": conv.ID, "trims": items})
	}
	if got := conv.blockStarts(); !slices.Equal(got, []int{0, 3, 5, 6}) {
		t.Fatalf("initial groups: %v", got)
	}
	before := conv.rowOfMessage(5)
	trim("ssh1", "cmd")
	rows := conv.cachedTranscriptRows()
	if got := conv.blockStarts(); !slices.Equal(got, []int{0, 1, 4, 5, 6}) || rows.kindAt(1) != rowPlain || rows.trimmedCounts[1] != 2 || rows.toolOwner(3) != 1 {
		t.Fatalf("cleared run: starts=%v, counts=%v, owner=%d", got, rows.trimmedCounts, rows.toolOwner(3))
	}
	if got := rows.groupMembers(0); !slices.Equal(got, []int{0}) || rows.sshCommands[4].count != 1 {
		t.Fatalf("remaining groups: local=%v, ssh=%v", got, rows.sshCommands)
	}
	trim("ssh2")
	if got := conv.cachedTranscriptRows().trimmedCounts[1]; got != 3 {
		t.Fatalf("next event did not extend the run: %d", got)
	}
	trim("read")
	matches := chatSearchCompute(conv, &chatSearch{Query: "needle"})
	if len(matches) != 1 || matches[0].Message != 5 || conv.rowOfMessage(5) != before-1 || conv.rowOfMessage(4) != conv.rowOfMessage(0) {
		t.Fatalf("search hit or row mapping changed: hits=%v rows=%v", matches, conv.chatRows())
	}
	for _, i := range []int{0, 1, 3, 4} {
		if str(conv.Messages[i], "trimmedReason") != "needle" || conv.toolCallIndex(str(conv.Messages[i], "toolCallId")) != i {
			t.Fatalf("lost original tool at %d", i)
		}
	}
}

func TestToolTrimmedRunBoundaries(t *testing.T) {
	reason := strings.Repeat("a", 120)
	for _, between := range []map[string]any{
		{"role": "user", "content": "question"},
		{"role": "assistant", "content": "answer"},
		{"role": "assistant", "attachments": []map[string]any{{"name": "image"}}},
		{"role": "notice", "content": "notice"},
		{"role": "tool_call", "name": "read", "status": "running"},
		{"role": "tool_call", "name": "read", "trimmedReason": reason + "different"},
	} {
		conv := &conversation{Messages: []map[string]any{
			{"role": "tool_call", "name": "read", "trimmedReason": reason}, between,
			{"role": "tool_call", "name": "read", "trimmedReason": reason},
		}}
		if got := conv.blockStarts(); !slices.Equal(got, []int{0, 1, 2, 3}) {
			t.Fatalf("merged across %v: %v", between, got)
		}
	}
}
