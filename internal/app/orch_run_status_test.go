// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"reflect"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestRunStatusCadence(t *testing.T) {
	history := []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "task"}}
	cfg := ConfigState{ContextWindow: 200000, CompactThresholdMode: "tokens", CompactThresholdTokens: 120000}
	for _, step := range []int{0, 1, 4, 5, 6, 10} {
		request := appendRunStatus(history, step, 40500, cfg, 10-step, 10)
		want := step > 0 && step%5 == 0
		if (len(request) == 2) != want {
			t.Fatalf("step %d: unexpected messages: %+v", step, request)
		}
		if want && (!strings.Contains(request[1].Content, "41K / 200K") || !strings.Contains(request[1].Content, "120K tokens") || !strings.Contains(request[1].Content, "Tool-call rounds remaining:")) {
			t.Fatalf("step %d: incorrect status: %s", step, request[1].Content)
		}
	}
	if len(history) != 1 || history[0].Content != "task" {
		t.Fatalf("history changed: %+v", history)
	}
}

func TestSubagentPeriodicStatusSurvivesOverflow(t *testing.T) {
	toolReply := subagentToolCallReply("unknown_tool", `{}`)
	replies := []string{toolReply, toolReply, toolReply, toolReply, toolReply, overflowLengthError, subagentTextReply("compacted work"), toolReply, subagentTextReply("finished")}
	h := newSubagentReportHarness(t, replies...)
	a := newIsolatedTestApp(t)
	a.stats = nil
	cfg := subagentReportBaseConfig(h.server.URL, t.TempDir())
	cfg.ContextWindow = 200000
	cfg.LLMRetries = 1
	result, err := a.executeDelegate(t.Context(), cfg, "parent", AgentDelegateRequest{Task: "test", CleanContext: true, MaxSteps: 10, tools: []openai.Tool{subagentReportTool("unknown_tool")}})
	if err != nil || result == nil || result.Summary != "finished" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	requests := h.recorded()
	if len(requests) != len(replies) {
		t.Fatalf("got %d requests, want %d", len(requests), len(replies))
	}
	for i, request := range requests {
		var statuses []string
		for _, message := range request.Messages {
			if isRunStatusNotice(message) {
				statuses = append(statuses, message.Content)
			}
		}
		want := i == 5 || i == 6 || i == 7 || i == 8
		if (len(statuses) == 1) != want || len(statuses) > 1 {
			t.Fatalf("request %d: statuses=%v", i, statuses)
		}
		if want && i != 6 && !strings.Contains(statuses[0], "remaining: 5 / 10") {
			t.Fatalf("request %d: %v", i, statuses)
		}
	}
}

func TestMainRunPeriodicStatusPreservesRequestPrefix(t *testing.T) {
	toolReply := subagentToolCallReply("unknown_tool", `{}`)
	h := newSubagentReportHarness(t, toolReply, toolReply, toolReply, toolReply, toolReply, toolReply, subagentTextReply("finished"))
	_, recorder := runOverflowSession(t, h.server.URL, "status-main")
	if got := recorder.endStatus(); got != "run:done" {
		t.Fatalf("run status = %q", got)
	}
	requests := h.recorded()
	if len(requests) != 7 {
		t.Fatalf("requests = %d, want 7", len(requests))
	}
	for i, request := range requests {
		count := 0
		for _, m := range request.Messages {
			if isRunStatusNotice(m) {
				count++
			}
		}
		if (count == 1) != (i >= 5) || count > 1 {
			t.Fatalf("request %d has %d status messages", i, count)
		}
	}
	for i := 1; i < len(requests); i++ {
		prev, next := requests[i-1].Messages, requests[i].Messages
		if len(next) < len(prev) || !reflect.DeepEqual(prev, next[:len(prev)]) {
			t.Fatalf("request %d changed previous request prefix", i+1)
		}
	}
	snapshot := legacySessionSnapshot("status-main", requests[6].Messages)
	for _, m := range snapshot.Messages {
		if content, _ := m["content"].(string); strings.Contains(content, "[Status note — no reply needed]") {
			t.Fatal("status appeared in session display")
		}
	}
}

func TestSubagentStatusPreservesLiveRequestPrefix(t *testing.T) {
	toolReply := subagentToolCallReply("unknown_tool", `{}`)
	h := newSubagentReportHarness(t, toolReply, toolReply, toolReply, toolReply, toolReply, toolReply, subagentTextReply("finished"))
	a := newIsolatedTestApp(t)
	a.stats = nil
	cfg := subagentReportBaseConfig(h.server.URL, t.TempDir())
	result, err := a.executeDelegate(t.Context(), cfg, "parent", AgentDelegateRequest{Task: "test", CleanContext: true, MaxSteps: 10, tools: []openai.Tool{subagentReportTool("unknown_tool")}})
	if err != nil || result == nil || result.Summary != "finished" {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	requests := h.recorded()
	if len(requests) != 7 {
		t.Fatalf("requests=%d", len(requests))
	}
	for i := 1; i < len(requests); i++ {
		prev, next := requests[i-1].Messages, requests[i].Messages
		if len(next) < len(prev) || !reflect.DeepEqual(prev, next[:len(prev)]) {
			t.Fatalf("request %d changed previous request's prefix", i+1)
		}
	}
	var notices int
	for _, m := range requests[6].Messages {
		if isRunStatusNotice(m) {
			notices++
		}
	}
	if notices != 1 {
		t.Fatalf("notices=%d", notices)
	}
}

func TestRunStatusIsNotAUserTurnDuringDeletionOrCompaction(t *testing.T) {
	notice := appendRunStatus(nil, 5, 50000, ConfigState{}, 0, 0)[0]
	history := []openai.ChatCompletionMessage{
		{Role: "user", Content: "first"},
		{Role: "assistant", Content: "answer"},
		notice,
		{Role: "user", Content: "second"},
	}
	if i, j := locateHistoryUser(history, 1, ""); i != 3 || j != -1 {
		t.Fatalf("uncompressed user target = (%d,%d)", i, j)
	}
	packed := encodeFastCompactHistory([]fastCompactEntry{{Role: "user", Content: "first"}, {Role: notice.Role, Content: notice.Content}, {Role: "user", Content: "second"}})
	if i, j := locateHistoryUser([]openai.ChatCompletionMessage{packed}, 1, ""); i != 0 || j != 2 {
		t.Fatalf("compacted user target = (%d,%d)", i, j)
	}
	snapshot := legacySessionSnapshot("session", []openai.ChatCompletionMessage{packed})
	if len(snapshot.Messages) != 2 || snapshot.Messages[0]["content"] != "first" || snapshot.Messages[1]["content"] != "second" {
		t.Fatalf("visible history = %+v", snapshot.Messages)
	}
	a := newIsolatedChatTestApp(t)
	candidate, err := a.projectFastCompactHistory(t.Context(), "session", history)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range candidate.history {
		if entries, ok := decodeFastCompactHistory(m); ok {
			for _, entry := range entries {
				if entry.Content == notice.Content {
					t.Fatal("compaction retained an obsolete status notice")
				}
			}
		}
	}
}
