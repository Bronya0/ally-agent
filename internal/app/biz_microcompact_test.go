// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"fmt"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"

	toolshared "ally-dev/internal/tools/shared"
)

// microcompactCall builds the pending microcompact call that names ids.
func microcompactCall(ids ...string) openai.ToolCall {
	trimJSON := `{"trims":[`
	for i, id := range ids {
		if i > 0 {
			trimJSON += ","
		}
		trimJSON += `{"id":"` + id + `","reason":"conclusion ` + id + `"}`
	}
	trimJSON += `]}`
	return openai.ToolCall{ID: "call_mc", Function: openai.FunctionCall{Name: microcompactName, Arguments: trimJSON}}
}

// appendMicrocompactTurn closes a history with the pending call and its result.
func appendMicrocompactTurn(messages []openai.ChatCompletionMessage, call openai.ToolCall) []openai.ChatCompletionMessage {
	return append(messages,
		openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{call}},
		openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool, ToolCallID: call.ID, Content: "microcompact: queued 1 result(s)"},
	)
}

// microcompactHistory builds a history of `results` single-call turns — every
// turn is fully clearable — followed by one pending microcompact call.
func microcompactHistory(results int, ids ...string) ([]openai.ChatCompletionMessage, []openai.ToolCall) {
	messages := make([]openai.ChatCompletionMessage, 0, results+2)
	for i := 0; i < results; i++ {
		id := fmt.Sprintf("call_%d", i)
		messages = append(messages,
			openai.ChatCompletionMessage{
				Role:             openai.ChatMessageRoleAssistant,
				ReasoningContent: "thinking about " + id,
				ToolCalls:        []openai.ToolCall{{ID: id, Function: openai.FunctionCall{Name: "read", Arguments: `{"path":"a.go"}`}}},
			},
			openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool, ToolCallID: id, Content: strings.Repeat("file body line ", 40)},
		)
	}
	call := microcompactCall(ids...)
	return appendMicrocompactTurn(messages, call), []openai.ToolCall{call}
}

// microcompactPairHistory builds `turns` turns of two calls each, so clearing
// one result leaves the turn with a live call that cannot be collapsed.
func microcompactPairHistory(turns int, ids ...string) ([]openai.ChatCompletionMessage, []openai.ToolCall) {
	messages := make([]openai.ChatCompletionMessage, 0, turns*3+2)
	for i := 0; i < turns; i++ {
		a, b := fmt.Sprintf("call_a%d", i), fmt.Sprintf("call_b%d", i)
		messages = append(messages,
			openai.ChatCompletionMessage{
				Role:             openai.ChatMessageRoleAssistant,
				ReasoningContent: "thinking about turn " + a,
				ToolCalls: []openai.ToolCall{
					{ID: a, Function: openai.FunctionCall{Name: "read", Arguments: `{"path":"a.go"}`}},
					{ID: b, Function: openai.FunctionCall{Name: "command", Arguments: `{"cmd":"go test"}`}},
				},
			},
			openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool, ToolCallID: a, Content: strings.Repeat("file body line ", 40)},
			openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool, ToolCallID: b, Content: strings.Repeat("ok ", 40)},
		)
	}
	call := microcompactCall(ids...)
	return appendMicrocompactTurn(messages, call), []openai.ToolCall{call}
}

func lastToolContent(messages []openai.ChatCompletionMessage) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == openai.ChatMessageRoleTool && messages[i].ToolCallID == "call_mc" {
			return messages[i].Content
		}
	}
	return ""
}

// collapsedTurns returns the assistant messages left behind by collapsed turns.
func collapsedTurns(messages []openai.ChatCompletionMessage) []openai.ChatCompletionMessage {
	var out []openai.ChatCompletionMessage
	for _, m := range messages {
		if isCollapsedTurn(m) {
			out = append(out, m)
		}
	}
	return out
}

func hasToolResult(messages []openai.ChatCompletionMessage, id string) bool {
	for _, m := range messages {
		if m.Role == openai.ChatMessageRoleTool && m.ToolCallID == id {
			return true
		}
	}
	return false
}

// assertOnlyReceiptChanged requires that nothing but the microcompact call's own
// result was rewritten. The count check comes first because the apply pass only
// ever drops messages: with the count intact, comparing by position really does
// compare the same message twice, and a shifted pair cannot pass.
func assertOnlyReceiptChanged(t *testing.T, before, after []openai.ChatCompletionMessage) {
	t.Helper()
	if len(after) != len(before) {
		t.Fatalf("the message count changed: %d -> %d", len(before), len(after))
	}
	for i := range after {
		if after[i].Role == openai.ChatMessageRoleTool && after[i].ToolCallID == "call_mc" {
			continue
		}
		if after[i].Content != before[i].Content {
			t.Fatalf("message %d changed: %q -> %q", i, before[i].Content, after[i].Content)
		}
	}
}

// assertToolPairing enforces the invariant every provider validates: a tool
// result answers a call declared by an assistant message, and no call is left
// unanswered.
func assertToolPairing(t *testing.T, messages []openai.ChatCompletionMessage) {
	t.Helper()
	pending := map[string]bool{}
	for _, m := range messages {
		switch m.Role {
		case openai.ChatMessageRoleAssistant:
			for _, call := range m.ToolCalls {
				pending[call.ID] = true
			}
		case openai.ChatMessageRoleTool:
			if !pending[m.ToolCallID] {
				t.Fatalf("tool result %s answers no declared call", m.ToolCallID)
			}
			delete(pending, m.ToolCallID)
		}
	}
	if len(pending) > 0 {
		t.Fatalf("calls left unanswered: %v", pending)
	}
}

func TestMicrocompactRefusedBelowQuota(t *testing.T) {
	messages, calls := microcompactHistory(8, "call_0")
	before := len(messages)
	got, _ := (&App{}).applyMicrocompact(messages, calls)
	if len(got) != before {
		t.Fatalf("message count changed: %d -> %d", before, len(got))
	}
	for _, m := range got {
		if strings.HasPrefix(m.Content, microcompactMarkerPrefix) || isCollapsedTurn(m) {
			t.Fatalf("history was cleared below quota: %q", m.Content)
		}
	}
	if receipt := lastToolContent(got); !strings.Contains(receipt, "cleared=0") || !strings.Contains(receipt, "more needed") {
		t.Fatalf("receipt should explain the refusal, got %q", receipt)
	}
}

func TestMicrocompactCollapsesAFullyClearedTurn(t *testing.T) {
	messages, calls := microcompactHistory(20, "call_0")
	got, applied := (&App{}).applyMicrocompact(messages, calls)
	if applied.collapse != 1 {
		t.Fatalf("expected one collapsed turn, got %d", applied.collapse)
	}
	if len(applied.dropped) != 1 || applied.dropped[0] != "call_0" {
		t.Fatalf("collapsed turn ids not reported for ledger cleanup: %+v", applied.dropped)
	}
	if len(applied.trimmed) != 1 || applied.trimmed[0].ID != "call_0" {
		t.Fatalf("applied trims not reported: %+v", applied.trimmed)
	}
	if hasToolResult(got, "call_0") {
		t.Fatal("the collapsed turn's result is still in the history")
	}
	turns := collapsedTurns(got)
	if len(turns) != 1 {
		t.Fatalf("expected exactly one collapsed turn, got %d", len(turns))
	}
	if turns[0].ReasoningContent != "" {
		t.Fatalf("the collapsed turn kept its reasoning: %q", turns[0].ReasoningContent)
	}
	if !strings.Contains(turns[0].Content, "conclusion call_0") || !strings.Contains(turns[0].Content, "read") {
		t.Fatalf("the collapsed turn lost its conclusion: %q", turns[0].Content)
	}
	assertToolPairing(t, got)
	if receipt := lastToolContent(got); !strings.Contains(receipt, "cleared=1") || !strings.Contains(receipt, "turns=1") || !strings.Contains(receipt, "freed=") {
		t.Fatalf("unexpected receipt: %q", receipt)
	}
}

func TestMicrocompactKeepsATurnWithALiveCall(t *testing.T) {
	messages, calls := microcompactPairHistory(10, "call_a0")
	got, applied := (&App{}).applyMicrocompact(messages, calls)
	if applied.collapse != 0 || len(applied.dropped) != 0 {
		t.Fatalf("a turn with a live call must not collapse: %+v", applied)
	}
	if len(got) != len(messages) {
		t.Fatalf("no message may be dropped: %d -> %d", len(messages), len(got))
	}
	if len(got[0].ToolCalls) != 2 || got[0].ReasoningContent == "" {
		t.Fatalf("the turn lost its calls or reasoning: %+v", got[0])
	}
	if got[1].Content != microcompactMarkerPrefix+"conclusion call_a0"+microcompactMarkerSuffix {
		t.Fatalf("the cleared result was not replaced by its conclusion: %q", got[1].Content)
	}
	if !isTrimmedResult(got[1]) {
		t.Fatalf("cleared result is not recognisable as trimmed: %q", got[1].Content)
	}
	assertToolPairing(t, got)

	// Re-sending a cleared id is a no-op, not an error.
	second, _ := (&App{}).applyMicrocompact(got, calls)
	if receipt := lastToolContent(second); !strings.Contains(receipt, "already=1") {
		t.Fatalf("re-clearing should report a no-op, got %q", receipt)
	}
}

func TestMicrocompactCollapsesATurnOnceEveryCallIsCleared(t *testing.T) {
	messages, calls := microcompactPairHistory(10, "call_a0", "call_b0")
	got, applied := (&App{}).applyMicrocompact(messages, calls)
	if applied.collapse != 1 {
		t.Fatalf("expected one collapsed turn, got %d", applied.collapse)
	}
	turns := collapsedTurns(got)
	if len(turns) != 1 {
		t.Fatalf("expected exactly one collapsed turn, got %d", len(turns))
	}
	if !strings.Contains(turns[0].Content, "conclusion call_a0") || !strings.Contains(turns[0].Content, "conclusion call_b0") {
		t.Fatalf("the collapsed turn lost a conclusion: %q", turns[0].Content)
	}
	if hasToolResult(got, "call_a0") || hasToolResult(got, "call_b0") {
		t.Fatal("a collapsed turn's results are still in the history")
	}
	// Turns nobody asked about keep their results and their reasoning.
	if !hasToolResult(got, "call_a1") || got[1].ReasoningContent == "" {
		t.Fatalf("an untouched turn was rewritten: %+v", got[1])
	}
	assertToolPairing(t, got)
}

func TestMicrocompactCollapsedTurnRestartsTheQuota(t *testing.T) {
	messages, calls := microcompactHistory(20, "call_19")
	if microcompactCountSinceLastTrim(messages) < microcompactQuota {
		t.Fatal("fixture should start above the quota")
	}
	got, applied := (&App{}).applyMicrocompact(messages, calls)
	if applied.collapse != 1 {
		t.Fatalf("expected one collapsed turn, got %d", applied.collapse)
	}
	// Only the microcompact receipt itself sits behind the new clear point.
	if n := microcompactCountSinceLastTrim(got); n != 1 {
		t.Fatalf("quota did not restart behind the collapsed turn: %d results counted", n)
	}
}

func TestMicrocompactUnknownIDLeavesHistoryUntouched(t *testing.T) {
	messages, calls := microcompactHistory(20, "call_nope")
	before := append([]openai.ChatCompletionMessage(nil), messages...)
	got, _ := (&App{}).applyMicrocompact(messages, calls)
	assertOnlyReceiptChanged(t, before, got)
	if receipt := lastToolContent(got); !strings.Contains(receipt, "no result matches") {
		t.Fatalf("unexpected receipt: %q", receipt)
	}
}

func TestMicrocompactUsesTheIDShownOnTheResult(t *testing.T) {
	// The model names a result by the id on its first line; the provider-level
	// id never reaches its context any other way.
	body := "// read | path=\"a.go\"\n\nfile body line"
	content := toolResultContentForModel(body, "r7")
	first, rest, _ := strings.Cut(content, "\n")
	if first != "// read | path=\"a.go\" | id=r7" {
		t.Fatalf("id was not merged into the first line: %q", first)
	}
	if strings.Contains(rest, "id=") {
		t.Fatalf("the id was repeated below the first line: %q", content)
	}
	// Merging must not add a line: the result reads the same with or without it.
	if got, want := strings.Count(content, "\n"), strings.Count(body, "\n"); got != want {
		t.Fatalf("merging the id changed the line count: %d -> %d", want, got)
	}
	if loose := toolResultContentForModel("loose body", "r9"); loose != "// id=r9\n\nloose body" {
		t.Fatalf("a header-less result got no header: %q", loose)
	}

	messages, calls := microcompactHistory(20, "r7")
	messages[15].Content = content
	got, applied := (&App{}).applyMicrocompact(messages, calls)
	if len(applied.trimmed) != 1 || applied.trimmed[0].ID != "call_7" {
		t.Fatalf("applied trims not reported: %+v", applied.trimmed)
	}
	if hasToolResult(got, "call_7") {
		t.Fatal("the addressed result survived the clear")
	}
	turns := collapsedTurns(got)
	if len(turns) != 1 || !strings.Contains(turns[0].Content, "conclusion r7") {
		t.Fatalf("the conclusion did not land on the turn that declared call_7: %+v", turns)
	}
}

func microcompactNoticeTools() []openai.Tool {
	return []openai.Tool{{Function: &openai.FunctionDefinition{Name: microcompactName}}}
}

// microcompactSizedHistory builds `results` single-call turns whose result size
// grows with the index, so the largest candidate is predictable. Every result
// carries the short id the hint names it by.
func microcompactSizedHistory(results int) []openai.ChatCompletionMessage {
	messages := make([]openai.ChatCompletionMessage, 0, results*2)
	for i := 0; i < results; i++ {
		id := fmt.Sprintf("call_%d", i)
		messages = append(messages,
			openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{{ID: id, Function: openai.FunctionCall{Name: "read", Arguments: "{}"}}}},
			openai.ChatCompletionMessage{
				Role:       openai.ChatMessageRoleTool,
				ToolCallID: id,
				Content:    toolResultContentForModel(strings.Repeat("x", 20*(i+1)), microcompactMintID("read", i+1)),
			},
		)
	}
	return messages
}

func TestMicrocompactNoticeNamesTheLargestClearableResults(t *testing.T) {
	messages := microcompactSizedHistory(22)
	messages[1].Content = microcompactMarkerPrefix + "already known" + microcompactMarkerSuffix
	notice := microcompactNotice(messages, microcompactNoticeTools())
	if notice == "" {
		t.Fatal("a clear is allowed above the quota, so the hint must appear")
	}
	if strings.Contains(notice, "- r1 ") {
		t.Fatalf("an already cleared result was offered again: %q", notice)
	}
	// The twenty biggest clearable results, biggest first.
	biggest, smallest := strings.Index(notice, "- rm "), strings.Index(notice, "- r3 ")
	if biggest < 0 || smallest < 0 || biggest > smallest {
		t.Fatalf("candidates are not ordered biggest first: %q", notice)
	}
	if strings.Contains(notice, "- r2 ") {
		t.Fatalf("more candidates than the limit were listed: %q", notice)
	}
	if !strings.Contains(notice, "read") {
		t.Fatalf("the hint lost the tool name: %q", notice)
	}
}

// The ranking has to weigh what clearing frees, not what the result body
// weighs: collapsing a turn also drops its reasoning, so a tiny result behind a
// huge thinking block outranks a large result behind none. Ranking by body
// alone would keep the most profitable clear out of the hint forever.
func TestMicrocompactNoticeRanksByWhatClearingFrees(t *testing.T) {
	thinking := strings.Repeat("weighing the options ", 400)
	body := strings.Repeat("x", 4000)
	messages := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleAssistant, ReasoningContent: thinking, ToolCalls: []openai.ToolCall{
			{ID: "call_small", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}},
		}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_small", Content: toolResultContentForModel("tiny", microcompactMintID("read", 1))},
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{
			{ID: "call_big", Function: openai.FunctionCall{Name: "command", Arguments: "{}"}},
		}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_big", Content: toolResultContentForModel(body, microcompactMintID("command", 2))},
	}
	got := microcompactCandidates(messages, microcompactNoticeLimit)
	if len(got) != 2 {
		t.Fatalf("expected both results as candidates, got %+v", got)
	}
	if got[0].id != "r1" {
		t.Fatalf("the result behind the thinking block must rank first, got %+v", got)
	}
	if got[0].tokens <= got[1].tokens {
		t.Fatalf("the reasoning must be counted into the candidate: %+v", got)
	}
}

// A turn that cannot collapse frees nothing but its result body, so its
// reasoning must not inflate the ranking.
func TestMicrocompactNoticeSkipsOverheadATurnCannotFree(t *testing.T) {
	thinking := strings.Repeat("weighing the options ", 400)
	body := strings.Repeat("x", 4000)
	messages := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleAssistant, ReasoningContent: thinking, ToolCalls: []openai.ToolCall{
			{ID: "call_multimodal", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}},
		}, MultiContent: []openai.ChatMessagePart{{Type: openai.ChatMessagePartTypeText, Text: "look"}}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_multimodal", Content: toolResultContentForModel("tiny", microcompactMintID("read", 1))},
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{
			{ID: "call_big", Function: openai.FunctionCall{Name: "command", Arguments: "{}"}},
		}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_big", Content: toolResultContentForModel(body, microcompactMintID("command", 2))},
	}
	got := microcompactCandidates(messages, microcompactNoticeLimit)
	if len(got) != 2 || got[0].id != "c2" {
		t.Fatalf("a turn that keeps its parts frees no reasoning, got %+v", got)
	}
}

// One id the model got wrong must not cost the call the ids it got right: the
// short ids are short enough to guess, and a single miss would otherwise throw
// away the whole batch.
func TestMicrocompactClearsTheIDsItGotRight(t *testing.T) {
	messages, calls := microcompactHistory(20, "call_0", "call_nope", "call_1")
	got, applied := (&App{}).applyMicrocompact(messages, calls)
	if len(applied.trimmed) != 2 {
		t.Fatalf("the two matching ids must still be cleared: %+v", applied.trimmed)
	}
	if !hasToolResult(got, "call_2") {
		t.Fatal("a result nobody named must survive")
	}
	if receipt := lastToolContent(got); !strings.Contains(receipt, "cleared=2") || !strings.Contains(receipt, "unknown=1") {
		t.Fatalf("the receipt must report what was skipped: %q", receipt)
	}
	assertToolPairing(t, got)
}

// A batch where nothing matches still leaves the history byte-identical.
// The executor repairs a stringified trims array and queues the call, so the
// apply pass has to read it with the same decoder — otherwise the receipt says
// "nothing to clear" right behind a queued result.
func TestMicrocompactAppliesAStringifiedTrimList(t *testing.T) {
	messages, calls := microcompactHistory(20)
	calls[0].Function.Arguments = `{"trims":"[{\"id\":\"call_0\",\"reason\":\"not needed\"}]"}`
	messages[len(messages)-2].ToolCalls = []openai.ToolCall{calls[0]}
	got, applied := (&App{}).applyMicrocompact(messages, calls)
	if len(applied.trimmed) != 1 || applied.trimmed[0].ID != "call_0" {
		t.Fatalf("a repaired trim list must still clear: %+v", applied)
	}
	if receipt := lastToolContent(got); !strings.Contains(receipt, "cleared=1") {
		t.Fatalf("unexpected receipt: %q", receipt)
	}
	assertToolPairing(t, got)
}

func TestMicrocompactAllUnknownIDsLeaveHistoryUntouched(t *testing.T) {
	messages, calls := microcompactHistory(20, "call_nope", "call_nada")
	before := append([]openai.ChatCompletionMessage(nil), messages...)
	got, _ := (&App{}).applyMicrocompact(messages, calls)
	assertOnlyReceiptChanged(t, before, got)
}

// The receipt states how many ids missed, so it has to count every one even
// though the note only lists three examples.
func TestMicrocompactReceiptCountsEveryUnknownID(t *testing.T) {
	messages, calls := microcompactHistory(20, "call_0", "call_x1", "call_x2", "call_x3", "call_x4", "call_x5")
	got, applied := (&App{}).applyMicrocompact(messages, calls)
	if len(applied.trimmed) != 1 {
		t.Fatalf("only the matching id may be cleared: %+v", applied.trimmed)
	}
	receipt := lastToolContent(got)
	if !strings.Contains(receipt, "unknown=5") {
		t.Fatalf("the receipt must count every unmatched id: %q", receipt)
	}
	if !strings.Contains(receipt, "and 2 more") {
		t.Fatalf("the note must say how many ids it did not list: %q", receipt)
	}
}

// A single unusable entry is dropped, not a reason to refuse the call.
func TestMicrocompactDropsUnusableEntriesInsteadOfRefusing(t *testing.T) {
	trims := []microcompactTrim{
		{ID: "call_0", Reason: "kept"},
		{ID: "  ", Reason: "empty id"},
		{ID: "call_1", Reason: "   "},
		{ID: "call_2", Reason: strings.Repeat("x", microcompactMaxReason+1)},
		{ID: "call_0", Reason: "duplicate"},
	}
	valid, rejected := microcompactValidTrims(trims)
	if len(valid) != 1 || valid[0].ID != "call_0" {
		t.Fatalf("only the usable entry must survive: %+v", valid)
	}
	if len(rejected) != 4 {
		t.Fatalf("every dropped entry must be reported: %+v", rejected)
	}
}

func TestMicrocompactShortIDsAreUniqueAndReadable(t *testing.T) {
	if got := microcompactMintID("read", 1); got != "r1" {
		t.Fatalf("short id = %q, want r1", got)
	}
	if got := microcompactMintID("command", 10); got != "ca" {
		t.Fatalf("short id = %q, want ca", got)
	}
	if got := microcompactMintID("mcp__github__issues", 3); got != "m3" {
		t.Fatalf("short id = %q, want m3", got)
	}
	if got := microcompactMintID("  ", 5); got != "x5" {
		t.Fatalf("a nameless call must still get an id, got %q", got)
	}

	messages := microcompactSizedHistory(22)
	if next := microcompactNextOrdinal(messages); next != 23 {
		t.Fatalf("the next ordinal must continue past every id in the history, got %d", next)
	}
	// A provider id is far too long to be a base-36 ordinal, so an old history
	// never pushes the counter into a long one.
	legacy := "// read | path=\"a.go\" | tool_call_id=toolu_01ABCdefGHIjklMNOpqrSTUvWx"
	if id := microcompactLegacyID(legacy); id != "toolu_01ABCdefGHIjklMNOpqrSTUvWx" {
		t.Fatalf("legacy id not readable: %q", id)
	}
	if id := microcompactShortID(legacy); id != "" {
		t.Fatalf("a legacy header must not read as a short id: %q", id)
	}
	if _, ok := microcompactIDOrdinal("toolu_01ABCdefGHIjklMNOpqrSTUvWx"); ok {
		t.Fatal("a provider id must not be read as an ordinal")
	}
	// A body that merely mentions an id is a log line, not an address.
	if id := microcompactShortID("// read | path=\"a.go\"\n\nlog line id=r1 here"); id != "" {
		t.Fatalf("a body must not be read as an address: %q", id)
	}
	if id := microcompactShortID("plain body id=r1"); id != "" {
		t.Fatalf("a header-less body must not be read as an address: %q", id)
	}
	// A gateway is free to put punctuation in a provider id; refusing it would
	// silently make an upgraded session's result unaddressable.
	punctuated := "// read | path=\"a.go\" | tool_call_id=call:01.ab/cd"
	if id := microcompactLegacyID(punctuated); id != "call:01.ab/cd" {
		t.Fatalf("a punctuated provider id must stay addressable: %q", id)
	}
	if id := microcompactLegacyID("// read | path=\"a.go\" | tool_call_id=two words"); id != "" {
		t.Fatalf("a value with whitespace is prose, not an id: %q", id)
	}
}

func TestMicrocompactNoticeStaysSilentWhenItCannotHelp(t *testing.T) {
	if notice := microcompactNotice(microcompactSizedHistory(9), microcompactNoticeTools()); notice != "" {
		t.Fatalf("below the quota the hint must stay silent: %q", notice)
	}
	if notice := microcompactNotice(microcompactSizedHistory(22), nil); notice != "" {
		t.Fatalf("a run without the tool must not be told to call it: %q", notice)
	}
	// A restarted session replays its tool output as placeholders. They fill the
	// quota but carry no id, so the hint has nothing to name.
	restored := microcompactSizedHistory(20)
	for i := range restored {
		if restored[i].Role == openai.ChatMessageRoleTool {
			restored[i].Content = toolResultPlaceholder
		}
	}
	if notice := microcompactNotice(restored, microcompactNoticeTools()); notice != "" {
		t.Fatalf("a hint that can name nothing must stay silent: %q", notice)
	}
}

func TestMicrocompactNoticeRidesTheRunStatusRhythm(t *testing.T) {
	// A new question's first step stays silent; after that the hint fires every
	// microcompactNoticeInterval-th step only.
	due := map[int]bool{0: false, 1: false, 10: false, 20: false, 21: false, 39: false, 40: true, 41: false, 79: false, 80: true}
	for step, want := range due {
		if got := microcompactNoticeDue(step); got != want {
			t.Fatalf("step %d: due = %v, want %v", step, got, want)
		}
	}
}

func TestDropTurnsRemovesOnlyTheClearedTurns(t *testing.T) {
	stash := newReasoningStash()
	cfg := ConfigState{APIFormat: apiFormatAnthropicMessages, Model: "claude-sonnet-4-5", responsesPromptCacheKey: "sess"}
	key := reasoningReplayKey(cfg, cfg.Model)
	stash.appendTurn(key, reasoningTurn{callIDs: []string{"c1"}, anthropic: []anthropicThinkingBlock{{Thinking: "one", Signature: "s1"}}})
	stash.appendTurn(key, reasoningTurn{callIDs: []string{"c2"}, anthropic: []anthropicThinkingBlock{{Thinking: "two", Signature: "s2"}}})

	stash.dropTurns(reasoningReplayScope(cfg), []string{"c1"})

	payload := stash.get(key)
	if payload == nil || len(payload.turns) != 1 {
		t.Fatalf("expected one surviving turn, got %+v", payload)
	}
	if payload.turnForAny([]string{"c1"}) != nil {
		t.Fatal("the cleared turn's replay payload survived")
	}
	if payload.turnForAny([]string{"c2"}) == nil {
		t.Fatal("a live turn lost its replay payload")
	}
}

// The tool ships as micro_compact. The pre-rename spelling must stay out of the
// advertised list, yet a call sent under it still has to run and still has to be
// applied — a model that copies a name out of its own history would otherwise
// keep a "queued" result that never turns into a receipt.
func TestMicrocompactRenameKeepsTheLegacySpelling(t *testing.T) {
	if !toolshared.IsBuiltinTool(microcompactName) {
		t.Fatalf("%q is not registered as a builtin", microcompactName)
	}
	if toolshared.IsBuiltinTool(microcompactLegacyName) {
		t.Fatalf("%q must no longer be advertised in the tool list", microcompactLegacyName)
	}
	if !isMicrocompactTool(microcompactLegacyName) || !isMicrocompactTool("Micro_Compact") {
		t.Fatal("both spellings must be recognised")
	}

	messages, _ := microcompactHistory(20)
	legacy := openai.ToolCall{ID: "call_legacy", Function: openai.FunctionCall{
		Name:      microcompactLegacyName,
		Arguments: `{"trims":[{"id":"call_0","reason":"legacy conclusion"}]}`,
	}}
	messages = append(messages,
		openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{legacy}},
		openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool, ToolCallID: "call_legacy", Content: "queued"},
	)

	got, applied := (&App{}).applyMicrocompact(messages, []openai.ToolCall{legacy})
	if len(applied.trimmed) != 1 || applied.trimmed[0].ID != "call_0" {
		t.Fatalf("the legacy call was not applied: %+v", applied)
	}
	for _, m := range got {
		if m.Role == openai.ChatMessageRoleTool && m.ToolCallID == "call_legacy" {
			if !strings.Contains(m.Content, "cleared=1") {
				t.Fatalf("the legacy result kept a placeholder: %q", m.Content)
			}
			return
		}
	}
	t.Fatal("the legacy result vanished")
}
