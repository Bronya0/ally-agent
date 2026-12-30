// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestGitRefreshCoalescesAndImmediateRefreshSupersedesQueuedWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var state gitRefreshState
		queue := make(chan func(), 4)
		post := func(fn func()) { queue <- fn }
		calls := 0
		refresh := func() { calls++ }
		state.schedule(post, refresh)
		time.Sleep(300 * time.Millisecond) // virtual clock
		state.schedule(post, refresh)
		time.Sleep(300 * time.Millisecond)
		if len(queue) != 0 {
			t.Fatal("first change triggered a refresh during the burst")
		}
		time.Sleep(200 * time.Millisecond)
		synctest.Wait()
		if len(queue) != 1 {
			t.Fatalf("expected one refresh after the burst, got %d", len(queue))
		}
		(<-queue)()
		state.schedule(post, refresh)
		queued := <-queue
		state.supersede() // immediate refresh at run completion
		queued()
		state.schedule(post, refresh)
		state.supersede() // completion before the timer fires
		time.Sleep(time.Second)
		synctest.Wait()
		if calls != 1 || len(queue) != 0 {
			t.Fatalf("superseded refresh ran: calls=%d, pending=%d", calls, len(queue))
		}
	})
}
