// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func slotsInUse(a *App) int {
	a.subSlots.mu.Lock()
	defer a.subSlots.mu.Unlock()
	return a.subSlots.inUse
}

func TestSubagentSlotsResizeCancelAndFIFO(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p subagentSlotPool
		p.setLimit(2)
		for range 2 {
			if err := p.acquire(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		ctx1, cancel := context.WithCancel(t.Context())
		defer cancel()
		results := make(chan string, 3)
		queue := func(ctx context.Context, id string) {
			go func() {
				if err := p.acquire(ctx); err == nil {
					results <- id
				} else if errors.Is(err, context.Canceled) {
					results <- id + " cancelled"
				} else {
					t.Error(err)
				}
			}()
			synctest.Wait() // Wait until each waiter has entered the pool.
		}
		quiet := func() {
			t.Helper()
			synctest.Wait()
			select {
			case got := <-results:
				t.Fatalf("unexpected admission: %s", got)
			default:
			}
		}
		want := func(expected string) {
			t.Helper()
			synctest.Wait()
			select {
			case got := <-results:
				if got != expected {
					t.Fatalf("got %s, want %s", got, expected)
				}
			default:
				t.Fatalf("missing result %s", expected)
			}
		}
		queue(ctx1, "first")
		queue(t.Context(), "second")
		queue(t.Context(), "third")
		quiet()
		p.setLimit(1)
		p.release()
		quiet() // Remaining old owner exactly fills the reduced capacity.
		cancel()
		want("first cancelled")
		p.release()
		want("second") // Cancelled first waiter cannot block next or steal its slot.
		quiet()
		p.setLimit(2)
		want("third") // Live increase wakes queued work without restarting.
		p.release()
		p.release()
		if p.inUse != 0 || p.waiters.Len() != 0 {
			t.Fatalf("slots leaked: used=%d queued=%d", p.inUse, p.waiters.Len())
		}
	})
}

func TestSubagentSlotGrantedDuringCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var p subagentSlotPool
		p.setLimit(1)
		if err := p.acquire(t.Context()); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		cancelled := make(chan error, 1)
		next := make(chan error, 1)
		go func() { cancelled <- p.acquire(ctx) }()
		synctest.Wait()
		go func() { next <- p.acquire(t.Context()) }()
		synctest.Wait()

		// Cancel and grant the first waiting slot under the same lock.
		// Whether the waiter selects ready or Done, only its own reservation
		// must be returned so the following waiter can proceed.
		p.mu.Lock()
		cancel()
		p.inUse--
		p.admit()
		p.mu.Unlock()
		synctest.Wait()
		if err := <-cancelled; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled waiter: %v", err)
		}
		if err := <-next; err != nil {
			t.Fatal(err)
		}
		if p.inUse != 1 || p.waiters.Len() != 0 {
			t.Fatalf("used=%d queued=%d", p.inUse, p.waiters.Len())
		}
		p.release()
	})
}

// Regression through the actual spawn path: holding execution slots must not
// reject further queued tasks or evict active records at the old display cap.
func TestSubagentUnlimitedPendingAndReports(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := newSubagentReportHarness(t, subagentTextReply("unexpected"))
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	for range DefaultSubagentConcurrency {
		if err := a.acquireSubagentSlot(t.Context()); err != nil {
			t.Fatal(err)
		}
		defer a.releaseSubagentSlot()
	}

	g := newDelegateGroup()
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), delegateGroupKey{}, g))
	defer func() { cancel(); g.workers.Wait() }()
	const count = 120
	ids := make([]string, 0, count)
	for i := range count {
		result, err := a.executeDelegate(ctx, cfg, "large", AgentDelegateRequest{Task: fmt.Sprintf("task %d", i), MaxSteps: 1})
		if err != nil || result.Status != "queued" {
			t.Fatalf("spawn %d: %v %v", i, result, err)
		}
		ids = append(ids, result.AgentID)
	}
	rows := a.GetSubagents()
	if len(rows) != count {
		t.Fatalf("queued records=%d want=%d", len(rows), count)
	}
	for _, r := range rows {
		if r.Status != "queued" {
			t.Fatalf("unexpected started child: %+v", r)
		}
	}
	if err := a.CancelSubagent("large", ids[0]); err != nil {
		t.Fatal(err)
	}
	awaitChildTest(t, g.wake)
	cancel()
	g.workers.Wait()
	updates := a.takeDelegateUpdatesForSession(g, "large")
	if len(updates) != count {
		t.Fatalf("reports=%d want=%d", len(updates), count)
	}
	seen := make(map[string]bool)
	for _, u := range updates {
		if u.kind != "report" || u.run.Status != "cancelled" || seen[u.run.ID] {
			t.Fatalf("incorrect report: %+v", u)
		}
		seen[u.run.ID] = true
	}
	if len(h.recorded()) != 0 || slotsInUse(a) != DefaultSubagentConcurrency {
		t.Fatal("queued cancelled workers ran or lost another owner's slot")
	}
}

// Exercise the actual provider boundary rather than just the slot abstraction:
// one full burst must execute no more than the configured count concurrently.
func TestSubagentProviderConcurrencyBound(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const workers, limit = 80, 4
	base, _ := a.GetConfig()
	draft := base.Clone()
	draft.SubagentConcurrency = limit
	if err := a.SaveNativeSettings(NativeSettingsRequest{Base: base, Draft: draft}); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, workers)
	release := make(chan struct{})
	var live, peak, calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := live.Add(1)
		for old := peak.Load(); now > old && !peak.CompareAndSwap(old, now); old = peak.Load() {
		}
		calls.Add(1)
		started <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			live.Add(-1)
			return
		}
		live.Add(-1)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, subagentTextReply("verified"))
	}))
	defer server.Close()
	g := newDelegateGroup()
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), delegateGroupKey{}, g))
	defer func() { cancel(); g.workers.Wait() }()
	cfg := subagentReportBaseConfig(server.URL, a.config.Workspace)
	for i := range workers {
		if _, err := a.executeDelegate(ctx, cfg, "burst", AgentDelegateRequest{Task: fmt.Sprintf("task %d", i), MaxSteps: 1}); err != nil {
			t.Fatal(err)
		}
	}
	for range limit {
		awaitChildTest(t, started)
	}
	if n := slotsInUse(a); n != limit {
		t.Fatalf("provider burst holds %d slots; want %d", n, limit)
	}
	close(release)
	g.workers.Wait()
	updates := a.takeDelegateUpdatesForSession(g, "burst")
	if peak.Load() != limit || calls.Load() != workers || len(updates) != workers || slotsInUse(a) != 0 || len(a.GetSubagents()) != maxFinishedSubagents {
		t.Fatalf("peak=%d calls=%d reports=%d slots=%d", peak.Load(), calls.Load(), len(updates), slotsInUse(a))
	}
	for _, u := range updates {
		if u.run.Status != "completed" || u.run.Summary != "verified" {
			t.Fatalf("incorrect completed child: %+v", u.run)
		}
	}
}
