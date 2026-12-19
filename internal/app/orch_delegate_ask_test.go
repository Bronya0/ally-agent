// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSubagentQuestionsUseMainAskAndIsolateAnswers(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	rec := &compactRecorder{done: make(chan struct{})}
	asks := make(chan string, 2)
	var askCount atomic.Int32
	a.events = nativeEventSink{send: func(name string, payload any) {
		rec.Emit(name, payload)
		if name == "ask:ready" {
			askCount.Add(1)
			asks <- payload.(map[string]any)["askId"].(string)
		}
	}}
	allowSibling, siblingDone := make(chan struct{}), make(chan struct{}, 1)
	children := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req subagentReportRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		which := req.Messages[2].Content
		w.Header().Set("Content-Type", "text/event-stream")
		output := ""
		switch {
		case strings.Contains(which, "inspect storage details"):
			if !requestHasMessage(req, "user", "[Parent] ") {
				output = "NEED_INPUT: Which storage scope?"
				break
			}
			if !requestHasMessage(req, "user", "[Parent] local only") || requestHasMessage(req, "user", "confirmed-style") {
				t.Error("A did not receive its own answer")
			}
			output = "storage checked"
		case strings.Contains(which, "inspect style details"):
			if !requestHasMessage(req, "user", "[Parent] ") {
				output = "NEED_INPUT: Which style?"
				break
			}
			if !requestHasMessage(req, "user", "[Parent] confirmed-style") || requestHasMessage(req, "user", "local only") {
				t.Error("B did not receive its own answer")
			}
			output = "style checked"
		default:
			select {
			case <-allowSibling:
				output = "independent work finished"
				siblingDone <- struct{}{}
			case <-r.Context().Done():
				return
			}
		}
		fmt.Fprint(w, subagentTextReply(output))
	}))
	defer children.Close()
	var storageAnswered, styleAsked, styleAnswered atomic.Bool
	main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req subagentReportRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		last := req.Messages[len(req.Messages)-1]
		if last.Content == "begin local only" {
			calls := []string{
				sseChatToolCallChunk("sa", "subagent", string(mustDelegateTestJSON(map[string]any{"task": "inspect storage details", "role": "storage", "maxSteps": 4}))),
				sseChatToolCallChunk("sb", "subagent", string(mustDelegateTestJSON(map[string]any{"task": "inspect style details", "role": "style", "maxSteps": 4}))),
				sseChatToolCallChunk("sc", "subagent", string(mustDelegateTestJSON(map[string]any{"task": "inspect independent details", "role": "independent", "maxSteps": 4}))),
			}
			fmt.Fprint(w, strings.Join(calls, "")+sseChatFinishChunk("tool_calls")+sseDone)
			return
		}
		ids := map[string]string{}
		for _, child := range a.GetSubagents() {
			ids[child.Role] = child.ID
		}
		if requestHasMessage(req, "user", ids["storage"]+" question role=") && storageAnswered.CompareAndSwap(false, true) {
			fmt.Fprint(w, subagentToolCallReply("subagent", string(mustDelegateTestJSON(map[string]any{"action": "send", "id": ids["storage"], "task": "local only"}))))
			return
		}
		if requestHasMessage(req, "user", ids["style"]+" question role=") && styleAsked.CompareAndSwap(false, true) {
			if !requestHasMessage(req, "user", "Only when user input is required") {
				t.Error("missing host question-routing guidance")
			}
			fmt.Fprint(w, subagentToolCallReply("ask", runTestAskArgs))
			return
		}
		if requestHasMessage(req, "tool", "confirmed-style") && styleAnswered.CompareAndSwap(false, true) {
			fmt.Fprint(w, subagentToolCallReply("subagent", string(mustDelegateTestJSON(map[string]any{"action": "send", "id": ids["style"], "task": "confirmed-style"}))))
			return
		}
		fmt.Fprint(w, subagentTextReply("ready"))
	}))
	defer main.Close()
	cfg := subagentReportBaseConfig(main.URL, a.config.Workspace)
	model := ModelConfig{Model: "worker", ProviderName: "local", BaseURL: children.URL, APIKey: "test", APIFormat: apiFormatOpenAIChat}
	cfg.Models = []ModelConfig{model}
	runID, err := a.StartChat(ChatRequest{SessionID: "ask-route", Message: "begin local only", Config: cfg, SubagentModel: &SubagentModelSelection{Model: identityOfModel(model)}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.CancelRun(runID)
	askID := awaitChildTest(t, asks)
	close(allowSibling)
	awaitChildTest(t, siblingDone)
	if err := a.SubmitAskResponse(AskSubmitRequest{AskID: askID, Answers: []AskSubmittedAnswer{{QuestionID: "q1", SelectedOptionIDs: []string{"o1"}, CustomText: "confirmed-style"}}}); err != nil {
		t.Fatal(err)
	}
	awaitChildTest(t, rec.done)
	if askCount.Load() != 1 || rec.endStatus() != "run:done" || !storageAnswered.Load() || !styleAnswered.Load() {
		t.Fatalf("expected one main ask and two correctly routed decisions; errors=%v", rec.errorEvents())
	}
	for _, child := range a.GetSubagents() {
		if child.Status != "completed" {
			t.Fatalf("child did not complete: %+v", child)
		}
	}
}

func mustDelegateTestJSON(v map[string]any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func TestSubagentQuestionsFilterObsoleteBlockersBeforeDelivery(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	g := newDelegateGroup()
	cancel := func() {}
	stale := &SubagentRun{ID: "stale", SessionID: "s", Status: "waiting", control: &delegateControl{group: g, cancel: cancel, resume: make(chan struct{}, 1)}}
	live := &SubagentRun{ID: "live", SessionID: "s", Status: "waiting", control: &delegateControl{group: g}}
	stale.notifyParent("question", "obsolete question")
	live.notifyParent("question", "live question")
	a.subRuns[stale.ID] = stale
	if _, err := a.controlDelegate("s", AgentDelegateRequest{ID: "stale", Action: "send", Task: "already resolved"}); err != nil {
		t.Fatal(err)
	}
	updates := a.takeDelegateUpdates(g)
	if len(updates) != 1 || updates[0].run.ID != "live" || strings.Contains(delegateUpdateMessage(updates).Content, "obsolete question") {
		t.Fatalf("delivered outdated blocker: %+v", updates)
	}
}
