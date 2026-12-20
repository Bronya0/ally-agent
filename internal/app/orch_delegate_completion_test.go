// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSubagentWaitingChildCanBeReleasedAfterItsQuestion(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	rec := &compactRecorder{done: make(chan struct{})}
	blocked := make(chan struct{}, 1)
	a.events = nativeEventSink{send: func(name string, payload any) {
		rec.Emit(name, payload)
		if v, ok := payload.(map[string]any); name == "sub:state" && ok && v["status"] == "waiting" {
			select {
			case blocked <- struct{}{}:
			default:
			}
		}
	}}
	worker := newSubagentReportHarness(t, subagentToolCallReply("ask", delegateTestAskRequest("q1", "Optional details?", "yes", "Continue", "no", "Stop")))
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req subagentReportRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if !requestHasMessage(req, "tool", "queued") {
			fmt.Fprint(w, subagentToolCallReply("subagent", `{"task":"remaining research","role":"optional","maxSteps":3}`))
			return
		}
		if requestHasMessage(req, "user", "Optional details?") {
			fmt.Fprint(w, subagentTextReply("The requested work is done; no additional input is needed."))
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-blocked:
			fmt.Fprint(w, subagentTextReply("The requested work is done. I don't need the optional research."))
		}
	}))
	defer main.Close()
	cfg := subagentReportBaseConfig(main.URL, a.config.Workspace)
	model := ModelConfig{Model: "worker", ProviderName: "local", BaseURL: worker.server.URL, APIKey: "test", APIFormat: apiFormatOpenAIChat}
	cfg.Models = []ModelConfig{model}
	id, err := a.StartChat(ChatRequest{SessionID: "optional", Message: "finish the requested work", Config: cfg, SubagentModel: &SubagentModelSelection{Model: identityOfModel(model)}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.CancelRun(id)
	awaitChildTest(t, rec.done)
	children := a.GetSubagents()
	if rec.endStatus() != "run:done" || len(children) != 1 || children[0].Status != "cancelled" {
		t.Fatalf("run did not finish and release optional work: %s %+v", rec.endStatus(), children)
	}
	for _, note := range children[0].Exchange {
		if note.Kind == "report" && strings.Contains(note.Text, "cancelled") {
			t.Fatal("successful finalization created an unsolicited cancellation notice")
		}
	}
}

func TestSubagentRetiredActionsRejected(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	a.subRuns["child"] = &SubagentRun{ID: "child", SessionID: "s", Status: "completed"}
	if got, err := a.controlDelegate("s", AgentDelegateRequest{Action: "status", ID: "child"}); err != nil || got.Status != "completed" {
		t.Fatalf("status must remain available: %+v, %v", got, err)
	}
	if _, err := a.controlDelegate("s", AgentDelegateRequest{Action: "result", ID: "child"}); err == nil {
		t.Fatal("retired result action was accepted")
	}
	if _, err := a.controlDelegate("s", AgentDelegateRequest{Action: "wait", ID: "child"}); err == nil {
		t.Fatal("retired wait action was accepted")
	}
	for _, action := range []string{"wait", "result"} {
		req := []byte(`{"action":"` + action + `","id":"child"}`)
		if got := a.executeTool(t.Context(), ConfigState{}, "s", "subagent", req); got.OK || got.ErrorCode != "E_BAD_ARGS" {
			t.Fatalf("tool still accepts %s: %+v", action, got)
		}
	}
}

func TestSubagentSchemaOnlyExposesCurrentArguments(t *testing.T) {
	for _, tool := range chatTools() {
		if tool.Function == nil || tool.Function.Name != "subagent" {
			continue
		}
		if !strings.Contains(tool.Function.Description, "Do not call wait or poll for subagents") ||
			!strings.Contains(tool.Function.Description, "finish your reply if none remains") {
			t.Fatal("the schema must tell the main agent to let the host deliver subagent updates")
		}
		schema := tool.Function.Parameters.(map[string]any)
		fields := schema["properties"].(map[string]any)
		for _, name := range []string{"action", "id", "task", "role", "maxSteps"} {
			if _, ok := fields[name]; !ok {
				t.Fatalf("missing subagent argument %s", name)
			}
		}
		for _, name := range []string{"writeFiles", "cleanContext", "optional"} {
			if _, ok := fields[name]; ok {
				t.Fatalf("retired subagent argument %s is still advertised", name)
			}
		}
		return
	}
	t.Fatal("subagent schema is missing")
}
