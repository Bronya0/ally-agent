// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestLargeDelegateReportsFitModelWindow(t *testing.T) {
	testDelegateReportsFitModelWindow(t, 80, 32768, false, false)
}

func TestLargeDelegatePartialBatchReplaysAfterFailure(t *testing.T) {
	testDelegateReportsFitModelWindow(t, 80, 32768, true, false)
}

func TestLargeDelegateReportsUseAvailableHeadroom(t *testing.T) {
	// All 80 reports fit in this model's available headroom, but would be
	// split by a fixed 25% of context limit.
	testDelegateReportsFitModelWindow(t, 80, 128000, false, true)
}

func TestSmallDelegateReportsUseSingleModelRequest(t *testing.T) {
	testDelegateReportsFitModelWindow(t, 5, 32768, false, true)
}

func testDelegateReportsFitModelWindow(t *testing.T, count, window int, interrupt, single bool) {
	t.Helper()
	a := newIsolatedChatTestApp(t)
	const session = "report-burst"
	g := newDelegateGroup()
	rows := make([]*SubagentRun, count)
	reports := make([]string, count)
	for i := range rows {
		r := &SubagentRun{ID: fmt.Sprintf("job-%d", i), SessionID: session, Status: "completed", StartTime: int64(i), control: &delegateControl{group: g}}
		reports[i] = fmt.Sprintf("batch-marker-%03d-END %s tail-%03d", i, strings.Repeat("review detail ", 160), i)
		r.notifyParent("report", reports[i])
		r.control = nil
		a.subRuns[r.ID] = r
		rows[i] = r
	}
	a.pruneSubagentRecords()
	seen := make([]int, count)
	batches, rejected, requests := 0, 0, 0
	var failed bool
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req subagentReportRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		total := estimateToolSchemaTokens(req.Tools)
		compact := false
		for _, msg := range req.Messages {
			total += estimateMessageBodyTokens(msg)
			compact = compact || strings.Contains(msg.Content, overflowCompactPromptMarker)
		}
		mu.Lock()
		defer mu.Unlock()
		requests++
		if total > window {
			rejected++
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, overflowLengthError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if compact {
			fmt.Fprint(w, subagentTextReply(overflowSummaryText))
			return
		}
		last := req.Messages[len(req.Messages)-1].Content
		if strings.HasPrefix(last, turnNoticeMarker(delegateNoticeID)) {
			// A terminally rejected second batch must leave both its own
			// reports and those still queued unacknowledged for next run.
			if interrupt && batches == 1 && !failed {
				failed = true
				fmt.Fprint(w, sseChatChunk("invalid")+sseChatFinishChunk("content_filter")+sseDone)
				return
			}
			batches++
			for i, report := range reports {
				if strings.Contains(last, report) {
					seen[i]++
				}
			}
		}
		fmt.Fprint(w, subagentTextReply("checked this group"))
	}))
	defer server.Close()

	cfg := subagentReportBaseConfig(server.URL, a.config.Workspace)
	cfg.ContextWindow = window
	terminal := ""
	a.events = nativeEventSink{send: func(name string, payload any) {
		if name == "run:done" || name == "run:error" {
			terminal = name
		}
	}}
	a.runChat(t.Context(), "report-run", ChatRequest{SessionID: session, Message: "review these child reports"}, cfg)
	if interrupt {
		mu.Lock()
		firstBatches, failedBatch := batches, failed
		mu.Unlock()
		received := 0
		for _, row := range rows {
			if row.Exchange[0].Received {
				received++
			}
		}
		if terminal != "run:error" || firstBatches != 1 || !failedBatch || received == 0 || received == count {
			t.Fatalf("first run terminal=%s, batches=%d, failed=%t, receipts=%d", terminal, firstBatches, failedBatch, received)
		}
		terminal = ""
		a.runChat(t.Context(), "report-retry", ChatRequest{SessionID: session, Message: "finish remaining reports"}, cfg)
	}
	mu.Lock()
	defer mu.Unlock()
	if terminal != "run:done" || rejected != 0 {
		t.Fatalf("terminal=%s, rejected requests=%d, accepted batches=%d", terminal, rejected, batches)
	}
	if single && (requests != 1 || batches != 1) {
		t.Fatalf("reports fit in one request: requests=%d, batches=%d", requests, batches)
	}
	if !single && batches < 2 {
		t.Fatalf("overflowing reports not split: batches=%d", batches)
	}
	for i, row := range rows {
		if seen[i] != 1 || !row.Exchange[0].Received {
			t.Fatalf("report %d: deliveries=%d, receipt=%t", i, seen[i], row.Exchange[0].Received)
		}
	}
}

// A stale Ask can be removed during a provider retry. Recombining that
// attempt with deferred and newly arrived updates must preserve every report
// once, with a valid question delivered ahead of the report backlog.
func TestDelegateBatchPrioritizesQuestionsAcrossRetry(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	g := newDelegateGroup()
	report := func(id string) *SubagentRun {
		r := &SubagentRun{ID: id, Status: "completed", control: &delegateControl{group: g}}
		r.notifyParent("report", strings.Repeat("evidence ", 120))
		r.control = nil
		return r
	}
	rows := []*SubagentRun{report("a"), report("b"), report("c")}
	askCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	q := &SubagentRun{ID: "question", Status: "waiting", control: &delegateControl{group: g, ask: &pendingDelegateAsk{id: "q1", ctx: askCtx}}}
	q.notifyParent("question", "Which option?")
	updates := a.takeDelegateUpdates(g)
	first, more := a.batchDelegateUpdates(g, updates, 4096, 2670)
	if !more || len(first) != 2 || first[0].run != q || first[1].run != rows[0] {
		t.Fatalf("question did not lead first partial batch: %+v, more=%t", first, more)
	}
	cancel()
	rows = append(rows, report("d"))
	// This is the same reconstruction runChat uses when the adapter reports
	// that a previously valid question has expired while retrying the turn.
	updates = append(a.currentDelegateUpdates(first), a.takeDelegateUpdates(g)...)
	seen := map[string]int{}
	for len(updates) != 0 {
		batch, _ := a.batchDelegateUpdates(g, updates, 4096, 2670)
		for _, u := range batch {
			if u.kind != "report" {
				t.Fatalf("expired question survived: %+v", u)
			}
			seen[u.run.ID]++
		}
		a.confirmDelegateUpdates(batch)
		updates = a.takeDelegateUpdates(g)
	}
	for _, row := range rows {
		if seen[row.ID] != 1 || !row.Exchange[0].Received {
			t.Fatalf("report %s deliveries=%d, receipt=%t", row.ID, seen[row.ID], row.Exchange[0].Received)
		}
	}
	if q.Exchange[0].Received {
		t.Fatal("expired question was incorrectly acknowledged")
	}
}
