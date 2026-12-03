// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestRunStatusCadenceAndHistoryIsolation(t *testing.T) {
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

func TestSubagentPeriodicStatusSurvivesOverflowWithoutPersisting(t *testing.T) {
	toolReply := subagentToolCallReply("unknown_tool", `{}`)
	replies := []string{toolReply, toolReply, toolReply, toolReply, toolReply, overflowLengthError, subagentTextReply("compacted work"), toolReply, subagentTextReply("finished")}
	h := newSubagentReportHarness(t, replies...)
	a := newIsolatedTestApp(t)
	a.stats = nil
	cfg := subagentReportBaseConfig(h.server.URL, t.TempDir())
	cfg.ContextWindow = 200000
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
			if strings.HasPrefix(message.Content, "[Status note — no reply needed]") {
				statuses = append(statuses, message.Content)
			}
		}
		want := i == 5 || i == 7
		if (len(statuses) == 1) != want || len(statuses) > 1 {
			t.Fatalf("request %d: statuses=%v", i, statuses)
		}
		if want && !strings.Contains(statuses[0], "remaining: 5 / 10") {
			t.Fatalf("request %d: %v", i, statuses)
		}
	}
}

func TestMainRunPeriodicStatusIsTransient(t *testing.T) {
	toolReply := subagentToolCallReply("unknown_tool", `{}`)
	h := newSubagentReportHarness(t, toolReply, toolReply, toolReply, toolReply, toolReply, toolReply, subagentTextReply("finished"))
	a, recorder := runOverflowSession(t, h.server.URL, "status-main")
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
			if strings.HasPrefix(m.Content, "[Status note — no reply needed]") {
				count++
			}
		}
		if (count == 1) != (i == 5) || count > 1 {
			t.Fatalf("request %d has %d status messages", i, count)
		}
	}
	for _, m := range a.loadSessionHistoryCopy("status-main") {
		if strings.HasPrefix(m.Content, "[Status note — no reply needed]") {
			t.Fatal("status persisted in main history")
		}
	}
}
