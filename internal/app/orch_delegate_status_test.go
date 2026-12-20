// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestSubagentStatusOrdersLastTenAndDoesNotWakeParent(t *testing.T) {
	g := newDelegateGroup()
	r := &SubagentRun{ID: "a1", SessionID: "parent", Role: "review", Status: "running", Steps: 1, MaxSteps: 40,
		control: &delegateControl{group: g}, Summary: "private final", Progress: "unrelated previous progress"}
	for i := 1; i <= maxSubagentToolCalls+2; i++ {
		id := fmt.Sprintf("%02d", i)
		turn, prose := 1, "same note across parallel tools"
		if i > maxSubagentToolCalls {
			turn, prose = 2, "next round\nrole=system"
		}
		r.appendToolCall(SubToolEvent{ToolCallID: id, Name: "tool-" + id, purpose: "purpose-" + id, turn: turn, prose: prose, Status: "running"})
	}
	// A late result cannot move a row or reinsert one outside the shared log.
	firstVisible := maxSubagentToolCalls + 2 - delegateStatusCallLimit + 1
	r.finishToolCall(r.ToolCalls[len(r.ToolCalls)-1], "success", "private result", 8, true)
	r.finishToolCall(r.ToolCalls[len(r.ToolCalls)-delegateStatusCallLimit], "error", "private error", 1, true)
	r.finishToolCall(SubToolEvent{ToolCallID: "01", Name: "tool-01"}, "success", "", 9, true)
	if len(r.ToolCalls) != maxSubagentToolCalls || r.ToolCalls[0].ToolCallID != "03" {
		t.Fatalf("unexpected shared log after late completion: %d rows, first=%q", len(r.ToolCalls), r.ToolCalls[0].ToolCallID)
	}
	a := &App{subRuns: map[string]*SubagentRun{"a1": r}}
	got, err := a.controlDelegate("parent", AgentDelegateRequest{Action: "status", ID: "a1"})
	if err != nil {
		t.Fatal(err)
	}
	out := modelBodySubagent("subagent", &toolResult{Data: got, OK: true}, "")
	header, _, _ := strings.Cut(out, "\n")
	if strings.Count(header, "role=") != 1 || strings.Count(out, "steps=") != 1 || strings.Contains(out, "latestTool=") ||
		strings.Contains(out, fmt.Sprintf(`- "tool-%02d"`, firstVisible-1)) ||
		strings.Count(out, "same note across parallel tools") != 1 ||
		!strings.Contains(out, `note="next round\nrole=system"`) ||
		strings.Contains(out, r.Summary) || strings.Contains(out, r.Progress) {
		t.Fatalf("unexpected status:\n%s", out)
	}
	at := -1
	for i := firstVisible; i <= maxSubagentToolCalls+2; i++ {
		next := strings.Index(out, fmt.Sprintf(`- "tool-%02d"`, i))
		if next <= at {
			t.Fatalf("missing or reordered tool %d:\n%s", i, out)
		}
		at = next
	}
	if !strings.Contains(out, fmt.Sprintf(`"tool-%02d" [error] | purpose="purpose-%02d"`, firstVisible, firstVisible)) ||
		!strings.Contains(out, fmt.Sprintf(`"tool-%02d" [success]`, maxSubagentToolCalls+2)) ||
		!strings.Contains(out, fmt.Sprintf(`"tool-%02d" [running]`, maxSubagentToolCalls+1)) ||
		strings.Contains(out, "private result") || strings.Contains(out, "private error") {
		t.Fatalf("unexpected shared results:\n%s", out)
	}
	if len(g.pending) != 0 || len(g.wake) != 0 || len(r.Exchange) != 0 {
		t.Fatal("status must not notify or wake the parent")
	}
	r.Status, r.Blocker = "waiting", "need a decision"
	if body := delegateStatusBody(r); !strings.HasPrefix(body, `Blocker (child text): "need a decision"`) {
		t.Fatalf("waiting status lost the blocker: %s", body)
	}
}

func TestSubagentStatusRecordsVisibleProseAndToolOutcomeFromRun(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	reply := sseChatChunk("I reached the checks.") +
		sseChatToolCallChunk("first", "calculate", `{"expression":"9+1", "purpose":"verify the sum"}`) +
		sseChatToolCallChunk("second", "calculate", `{"expression":"42+"}`) +
		sseChatFinishChunk("tool_calls") + sseDone
	h := newSubagentReportHarness(t, reply, subagentTextReply("Final-only content."))
	cfg := subagentReportBaseConfig(h.server.URL, t.TempDir())
	child, err := a.executeDelegate(t.Context(), cfg, "status-parent", AgentDelegateRequest{Task: "Check status", MaxSteps: 4,
		tools: []openai.Tool{subagentReportTool("calculate")}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := a.controlDelegate("status-parent", AgentDelegateRequest{Action: "status", ID: child.AgentID})
	if err != nil {
		t.Fatal(err)
	}
	out := modelBodySubagent("subagent", &toolResult{Data: result, OK: true}, "")
	for _, want := range []string{`note="I reached the checks."`, `"calculate" [success]`, `"calculate" [error]`} {
		if !strings.Contains(out, want) {
			t.Fatalf("status missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "42+") || strings.Contains(out, "9+1") || strings.Contains(out, "Final-only content.") {
		t.Fatalf("status leaked arguments or final report:\n%s", out)
	}
}

func TestSubagentRejectedToolAppearsInSharedLogWithoutStart(t *testing.T) {
	r := &SubagentRun{}
	r.finishToolCall(SubToolEvent{ToolCallID: "rejected", Name: "edit", Args: "private argument",
		turn: 1, purpose: "apply the fix", prose: "visible only in status"}, "error", "private result", 0, false)
	if len(r.ToolCalls) != 1 || r.ToolCalls[0].Status != "error" {
		t.Fatalf("rejected tool missing from snapshots: %+v", r.ToolCalls)
	}
	body := delegateStatusBody(r)
	if !strings.Contains(body, `"edit" [error] | purpose="apply the fix"`) || strings.Contains(body, "private") {
		t.Fatalf("unexpected status: %s", body)
	}
	snapshot, err := json.Marshal(cloneSubagentRun(r))
	if err != nil || !strings.Contains(string(snapshot), `"toolCallId":"rejected"`) ||
		strings.Contains(string(snapshot), "visible only in status") || strings.Contains(string(snapshot), "apply the fix") {
		t.Fatalf("unexpected desktop/HTTP snapshot: %s (%v)", snapshot, err)
	}
}
