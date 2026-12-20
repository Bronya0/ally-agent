// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func TestSubagentRunMetricsReachParentModel(t *testing.T) {
	for _, tc := range []struct {
		name, reply, status string
		steps               int
	}{
		{"success", subagentTextReply(strings.Repeat("结", 520)), "completed", 2},
		{"provider failure", sseChatChunk("rejected") + sseChatFinishChunk("content_filter") + sseDone, "failed", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			rec := &compactRecorder{done: make(chan struct{})}
			metrics := make(chan map[string]any, 8)
			a.events = nativeEventSink{send: func(name string, payload any) {
				rec.Emit(name, payload)
				if m, ok := payload.(map[string]any); name == "sub:metrics" && ok {
					metrics <- m
				}
			}}
			worker := newSubagentReportHarness(t,
				sseChatChunk("Partial evidence")+subagentToolCallReply("calculate", `{"expression":"1+2","purpose":"verify total"}`),
				tc.reply,
			)
			parent := newSubagentReportHarness(t,
				subagentToolCallReply("subagent", `{"task":"verify the math","role":"review","maxSteps":7}`),
				subagentTextReply("parent response"), subagentTextReply("parent response"),
			)
			cfg := subagentReportBaseConfig(parent.server.URL, a.config.Workspace)
			cfg.ContextWindow = 200_000
			model := ModelConfig{Model: "worker", ProviderName: "local", BaseURL: worker.server.URL, APIKey: "test", APIFormat: apiFormatOpenAIChat, ContextWindow: 64_000}
			cfg.Models = []ModelConfig{model}
			id, err := a.StartChat(ChatRequest{SessionID: "metrics", Message: "review this", Config: cfg, SubagentModel: &SubagentModelSelection{Model: identityOfModel(model)}})
			if err != nil {
				t.Fatal(err)
			}
			defer a.CancelRun(id)

			first := awaitChildTest(t, metrics)
			if ctx, ok := first["contextTokens"].(int); !ok || ctx <= 0 || first["contextWindow"] != 64_000 || first["maxSteps"] != 7 || first["steps"] != 0 || first["role"] != "review" {
				t.Fatalf("first request did not publish estimated context and worker limits: %+v", first)
			}
			awaitChildTest(t, rec.done)
			if rec.endStatus() != "run:done" {
				t.Fatalf("parent run did not complete: %s %+v", rec.endStatus(), rec.errorEvents())
			}
			children := a.GetSubagents()
			if len(children) != 1 {
				t.Fatalf("expected one child: %+v", children)
			}
			got := children[0]
			if len(got.ToolCalls) != 1 || got.ToolCalls[0].Name != "calculate" || got.ToolCalls[0].Status != "success" {
				t.Fatalf("backend lost the worker's tool record: %+v", got.ToolCalls)
			}
			if got.Status != tc.status || got.ContextWindow != 64_000 || got.ContextTokens <= 0 ||
				got.Steps != tc.steps || got.MaxSteps != 7 || got.LatestToolName != "calculate" || got.LatestToolPurpose != "verify total" ||
				got.DurationMS < 0 || got.Role != "review" {
				t.Fatalf("incorrect child snapshot: %+v", got)
			}
			var notice string
			for _, req := range parent.recorded() {
				for _, message := range req.Messages {
					if strings.HasPrefix(message.Content, turnNoticeMarker(delegateNoticeID)) {
						notice = message.Content
					}
				}
			}
			line := subagentTestNoticeLine(t, notice, got.ID)
			if !strings.HasPrefix(line, tc.status+" ") {
				t.Fatalf("terminal notice lost its status prefix: %q", line)
			}
			for _, field := range []string{
				"role=\"review\"", fmt.Sprintf("steps=%d/7", tc.steps), "/64k tokens",
				"elapsed=", "latestTool=\"calculate\"", "purpose=\"verify total\"",
			} {
				if !strings.Contains(line, field) {
					t.Fatalf("parent did not get %q in %+q", field, line)
				}
			}
			if _, report, ok := strings.Cut(line, " | report="); !ok || report != got.Summary || strings.Contains(line, "context=0/") {
				t.Fatalf("parent report differs from the child result or lacks a context estimate: %+q", line)
			}
			res, err := a.controlDelegate("metrics", AgentDelegateRequest{Action: "status", ID: got.ID})
			if err != nil || res.ContextTokens != got.ContextTokens || res.DurationMS != got.DurationMS || res.MaxSteps != got.MaxSteps {
				t.Fatalf("result query metrics mismatch: %+v err=%v", res, err)
			}
		})
	}
}

func subagentTestNoticeLine(t *testing.T, notice, id string) string {
	t.Helper()
	for _, line := range strings.Split(notice, "\n") {
		if quoted, found := strings.CutPrefix(line, id+" "); found {
			data, err := strconv.Unquote(quoted)
			if err != nil {
				t.Fatalf("invalid report envelope: %v", err)
			}
			return data
		}
	}
	t.Fatalf("no report for %s in %q", id, notice)
	return ""
}
