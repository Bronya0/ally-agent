// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"fmt"
	"sync"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

func TestSessionRecordLocksIsolateIndependentSessions(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	for _, id := range []string{"blocked", "independent"} {
		if err := a.SaveSession(SessionSnapshot{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	unlock := a.sessionRecordsMu.lock("blocked")
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	blocked, independent := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := a.LoadSession("blocked")
		blocked <- err
	}()
	go func() {
		if err := a.SaveSession(SessionSnapshot{ID: "independent", Title: "updated"}); err != nil {
			independent <- err
			return
		}
		_, err := a.ListSessionIndex()
		independent <- err
	}()
	select {
	case err := <-independent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("independent session and index waited for an unrelated record lock")
	}
	select {
	case err := <-blocked:
		t.Fatalf("same-session load bypassed lock: %v", err)
	default:
	}
	unlock()
	unlock = nil
	select {
	case err := <-blocked:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("record waiter did not resume")
	}
	a.sessionRecordsMu.mu.Lock()
	defer a.sessionRecordsMu.mu.Unlock()
	if len(a.sessionRecordsMu.entries) != 0 {
		t.Fatal("unused session locks were retained")
	}
}

func TestConcurrentSessionRecordAndIndexWrites(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const count = 32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range count {
		id := fmt.Sprintf("session-%d", i)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			if err := a.SaveSession(SessionSnapshot{ID: id, Title: id, Messages: []map[string]any{{"role": "assistant", "content": id}}}); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			if err := a.saveHistory(id, []openai.ChatCompletionMessage{{Role: "assistant", Content: id}}); err != nil {
				t.Error(err)
			}
		}()
	}
	close(start)
	wg.Wait()
	index, _, err := a.SessionIndexSnapshot()
	if err != nil || len(index) != count {
		t.Fatalf("lost index updates: %d entries, %v", len(index), err)
	}
	for _, entry := range index {
		snapshot, err := a.LoadSession(entry.ID)
		if err != nil || len(snapshot.Messages) != 1 || snapshot.Messages[0]["content"] != entry.ID || snapshot.Title != entry.ID {
			t.Fatalf("lost snapshot %s: %+v, %v", entry.ID, snapshot, err)
		}
		history, _ := a.readHistoryFromDisk(entry.ID)
		if len(history) != 1 || history[0].Content != entry.ID {
			t.Fatalf("lost history %s: %+v", entry.ID, history)
		}
	}
}

func TestSessionIndexRepairRejectsUncommittedRecordMutation(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	finish := a.beginSessionIndexMutation()
	_, revision, err := a.SessionIndexSnapshot()
	if err != nil {
		finish()
		t.Fatal(err)
	}
	committed, err := a.commitSessionIndexRepair(revision, nil, true)
	finish()
	if err != nil || committed {
		t.Fatalf("repair published a record during a pending mutation: %v, %v", committed, err)
	}
	committed, err = a.commitSessionIndexRepair(revision, nil, true)
	if err != nil || committed {
		t.Fatalf("repair accepted revision spanning rollback: %v, %v", committed, err)
	}
	_, revision, err = a.SessionIndexSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if committed, err = a.commitSessionIndexRepair(revision, nil, true); err != nil || !committed {
		t.Fatalf("repair failed after transaction completed: %v, %v", committed, err)
	}
}
