// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"container/list"
	"context"
	"sync"
)

// One instance-wide pool for delegated model execution. A configured reduction
// only constrains future admissions; existing owners retain their slots.
// The zero value has the default capacity, including before app initialization.
type subagentSlotPool struct {
	mu      sync.Mutex
	limit   int
	inUse   int
	waiters list.List // *subagentSlotWaiter, FIFO by arrival at the pool
}

type subagentSlotWaiter struct {
	ready chan struct{}
	entry *list.Element
}

func (p *subagentSlotPool) setLimit(limit int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.limit = clampSubagentConcurrency(limit)
	p.admit()
}

// Call while holding p.mu. Reserve a slot before waking its new owner.
func (p *subagentSlotPool) admit() {
	for p.inUse < clampSubagentConcurrency(p.limit) && p.waiters.Len() != 0 {
		entry := p.waiters.Front()
		w := entry.Value.(*subagentSlotWaiter)
		p.waiters.Remove(entry)
		w.entry = nil
		p.inUse++
		close(w.ready)
	}
}

func (p *subagentSlotPool) acquire(ctx context.Context) error {
	p.mu.Lock()
	if err := ctx.Err(); err != nil {
		p.mu.Unlock()
		return err
	}
	if p.waiters.Len() == 0 && p.inUse < clampSubagentConcurrency(p.limit) {
		p.inUse++
		p.mu.Unlock()
		return nil
	}
	w := &subagentSlotWaiter{ready: make(chan struct{})}
	w.entry = p.waiters.PushBack(w)
	p.mu.Unlock()

	select {
	case <-w.ready:
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		p.mu.Lock()
		// A cancelled waiter either remains in the queue or owns a granted
		// slot. Resolve both wake-up paths under the same mutex.
		if w.entry != nil {
			p.waiters.Remove(w.entry)
		} else {
			p.inUse--
		}
		p.admit()
		p.mu.Unlock()
		return err
	}
	return nil
}

func (p *subagentSlotPool) release() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.inUse == 0 {
		panic("release of unowned subagent slot")
	}
	p.inUse--
	p.admit()
}

func (a *App) acquireSubagentSlot(ctx context.Context) error {
	return a.subSlots.acquire(ctx)
}

func (a *App) releaseSubagentSlot() {
	a.subSlots.release()
}
