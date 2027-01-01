// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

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
			openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool, ToolCallID: id, Content: toolResultContentForModel(strings.Repeat("file body line ", 40), microcompactMintID("read", i+1))},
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
			openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool, ToolCallID: a, Content: toolResultContentForModel(strings.Repeat("file body line ", 40), microcompactMintID("read", 2*i+1))},
			openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool, ToolCallID: b, Content: toolResultContentForModel(strings.Repeat("ok ", 40), microcompactMintID("command", 2*i+2))},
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

func isCollapsedTurn(m openai.ChatCompletionMessage) bool {
	return m.Role == openai.ChatMessageRoleAssistant && len(m.ToolCalls) == 0 && strings.Contains(m.Content, microcompactTurnMarker)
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

func TestToolResultWindowIndependentCheckpoints(t *testing.T) {
	archive := encodeFastCompactHistory([]fastCompactEntry{
		{Role: "tool_call", ToolCallID: "first", CleanupResult: true},
		{Role: "tool_call", ToolCallID: "second", CleanupResult: true},
		{Role: "tool_call", ToolCallID: "cleanup", CleanupReset: true},
		{Role: "tool_call", ToolCallID: "third", CleanupResult: true},
	})
	history := append([]openai.ChatCompletionMessage{archive}, microcompactSizedHistory(1)...)
	for window, want := range map[toolResultWindow]int{
		{After: "first"}:                       3,
		{After: "first", ResetOnCleanup: true}: 2,
		{After: "third", ResetOnCleanup: true}: 1,
	} {
		if n, newest := window.count(history); n != want || newest != "call_0" {
			t.Fatalf("window %+v: count=%d newest=%q", window, n, newest)
		}
	}
}

func TestMainRunMicrocompactBelowQuotaKeepsEvidence(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	a.stats = nil
	const session = "below-quota"
	if err := a.saveHistory(session, microcompactSizedHistory(1)); err != nil {
		t.Fatal(err)
	}
	h := newSubagentReportHarness(t, subagentToolCallReply(microcompactName, microcompactCall("r1").Function.Arguments), subagentTextReply("done"))
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	a.runChat(t.Context(), "early", ChatRequest{SessionID: session, Message: "continue"}, cfg)
	requests := h.recorded()
	if len(requests) != 2 || !requestHasMessage(requests[1], "tool", "id=r1") || !requestHasMessage(requests[1], "tool", fmt.Sprintf("remaining=%d |", microcompactNoticeThreshold-1)) {
		t.Fatal("next request must retain the evidence and tell the model how many results are missing")
	}
	assertToolPairing(t, requests[1].Messages)
}

func TestMicrocompactRequiresFullInterval(t *testing.T) {
	a := &App{}
	messages, calls := microcompactHistory(microcompactNoticeThreshold-1, "r1")
	before := cloneChatMessages(messages)
	got, applied := a.applyMicrocompact(messages, calls)
	assertOnlyReceiptChanged(t, before, got)
	if len(applied.trimmed) != 0 || len(applied.dropped) != 0 || !strings.HasPrefix(lastToolContent(got), microcompactReceiptPrefix+"0 |") || !strings.Contains(applied.receipt, "remaining=1 |") {
		t.Fatalf("early cleanup: %+v", applied)
	}
	// The denial is neither a new result nor a reset. A sibling arriving
	// after the next cleanup call in wire order can complete the interval.
	if n, _ := microcompactRecentResults(got, ""); n != microcompactNoticeThreshold-1 {
		t.Fatalf("denied cleanup changed quota to %d", n)
	}
	call := microcompactCall("r1")
	call.ID = "second"
	got = appendMicrocompactTurn(got, call)
	batch := &got[len(got)-2]
	batch.ToolCalls = append(batch.ToolCalls, openai.ToolCall{ID: "sibling", Function: openai.FunctionCall{Name: "read"}})
	got = append(got, openai.ChatCompletionMessage{Role: "tool", ToolCallID: "sibling", Content: toolResultContentForModel("keep", microcompactMintID("read", microcompactNoticeThreshold))})
	got, applied = a.applyMicrocompact(got, []openai.ToolCall{call})
	if applied.collapse != 1 || hasToolResult(got, "call_0") || !hasToolResult(got, "sibling") {
		t.Fatalf("cleanup at threshold: %+v", applied)
	}
	assertToolPairing(t, got)
}

func TestMicrocompactRetryAfterFailureClearsBatch(t *testing.T) {
	ids := make([]string, microcompactNoticeThreshold)
	for i := range ids {
		ids[i] = microcompactMintID("read", i+1)
	}
	messages, calls := microcompactHistory(microcompactNoticeThreshold, ids...)
	// A failed call must not prevent retrying the batch.
	messages = append(messages[:len(messages)-2], append([]openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{{ID: "failed"}}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "failed", Content: `{"error":"E_TRUNCATED_ARGS"}`},
	}, messages[len(messages)-2:]...)...)
	got, applied := (&App{}).applyMicrocompact(messages, calls)
	if len(applied.trimmed) != len(ids) || !strings.Contains(lastToolContent(got), fmt.Sprintf("cleared=%d |", len(ids))) {
		t.Fatalf("retry did not clear all results: trimmed=%d receipt=%q", len(applied.trimmed), lastToolContent(got))
	}
}

func TestMicrocompactCollapsesAFullyClearedTurn(t *testing.T) {
	messages, calls := microcompactHistory(microcompactNoticeThreshold, "r1")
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
	if !strings.Contains(turns[0].Content, "conclusion r1") || !strings.Contains(turns[0].Content, "read") {
		t.Fatalf("the collapsed turn lost its conclusion: %q", turns[0].Content)
	}
	assertToolPairing(t, got)
	if receipt := lastToolContent(got); !strings.Contains(receipt, "cleared=1") || !strings.Contains(receipt, "turns=1") || !strings.Contains(receipt, "freed=") {
		t.Fatalf("unexpected receipt: %q", receipt)
	}
}

func TestMicrocompactKeepsATurnWithALiveCall(t *testing.T) {
	messages, calls := microcompactPairHistory(microcompactNoticeThreshold/2, "r1")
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
	if got[1].Content != microcompactMarkerPrefix+"conclusion r1"+microcompactMarkerSuffix {
		t.Fatalf("the cleared result was not replaced by its conclusion: %q", got[1].Content)
	}
	if !isTrimmedResult(got[1]) {
		t.Fatalf("cleared result is not recognisable as trimmed: %q", got[1].Content)
	}
	assertToolPairing(t, got)
}

func TestMicrocompactCollapsesATurnOnceEveryCallIsCleared(t *testing.T) {
	messages, calls := microcompactPairHistory(microcompactNoticeThreshold/2, "r1", "c2")
	got, applied := (&App{}).applyMicrocompact(messages, calls)
	if applied.collapse != 1 {
		t.Fatalf("expected one collapsed turn, got %d", applied.collapse)
	}
	turns := collapsedTurns(got)
	if len(turns) != 1 {
		t.Fatalf("expected exactly one collapsed turn, got %d", len(turns))
	}
	if !strings.Contains(turns[0].Content, "conclusion r1") || !strings.Contains(turns[0].Content, "conclusion c2") {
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

func TestMicrocompactReminderRestartsAtSuccessfulBatch(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	messages, calls := microcompactHistory(microcompactNoticeThreshold, "r1")
	// This sibling result follows the receipt in wire order but preceded the clear.
	const siblingID = "call_sibling"
	messages[len(messages)-2].ToolCalls = append(messages[len(messages)-2].ToolCalls, openai.ToolCall{ID: siblingID, Function: openai.FunctionCall{Name: "read", Arguments: "{}"}})
	messages = append(messages, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool, ToolCallID: siblingID, Content: toolResultContentForModel("more output", microcompactMintID("read", microcompactNoticeThreshold+1))})
	got, applied := a.applyMicrocompact(messages, calls)
	if applied.collapse != 1 || !hasToolResult(got, siblingID) {
		t.Fatalf("first cleanup did not clear only the oldest result: %+v", applied)
	}
	if err := a.saveHistory("cleared", got); err != nil {
		t.Fatal(err)
	}
	reloaded, _ := a.readHistoryFromDisk("cleared")
	for label, history := range map[string][]openai.ChatCompletionMessage{"live": got, "saved": reloaded} {
		if n, newest := microcompactRecentResults(history, ""); n != 0 || newest != "" {
			t.Fatalf("%s: counted %d results after the successful cleanup batch, newest=%q", label, n, newest)
		}
	}
	second := microcompactCall("r2")
	second.ID = "call_mc_second"
	_, applied = a.applyMicrocompact(appendMicrocompactTurn(got, second), []openai.ToolCall{second})
	if len(applied.trimmed) != 0 || !strings.Contains(applied.receipt, fmt.Sprintf("remaining=%d |", microcompactNoticeThreshold)) {
		t.Fatalf("repeated cleanup did not respect reset: %s", applied.receipt)
	}
}

func TestMicrocompactIntervalAcrossFastCompactAndRestart(t *testing.T) {
	const session = "archived-quota"
	a := newIsolatedChatTestApp(t)
	prior := append([]openai.ChatCompletionMessage{{Role: "user", Content: "old task"}}, microcompactSizedHistory(microcompactNoticeThreshold-1)...)
	prior = append(prior, openai.ChatCompletionMessage{Role: "assistant", Content: "done"}, openai.ChatCompletionMessage{Role: "user", Content: "new task"})
	if err := a.saveHistory(session, prior); err != nil {
		t.Fatal(err)
	}
	if result, err := a.FastCompactSession(session); err != nil || result["changed"] != true {
		t.Fatalf("expected a fast rewrite: changed=%v err=%v", result["changed"], err)
	}
	if err := a.ReleaseSession(session); err != nil {
		t.Fatal(err)
	}
	restarted := newIsolatedChatTestApp(t)
	restarted.sessionsDir, restarted.historiesDir = a.sessionsDir, a.historiesDir
	for _, app := range []*App{a, restarted} {
		history := app.loadSessionHistoryCopy(session)
		if len(history) == 0 || !isFastCompactHistory(history[0]) {
			t.Fatal("missing archived history after reopen")
		}
		if n, _ := microcompactRecentResults(history, ""); n != microcompactNoticeThreshold-1 {
			t.Fatalf("restored quota = %d", n)
		}
		fresh := microcompactSizedHistory(microcompactNoticeThreshold)
		history = append(history, fresh[len(fresh)-2:]...)
		call := microcompactCall("r1", microcompactShortID(history[len(history)-1].Content))
		_, applied := app.applyMicrocompact(appendMicrocompactTurn(history, call), []openai.ToolCall{call})
		if len(applied.trimmed) != 1 || applied.trimmed[0].ID != fresh[len(fresh)-1].ToolCallID {
			t.Fatalf("only the fresh result should be clearable: %s", applied.receipt)
		}
	}
}

func TestMicrocompactCountsFailedAndCancelledReceipts(t *testing.T) {
	const session = "failed-tools"
	a := newIsolatedChatTestApp(t)
	a.stats = nil
	if err := a.saveHistory(session, microcompactSizedHistory(microcompactNoticeThreshold-2)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.events = nativeEventSink{send: func(event string, payload any) {
		if p, ok := payload.(map[string]any); ok && event == "tool:execute" && p["name"] == "wait" {
			cancel()
		}
	}}
	h := newSubagentReportHarness(t,
		sseChatToolCallChunk("bad", "calculate", `{"expression":"1/0"}`)+sseChatFinishChunk("tool_calls")+sseDone,
		sseChatToolCallChunk("stop", "wait", `{"seconds":1,"purpose":"cancel"}`)+sseChatFinishChunk("tool_calls")+sseDone,
	)
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	a.runChat(ctx, "run", ChatRequest{SessionID: session, Message: "continue"}, cfg)
	history := a.loadSessionHistoryCopy(session)
	for id, outcome := range map[string]string{"bad": "failed", "stop": "cancelled"} {
		if !slices.ContainsFunc(history, func(m openai.ChatCompletionMessage) bool {
			return m.Role == "tool" && m.ToolCallID == id && strings.Contains(m.Content, "outcome="+outcome)
		}) {
			t.Fatalf("missing %s receipt for %s", outcome, id)
		}
	}
	if n, newest := microcompactRecentResults(history, ""); n != microcompactNoticeThreshold || newest != "stop" {
		t.Fatalf("count=%d newest=%q", n, newest)
	}
}

func TestMicrocompactSavedPlaceholdersCountWithoutOfferingClears(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const session = "reopened"
	old := []openai.ChatCompletionMessage{{Role: "user", Content: "older task"}}
	old = append(old, microcompactSizedHistory(microcompactNoticeThreshold-1)...)
	old = append(old, openai.ChatCompletionMessage{Role: "assistant", Content: "answer"}, openai.ChatCompletionMessage{Role: "user", Content: "current task"})
	old = append(old, microcompactSizedHistory(microcompactNoticeThreshold)[2*(microcompactNoticeThreshold-1):]...)
	if err := a.saveHistory(session, old); err != nil {
		t.Fatal(err)
	}
	history, _ := a.readHistoryFromDisk(session)
	if n, _ := microcompactRecentResults(history, ""); n != microcompactNoticeThreshold {
		t.Fatalf("reopened session counted %d results, want %d", n, microcompactNoticeThreshold)
	}
	if next := microcompactNextOrdinal(history); next != microcompactNoticeThreshold+1 {
		t.Fatalf("reopened session will reuse an address: next ordinal is %d", next)
	}
	if candidates, _ := microcompactCandidates(history, microcompactNoticeLimit); len(candidates) != 0 {
		t.Fatalf("clearing was offered for omitted output: %+v", candidates)
	}
}

func TestMicrocompactUnknownIDLeavesHistoryUntouched(t *testing.T) {
	messages, calls := microcompactHistory(microcompactNoticeThreshold, "call_nope")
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

	messages, calls := microcompactHistory(microcompactNoticeThreshold, "r7")
	messages[13].Content = content
	got, applied := (&App{}).applyMicrocompact(messages, calls)
	if len(applied.trimmed) != 1 || applied.trimmed[0].ID != "call_6" {
		t.Fatalf("applied trims not reported: %+v", applied.trimmed)
	}
	if hasToolResult(got, "call_6") {
		t.Fatal("the addressed result survived the clear")
	}
	turns := collapsedTurns(got)
	if len(turns) != 1 || !strings.Contains(turns[0].Content, "conclusion r7") {
		t.Fatalf("the conclusion did not land on the turn that declared call_6: %+v", turns)
	}
}

func microcompactNoticeTools() []openai.Tool {
	return []openai.Tool{{Function: &openai.FunctionDefinition{Name: microcompactName}}}
}

// microcompactSizedHistory builds `results` single-call turns whose result size
// grows with the index. Every result carries the short id the hint names it by.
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

func TestMicrocompactNoticeNamesTheMostRecentClearableResults(t *testing.T) {
	messages := microcompactSizedHistory(microcompactNoticeLimit + 4)
	messages[1].Content = microcompactMarkerPrefix + "already known" + microcompactMarkerSuffix
	// The oldest remaining result is the largest; size must not affect order.
	messages[3].Content = toolResultContentForModel(strings.Repeat("x", 20000), "r2")
	candidates, total := microcompactCandidates(messages, microcompactNoticeLimit)
	notice := formatMicrocompactNotice(candidates, total)
	if notice == "" {
		t.Fatal("notice should list the clearable results")
	}
	if strings.Contains(notice, "\nid=r1 ") {
		t.Fatalf("an already cleared result was offered again: %q", notice)
	}
	var entries []string
	for _, raw := range strings.Split(strings.TrimSpace(notice), "\n") {
		if line := strings.TrimSpace(raw); strings.HasPrefix(line, "id=") {
			entries = append(entries, line)
		}
	}
	if len(entries) != microcompactNoticeLimit {
		t.Fatalf("notice listed %d candidates, want %d: %q", len(entries), microcompactNoticeLimit, notice)
	}
	newest := microcompactMintID("read", microcompactNoticeLimit+4)
	if !strings.HasPrefix(entries[0], "id="+newest+" tool=read ") {
		t.Fatalf("the newest result must lead: %q", entries[0])
	}
	if !strings.HasPrefix(entries[len(entries)-1], "id=r5 tool=read ") {
		t.Fatalf("the list must stop at the limit: %q", entries[len(entries)-1])
	}
	if strings.Contains(notice, "\nid=r4 ") {
		t.Fatalf("more candidates than the limit were listed: %q", notice)
	}
	if !strings.Contains(notice, "read") {
		t.Fatalf("the hint lost the tool name: %q", notice)
	}
}

func TestMicrocompactNoticePreservesRecentOrderAndWholeTurns(t *testing.T) {
	call := func(id string) openai.ToolCall {
		return openai.ToolCall{ID: id, Function: openai.FunctionCall{Name: "read", Arguments: "{}"}}
	}
	result := func(id, short string) openai.ChatCompletionMessage {
		return openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool, ToolCallID: id, Content: toolResultContentForModel("output", short)}
	}
	messages := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{call("one")}}, result("one", "r1"),
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{call("two"), call("three")}}, result("two", "r2"), result("three", "r3"),
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{call("four")}}, result("four", "r4"),
		{Role: openai.ChatMessageRoleAssistant, MultiContent: []openai.ChatMessagePart{{Type: openai.ChatMessagePartTypeText, Text: "look"}}, ToolCalls: []openai.ToolCall{call("five")}}, result("five", "r5"),
	}
	for _, tc := range []struct {
		limit int
		ids   []string
	}{
		{3, []string{"r5", "r4", "r1"}}, // The two-result turn does not fit.
		{4, []string{"r5", "r4", "r3", "r2"}},
	} {
		candidates, total := microcompactCandidates(messages, tc.limit)
		if total != 5 || len(candidates) != len(tc.ids) {
			t.Fatalf("limit %d: total=%d candidates=%+v", tc.limit, total, candidates)
		}
		notice := formatMicrocompactNotice(candidates, total)
		last := -1
		for i, id := range tc.ids {
			if candidates[i].id != id {
				t.Fatalf("limit %d: candidates=%+v", tc.limit, candidates)
			}
			at := strings.Index(notice, "\nid="+id+" ")
			if at <= last {
				t.Fatalf("limit %d: notice is not in candidate order: %q", tc.limit, notice)
			}
			last = at
		}
		if candidates[0].turn != 1 || candidates[0].foldable || candidates[1].turn != 2 || !candidates[1].foldable {
			t.Fatalf("turns or foldability are wrong: %+v", candidates)
		}
		if tc.limit == 4 && (candidates[2].turn != 3 || candidates[2].turn != candidates[3].turn || !candidates[2].foldable) {
			t.Fatalf("foldable turn was not kept together: %+v", candidates)
		}
	}
}

// A hint line carries the id, the tool, the purpose the model wrote in that call
// and the size — never the command, the path or the output.
func TestMicrocompactNoticeShowsTheCallPurpose(t *testing.T) {
	messages := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{
			{ID: "call_log", Function: openai.FunctionCall{Name: "command", Arguments: `{"purpose":"看测试结果","cmd":"go test"}`}},
			{ID: "call_plain", Function: openai.FunctionCall{Name: "read", Arguments: `{"path":"notes.md"}`}},
		}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_log",
			Content: toolResultContentForModel("// command | cmd=\"go test\" | exit=1\n\npanic: nil map write", microcompactMintID("command", 1))},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_plain",
			Content: toolResultContentForModel("package main\n\nfunc main() {}", microcompactMintID("read", 2))},
	}
	candidates, total := microcompactCandidates(messages, microcompactNoticeLimit)
	if len(candidates) != 2 {
		t.Fatalf("expected both results as candidates, got %+v", candidates)
	}
	notice := formatMicrocompactNotice(candidates, total)
	if !strings.Contains(notice, "tool=command size=") || !strings.Contains(notice, " purpose=看测试结果") {
		t.Fatalf("the hint lost the purpose the call declared: %q", notice)
	}
	if strings.Contains(notice, "cmd=") || strings.Contains(notice, "package main") {
		t.Fatalf("the hint must not quote the call or the result: %q", notice)
	}
	// A call without a purpose (an older history, an MCP server's own field) is
	// still listed by id, tool and size.
	if !strings.Contains(notice, "tool=read size=") {
		t.Fatalf("a call without a purpose must still be listed: %q", notice)
	}
}

func TestMicrocompactNoticeSizesIncludeFoldedReasoning(t *testing.T) {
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
	got, _ := microcompactCandidates(messages, microcompactNoticeLimit)
	if len(got) != 2 {
		t.Fatalf("expected both results as candidates, got %+v", got)
	}
	if got[0].id != "c2" || got[1].id != "r1" {
		t.Fatalf("the newest result must rank first, got %+v", got)
	}
	if got[1].tokens <= got[0].tokens {
		t.Fatalf("the reasoning must be counted into the candidate: %+v", got)
	}
}

// A turn that cannot collapse frees nothing but its result body, so its
// reasoning must not inflate the displayed savings.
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
	got, _ := microcompactCandidates(messages, microcompactNoticeLimit)
	if len(got) != 2 || got[0].id != "c2" || got[1].foldable || got[1].tokens >= got[0].tokens {
		t.Fatalf("a turn that keeps its parts frees no reasoning, got %+v", got)
	}
}

// The hint may only promise a fold applyMicrocompact will perform. A turn that
// keeps its parts, or that holds a result nobody can name, never collapses —
// promising otherwise costs the model a call and teaches it to distrust the list.
func TestMicrocompactNoticeNeverPromisesAFoldThatCannotHappen(t *testing.T) {
	thinking := strings.Repeat("weighing the options ", 400)
	body := strings.Repeat("x", 800)
	unfoldable := []struct {
		name string
		turn openai.ChatCompletionMessage
		// results carries the rows behind the turn; the last one is what blocks
		// the fold, if anything.
		results []openai.ChatCompletionMessage
	}{
		{
			name: "multimodal turn",
			turn: openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, ReasoningContent: thinking,
				MultiContent: []openai.ChatMessagePart{{Type: openai.ChatMessagePartTypeText, Text: "look"}},
				ToolCalls: []openai.ToolCall{
					{ID: "t1", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}},
					{ID: "t2", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}},
				}},
			results: []openai.ChatCompletionMessage{
				{Role: openai.ChatMessageRoleTool, ToolCallID: "t1", Content: toolResultContentForModel(body, microcompactMintID("read", 101))},
				{Role: openai.ChatMessageRoleTool, ToolCallID: "t2", Content: toolResultContentForModel(body, microcompactMintID("read", 102))},
			},
		},
		{
			name: "sibling result nobody can name",
			turn: openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, ReasoningContent: thinking, ToolCalls: []openai.ToolCall{
				{ID: "t1", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}},
				{ID: "t2", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}},
				{ID: "t3", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}},
			}},
			results: []openai.ChatCompletionMessage{
				{Role: openai.ChatMessageRoleTool, ToolCallID: "t1", Content: toolResultContentForModel(body, microcompactMintID("read", 101))},
				{Role: openai.ChatMessageRoleTool, ToolCallID: "t2", Content: toolResultContentForModel(body, microcompactMintID("read", 102))},
				// A disk placeholder is neither clearable nor already cleared, so
				// the turn can never be fully spent.
				{Role: openai.ChatMessageRoleTool, ToolCallID: "t3", Content: "// id=" + microcompactMintID("read", 103) + "\n\n" + toolResultPlaceholder},
			},
		},
	}
	for _, tc := range unfoldable {
		t.Run(tc.name, func(t *testing.T) {
			messages := append([]openai.ChatCompletionMessage{tc.turn}, tc.results...)
			candidates, clearable := microcompactCandidates(messages, microcompactNoticeLimit)
			if len(candidates) == 0 {
				t.Fatal("the clearable rows must still be listed")
			}
			for _, c := range candidates {
				if c.turn != 1 || c.foldable {
					t.Fatalf("a turn that cannot fold was listed as foldable: %+v", c)
				}
			}
			notice := formatMicrocompactNotice(candidates, clearable)
			for _, c := range candidates {
				if !strings.Contains(notice, "id="+c.id+" tool=read size=") || !strings.Contains(notice, "turn=1 fold=0") {
					t.Fatalf("the rows must mark the turn as not foldable: %q", notice)
				}
			}
			// Naming every listed row must clear the bodies and fold nothing.
			ids := make([]string, 0, len(candidates))
			for _, c := range candidates {
				ids = append(ids, c.id)
			}
			history := append(microcompactFillerHistory(microcompactNoticeThreshold), messages...)
			call := microcompactCall(ids...)
			_, applied := (&App{}).applyMicrocompact(appendMicrocompactTurn(history, call), []openai.ToolCall{call})
			if len(applied.trimmed) != len(ids) {
				t.Fatalf("the listed rows were not cleared: %+v", applied)
			}
			if applied.collapse != 0 {
				t.Fatalf("a turn that cannot fold was collapsed: %+v", applied)
			}
		})
	}
}

// microcompactFillerHistory builds `results` clearable single-call turns, enough
// with short ids in the low ordinals, clear of those minted for appended turns.
func microcompactFillerHistory(results int) []openai.ChatCompletionMessage {
	messages := make([]openai.ChatCompletionMessage, 0, results*2)
	for i := 0; i < results; i++ {
		id := fmt.Sprintf("fill_%d", i)
		messages = append(messages,
			openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant,
				ToolCalls: []openai.ToolCall{{ID: id, Function: openai.FunctionCall{Name: "read", Arguments: "{}"}}}},
			openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool, ToolCallID: id,
				Content: toolResultContentForModel("filler", microcompactMintID("read", i+1))},
		)
	}
	return messages
}

// A turn whose every call can be spent — named now, or cleared by an earlier
// call — does fold, so the hint may group it and promise the fold.
func TestMicrocompactNoticeGroupsATurnThatReallyFolds(t *testing.T) {
	thinking := strings.Repeat("weighing the options ", 400)
	body := strings.Repeat("x", 800)
	turn := openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, ReasoningContent: thinking, ToolCalls: []openai.ToolCall{
		{ID: "t1", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}},
		{ID: "t2", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}},
		{ID: "t3", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}},
	}}
	results := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleTool, ToolCallID: "t1", Content: toolResultContentForModel(body, microcompactMintID("read", 1))},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "t2", Content: toolResultContentForModel(body, microcompactMintID("read", 2))},
		// Already cleared by an earlier call: naming the other two still folds.
		{Role: openai.ChatMessageRoleTool, ToolCallID: "t3", Content: microcompactMarkerPrefix + "old" + microcompactMarkerSuffix},
	}
	messages := append([]openai.ChatCompletionMessage{turn}, results...)
	candidates, clearable := microcompactCandidates(messages, microcompactNoticeLimit)
	if len(candidates) != 2 {
		t.Fatalf("expected the two clearable rows, got %+v", candidates)
	}
	for _, c := range candidates {
		if c.turn != 1 || !c.foldable {
			t.Fatalf("a turn that folds must be listed as one group: %+v", candidates)
		}
	}
	notice := formatMicrocompactNotice(candidates, clearable)
	if strings.Count(notice, "turn=1") != 2 || strings.Contains(notice, "turn=1 fold=0") {
		t.Fatalf("the foldable turn was not identified: %q", notice)
	}
	// The reasoning the fold frees has to be counted into the size shown.
	if !strings.Contains(notice, "K") {
		t.Fatalf("the turn size should carry the reasoning it frees: %q", notice)
	}
}

// A bounded reminder must not promise a whole-turn fold from a partial list.
func TestMicrocompactLargeTurnClearsBeyondNoticeLimit(t *testing.T) {
	count := max(microcompactNoticeThreshold, microcompactNoticeLimit+1)
	calls := make([]openai.ToolCall, 0, count)
	results := make([]openai.ChatCompletionMessage, 0, count)
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("h_%d", i)
		calls = append(calls, openai.ToolCall{ID: id, Function: openai.FunctionCall{Name: "read", Arguments: "{}"}})
		results = append(results, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleTool, ToolCallID: id,
			Content: toolResultContentForModel(strings.Repeat("z", 400), microcompactMintID("read", i+1))})
	}
	messages := append([]openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleAssistant, ReasoningContent: strings.Repeat("think ", 200), ToolCalls: calls},
	}, results...)
	candidates, clearable := microcompactCandidates(messages, microcompactNoticeLimit)
	if clearable != len(results) || len(candidates) != microcompactNoticeLimit {
		t.Fatalf("clearable=%d candidates=%d", clearable, len(candidates))
	}
	for _, c := range candidates {
		if c.turn != 1 || c.foldable {
			t.Fatalf("a partial reminder promised a whole-turn fold: %+v", c)
		}
	}
	if notice := formatMicrocompactNotice(candidates, clearable); strings.Count(notice, "turn=1 fold=0") != len(candidates) {
		t.Fatalf("the hint did not mark the excerpt as not foldable: %q", notice)
	}
	ids := make([]string, len(results))
	for i := range results {
		ids[i] = microcompactShortID(results[i].Content)
	}
	call := microcompactCall(ids...)
	got, applied := (&App{}).applyMicrocompact(appendMicrocompactTurn(messages, call), []openai.ToolCall{call})
	if len(applied.trimmed) != len(ids) || applied.collapse != 1 || hasToolResult(got, calls[0].ID) {
		t.Fatalf("large turn did not fully clear: %+v", applied)
	}
	assertToolPairing(t, got)
}

// A small result has to stay distinguishable from its neighbours: rounding a
// few dozen tokens to 0.0K would erase the ranking the hint is built on.
func TestMicrocompactSizeTextKeepsSmallResultsReadable(t *testing.T) {
	for _, tc := range []struct {
		tokens int
		want   string
	}{
		{0, "0"},
		{5, "5"},
		{40, "40"},
		{999, "999"},
		{1000, "1.0K"},
		{1500, "1.5K"},
		{999949, "999.9K"},
		{999950, "1.0M"},
		{1500000, "1.5M"},
	} {
		if got := compactTokenCount(tc.tokens); got != tc.want {
			t.Fatalf("compactTokenCount(%d) = %q, want %q", tc.tokens, got, tc.want)
		}
	}
}

// One id the model got wrong must not cost the call the ids it got right: the
// short ids are short enough to guess, and a single miss would otherwise throw
// away the whole batch.
func TestMicrocompactClearsTheIDsItGotRight(t *testing.T) {
	messages, calls := microcompactHistory(microcompactNoticeThreshold, "r1", "call_nope", "r2")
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

func TestMicrocompactAllUnknownIDsLeaveHistoryUntouched(t *testing.T) {
	messages, calls := microcompactHistory(microcompactNoticeThreshold, "call_nope", "call_nada")
	before := append([]openai.ChatCompletionMessage(nil), messages...)
	got, _ := (&App{}).applyMicrocompact(messages, calls)
	assertOnlyReceiptChanged(t, before, got)
}

// The receipt states how many ids missed, so it has to count every one even
// though the note only lists three examples.
func TestMicrocompactReceiptCountsEveryUnknownID(t *testing.T) {
	messages, calls := microcompactHistory(microcompactNoticeThreshold, "r1", "call_x1", "call_x2", "call_x3", "call_x4", "call_x5")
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

// A single unusable entry is dropped, not a reason to refuse the call; a
// conclusion that runs long is cut instead of costing its clear.
func TestMicrocompactDropsUnusableEntriesInsteadOfRefusing(t *testing.T) {
	trims := []microcompactTrim{
		{ID: "call_0", Reason: "kept"},
		{ID: "  ", Reason: "empty id"},
		{ID: "call_1", Reason: "   "},
		{ID: "call_2", Reason: strings.Repeat("x", microcompactMaxReason+1)},
		{ID: "call_0", Reason: "duplicate"},
	}
	valid, dropped, clipped := microcompactValidTrims(trims)
	if len(valid) != 2 || valid[0].ID != "call_0" || valid[1].ID != "call_2" {
		t.Fatalf("the unusable entries must not cost the usable ones: %+v", valid)
	}
	if len(dropped) != 3 {
		t.Fatalf("every dropped entry must be reported: %+v", dropped)
	}
	if len(clipped) != 1 || clipped[0] != "call_2" {
		t.Fatalf("the cut conclusion must be reported: %+v", clipped)
	}
	if got := utf8.RuneCountInString(valid[1].Reason); got != microcompactMaxReason {
		t.Fatalf("a cut conclusion keeps %d runes, want %d", got, microcompactMaxReason)
	}
	if !strings.HasSuffix(valid[1].Reason, "…") {
		t.Fatalf("a cut conclusion must say it was cut: %q", valid[1].Reason)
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
		t.Fatalf("next ordinal = %d, want 23", next)
	}
	// A body that merely mentions an id is a log line, not an address.
	if id := microcompactShortID("// read | path=\"a.go\"\n\nlog line id=r1 here"); id != "" {
		t.Fatalf("a body must not be read as an address: %q", id)
	}
	if id := microcompactShortID("plain body id=r1"); id != "" {
		t.Fatalf("a header-less body must not be read as an address: %q", id)
	}
}

func TestMicrocompactDoesNotReuseClearedIDs(t *testing.T) {
	ids := make([]string, microcompactNoticeThreshold)
	for i := range ids {
		ids[i] = microcompactMintID("read", i+1)
	}
	messages, calls := microcompactHistory(len(ids), ids...)
	got, applied := (&App{}).applyMicrocompact(messages, calls)
	if applied.collapse != len(ids) || hasToolResult(got, "call_0") {
		t.Fatal("expected all original results to be removed")
	}
	// A successful cleanup receipt must keep the ordinal after a restart.
	disk := sanitizeHistoryMessagesForDisk(got)
	// Fast compaction of the old task must not drop the ordinal either.
	history := append([]openai.ChatCompletionMessage{{Role: "user", Content: "earlier task"}}, disk...)
	history = append(history, openai.ChatCompletionMessage{Role: "assistant", Content: "done"}, openai.ChatCompletionMessage{Role: "user", Content: "next task"})
	a := newIsolatedChatTestApp(t)
	archived, err := a.projectFastCompactHistory(context.Background(), "ordinal", history)
	if err != nil || archived == nil || !archived.messageChange {
		t.Fatalf("fast compact did not archive old task: %v", err)
	}
	for _, stage := range [][]openai.ChatCompletionMessage{got, disk, archived.history} {
		next := microcompactNextOrdinal(stage)
		if next != len(ids)+1 {
			t.Fatalf("cleared ID was recycled: next ordinal %d", next)
		}
		// Issue another complete interval so quota cannot mask a stale address.
		fresh := microcompactSizedHistory(len(ids) + microcompactNoticeThreshold)[2*len(ids):]
		live := append(cloneChatMessages(stage), fresh...)
		stale := microcompactCall("r1")
		stale.ID = "stale_cleanup"
		after, again := a.applyMicrocompact(appendMicrocompactTurn(live, stale), []openai.ToolCall{stale})
		if len(again.trimmed) != 0 || !hasToolResult(after, fresh[1].ToolCallID) || strings.Contains(again.receipt, "remaining=") {
			t.Fatal("a stale ID cleared new evidence")
		}
	}
}

func TestMicrocompactSkipsReusedProviderID(t *testing.T) {
	history := microcompactSizedHistory(microcompactNoticeThreshold)
	history[2].ToolCalls[0].ID = history[0].ToolCalls[0].ID
	history[3].ToolCallID = history[1].ToolCallID
	addresses := microcompactAddresses(history, microcompactResultUses(history))
	for _, id := range []string{"r1", "r2"} {
		if addresses[id] != "" {
			t.Fatalf("ambiguous short address %s still clears a reused call: %v", id, addresses[id])
		}
	}
	if addresses["r3"] == "" {
		t.Fatal("remaining independent tool result should stay addressable")
	}
}

func TestMicrocompactSkipsConflictingAddresses(t *testing.T) {
	history := microcompactSizedHistory(microcompactNoticeThreshold)
	history[2].ToolCalls[0].ID = "r1"
	history[3].ToolCallID = "r1"
	history[3].Content = "// read | id=r1"
	candidates, _ := microcompactCandidates(history, microcompactNoticeThreshold)
	for _, candidate := range candidates {
		if candidate.id == "r1" {
			t.Fatal("offered an address shared by two results")
		}
	}
	call := microcompactCall("r1", "r3")
	got, applied := (&App{}).applyMicrocompact(appendMicrocompactTurn(history, call), []openai.ToolCall{call})
	if len(applied.trimmed) != 1 || applied.trimmed[0].ID != "call_2" {
		t.Fatalf("only the unambiguous result should be cleared, got %+v", applied)
	}
	if !hasToolResult(got, "r1") || !hasToolResult(got, "call_0") || !strings.Contains(applied.receipt, "unknown=1") {
		t.Fatalf("ambiguous id was mishandled: %q", applied.receipt)
	}
	assertToolPairing(t, got)
}

func TestMicrocompactNoticeStaysSilentWhenItCannotHelp(t *testing.T) {
	a := newIsolatedTestApp(t)
	history := microcompactSizedHistory(microcompactNoticeThreshold)
	if notice, _ := a.microcompactNotice("disabled", history, nil); notice != "" {
		t.Fatalf("a run without the tool must not be told to call it: %q", notice)
	}
	// Disk-restored placeholders fill the interval but have no ids to name.
	for i := range history {
		if history[i].Role == openai.ChatMessageRoleTool {
			history[i].Content = toolResultPlaceholder
		}
	}
	if notice, _ := a.microcompactNotice("restored", history, microcompactNoticeTools()); notice != "" {
		t.Fatalf("a hint that can name nothing must stay silent: %q", notice)
	}
}

func TestMicrocompactIgnoresResultsWithoutShortIDs(t *testing.T) {
	a := newIsolatedTestApp(t)
	history := microcompactSizedHistory(microcompactNoticeThreshold + 1)
	history[1].Content = "// read | tool_call_id=call_0"
	tools := microcompactNoticeTools()
	if notice, _ := a.microcompactNotice("old-results", history[:len(history)-2], tools); notice != "" {
		t.Fatal("old result counted toward the reminder quota")
	}
	call := microcompactCall("call_0", "r2")
	got, applied := a.applyMicrocompact(appendMicrocompactTurn(history, call), []openai.ToolCall{call})
	if len(applied.trimmed) != 1 || applied.trimmed[0].ID != "call_1" || !hasToolResult(got, "call_0") {
		t.Fatalf("cleanup should leave the old result untouched: %q", applied.receipt)
	}
}

func TestMicrocompactNoticeWaitsForAnotherInterval(t *testing.T) {
	a := newIsolatedTestApp(t)
	tools := microcompactNoticeTools()
	history := microcompactSizedHistory(2 * microcompactNoticeThreshold)
	const session = "notice-interval"
	if notice, after := a.microcompactNotice(session, history[:2*microcompactNoticeThreshold], tools); notice == "" {
		t.Fatal("first interval did not offer cleanup")
	} else {
		a.recordMicrocompactNotice(session, after)
	}
	if notice, _ := a.microcompactNotice(session, history[:len(history)-2], tools); notice != "" {
		t.Fatal("offered cleanup again before a full interval of new results")
	}
	if notice, _ := a.microcompactNotice(session, history, tools); notice == "" {
		t.Fatal("new results did not make cleanup due again")
	}
}

func TestMainRunOffersMicrocompactAtTheIntervalMidTask(t *testing.T) {
	firstTool := sseChatToolCallChunk("first_call", "unknown_tool", "{}") + sseChatFinishChunk("tool_calls") + sseDone
	secondTool := sseChatToolCallChunk("second_call", "unknown_tool", "{}") + sseChatFinishChunk("tool_calls") + sseDone
	h := newSubagentReportHarness(t, firstTool, secondTool, subagentTextReply("first answer"), subagentTextReply("second answer"))
	a := newIsolatedChatTestApp(t)
	a.stats = nil
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	cfg.ContextWindow = 200_000
	const session = "microcompact-main"
	history := []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "earlier task"}}
	history = append(history, microcompactSizedHistory(microcompactNoticeThreshold-1)...)
	history = append(history, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, Content: "earlier answer"})
	if err := a.saveHistory(session, history); err != nil {
		t.Fatal(err)
	}

	// The first tool result completes the interval. The next request should
	// offer cleanup, then the model can keep working without accepting.
	a.runChat(t.Context(), "first-run", ChatRequest{SessionID: session, Message: "first task"}, cfg)
	a.runChat(t.Context(), "second-run", ChatRequest{SessionID: session, Message: "second task"}, cfg)
	requests := h.recorded()
	want := []int{0, 1, 0, 0}
	if len(requests) != len(want) {
		t.Fatalf("model requests = %d, want %d", len(requests), len(want))
	}
	for i, request := range requests {
		var notices int
		for _, m := range request.Messages {
			if strings.Contains(m.Content, turnNoticeMarker(microcompactName)) {
				notices++
			}
		}
		if notices != want[i] {
			t.Fatalf("request %d: got %d microcompact notices, want %d", i+1, notices, want[i])
		}
	}
	live := a.loadSessionHistoryCopy(session)
	if got := countToolMessages(live); got != microcompactNoticeThreshold+1 {
		t.Fatalf("live tool results = %d, want %d after model skips cleanup", got, microcompactNoticeThreshold+1)
	}
	stored, _ := a.readHistoryFromDisk(session)
	for _, m := range stored {
		if strings.Contains(m.Content, turnNoticeMarker(microcompactName)) {
			t.Fatal("microcompact notice entered the saved history")
		}
	}
}

func TestMainRunMicrocompactNoticeFollowsWireToolList(t *testing.T) {
	for _, tc := range []struct {
		name               string
		disabled, frozenOn bool
	}{
		{name: "enabled"},
		{name: "disabled", disabled: true},
		{name: "already started with tool", disabled: true, frozenOn: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSubagentReportHarness(t, subagentTextReply("done"))
			a := newIsolatedChatTestApp(t)
			a.stats = nil
			cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
			cfg.ContextWindow = 200_000
			const session = "microcompact-wire"
			history := []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "earlier task"}}
			history = append(history, microcompactSizedHistory(microcompactNoticeThreshold)...)
			history = append(history, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, Content: "earlier answer"})
			if err := a.saveHistory(session, history); err != nil {
				t.Fatal(err)
			}
			if tc.frozenOn {
				a.buildToolsForSession(session, cfg)
			}
			if tc.disabled {
				cfg.DisabledTools = []string{microcompactName}
			}
			a.runChat(t.Context(), "run", ChatRequest{SessionID: session, Message: "continue"}, cfg)
			requests := h.recorded()
			if len(requests) != 1 {
				t.Fatalf("got %d model requests, expected one", len(requests))
			}
			var notice bool
			for _, message := range requests[0].Messages {
				if strings.Contains(message.Content, turnNoticeMarker(microcompactName)) {
					notice = true
				}
			}
			want := !tc.disabled || tc.frozenOn
			if listed := toolsContainBuiltin(requests[0].Tools, microcompactName); listed != want || notice != listed {
				t.Fatalf("tool=%t, notice=%t, want both %t", listed, notice, want)
			}
		})
	}
}

func TestMicrocompactLegacyNameFollowsInjectedAvailability(t *testing.T) {
	a := newIsolatedTestApp(t)
	cfg := ConfigState{DisabledTools: []string{microcompactName}}
	enabled := withBuiltinToolAvailability(t.Context(), microcompactNoticeTools())
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		allowed bool
	}{
		{"existing", enabled, true},
		{"fresh", withBuiltinToolAvailability(t.Context(), a.buildToolsForConfig(cfg)), false},
		{"child_default", withBuiltinToolAvailability(enabled, subagentTools(ConfigState{}, false)), true},
		{"child_disabled", withBuiltinToolAvailability(enabled, subagentTools(ConfigState{SubagentDisabledTools: []string{microcompactName}}, false)), false},
		{"child_global_disabled", withBuiltinToolAvailability(enabled, subagentTools(cfg, false)), false},
		{"stateless", t.Context(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := a.executeTool(tc.ctx, cfg, "legacy", microcompactLegacyName, []byte(microcompactCall("r1").Function.Arguments))
			if result.OK != tc.allowed || (!tc.allowed && result.ErrorCode != "E_TOOL_DISABLED") {
				t.Fatalf("allowed=%v, result=%+v", tc.allowed, result)
			}
		})
	}
}

func TestMainRunMicrocompactNoticeSurvivesRejectedRequests(t *testing.T) {
	for _, retry := range []bool{false, true} {
		t.Run(fmt.Sprintf("retry=%v", retry), func(t *testing.T) {
			h := &subagentReportHarness{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req subagentReportRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				h.mu.Lock()
				h.sent = append(h.sent, req)
				index := len(h.sent)
				h.mu.Unlock()
				if index == 1 {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, `{"error":{"message":"invalid signature for thinking block"}}`)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, subagentTextReply("done"))
			}))
			defer server.Close()
			a := newIsolatedChatTestApp(t)
			a.stats = nil
			cfg := subagentReportBaseConfig(server.URL, a.config.Workspace)
			cfg.ContextWindow = 200_000
			if retry {
				cfg.LLMRetries = 1
			}
			const session = "notice-recovery"
			history := append([]openai.ChatCompletionMessage{{Role: "user", Content: "earlier task"}}, microcompactSizedHistory(microcompactNoticeThreshold)...)
			history = append(history, openai.ChatCompletionMessage{Role: "assistant", Content: "earlier answer"})
			if err := a.saveHistory(session, history); err != nil {
				t.Fatal(err)
			}
			a.runChat(t.Context(), "first", ChatRequest{SessionID: session, Message: "continue"}, cfg)
			if !retry {
				a.runChat(t.Context(), "resumed", ChatRequest{SessionID: session, Message: "try again"}, cfg)
			}
			a.runChat(t.Context(), "next", ChatRequest{SessionID: session, Message: "next task"}, cfg)
			sent := h.recorded()
			if len(sent) != 3 {
				t.Fatalf("requests=%d, want rejected, accepted, next", len(sent))
			}
			for i, req := range sent {
				notices := 0
				for _, m := range req.Messages {
					if strings.Contains(m.Content, turnNoticeMarker(microcompactName)) {
						notices++
					}
				}
				want := 1
				if i == 2 {
					want = 0
				}
				if notices != want {
					t.Errorf("request %d notices=%d, want %d", i, notices, want)
				}
			}
			for _, m := range a.loadSessionHistoryCopy(session) {
				if strings.Contains(m.Content, turnNoticeMarker(microcompactName)) {
					t.Fatal("transient reminder entered history")
				}
			}
		})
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

	messages, _ := microcompactHistory(microcompactNoticeThreshold)
	legacy := openai.ToolCall{ID: "call_legacy", Function: openai.FunctionCall{
		Name:      microcompactLegacyName,
		Arguments: `{"trims":[{"id":"r1","reason":"legacy conclusion"}]}`,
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

func TestTrimmedTurnBlockSplitsCollapsedTurn(t *testing.T) {
	t.Parallel()
	text, conclusions, collapsed := TrimmedTurnBlock(
		"回答正文\n\n[trimmed tool calls]\n- read: 读了索引实现\n- edit: 改了缓存")
	if !collapsed {
		t.Fatal("a collapsed turn was not recognised")
	}
	if text != "回答正文" {
		t.Fatalf("text = %q, want the model's own answer", text)
	}
	if len(conclusions) != 2 || conclusions[0] != "read: 读了索引实现" || conclusions[1] != "edit: 改了缓存" {
		t.Fatalf("conclusions = %#v, want both one-line reasons without the list dash", conclusions)
	}

	if text, conclusions, collapsed := TrimmedTurnBlock("普通回答"); collapsed || text != "普通回答" || conclusions != nil {
		t.Fatalf("a plain answer was split: %q %#v %v", text, conclusions, collapsed)
	}
	// A marker quoted inside a sentence is part of the answer, not a block.
	if _, _, collapsed := TrimmedTurnBlock("他写了 [trimmed tool calls] 这个标记"); collapsed {
		t.Fatal("an inline marker was treated as a collapsed turn")
	}
	// A turn that carried no text of its own still reports its conclusions.
	text, conclusions, collapsed = TrimmedTurnBlock("[trimmed tool calls]\n- command: 跑过测试")
	if !collapsed || text != "" || len(conclusions) != 1 {
		t.Fatalf("marker-only block = %q %#v %v", text, conclusions, collapsed)
	}
}

func TestMicrocompactGroupedIDs(t *testing.T) {
	messages, calls := microcompactPairHistory(microcompactNoticeThreshold / 2)
	calls[0].Function.Arguments = `{"trims":[{"ids":["r1","c2"],"reason":"checked together"},{"ids":["r3"],"reason":"separate"}]}`
	got, applied := (&App{}).applyMicrocompact(messages, calls)
	if len(applied.trimmed) != 3 || applied.collapse != 1 || !strings.Contains(got[0].Content, "read, command: checked together") || strings.Count(got[0].Content, "checked together") != 1 || applied.trimmed[2].Reason != "separate" {
		t.Fatalf("grouped result: %q %v", got[0].Content, applied)
	}
}

func TestMainRunMicrocompactSharesAdjacentConclusions(t *testing.T) {
	const session = "adjacent-trims"
	const reason = "同一组文件的格式和编译检查均通过"
	const args = `{"trims":[{"ids":["r3","r1","r2"],"reason":"` + reason + `"}]}`
	a := newIsolatedChatTestApp(t)
	a.stats = nil
	history, _ := microcompactHistory(microcompactNoticeThreshold)
	history[0].Content = "检查相关文件"
	if err := a.saveHistory(session, history[:len(history)-2]); err != nil {
		t.Fatal(err)
	}
	h := newSubagentReportHarness(t, subagentToolCallReply(microcompactName, args), subagentTextReply("done"))
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	a.runChat(t.Context(), "trim-run", ChatRequest{SessionID: session, Message: "continue"}, cfg)
	requests := h.recorded()
	if len(requests) != 2 {
		t.Fatalf("model requests = %d, want 2", len(requests))
	}
	wire := requests[1].Messages
	assertToolPairing(t, wire)
	for _, messages := range [][]openai.ChatCompletionMessage{wire, sanitizeHistoryMessagesForDisk(a.loadSessionHistoryCopy(session))} {
		turns := collapsedTurns(messages)
		if len(turns) != 3 || !strings.Contains(turns[0].Content, "检查相关文件") || !strings.Contains(turns[0].Content, reason) {
			t.Fatalf("missing original text, conclusion or assistant ordinal: %+v", turns)
		}
		_, original, _ := TrimmedTurnBlock(turns[0].Content)
		for _, m := range turns[1:] {
			_, lines, ok := TrimmedTurnBlock(m.Content)
			if !ok || len(lines) != 1 || !strings.Contains(lines[0], "read") || strings.Contains(m.Content, reason) || estimateTokensFromText(lines[0]) >= estimateTokensFromText(original[0]) {
				t.Fatalf("repeated turn was not reduced to a short tool reference: %q", m.Content)
			}
		}
		if !hasToolResult(messages, "call_3") {
			t.Fatal("live result lost after the folded run")
		}
	}
}

func TestMicrocompactSharedConclusionBoundaries(t *testing.T) {
	const reason = "已核对相关文件，结果无需重复读取"
	for _, boundary := range []string{"user", "comment", "live", "short"} {
		t.Run(boundary, func(t *testing.T) {
			messages, _ := microcompactHistory(microcompactNoticeThreshold + 1)
			messages = messages[:len(messages)-2]
			if boundary != "live" {
				messages = slices.Delete(messages, 2, 4)
			}
			want := reason
			switch boundary {
			case "user":
				messages = slices.Insert(messages, 2, openai.ChatCompletionMessage{Role: "user", Content: "继续"})
			case "comment":
				messages[2].Content = "开始下一项检查"
			case "short":
				want = "ok"
			}
			call := microcompactCall()
			call.Function.Arguments = `{"trims":[{"ids":["r1","r3"],"reason":"` + want + `"}]}`
			got, _ := (&App{}).applyMicrocompact(appendMicrocompactTurn(messages, call), []openai.ToolCall{call})
			turns := collapsedTurns(got)
			if len(turns) != 2 || !strings.Contains(turns[0].Content, want) || !strings.Contains(turns[1].Content, want) {
				t.Fatalf("independent conclusion lost: %+v", turns)
			}
			assertToolPairing(t, got)
		})
	}
}

func TestMicrocompactUnpairedResultPreventsCollapse(t *testing.T) {
	messages, calls := microcompactHistory(microcompactNoticeThreshold, "r1")
	extra := openai.ChatCompletionMessage{Role: "tool", ToolCallID: "unrelated", Content: "keep"}
	messages = slices.Insert(messages, 2, extra)
	rows, _ := microcompactCandidates(messages[:3], 1)
	got, applied := (&App{}).applyMicrocompact(messages, calls)
	if len(rows) != 1 || rows[0].foldable || applied.collapse != 0 || !isTrimmedResult(got[1]) || got[2].Content != extra.Content {
		t.Fatal("unpaired result must block the fold, but not the individual trim")
	}
}

func TestMicrocompactGroupedIDsAndLegacy(t *testing.T) {
	raw := []byte(`{"trims":[{"ids":["r1","r2"],"reason":"one"},{"id":"c3","reason":"old"}]}`)
	trims, _, err := decodeMicrocompact(microcompactName, raw)
	if err != nil || len(trims) != 3 || trims[2].ID != "c3" {
		t.Fatalf("mixed history: %v %v", trims, err)
	}
	batch := strings.Repeat(`"r1",`, 80) + `"r2"`
	large := `{"trims":[{"ids":[` + batch + `],"reason":"a"},{"ids":["r3"],"reason":"b"}]}`
	if got, _, err := decodeMicrocompact(microcompactName, []byte(large)); err != nil || len(got) != 82 {
		t.Fatalf("large grouped request rejected: len=%d err=%v", len(got), err)
	}
	for _, input := range []string{`{"trims":[{"ids":{},"reason":"bad"}]}`, `{"trims":[`} {
		if got, _, err := decodeMicrocompact(microcompactName, []byte(input)); err == nil || len(got) != 0 {
			t.Fatalf("accepted invalid input: %v", got)
		}
	}
}
