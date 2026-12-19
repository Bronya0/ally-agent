// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestSubagentTokenTotalsMatchDashboardAndParentReport(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		compactFinish           string
		input, output, attempts int
	}{
		{"successful compaction", "stop", 76_000, 46, 4},
		{"provider rejects compaction", "content_filter", 71_000, 33, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			a.stats = newStatsRecorder("")
			rec := &compactRecorder{done: make(chan struct{})}
			a.events = rec
			workReplies := []string{
				subagentUsageSSE(sseChatToolCallChunk("calc", "calculate", `{"expression":"1+2","purpose":"verify figures"}`), "tool_calls", 60_000, 5),
				subagentUsageSSE(sseChatChunk("compaction checkpoint"), tc.compactFinish, 4_000, 11),
			}
			if tc.compactFinish == "stop" {
				workReplies = append(workReplies, subagentUsageSSE("", "stop", 5_000, 13)) // an empty forced-report turn
			}
			workReplies = append(workReplies, subagentUsageSSE(sseChatChunk("figures verified"), "stop", 7_000, 17))
			worker := newSubagentReportHarness(t, workReplies...)
			parent := newSubagentReportHarness(t,
				subagentToolCallReply("subagent", `{"task":"check the figures","role":"review","maxSteps":1}`),
				subagentTextReply("parent done"), subagentTextReply("parent done"),
			)
			cfg := subagentReportBaseConfig(parent.server.URL, a.config.Workspace)
			cfg.CompactThresholdMode, cfg.CompactThresholdTokens = CompactThresholdModeTokens, 50_000
			model := ModelConfig{Model: "accounted-worker", ProviderName: "local", BaseURL: worker.server.URL, APIKey: "test", APIFormat: apiFormatOpenAIChat, ContextWindow: 128_000}
			cfg.Models = []ModelConfig{model}
			id, err := a.StartChat(ChatRequest{SessionID: "token-summary", Message: "review", Config: cfg, SubagentModel: &SubagentModelSelection{Model: identityOfModel(model)}})
			if err != nil {
				t.Fatal(err)
			}
			defer a.CancelRun(id)
			awaitChildTest(t, rec.done)
			if rec.endStatus() != "run:done" {
				t.Fatalf("parent failed: %v", rec.errorEvents())
			}
			children, requests := a.GetSubagents(), worker.recorded()
			if len(children) != 1 || len(requests) != tc.attempts {
				t.Fatalf("unexpected child/request count: children=%+v requests=%d", children, len(requests))
			}
			child := children[0]
			if child.Status != "completed" || child.StopReason != "step_limit" || child.InputTokens != tc.input || child.OutputTokens != tc.output || child.TotalTokens != tc.input+tc.output {
				t.Fatalf("incorrect child accounting (step, compact, empty forced reply, final): %+v", child)
			}
			dashboard := a.GetTokenStats()
			at := slices.IndexFunc(dashboard.ModelWeek, func(m TokenDimensionStat) bool { return m.Name == "accounted-worker" })
			if !dashboard.OK || at == -1 {
				t.Fatalf("child model missing from Token page aggregation: %+v", dashboard.ModelWeek)
			}
			modelStats := dashboard.ModelWeek[at]
			if modelStats.InputTokens != child.InputTokens || modelStats.OutputTokens != child.OutputTokens || modelStats.Requests != tc.attempts {
				t.Fatalf("Token page disagrees with child report: %+v", modelStats)
			}

			var receipt, notice string
			for _, req := range parent.recorded() {
				for _, m := range req.Messages {
					if strings.HasPrefix(m.Content, turnNoticeMarker(delegateNoticeID)) {
						notice = m.Content
					}
					if m.Role == "tool" && strings.Contains(m.Content, " | queued") {
						receipt = m.Content
					}
				}
			}
			if child.ID == "" || !strings.Contains(receipt, "// subagent | id="+child.ID+" | queued") {
				t.Fatalf("generated child ID mismatch: receipt=%q child=%q", receipt, child.ID)
			}
			line := subagentTestNoticeLine(t, notice, child.ID)
			if !strings.Contains(line, fmt.Sprintf("input=%s output=%s tokens", runStatusTokenCount(tc.input), runStatusTokenCount(tc.output))) || !strings.Contains(line, "report=figures verified") {
				t.Fatalf("parent did not receive cumulative input/output and report: %q", line)
			}
		})
	}
}

func TestSubagentUnknownPromptUsageUsesOnlyObservedOutputEstimate(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	a.stats = newStatsRecorder("")
	run := &SubagentRun{ID: "child"}
	const answer = "Observed worker output has nonzero estimated tokens."
	want := estimateCompletionTokens(answer, "", nil)
	a.recordSubagentUsage(t.Context(), run, "estimated-worker", a.config.Workspace, &modelStreamResult{Content: answer})
	dashboard := a.GetTokenStats()
	if run.InputTokens != 0 || run.OutputTokens != want || want <= 0 ||
		dashboard.SummaryToday.InputTokens != 0 || dashboard.SummaryToday.OutputTokens != want || dashboard.SummaryToday.Requests != 1 {
		t.Fatalf("do not estimate billable inputs or lose actual output: child=%+v day=%+v", run, dashboard.SummaryToday)
	}
}

func subagentUsageSSE(body, finish string, input, output int) string {
	usage := fmt.Sprintf(`data: {"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}}`, input, output, input+output)
	return body + sseChatFinishChunk(finish) + usage + "\n\n" + sseDone
}
