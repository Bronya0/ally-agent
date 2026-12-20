// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSubagentUndeliveredReportReplaysOnNextChat(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	childDone := make(chan struct{}, 1)
	parentDone := make(chan string, 8)
	var pending, confirmations atomic.Int32
	a.events = nativeEventSink{send: func(name string, payload any) {
		switch name {
		case "sub:done":
			childDone <- struct{}{}
		case "run:attempt":
			if p, ok := payload.(map[string]any); ok && p["delegateUpdatePendingCount"] == 1 {
				rows, _ := p["delegateUpdates"].([]map[string]any)
				if len(rows) == 1 && rows[0]["role"] == "review" && rows[0]["status"] == "completed" && rows[0]["id"] != "" {
					pending.Add(1)
				}
			}
		case "run:delegate_received":
			confirmations.Add(1)
		case "run:done", "run:error":
			parentDone <- name
		}
	}}
	// Exceed both historical caps and verify the tail reaches the parent on replay.
	evidence := "retained child evidence " + strings.Repeat("review detail ", 2500) + "完整结论"
	const sessionID = "same-session"
	var retryReports, laterReports, foreignReports atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req subagentReportRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		count := 0
		for _, msg := range req.Messages {
			if strings.HasPrefix(msg.Content, turnNoticeMarker(delegateNoticeID)) && strings.Contains(msg.Content, evidence) {
				count++
			}
		}
		switch {
		case requestHasMessage(req, "user", "third parent request"):
			laterReports.Store(int32(count))
			fmt.Fprint(w, subagentTextReply("third answer"))
		case requestHasMessage(req, "user", "retry same session"):
			retryReports.Store(int32(count))
			fmt.Fprint(w, subagentTextReply("retry answer"))
		case requestHasMessage(req, "user", "unrelated session"):
			foreignReports.Store(int32(count))
			fmt.Fprint(w, subagentTextReply("unrelated answer"))
		case requestHasMessage(req, "user", "review worker task"):
			fmt.Fprint(w, subagentTextReply(evidence))
		case count > 0:
			fmt.Fprint(w, sseChatChunk("invalid")+sseChatFinishChunk("content_filter")+sseDone)
		case req.Messages[len(req.Messages)-1].Content == "first parent request":
			fmt.Fprint(w, subagentToolCallReply("subagent", `{"task":"review worker task","role":"review","maxSteps":2}`))
		default:
			// If the first follow-up request won the race with the child,
			// let a status round finish before rejecting the actual report.
			select {
			case <-childDone:
			case <-r.Context().Done():
				return
			}
			for _, child := range a.GetSubagents() {
				if child.SessionID == sessionID {
					fmt.Fprint(w, subagentToolCallReply("subagent", fmt.Sprintf(`{"action":"status","id":%q}`, child.ID)))
					return
				}
			}
			http.Error(w, "child disappeared", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	cfg := subagentReportBaseConfig(srv.URL, a.config.Workspace)
	run := func(sid, input, want string) {
		t.Helper()
		id, err := a.StartChat(ChatRequest{SessionID: sid, Message: input, Config: cfg})
		if err != nil {
			t.Fatal(err)
		}
		defer a.CancelRun(id)
		if got := awaitChildTest(t, parentDone); got != want {
			t.Fatalf("%s: %s, want %s", input, got, want)
		}
	}
	reportReceipt := func() bool {
		t.Helper()
		for _, child := range a.GetSubagents() {
			for _, msg := range child.Exchange {
				if msg.Kind == "report" && strings.Contains(msg.Text, evidence) {
					return msg.Received
				}
			}
		}
		t.Fatal("no retained child report")
		return false
	}

	run(sessionID, "first parent request", "run:error")
	if pending.Load() == 0 || reportReceipt() || confirmations.Load() != 0 {
		t.Fatal("a rejected model turn must announce the pending update without confirming receipt")
	}
	run("other-session", "unrelated session", "run:done")
	run(sessionID, "retry same session", "run:done")
	if retryReports.Load() != 1 || foreignReports.Load() != 0 || !reportReceipt() || confirmations.Load() != 1 {
		t.Fatalf("same-session notices=%d other-session notices=%d acknowledged=%t confirmations=%d",
			retryReports.Load(), foreignReports.Load(), reportReceipt(), confirmations.Load())
	}
	run(sessionID, "third parent request", "run:done")
	if laterReports.Load() != 1 || confirmations.Load() != 1 {
		t.Fatalf("wanted only the acknowledged notice in history, got %d reports and %d confirmations",
			laterReports.Load(), confirmations.Load())
	}
	if len(a.GetSubagents()) != 1 {
		t.Fatal("report delivery started another worker")
	}
}

func TestSubagentReplayFiltersQuestionsAndFinalizationCancellation(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	old := newDelegateGroup()
	finished := &SubagentRun{ID: "finished", SessionID: "parent", Status: "completed", control: &delegateControl{group: old}}
	finished.addMessage("question", "stale question")
	finished.notifyParent("report", "retained report")
	finished.control = nil
	a.subRuns[finished.ID] = finished

	a.suppressDelegateCancellationReports(old)
	cancelled := &SubagentRun{ID: "cancelled", SessionID: "parent", Status: "cancelled", control: &delegateControl{group: old}}
	cancelled.notifyParent("report", "automatic cancellation")
	cancelled.control = nil
	a.subRuns[cancelled.ID] = cancelled

	requested := &SubagentRun{ID: "requested", SessionID: "parent", Status: "running", StartTime: 1, control: &delegateControl{group: old, cancel: func() {}}}
	a.subRuns[requested.ID] = requested
	if err := a.CancelSubagent("parent", requested.ID); err != nil {
		t.Fatal(err)
	}
	requested.Status = "cancelled"
	requested.notifyParent("report", "requested cancellation")
	requested.control = nil

	current := newDelegateGroup()
	updates := a.takeDelegateUpdatesForSession(current, "parent")
	if len(updates) != 2 || updates[0].text != "retained report" || updates[1].text != "requested cancellation" {
		t.Fatalf("unexpected replay: %+v", updates)
	}
	if more := a.takeDelegateUpdatesForSession(current, "parent"); len(more) != 0 {
		t.Fatalf("resent in the same parent run: %+v", more)
	}
	if len(old.pending) != 2 {
		t.Fatalf("suppression destroyed partial work or queued a synthetic report: %+v", cancelled)
	}
}

func TestSubagentFinalizationPreservesAlreadyReturnedCompletion(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	g := newDelegateGroup()
	a.suppressDelegateCancellationReports(g)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	preserve := &SubagentRun{ID: "finished", SessionID: "parent", control: &delegateControl{group: g}}
	explicit := &SubagentRun{ID: "explicit", SessionID: "parent", control: &delegateControl{group: g, cancelRequested: true}}
	g.active = 2
	full := &AgentDelegateResult{Status: "completed", Summary: "finished before shutdown"}
	if r, err := a.finishDelegate(ctx, preserve, full, nil); err != nil || r.Status != "completed" || len(g.pending) != 1 {
		t.Fatalf("lost verified completion at parent shutdown: %+v %v", r, err)
	}
	if r, err := a.finishDelegate(ctx, explicit, full, nil); !errors.Is(err, context.Canceled) || r.Status != "cancelled" || len(g.pending) != 2 {
		t.Fatalf("changed targeted cancellation precedence: %+v %v", r, err)
	}
}
