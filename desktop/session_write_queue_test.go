// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"
	"time"

	backend "ally-dev/internal/app"
)

func TestSessionWriteQueueOnlyWaitsForTarget(t *testing.T) {
	a := &desktop{}
	gate := make(chan struct{})
	closed := false
	defer func() {
		if !closed {
			close(gate)
		}
	}()
	a.queueSessionWrite("a", "snapshot:a", func() error {
		<-gate
		return nil
	})
	a.queueSessionWrite("a", "roots:a", func() error { return nil })
	a.queueSessionWrite("b", "snapshot:b", func() error { return nil })
	secondA, b := a.persistTails["a"], a.persistTails["b"]
	select {
	case <-b:
	case <-time.After(5 * time.Second):
		t.Fatal("session B waited for session A")
	}
	select {
	case <-secondA:
		t.Fatal("same-session write overtook previous write")
	default:
	}
	// A deletion of B and C must not wait for unrelated blocked session A.
	previous, done := a.reserveSessionWrites("b", "c")
	deleted := make(chan struct{})
	go func() {
		waitSessionWrites(previous)
		close(done)
		close(deleted)
	}()
	select {
	case <-deleted:
	case <-time.After(5 * time.Second):
		t.Fatal("deletion waited for unrelated session A")
	}
	close(gate)
	closed = true
	select {
	case <-secondA:
	case <-time.After(5 * time.Second):
		t.Fatal("queued same-session write did not resume")
	}
}

func TestSessionIndexPublicationRejectsOlderWorker(t *testing.T) {
	a := &desktop{}
	a.applySessionIndex([]backend.SessionIndexEntry{{ID: "new"}}, 2)
	a.applySessionIndex([]backend.SessionIndexEntry{{ID: "old"}}, 1)
	if len(a.sessions) != 1 || a.sessions[0].ID != "new" {
		t.Fatalf("stale worker overwrote new session index: %+v", a.sessions)
	}
}
