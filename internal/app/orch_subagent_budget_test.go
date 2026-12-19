// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"strings"
	"testing"
)

type childDeliveryRecorder struct {
	compactRecorder
	noticeCounts []int
}

func (r *childDeliveryRecorder) Emit(name string, payload any) {
	if name == "run:attempt" {
		if fields, ok := payload.(map[string]any); ok {
			if count, ok := fields["delegateUpdateCount"].(int); ok {
				r.noticeCounts = append(r.noticeCounts, count)
			}
		}
	}
	r.compactRecorder.Emit(name, payload)
}

func TestSubagentSpawnDefaultsToFortySteps(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	events := &childDeliveryRecorder{compactRecorder: compactRecorder{done: make(chan struct{})}}
	a.events = events
	h := newRoutedReportHarness(t, subagentTextReply("child result"),
		subagentToolCallReply("subagent", `{"task":"inspect docs","role":"review"}`),
		subagentTextReply("parent final"), subagentTextReply("parent final"),
	)
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	runID, err := a.StartChat(ChatRequest{SessionID: "default-budget", Message: "inspect", Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer a.CancelRun(runID)
	awaitChildTest(t, events.done)
	if events.endStatus() != "run:done" {
		t.Fatalf("parent chat failed: %v", events.errorEvents())
	}
	if len(events.noticeCounts) != 1 || events.noticeCounts[0] != 1 {
		t.Fatalf("expected one UI notice for the parent request carrying the child result: %v", events.noticeCounts)
	}
	children := a.GetSubagents()
	if len(children) != 1 || children[0].MaxSteps != 40 || children[0].Status != "completed" {
		t.Fatalf("omitted maxSteps did not produce a completed 40-step child: %+v", children)
	}
	var childBudget, parentReport bool
	for _, req := range h.recorded() {
		for _, msg := range req.Messages {
			childBudget = childBudget || strings.Contains(msg.Content, "hard budget of 40 tool-call rounds")
			parentReport = parentReport || (strings.HasPrefix(msg.Content, turnNoticeMarker(delegateNoticeID)) && strings.Contains(msg.Content, "steps=1/40"))
		}
	}
	if !childBudget || !parentReport {
		t.Fatalf("default not shown in both worker prompt and report: child=%t parent=%t", childBudget, parentReport)
	}
}

func TestSubagentSpawnValidatesExplicitStepBudget(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := newSubagentReportHarness(t, subagentTextReply("done"), subagentTextReply("done"))
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	for _, value := range []string{"0", "-1", "1001", "1.5", `"40"`} {
		req := []byte(`{"task":"inspect","role":"review","maxSteps":` + value + `}`)
		if got := a.executeTool(t.Context(), cfg, "invalid", "subagent", req); got.OK || got.ErrorCode != "E_BAD_ARGS" {
			t.Fatalf("explicit maxSteps %s should be rejected: %+v", value, got)
		}
	}
	if len(h.recorded()) != 0 {
		t.Fatal("invalid budget reached a child model")
	}
	// Strict provider adapters can encode an omitted optional property as null.
	for _, tc := range []struct {
		value string
		want  int
	}{{"1", 1}, {"null", 40}} {
		req := []byte(`{"task":"inspect","role":"review","maxSteps":` + tc.value + `}`)
		got := a.executeTool(t.Context(), cfg, "override", "subagent", req)
		response, ok := got.Data.(*AgentDelegateResult)
		if !got.OK || !ok || response.MaxSteps != tc.want {
			t.Fatalf("maxSteps %s did not produce budget %d: %+v", tc.value, tc.want, got)
		}
	}
}
