// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestSubagentShortIDsAppearInReceiptAndKeepOwnership(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const session = "child-ids"
	rec := &compactRecorder{done: make(chan struct{})}
	a.events = rec
	spawn := sseChatToolCallChunk("delegate-1", "subagent", `{"task":"first task","role":"review"}`) +
		sseChatToolCallChunk("delegate-2", "subagent", `{"task":"second task","role":"review"}`) + sseChatFinishChunk("tool_calls") + sseDone
	h := newRoutedReportHarness(t, subagentTextReply("verified"), spawn, subagentTextReply("done"), subagentTextReply("done"))
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	runID, err := a.StartChat(ChatRequest{SessionID: session, Message: "review", Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer a.CancelRun(runID)
	awaitChildTest(t, rec.done)
	if rec.endStatus() != "run:done" {
		t.Fatalf("chat failed: %v", rec.errorEvents())
	}

	children := a.GetSubagents()
	var ids []string
	for _, child := range children {
		ids = append(ids, child.ID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"a1", "a2"}) {
		t.Fatalf("unexpected short IDs: %v", ids)
	}
	const legacy = "a123456789abcdef"
	a.subRunsMu.Lock()
	a.subRuns[legacy] = &SubagentRun{ID: legacy, SessionID: session, Status: "completed"}
	a.subRunsMu.Unlock()
	for _, id := range append(ids, legacy) {
		if result, err := a.controlDelegate(session, AgentDelegateRequest{Action: "result", ID: id}); err != nil || result.AgentID != id || result.Status != "completed" {
			t.Fatalf("owning session could not resolve %s: %+v %v", id, result, err)
		}
		if _, err := a.controlDelegate("other-session", AgentDelegateRequest{Action: "status", ID: id}); err == nil {
			t.Fatalf("another session resolved %s", id)
		}
	}

	reopened := newAppState(a.AppDataDir())
	reopened.sessionsDir, reopened.historiesDir = a.sessionsDir, a.historiesDir
	history := reopened.loadSessionHistoryCopy(session)
	for _, id := range ids {
		foundReceipt := false
		for _, req := range h.recorded() {
			for _, m := range req.Messages {
				foundReceipt = foundReceipt || (m.Role == "tool" && strings.Contains(m.Content, "// subagent | id="+id+" | queued"))
			}
		}
		if !foundReceipt {
			t.Fatalf("parent did not receive queued child %s", id)
		}
		foundNotice := false
		for _, m := range history {
			foundNotice = foundNotice || (strings.HasPrefix(m.Content, turnNoticeMarker(delegateNoticeID)) &&
				strings.Contains(m.Content, "\n"+id+` "completed`))
		}
		if !foundNotice {
			t.Fatalf("terminal notice for %s did not survive reload", id)
		}
	}
	next, err := reopened.mintSubagentID()
	if err != nil || next != "a1t" || slices.Contains(ids, next) {
		t.Fatalf("reopened data dir reused or did not advance the durable range: %q %v", next, err)
	}
}

func TestSubagentIDSequenceIsConcurrentAndDurableAcrossRangeRollover(t *testing.T) {
	dir := t.TempDir()
	a := newAppState(dir)
	const count = 130
	type minted struct {
		id  string
		err error
	}
	results := make(chan minted, count)
	var workers sync.WaitGroup
	for i := 0; i < count; i++ {
		workers.Go(func() {
			id, err := a.mintSubagentID()
			results <- minted{id, err}
		})
	}
	workers.Wait()
	close(results)

	seen := make(map[string]bool, count)
	for got := range results {
		if got.err != nil || !strings.HasPrefix(got.id, "a") || seen[got.id] {
			t.Fatalf("invalid or repeated in-process ID %q: %v", got.id, got.err)
		}
		seen[got.id] = true
	}
	if len(seen) != count || !seen["a1s"] || !seen["a1t"] {
		t.Fatalf("range rollover did not assign 64 and 65: %d IDs", len(seen))
	}
	reopened := newAppState(dir)
	if got, err := reopened.mintSubagentID(); err != nil || got != "a5d" || seen[got] {
		t.Fatalf("restart after rollover did not skip all reserved IDs: %q %v", got, err)
	}
}

func TestInvalidSubagentWatermarkCannotResetToReusedID(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, subagentIDWatermarkFile)
	if err := os.WriteFile(file, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := newAppState(dir)
	if id, err := a.mintSubagentID(); err == nil || id != "" {
		t.Fatalf("invalid watermark was silently reset: %q %v", id, err)
	}
	if got, err := os.ReadFile(file); err != nil || string(got) != "damaged" {
		t.Fatalf("invalid watermark was changed: %q %v", got, err)
	}
}
