// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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
			if !requestHasMessage(req, "tool", "custom=true") {
				fmt.Fprint(w, subagentToolCallReply("ask", delegateTestAskRequest("q1", "Which storage scope?", "local", "Local", "remote", "Remote")))
				return
			}
			if !requestHasMessage(req, "tool", "local only") || requestHasMessage(req, "tool", "confirmed-style") {
				t.Error("A did not receive its own answer")
			}
			output = "storage checked"
		case strings.Contains(which, "inspect style details"):
			if !requestHasMessage(req, "tool", "custom=true") {
				fmt.Fprint(w, subagentToolCallReply("ask", delegateTestAskRequest("q1", "Which style?", "small", "Small", "large", "Large")))
				return
			}
			if !requestHasMessage(req, "tool", "confirmed-style") || requestHasMessage(req, "tool", "local only") {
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
			fmt.Fprint(w, subagentToolCallReply("subagent", string(mustDelegateTestJSON(map[string]any{"action": "send", "id": ids["storage"], "task": delegateTestAnswer(delegateTestAskID(req, ids["storage"]), "local only")}))))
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
			fmt.Fprint(w, subagentToolCallReply("subagent", string(mustDelegateTestJSON(map[string]any{"action": "send", "id": ids["style"], "task": delegateTestAnswer(delegateTestAskID(req, ids["style"]), "confirmed-style")}))))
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
	stale := &SubagentRun{ID: "stale", SessionID: "s", Status: "waiting", control: &delegateControl{group: g, cancel: cancel, ask: &pendingDelegateAsk{id: "stale.1", ctx: t.Context(), ready: make(chan struct{}), request: AskRequest{Questions: []AskQuestion{{ID: "q1", Question: "obsolete question"}}}}}}
	live := &SubagentRun{ID: "live", SessionID: "s", Status: "waiting", control: &delegateControl{group: g, ask: &pendingDelegateAsk{id: "live.1", ctx: t.Context()}}}
	stale.notifyParent("question", "obsolete question")
	live.notifyParent("question", "live question")
	a.subRuns[stale.ID] = stale
	if _, err := a.controlDelegate("s", AgentDelegateRequest{ID: "stale", Action: "send", Task: delegateTestAnswer("stale.1", "already resolved")}); err != nil {
		t.Fatal(err)
	}
	updates := a.takeDelegateUpdates(g)
	if len(updates) != 1 || updates[0].run.ID != "live" || strings.Contains(delegateUpdateMessage(updates).Content, "obsolete question") {
		t.Fatalf("delivered outdated blocker: %+v", updates)
	}
}

func delegateTestAnswer(askID, text string) string {
	b, _ := json.Marshal(delegateAskAnswer{AskID: askID, Answers: []AskSubmittedAnswer{{QuestionID: "q1", CustomText: text}}})
	return string(b)
}

func delegateTestAskID(req subagentReportRequest, childID string) string {
	for _, m := range req.Messages {
		for _, line := range strings.Split(m.Content, "\n") {
			var id, role, body string
			if n, _ := fmt.Sscanf(line, "%s question role=%q %q", &id, &role, &body); n == 3 && id == childID {
				var notice struct {
					AskID string `json:"askId"`
				}
				if json.Unmarshal([]byte(body), &notice) == nil {
					return notice.AskID
				}
			}
		}
	}
	return ""
}

func TestSubagentAskDisabledDeliversBlockerAsReport(t *testing.T) {
	for _, report := range []string{
		"Could not continue: the destination is unspecified.",
		"NEED_INPUT: the destination is unspecified.",
	} {
		t.Run(report, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			rec := &compactRecorder{done: make(chan struct{})}
			var waiting atomic.Bool
			a.events = nativeEventSink{send: func(name string, payload any) {
				rec.Emit(name, payload)
				if m, ok := payload.(map[string]any); name == "sub:state" && ok && m["status"] == "waiting" {
					waiting.Store(true)
				}
			}}
			h := newRoutedReportHarness(t, subagentTextReply(report),
				subagentToolCallReply("subagent", `{"task":"check the destination","role":"reviewer","maxSteps":3}`),
				subagentTextReply("I noted the blocker."),
				subagentTextReply("I received the report."),
			)
			cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
			cfg.SubagentDisabledTools = []string{"ask"}
			id, err := a.StartChat(ChatRequest{SessionID: "blocker", Message: "Check the destination", Config: cfg})
			if err != nil {
				t.Fatal(err)
			}
			defer a.CancelRun(id)
			awaitChildTest(t, rec.done)
			children := a.GetSubagents()
			if waiting.Load() || rec.endStatus() != "run:done" || len(children) != 1 || children[0].Status != "completed" || children[0].Summary != report {
				t.Fatalf("plain final text paused or was lost: %v %+v", rec.endStatus(), children)
			}
			for _, note := range children[0].Exchange {
				if note.Kind == "question" {
					t.Fatal("plain final text became a question")
				}
			}
			requests := h.recorded()
			parentReceived, sawChild := false, false
			for _, req := range requests {
				parentReceived = parentReceived || requestHasMessage(req, "user", "report="+report)
				if !requestHasMessage(req, "system", "Complete only the assigned task for the parent") {
					continue
				}
				sawChild = true
				for _, tool := range req.Tools {
					if tool.Function != nil && tool.Function.Name == "ask" {
						t.Fatal("child received the disabled ask tool")
					}
				}
			}
			if !sawChild {
				t.Fatal("no child request was recorded")
			}
			if !parentReceived {
				t.Fatal("parent did not receive the child's plain-text report")
			}
		})
	}
}

// The retry guard must run after backoff, not only when the failure first
// arrives. A user can cancel a waiting child while a provider is cooling down.
func TestSubagentRetryDropsCancelledQuestion(t *testing.T) {
	for _, keys := range [][]string{{"first"}, {"first", "second"}} {
		t.Run(fmt.Sprintf("%d keys", len(keys)), func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			rec := &compactRecorder{done: make(chan struct{})}
			childDone := make(chan struct{}, 1)
			a.events = nativeEventSink{send: func(name string, payload any) {
				rec.Emit(name, payload)
				if name == "sub:error" {
					childDone <- struct{}{}
				}
			}}
			worker := newSubagentReportHarness(t, subagentToolCallReply("ask",
				delegateTestAskRequest("q1", "Need decision?", "yes", "Yes", "no", "No")))
			var questions atomic.Int32
			var reportSeen atomic.Bool
			main := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req subagentReportRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				switch {
				case !requestHasMessage(req, "tool", "queued"):
					fmt.Fprint(w, subagentToolCallReply("subagent", `{"task":"check","role":"review","maxSteps":3}`))
					return
				case requestHasMessage(req, "user", "Need decision?") && questions.Add(1) == 1:
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusTooManyRequests)
					fmt.Fprint(w, `{"error":{"message":"rate limited"}}`)
					return
				}
				if requestHasMessage(req, "user", "cancelled | role=") {
					reportSeen.Store(true)
				}
				fmt.Fprint(w, subagentTextReply("reply"))
			}))
			defer main.Close()
			a.retryWait = func(ctx context.Context, _ time.Duration) error {
				for _, child := range a.GetSubagents() {
					if child.Status == "waiting" {
						if err := a.CancelSubagent("retry-ask", child.ID); err != nil {
							return err
						}
						select {
						case <-childDone:
						case <-ctx.Done():
							return ctx.Err()
						}
					}
				}
				return ctx.Err()
			}
			cfg := subagentReportBaseConfig(main.URL, a.config.Workspace)
			cfg.APIKeys, cfg.LLMRetries = keys, 1
			model := ModelConfig{Model: "worker", ProviderName: "local", BaseURL: worker.server.URL, APIKey: "test", APIFormat: apiFormatOpenAIChat}
			cfg.Models = []ModelConfig{model}
			id, err := a.StartChat(ChatRequest{SessionID: "retry-ask", Message: "start", Config: cfg, SubagentModel: &SubagentModelSelection{Model: identityOfModel(model)}})
			if err != nil {
				t.Fatal(err)
			}
			defer a.CancelRun(id)
			awaitChildTest(t, rec.done)
			if questions.Load() != 1 || !reportSeen.Load() || rec.endStatus() != "run:done" {
				t.Fatalf("questions=%d cancellation report=%v terminal=%s", questions.Load(), reportSeen.Load(), rec.endStatus())
			}
		})
	}
}
