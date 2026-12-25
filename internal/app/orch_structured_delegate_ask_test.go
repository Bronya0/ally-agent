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

func delegateTestAskRequest(qid, question, firstID, first, secondID, second string) string {
	raw, _ := json.Marshal(AskRequest{Questions: []AskQuestion{{
		ID: qid, Question: question, Options: []AskOption{
			{ID: firstID, Label: first, Description: "first choice"},
			{ID: secondID, Label: second, Description: "second choice", Recommended: true},
		},
	}}})
	return string(raw)
}

func TestStructuredDelegateAskUsesSameToolCallAndOnlyParentPopup(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	rec := &compactRecorder{done: make(chan struct{})}
	userAsks := make(chan string, 4)
	var popupCount atomic.Int32
	a.events = nativeEventSink{send: func(name string, payload any) {
		rec.Emit(name, payload)
		if name == "ask:ready" {
			popupCount.Add(1)
			userAsks <- payload.(map[string]any)["askId"].(string)
		}
	}}
	children := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req subagentReportRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		role, question, qid, firstID, first, chosenID, chosen := "storage", "Which files?", "scope", "first", "documents", "images-id", "images"
		foreign := "wide"
		if requestHasMessage(req, "user", "check style") {
			role, question, qid, firstID, first, chosenID, chosen, foreign = "style", "Which layout?", "", "", "small", "", "wide", "images"
		}
		for _, m := range req.Messages {
			if m.Role == "user" && strings.HasPrefix(m.Content, "[Parent] ") {
				t.Errorf("%s got a synthetic user instruction instead of an ask reply: %q", role, m.Content)
			}
			if m.Role != "tool" || m.ToolCallID != "call_ask" {
				continue
			}
			if role == "style" {
				chosenID = "o2"
			}
			if !strings.Contains(m.Content, "selected: "+fmt.Sprintf("%q", chosen)) ||
				!strings.Contains(m.Content, fmt.Sprintf(`"selectedOptionIds":[%q]`, chosenID)) ||
				strings.Contains(m.Content, "selected: "+fmt.Sprintf("%q", foreign)) {
				t.Errorf("%s received the wrong structured tool result: %q", role, m.Content)
			}
			fmt.Fprint(w, subagentTextReply(role+" checked"))
			return
		}
		found := false
		for _, tool := range req.Tools {
			found = found || (tool.Function != nil && tool.Function.Name == "ask")
		}
		if !found {
			t.Errorf("%s was not given the ask tool", role)
		}
		fmt.Fprint(w, subagentToolCallReply("ask", delegateTestAskRequest(qid, question, firstID, first, chosenID, chosen)))
	}))
	defer children.Close()

	type childQuestion struct {
		id, role string
		askID    string
	}
	questionsSeen := make(chan map[string]childQuestion, 1)
	var asked, forwarded atomic.Bool
	parent := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req subagentReportRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if req.Messages[len(req.Messages)-1].Content == "begin structured" {
			fmt.Fprint(w, sseChatToolCallChunk("storage", "subagent", `{"task":"check storage","role":"storage","maxSteps":3}`)+
				sseChatToolCallChunk("style", "subagent", `{"task":"check style","role":"style","maxSteps":3}`)+sseChatFinishChunk("tool_calls")+sseDone)
			return
		}
		notices := map[string]childQuestion{}
		for _, m := range req.Messages {
			if !strings.HasPrefix(m.Content, turnNoticeMarker(delegateNoticeID)) {
				continue
			}
			for _, line := range strings.Split(m.Content, "\n") {
				var id, role, body string
				if quantity, _ := fmt.Sscanf(line, "%s question role=%q %q", &id, &role, &body); quantity != 3 {
					continue
				}
				var question struct {
					AskID     string        `json:"askId"`
					Questions []AskQuestion `json:"questions"`
				}
				if err := json.Unmarshal([]byte(body), &question); err != nil || len(question.Questions) != 1 || len(question.Questions[0].Options) != 2 {
					t.Errorf("malformed structural notice: %s", body)
					continue
				}
				q := question.Questions[0]
				if (role == "storage" && (q.ID != "scope" || q.Options[1].ID != "images-id" || q.Options[1].Label != "images")) ||
					(role == "style" && (q.ID != "q1" || q.Options[1].ID != "o2" || q.Options[1].Label != "wide")) ||
					!q.Options[1].Recommended || q.Options[1].Description != "second choice" {
					t.Errorf("structural notice lost IDs or option metadata: %+v", q)
				}
				notices[role] = childQuestion{id: id, role: role, askID: question.AskID}
			}
		}
		if len(notices) == 2 && asked.CompareAndSwap(false, true) {
			questionsSeen <- notices
			fmt.Fprint(w, subagentToolCallReply("ask", `{"questions":[{"question":"Choose files","options":[{"label":"documents","description":"docs"},{"label":"images","description":"images"}]},{"question":"Choose layout","options":[{"label":"small","description":"compact"},{"label":"wide","description":"spacious"}]}]}`))
			return
		}
		if requestHasMessage(req, "tool", "selected:") && forwarded.CompareAndSwap(false, true) {
			var calls strings.Builder
			for _, role := range []string{"storage", "style"} {
				notice := notices[role]
				qid, oid := "scope", "images-id"
				if role == "style" {
					qid, oid = "q1", "o2"
				}
				answer, _ := json.Marshal(delegateAskAnswer{AskID: notice.askID, Answers: []AskSubmittedAnswer{{QuestionID: qid, SelectedOptionIDs: []string{oid}}}})
				args := map[string]any{"action": "send", "id": notice.id}
				if role == "storage" {
					args["answer"] = json.RawMessage(answer)
				} else {
					args["task"] = string(answer) // Legacy double-encoded answer.
				}
				calls.WriteString(sseChatToolCallChunk("send-"+role, "subagent", string(mustDelegateTestJSON(args))))
			}
			fmt.Fprint(w, calls.String()+sseChatFinishChunk("tool_calls")+sseDone)
			return
		}
		fmt.Fprint(w, subagentTextReply("ready"))
	}))
	defer parent.Close()

	cfg := subagentReportBaseConfig(parent.URL, a.config.Workspace)
	model := ModelConfig{Model: "worker", ProviderName: "local", BaseURL: children.URL, APIKey: "test", APIFormat: apiFormatOpenAIChat}
	cfg.Models = []ModelConfig{model}
	const session = "structured-delegates"
	runID, err := a.StartChat(ChatRequest{SessionID: session, Message: "begin structured", Config: cfg, SubagentModel: &SubagentModelSelection{Model: identityOfModel(model)}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.CancelRun(runID)
	popup := awaitChildTest(t, userAsks)
	notices := awaitChildTest(t, questionsSeen)
	if slotsInUse(a) != 0 {
		t.Fatalf("waiting children still hold slots: %d", slotsInUse(a))
	}
	first, second := notices["storage"], notices["style"]
	wrong, _ := json.Marshal(delegateAskAnswer{AskID: second.askID, Answers: []AskSubmittedAnswer{{QuestionID: "q1", SelectedOptionIDs: []string{"o2"}}}})
	if _, err := a.controlDelegate(session, AgentDelegateRequest{Action: "send", ID: first.id, Task: string(wrong)}); toolErrorCode(err) != "E_BAD_ASK_ANSWER" {
		t.Fatalf("cross-child answer was not rejected: %v", err)
	}
	if _, err := a.controlDelegate("wrong-session", AgentDelegateRequest{Action: "send", ID: second.id, Task: string(wrong)}); toolErrorCode(err) != "E_BAD_ARGS" {
		t.Fatalf("cross-session answer was not rejected: %v", err)
	}
	answers := []AskSubmittedAnswer{{QuestionID: "q1", SelectedOptionIDs: []string{"o2"}}, {QuestionID: "q2", SelectedOptionIDs: []string{"o2"}}}
	if err := a.SubmitAskResponse(AskSubmitRequest{AskID: popup, Answers: answers}); err != nil {
		t.Fatal(err)
	}
	awaitChildTest(t, rec.done)
	if rec.endStatus() != "run:done" || popupCount.Load() != 1 || !forwarded.Load() {
		t.Fatalf("parent routing did not complete with exactly one popup: status=%s count=%d errors=%v", rec.endStatus(), popupCount.Load(), rec.errorEvents())
	}
	for _, child := range a.GetSubagents() {
		if child.Status != "completed" || len(child.ToolCalls) != 1 || child.ToolCalls[0].ToolCallID != "call_ask" || child.ToolCalls[0].Status != "success" {
			t.Fatalf("child did not complete its original ask call: %+v", child)
		}
		var acked bool
		for _, m := range child.Exchange {
			acked = acked || m.Kind == "answer" && m.Received
		}
		if !acked {
			t.Fatalf("child did not acknowledge the tool-result answer: %+v", child.Exchange)
		}
	}
	if _, err := a.controlDelegate(session, AgentDelegateRequest{Action: "send", ID: second.id, Task: string(wrong)}); err == nil {
		t.Fatal("completed child accepted a stale answer")
	}
}

func TestStructuredDelegateAskRejectsLastStepAndExpiredDeadline(t *testing.T) {
	for _, tc := range []struct {
		name   string
		budget int
		ctx    func(context.Context) context.Context
		code   string
	}{
		{"last step", 1, func(ctx context.Context) context.Context { return ctx }, "E_ASK_STEP_LIMIT"},
		{"expired policy", 3, func(ctx context.Context) context.Context {
			return context.WithValue(ctx, askTimeoutKey{}, time.Duration(0))
		}, "E_ASK_TIMEOUT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			h := newSubagentReportHarness(t, subagentToolCallReply("ask", delegateTestAskRequest("", "Choose?", "", "yes", "", "no")), subagentTextReply("blocked"))
			cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
			g := newDelegateGroup()
			parent, cancel := context.WithCancel(tc.ctx(context.WithValue(t.Context(), delegateGroupKey{}, g)))
			defer cancel()
			_, err := a.executeDelegate(parent, cfg, "s", AgentDelegateRequest{Task: "check", Role: "review", MaxSteps: tc.budget})
			if err != nil {
				t.Fatal(err)
			}
			g.workers.Wait()
			for _, update := range a.takeDelegateUpdates(g) {
				if update.kind == "question" {
					t.Fatalf("unanswerable ask parked: %+v", update)
				}
			}
			sent := h.recorded()
			if len(sent) < 2 || !requestHasMessage(sent[len(sent)-1], "tool", tc.code) {
				t.Fatalf("did not return %s to the original ask call", tc.code)
			}
		})
	}
}

func TestStructuredDelegateAskCancelReleasesWaitAndRejectsReply(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := newSubagentReportHarness(t, subagentToolCallReply("ask", delegateTestAskRequest("", "Choose?", "", "yes", "", "no")))
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	g := newDelegateGroup()
	waiting := make(chan string, 1)
	a.events = nativeEventSink{send: func(name string, payload any) {
		if name == "ask:ready" {
			t.Error("child ask created a direct user popup")
		}
		if event, ok := payload.(map[string]any); ok && name == "sub:state" && event["status"] == "waiting" {
			waiting <- event["askId"].(string)
		}
	}}
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), delegateGroupKey{}, g))
	defer cancel()
	receipt, err := a.executeDelegate(ctx, cfg, "s", AgentDelegateRequest{Task: "check", Role: "review", MaxSteps: 3})
	if err != nil {
		t.Fatal(err)
	}
	askID := awaitChildTest(t, waiting)
	if slotsInUse(a) != 0 {
		t.Fatal("pending child ask retained its execution slot")
	}
	if err := a.CancelSubagent("s", receipt.AgentID); err != nil {
		t.Fatal(err)
	}
	g.workers.Wait()
	answer, _ := json.Marshal(delegateAskAnswer{AskID: askID, Answers: []AskSubmittedAnswer{{QuestionID: "q1", SelectedOptionIDs: []string{"o2"}}}})
	if _, err := a.controlDelegate("s", AgentDelegateRequest{Action: "send", ID: receipt.AgentID, Task: string(answer)}); err == nil {
		t.Fatal("cancelled ask accepted a stale reply")
	}
	children := a.GetSubagents()
	if len(children) != 1 || children[0].Status != "cancelled" || slotsInUse(a) != 0 || len(h.recorded()) != 1 {
		t.Fatalf("cancelled worker did not cleanly stop: children=%+v slots=%d requests=%d", children, slotsInUse(a), len(h.recorded()))
	}
}
