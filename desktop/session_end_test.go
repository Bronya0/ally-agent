package desktop

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// The session-end listener may not hand the writes to a worker: the OS ends the
// process as soon as it returns, so the barrier has to wait on this thread and
// still honour its own deadline.
func TestSessionEndFlushWaitsOnTheCallingThread(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &desktop{}
		a.sshAuthTail = make(chan struct{})
		start := time.Now()
		err := a.flushWindowWritesNow(sessionEndWriteTimeout)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("flush = %v, want the deadline", err)
		}
		if waited := time.Since(start); waited < sessionEndWriteTimeout {
			t.Fatalf("returned after %v without waiting for the queued write", waited)
		}
	})
}

// Everything already written means nothing to wait for: logout must not stall
// for the whole budget when the queues are empty.
func TestSessionEndFlushReturnsAtOnceWhenNothingIsQueued(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &desktop{}
		done := make(chan struct{})
		a.prefsSaveTail = done
		close(done)
		start := time.Now()
		if err := a.flushWindowWritesNow(sessionEndWriteTimeout); err != nil {
			t.Fatalf("flush = %v", err)
		}
		if waited := time.Since(start); waited != 0 {
			t.Fatalf("waited %v with no pending writes", waited)
		}
	})
}

func TestWindowFlushOnlyWritesChangedSessions(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	tab := &conversation{ID: "unchanged", Workspace: t.TempDir(), Draft: "draft", Messages: []map[string]any{{"role": "user", "content": "question"}}}
	a.tabs = []*conversation{tab}
	gate := make(chan struct{})
	a.persistTails = map[string]chan struct{}{tab.ID: gate}
	a.persist(tab)
	first := tab.snapshotWrite
	tails := a.captureWindowWrites()
	close(gate)
	if err := waitWindowWrites(t.Context(), tails, &a.writeFailures); err != nil {
		t.Fatal(err)
	}
	if tab.snapshotWrite != first {
		t.Fatal("duplicated in-flight save")
	}
	flush := func() {
		t.Helper()
		if err := a.flushWindowWritesNow(sessionEndWriteTimeout); err != nil {
			t.Fatal(err)
		}
	}
	flush()
	if tab.snapshotWrite != first {
		t.Fatal("rewrote durable session")
	}
	saved, err := a.core.LoadSession(tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	reopened := a.conversationFromSnapshot(saved)
	a.tabs = []*conversation{reopened}
	flush()
	if reopened.snapshotWrite != nil {
		t.Fatal("rewrote freshly opened session")
	}
	reopened.setDraft("")
	flush()
	saved, err = a.core.LoadSession(tab.ID)
	if err != nil || saved.Draft != "" || len(saved.Messages) != 1 {
		t.Fatalf("draft clear: %+v %v", saved, err)
	}
	reopened.Messages[0]["content"] = "changed"
	reopened.markHistory()
	flush()
	saved, err = a.core.LoadSession(tab.ID)
	if err != nil || len(saved.Messages) != 1 || saved.Messages[0]["content"] != "changed" {
		t.Fatalf("row edit: %+v %v", saved, err)
	}
}

func TestInputHistoryLateLoadKeepsNewDraftAndLocalPosition(t *testing.T) {
	tab := &conversation{Draft: "typed while reading"}
	applyWorkspaceHistory(tab, []string{"older"}, false)
	if tab.Draft != "typed while reading" || tab.uiState().HistoryIndex != -1 {
		t.Fatal("late history replaced user input")
	}
	tab = &conversation{Messages: []map[string]any{{"role": "user", "content": "local"}}}
	text, ok := navigateInputHistory(tab, "", true)
	if !ok || text != "local" {
		t.Fatal(text)
	}
	tab.setDraft(text)
	applyWorkspaceHistory(tab, []string{"older", "local"}, true)
	if tab.Draft != "older" {
		t.Fatal(tab.Draft)
	}
	if text, ok = navigateInputHistory(tab, tab.Draft, false); !ok || text != "local" {
		t.Fatal(text)
	}
	if text, ok = navigateInputHistory(tab, text, false); !ok || text != "" {
		t.Fatal("original draft not restored")
	}
}
