// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"testing"
)

// The list builds a few rows either side of the viewport, so the handles and the
// derived text of a long conversation stay near the size of the screen, and a
// retired binding serves the next row instead of being registered again.
func TestToolEventsRefreshCachedRowOwnership(t *testing.T) {
	for _, tc := range []struct {
		name, toolName string
		child          map[string]any
		result         any
	}{
		{"agent result", "subagent", map[string]any{"role": "subagent", "subId": "child"}, map[string]any{"agentId": "child"}},
		{"JSON agent result", "subagent", map[string]any{"role": "subagent", "subId": "child"}, `{"agentId":"child"}`},
		{"late tool name", "", map[string]any{"role": "subagent", "parentToolCallId": "parent"}, map[string]any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conv := &conversation{Messages: []map[string]any{
				{"role": "tool_call", "name": tc.toolName, "toolCallId": "parent"}, tc.child,
			}}
			before := conv.cachedTranscriptRows()
			_ = conv.blockStarts()
			a := &desktop{}
			payload := map[string]any{"name": "subagent", "toolCallId": "parent", "result": tc.result}
			a.applyToolEvent(conv, "tool:result", payload)
			rows := conv.cachedTranscriptRows()
			if rows == before || !slices.Equal(rows.childrenOf("parent"), []int{1}) {
				t.Fatalf("result did not refresh child ownership: %v", rows.childrenOf("parent"))
			}
			if got := conv.blockStarts(); !slices.Equal(got, []int{0, 2}) {
				t.Fatalf("history still counts child activity as a block: %v", got)
			}
			// Status and repeated results do not change ownership or require a scan.
			a.applyToolEvent(conv, "tool:result", payload)
			if conv.cachedTranscriptRows() != rows {
				t.Fatal("unchanged ownership discarded the cache")
			}
			if tc.toolName == "subagent" {
				a.applyToolEvent(conv, "tool:result", map[string]any{
					"name": "subagent", "toolCallId": "parent", "result": map[string]any{"agentId": "other"},
				})
				if got := conv.cachedTranscriptRows().childrenOf("parent"); len(got) != 0 {
					t.Fatalf("changed agent ID retained the old child: %v", got)
				}
				if got := conv.blockStarts(); !slices.Equal(got, []int{0, 2}) {
					t.Fatalf("detached child should remain outside the transcript: %v", got)
				}
			}
		})
	}
}

func TestHistoryAppendMatchesFullOwnershipRebuild(t *testing.T) {
	conv := &conversation{ID: "incremental"}
	check := func() {
		t.Helper()
		full := newTranscriptRows(conv)
		want := []int{}
		for i := range conv.Messages {
			if full.startsBlock(i) {
				want = append(want, i)
			}
		}
		want = append(want, len(conv.Messages))
		if got := conv.blockStarts(); !slices.Equal(got, want) {
			t.Fatalf("history %d: page boundaries %v, full rebuild %v", len(conv.Messages), got, want)
		}
		got := conv.cachedTranscriptRows()
		for i := range conv.Messages {
			if got.kindAt(i) != full.kindAt(i) {
				t.Fatalf("history %d: row %d changed owner", len(conv.Messages), i)
			}
		}
		for id, children := range full.children {
			if !slices.Equal(got.childrenOf(id), children) {
				t.Fatalf("parent %s lost child order", id)
			}
		}
	}
	check() // empty sentinel must not become a duplicate first row
	for _, m := range []map[string]any{
		{"role": "user", "content": "question"},
		{"role": "assistant", "content": ""},
		{"role": "tool_call", "name": "read", "toolCallId": "read-1"},
		{"role": "tool_call", "name": "command", "toolCallId": "command-1"},
		{"role": "subagent", "parentToolCallId": "parent", "subId": "agent"},
		{"role": "tool_call", "name": "subagent", "toolCallId": "parent", "result": map[string]any{"agentId": "agent"}},
		{"role": "subagent", "subId": "agent"},
		{"role": "tool_call", "name": "list", "toolCallId": "list-1"},
		{"role": "tool_call", "name": "read", "toolCallId": "read-2"},
		{"role": "assistant", "content": "done"},
	} {
		conv.Messages = append(conv.Messages, m)
		check()
	}
	// Multiple appends may reach the ownership cache before the page index.
	for i := 0; i < 3; i++ {
		conv.Messages = append(conv.Messages, map[string]any{"role": "tool_call", "name": "read"})
		_ = conv.cachedTranscriptRows()
	}
	check()
	a := &desktop{}
	a.applyToolEvent(conv, "tool:result", map[string]any{"name": "subagent", "toolCallId": "parent", "result": map[string]any{"agentId": "other"}})
	check()
	conv.Messages[1]["content"] = "first token"
	conv.markHistoryAt(1)
	check()
	conv.Messages = conv.Messages[:4]
	conv.resetTranscriptLookup()
	conv.markHistory()
	check()
	conv.Messages = append(conv.Messages, map[string]any{"role": "assistant", "content": "after deletion"})
	check()
	replaceTranscript(conv, "summary")
	check()
}

func TestAppendedSubagentParentOnlyRebuildsWhenItClaimsOldRows(t *testing.T) {
	conv := &conversation{Messages: []map[string]any{{"role": "user", "content": "hello"}}}
	before := conv.cachedTranscriptRows()
	conv.Messages = append(conv.Messages,
		map[string]any{"role": "tool_call", "name": "subagent", "toolCallId": "new"},
		map[string]any{"role": "subagent", "parentToolCallId": "new"})
	rows := conv.cachedTranscriptRows()
	if rows != before || !slices.Equal(rows.childrenOf("new"), []int{2}) {
		t.Fatal("new parent and child did not extend the existing index")
	}
	conv.Messages = append(conv.Messages, map[string]any{"role": "subagent", "subId": "late"})
	rows = conv.cachedTranscriptRows()
	conv.Messages = append(conv.Messages, map[string]any{"role": "tool_call", "name": "subagent", "toolCallId": "parent", "result": map[string]any{"agentId": "late"}})
	got := conv.cachedTranscriptRows()
	if got == rows || !slices.Equal(got.childrenOf("parent"), []int{3}) {
		t.Fatal("late parent did not claim its existing child")
	}
}

func TestRoundFootersFollowSuggestions(t *testing.T) {
	conv := &conversation{Messages: []map[string]any{
		{"role": "user", "content": "question"},
		{"role": "assistant", "content": "answer"},
		{"role": "tool_call", "name": "read"},
		{"role": "tool_call", "name": "command"},
		{"role": "tool_call", "name": "suggest"},
		{"role": "user", "content": "next question"},
		{"role": "assistant", "content": "next answer"},
	}}
	st := conv.uiState()
	st.Round[1], st.Round[6] = &roundStat{Done: true}, &roundStat{Done: true}
	rows := conv.chatRows()
	if len(st.RoundAt) != 2 || st.RoundAt[4] != 1 || st.RoundAt[6] != 6 {
		t.Fatalf("a round's footer did not land on its suggestion: %v", st.RoundAt)
	}
	for _, target := range []int{4, 6} {
		if at := conv.rowOfMessage(target); at < 0 || rows[at].message != target {
			t.Fatalf("no row draws the footer at %d", target)
		}
	}
	conv.Messages = append(conv.Messages, map[string]any{"role": "tool_call", "name": "suggest"})
	conv.chatRows()
	if len(st.RoundAt) != 2 || st.RoundAt[7] != 6 {
		t.Fatal("an appended suggestion did not move its round's footer")
	}
	conv.Messages = conv.Messages[:4]
	resetTranscriptAfterDelete(conv, 4)
	conv.chatRows()
	if len(st.RoundAt) != 1 || st.RoundAt[2] != 1 {
		t.Fatal("deleting suggestions retained a retired footer placement")
	}
}

func TestRoundFooterLandsUnderTheTurnsLastRow(t *testing.T) {
	// A cancelled or silent turn ends on tool records: the statistics belong
	// under the card that draws them, not under the intermediate answer.
	conv := &conversation{Messages: []map[string]any{
		{"role": "user", "content": "question"},
		{"role": "assistant", "content": "looking into it"},
		{"role": "tool_call", "name": "command", "toolCallId": "a", "result": map[string]any{"exitCode": 0}},
		{"role": "tool_call", "name": "read", "toolCallId": "b", "result": map[string]any{"content": "x"}},
	}}
	st := conv.uiState()
	st.Round[1] = &roundStat{Done: true}
	conv.chatRows()
	if len(st.RoundAt) != 1 || st.RoundAt[2] != 1 {
		t.Fatalf("the footer did not follow the turn's last row: %v", st.RoundAt)
	}
}

func TestEveryRoundFooterLandsOnARowThatDrawsIt(t *testing.T) {
	cases := map[string][]map[string]any{
		"answer": {
			{"role": "user", "content": "q"},
			{"role": "assistant", "content": "a"},
		},
		"cancelled on a folded command run": {
			{"role": "user", "content": "q"},
			{"role": "assistant", "content": "looking"},
			{"role": "tool_call", "name": "command", "toolCallId": "a", "result": map[string]any{"exitCode": 0}},
			{"role": "tool_call", "name": "read", "toolCallId": "b", "result": map[string]any{"content": "x"}},
		},
		"cancelled on an empty answer": {
			{"role": "user", "content": "q"},
			{"role": "assistant", "content": "looking"},
			{"role": "tool_call", "name": "read", "toolCallId": "b", "result": map[string]any{"content": "x"}},
			{"role": "assistant", "content": ""},
		},
		"suggestion": {
			{"role": "user", "content": "q"},
			{"role": "assistant", "content": "a"},
			{"role": "tool_call", "name": "suggest"},
		},
		"subagent card": {
			{"role": "user", "content": "q"},
			{"role": "assistant", "content": "delegating"},
			{"role": "tool_call", "name": "subagent", "toolCallId": "p"},
			{"role": "subagent", "subId": "s1", "parentToolCallId": "p"},
		},
	}
	for name, messages := range cases {
		t.Run(name, func(t *testing.T) {
			conv := &conversation{Messages: messages}
			st := conv.uiState()
			key := lastContentIndex(messages)
			if key < 0 {
				t.Fatal("case has no content message")
			}
			st.Round[key] = &roundStat{Done: true}
			rows := conv.chatRows()
			drawn := conv.cachedTranscriptRows()
			for target := range st.RoundAt {
				if drawn.kindAt(target) == rowSkipped {
					t.Fatalf("footer landed on message %d, which another row already draws", target)
				}
				at := conv.rowOfMessage(target)
				if at < 0 || at >= len(rows) || rows[at].message != target {
					t.Fatalf("no row draws the footer at message %d", target)
				}
			}
		})
	}
}

func TestHistoryRewritesInvalidateBeforeSameLengthRegrowth(t *testing.T) {
	for _, operation := range []string{"delete", "drop preview"} {
		t.Run(operation, func(t *testing.T) {
			conv := &conversation{Messages: []map[string]any{
				{"role": "user", "content": "question"},
				{"role": "tool_call", "name": "read"},
				{"role": "assistant", "content": "old", compactPreviewFlag: true},
			}}
			_ = conv.blockStarts()
			if operation == "delete" {
				conv.Messages = conv.Messages[:2]
				resetTranscriptAfterDelete(conv, 2)
			} else {
				dropCompactPreview(conv)
			}
			// No UI frame between removal and another append: the length key
			// returns to its old value, but this tool now folds into the read.
			conv.Messages = append(conv.Messages, map[string]any{"role": "tool_call", "name": "command"})
			if got := conv.blockStarts(); !slices.Equal(got, []int{0, 1, 3}) {
				t.Fatalf("retired answer still opens a block: %v", got)
			}
		})
	}
}

// rowKindAt is the single judgement that decides whether a message gets a row.
// A message that another row already draws, or that draws nothing, must not
// claim a slot: an empty slot still costs the transcript column its gap.
func TestRowOwnershipDecidesWhoDraws(t *testing.T) {
	conv := &conversation{Messages: []map[string]any{
		{"role": "tool_call", "name": "subagent", "toolCallId": "call-parent", "status": "success"},
		{"role": "subagent", "parentToolCallId": "call-parent"},
		{"role": "user", "content": "question"},
		{"role": "assistant", "content": ""},
		{"role": "assistant", "content": "", "welcome": true},
		{"role": "assistant", "content": "answer"},
		{"role": "tool_call", "name": "read", "toolCallId": "call-read-1"},
		{"role": "tool_call", "name": "read", "toolCallId": "call-read-2"},
		{"role": "tool_call", "name": "read", "toolCallId": "call-read-3", "fastCompacted": true},
		{"role": "assistant", "content": "done reading"},
		{"role": "tool_call", "name": "command", "toolCallId": "call-cmd-1"},
		{"role": "tool_call", "name": "command", "toolCallId": "call-cmd-2"},
		{"role": "notice", "content": "note"},
		{"role": "unknown"},
		{"role": "unknown", "content": "text"},
	}}
	rows := newTranscriptRows(conv)
	for _, tc := range []struct {
		index int
		want  rowKind
		why   string
	}{
		{0, rowPlain, "subagent calls have one operation line"},
		{1, rowSkipped, "the status panel owns the child"},
		{2, rowPlain, "a prompt draws itself"},
		{3, rowSkipped, "an empty assistant message draws nothing"},
		{4, rowPlain, "the welcome card draws itself"},
		{5, rowPlain, "an answer draws itself"},
		{6, rowReadGroup, "the first read heads the group"},
		{7, rowSkipped, "the second read folds into the group"},
		{8, rowSkipped, "a locally trimmed card keeps the run it belongs to"},
		{9, rowPlain, "an answer ends the read run"},
		{10, rowCommandGroup, "the first command heads the group"},
		{11, rowSkipped, "the second command folds into the group"},
		{12, rowPlain, "a notice draws itself"},
		{13, rowSkipped, "an unknown role without content draws nothing"},
		{14, rowPlain, "an unknown role with content still draws"},
	} {
		if got := rows.kindAt(tc.index); got != tc.want {
			t.Errorf("message %d: kind %v, want %v (%s)", tc.index, got, tc.want, tc.why)
		}
	}
}

func TestWhitespaceAssistantDoesNotSplitToolGroup(t *testing.T) {
	conv := &conversation{Messages: []map[string]any{
		{"role": "tool_call", "name": "read", "toolCallId": "read-1"},
		{"role": "assistant", "content": " "},
		{"role": "tool_call", "name": "command", "toolCallId": "command-1"},
	}}
	rows := newTranscriptRows(conv)
	if rows.kindAt(1) != rowSkipped || rows.kindAt(0) != rowReadGroup || rows.kindAt(2) != rowSkipped {
		t.Fatalf("whitespace assistant split the tool group: %v %v %v", rows.kindAt(0), rows.kindAt(1), rows.kindAt(2))
	}
	if got := conv.blockStarts(); !slices.Equal(got, []int{0, 3}) {
		t.Fatalf("whitespace assistant opened a history block: %v", got)
	}
}

func TestToolGroupsDoNotCrossSubagentOwnership(t *testing.T) {
	for _, child := range []map[string]any{
		{"role": "assistant", "content": " ", "parentToolCallId": "parent"},
		{"role": "tool_call", "name": "read", "toolCallId": "child", "parentToolCallId": "parent"},
	} {
		conv := &conversation{Messages: []map[string]any{
			{"role": "tool_call", "name": "subagent", "toolCallId": "parent"},
			{"role": "tool_call", "name": "read", "toolCallId": "before"},
			child,
			{"role": "assistant", "content": " "},
			{"role": "tool_call", "name": "command", "toolCallId": "after"},
		}}
		rows := conv.cachedTranscriptRows()
		if rows.kindAt(4) != rowCommandGroup || rows.toolOwner(4) != 4 {
			t.Fatalf("main tool lost its own row after child %v", child)
		}
		if got := rows.groupMembers(1); !slices.Equal(got, []int{1}) {
			t.Fatalf("main group claimed subagent records: %v", got)
		}
		if got := rows.childrenOf("parent"); !slices.Equal(got, []int{2}) {
			t.Fatalf("parent lost its child: %v", got)
		}
	}
}

func TestSubagentChildIsFoundByAgentIDToo(t *testing.T) {
	conv := &conversation{Messages: []map[string]any{
		{"role": "tool_call", "name": "subagent", "toolCallId": "call-x", "result": map[string]any{"agentId": "agent-7"}},
		{"role": "subagent", "subId": "agent-7"},
	}}
	if got := newTranscriptRows(conv).kindAt(1); got != rowSkipped {
		t.Fatalf("child matched by agent id: kind %v, want skipped", got)
	}
}

// Every row the transcript asks the list to build draws something: a row that
// draws nothing would cost the list its gap for an empty band.
func TestTranscriptRowsOnlyDraw(t *testing.T) {
	conv := &conversation{}
	var questions []int
	for block := 0; block < 4; block++ {
		questions = append(questions, len(conv.Messages))
		conv.Messages = append(conv.Messages,
			map[string]any{"role": "user", "content": "question"},
			map[string]any{"role": "assistant", "content": ""},
			map[string]any{"role": "tool_call", "name": "subagent", "toolCallId": "call-sub"},
			map[string]any{"role": "subagent", "parentToolCallId": "call-sub"},
		)
		for call := 0; call < 3; call++ {
			conv.Messages = append(conv.Messages, map[string]any{"role": "tool_call", "name": "read"})
		}
	}
	rows := newTranscriptRows(conv)
	for _, row := range conv.chatRows() {
		if row.message == welcomeRow {
			continue
		}
		if rows.kindAt(row.message) == rowSkipped {
			t.Fatalf("row %d draws nothing", row.message)
		}
		if len(questions) > 0 && row.message == questions[0] {
			questions = questions[1:]
		}
	}
	if len(questions) != 0 {
		t.Fatalf("missing or out-of-order questions: %v", questions)
	}
}
