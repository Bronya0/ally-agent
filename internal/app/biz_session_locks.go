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
	// Non-nil only while startup's deferred retention is pending.
	retentionAccess map[string]bool
}

type sessionRecordLock struct {
	mu   sync.Mutex
	refs int
}

func (l *sessionRecordLocks) beginRetention() {
	l.mu.Lock()
	l.retentionAccess = make(map[string]bool)
	l.mu.Unlock()
}

func (l *sessionRecordLocks) endRetention() {
	l.mu.Lock()
	l.retentionAccess = nil
	l.mu.Unlock()
}

// History-only readers do not otherwise take a record lock.
func (l *sessionRecordLocks) noteRetentionAccess(id string) {
	l.mu.Lock()
	if l.retentionAccess != nil {
		l.retentionAccess[strings.ToLower(strings.TrimSpace(id))] = true
	}
	l.mu.Unlock()
}

func (l *sessionRecordLocks) retentionAccessed(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.retentionAccess[strings.ToLower(strings.TrimSpace(id))]
}

func (l *sessionRecordLocks) lock(id string) func() {
	return l.acquire(id, false)
}

// A retention candidate must never queue ahead of a normal reader/writer or
// delete a record previously loaded this runtime. Claim under the registry
// lock so no other normal access can slip between the check and acquisition.
func (l *sessionRecordLocks) tryRetentionLock(id string) func() {
	return l.acquire(id, true)
}

func (l *sessionRecordLocks) acquire(id string, retention bool) func() {
	// Also serialize case aliases on case-insensitive filesystems.
	key := strings.ToLower(strings.TrimSpace(id))
	l.mu.Lock()
	if retention && (l.retentionAccess[key] || l.entries[key] != nil) {
		l.mu.Unlock()
		return nil
	}
	if !retention && l.retentionAccess != nil {
		l.retentionAccess[key] = true
	}
	if l.entries == nil {
		l.entries = make(map[string]*sessionRecordLock)
	}
	entry := l.entries[key]
	if entry == nil {
		entry = new(sessionRecordLock)
		l.entries[key] = entry
	}
	entry.refs++
	if retention {
		// The entry must be fresh. Acquire it before publishing to readers.
		entry.mu.Lock()
	}
	l.mu.Unlock()

	if !retention {
		entry.mu.Lock()
	}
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
