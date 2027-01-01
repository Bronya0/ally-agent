// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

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
	result, err := a.executeDelegate(t.Context(), cfg, "parent", AgentDelegateRequest{Task: "test", MaxSteps: 10, tools: []openai.Tool{subagentReportTool("unknown_tool")}})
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
			if strings.Contains(message.Content, turnNoticeMarker("run-status")) {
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

func TestMainRunSendsCompletedAtWithUsageOnNextRequest(t *testing.T) {
	const usageChunk = `data: {"choices":[],"usage":{"prompt_tokens":12000,"completion_tokens":500,"prompt_tokens_details":{"cached_tokens":9000}}}` + "\n\n"
	toolReply := strings.TrimSuffix(subagentToolCallReply("unknown_tool", `{}`), sseDone) + usageChunk + sseDone
	answer := strings.TrimSuffix(subagentTextReply("finished"), sseDone) + usageChunk + sseDone
	h := newSubagentReportHarness(t, toolReply, toolReply, toolReply, toolReply, toolReply, answer, subagentTextReply("second answer"))
	a := newIsolatedChatTestApp(t)
	a.stats = nil
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	cfg.ContextWindow = 200_000
	const session = "status-main"
	var done map[string]any
	a.events = nativeEventSink{send: func(name string, payload any) {
		if name == "run:done" {
			done = payload.(map[string]any)
		}
	}}
	a.runChat(t.Context(), "first-run", ChatRequest{SessionID: session, Message: "first question"}, cfg)
	if done["steps"] != 6 || done["modelRequests"] != 6 || done["inputTokens"] != 72_000 || done["outputTokens"] != 3_000 || done["cacheHit"] != 54_000 || done["cacheMiss"] != 18_000 {
		t.Fatalf("first run usage = %v", done)
	}
	completedAt, _ := done["completedAt"].(string)
	stamp, err := time.Parse(time.RFC3339, completedAt)
	if err != nil || time.Since(stamp) > time.Minute {
		t.Fatalf("invalid completion timestamp: %q", completedAt)
	}
	history, _ := a.readHistoryFromDisk(session)
	if n := len(history); n < 2 || history[n-2].Content != "finished" || !isRunStatusNotice(history[n-1]) {
		t.Fatalf("the answer and its completion notice were not saved in order: %+v", history)
	}
	notice := history[len(history)-1]
	fields := strings.Split(strings.TrimSuffix(strings.TrimPrefix(notice.Content, completedRunMarker), "]"), " | ")
	if len(fields) != 4 || fields[0] != stamp.Format(runCompletionMinute) || fields[1] != runStatusDuration(done["durationMs"].(int64)) ||
		fields[2] != "6 steps" || fields[3] != "72k input / 3k output tokens" {
		t.Fatalf("saved notice did not match terminal event (%q): %v", notice.Content, done)
	}
	transcript := legacySessionSnapshot(session, history)
	if len(transcript.Messages) != 2 || transcript.Messages[1]["content"] != "finished" {
		t.Fatalf("stats leaked into visible history: %+v", transcript.Messages)
	}
	a.runChat(t.Context(), "second-run", ChatRequest{SessionID: session, Message: "second question"}, cfg)
	requests := h.recorded()
	if len(requests) != 7 {
		t.Fatalf("requests = %d, want 7", len(requests))
	}
	for i, request := range requests {
		var notices int
		for _, m := range request.Messages {
			if strings.Contains(m.Content, notice.Content) {
				notices++
			}
		}
		if (i < 6 && notices != 0) || (i == 6 && notices != 1) {
			t.Fatalf("request %d got %d completion notices", i+1, notices)
		}
		if i > 0 {
			prev := requests[i-1].Messages
			if len(request.Messages) < len(prev) || !reflect.DeepEqual(prev, request.Messages[:len(prev)]) {
				t.Fatalf("request %d changed previous request prefix", i+1)
			}
		}
	}
	next := requests[6].Messages
	if len(next) < 2 || next[len(next)-2].Content != "finished" || next[len(next)-1].Content != "second question"+promptBlockGap+notice.Content || strings.Contains(notice.Content, "\n") {
		t.Fatalf("next request did not continue from the previous answer: %+v", next)
	}
}

// Retried or rejected requests aren't accepted agent steps.
func TestMainRunStepAccounting(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stop  string
		steps int
		event string
	}{
		{"retry", subagentTextReply("finished"), 2, "run:done"},
		{"length stop", sseChatChunk("partial") + sseChatFinishChunk("length") + sseDone, 1, "run:error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newSubagentReportHarness(t, subagentToolCallReply("unknown_tool", `{}`), sseChatFinishChunk("stop")+sseDone, tc.stop)
			a := newIsolatedChatTestApp(t)
			a.stats = nil
			a.retryWait = func(context.Context, time.Duration) error { return nil }
			cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
			cfg.LLMRetries = 1
			var terminal map[string]any
			var name string
			a.events = nativeEventSink{send: func(event string, payload any) {
				if event == "run:done" || event == "run:error" {
					name, terminal = event, payload.(map[string]any)
				}
			}}
			a.runChat(t.Context(), "steps-run", ChatRequest{SessionID: "steps", Message: "task"}, cfg)
			if name != tc.event || terminal["modelRequests"] != 3 || terminal["steps"] != tc.steps {
				t.Fatalf("terminal %s: %v", name, terminal)
			}
		})
	}
}

func TestSubagentStatusPreservesLiveRequestPrefix(t *testing.T) {
	toolReply := subagentToolCallReply("unknown_tool", `{}`)
	h := newSubagentReportHarness(t, toolReply, toolReply, toolReply, toolReply, toolReply, toolReply, subagentTextReply("finished"))
	a := newIsolatedTestApp(t)
	a.stats = nil
	cfg := subagentReportBaseConfig(h.server.URL, t.TempDir())
	result, err := a.executeDelegate(t.Context(), cfg, "parent", AgentDelegateRequest{Task: "test", MaxSteps: 10, tools: []openai.Tool{subagentReportTool("unknown_tool")}})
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
		if strings.Contains(m.Content, turnNoticeMarker("run-status")) {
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

func TestCompletedTurnNoticeUsesReadableUnits(t *testing.T) {
	finishedAt := time.Date(2026, 12, 18, 13, 24, 56, 0, time.FixedZone("UTC+8", 8*60*60))
	usage := &modelRunUsageTotals{input: 1_250_000, output: 999, hit: 1_000, miss: 350, calls: 2, unknown: 1,
		modelDuration: 59*time.Second + 800*time.Millisecond}
	notice := completedTurnNotice(finishedAt, (time.Hour + 2*time.Minute + 3*time.Second).Milliseconds(), 1, usage)
	fields := strings.Split(strings.TrimSuffix(strings.TrimPrefix(notice.Content, completedRunMarker), "]"), " | ")
	if !isRunStatusNotice(notice) || len(fields) != 4 || fields[0] != "2026-12-18 13:24" || fields[1] != "1h02m03s" ||
		fields[2] != "1 step" || fields[3] != "1.2m (partial) input / 999 output tokens" {
		t.Fatalf("unexpected status fields: %q", notice.Content)
	}
	for _, tc := range []struct {
		ms   int64
		want string
	}{{0, "0s"}, {1, "1s"}, {999, "1s"}, {1000, "1s"}, {1499, "1s"}, {1500, "2s"}, {3_599_500, "1h00m00s"}} {
		if got := runStatusDuration(tc.ms); got != tc.want {
			t.Errorf("%dms = %q, want %q", tc.ms, got, tc.want)
		}
	}
}
