// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"strings"
	"sync"
)

// Independent session records share only the registry mutex, never their IO.
// Count waiters as well as owners so the entry cannot be replaced while queued.
type sessionRecordLocks struct {
	mu      sync.Mutex
	entries map[string]*sessionRecordLock
}

type sessionRecordLock struct {
	mu   sync.Mutex
	refs int
}

func (l *sessionRecordLocks) lock(id string) func() {
	// Also serialize case aliases on case-insensitive filesystems.
	key := strings.ToLower(strings.TrimSpace(id))
	l.mu.Lock()
	if l.entries == nil {
		l.entries = make(map[string]*sessionRecordLock)
	}
	entry := l.entries[key]
	if entry == nil {
		entry = new(sessionRecordLock)
		l.entries[key] = entry
	}
	entry.refs++
	l.mu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		l.mu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(l.entries, key)
		}
		l.mu.Unlock()
	}
}
