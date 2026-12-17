// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"ally-dev/internal/tools/pathutil"
)

// SetSessionExtraRoots publishes the session's current extra write roots.
//
// The composer calls this before queuing its disk write. The current run,
// including one waiting in ask, must use the new fence immediately.
func (a *App) SetSessionExtraRoots(sessionID string, roots []string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return errors.New("session id is required")
	}
	a.publishSessionExtraRoots(sessionID, roots)
	return nil
}

// SaveSessionExtraRoots updates an existing session's grants without
// rewriting its transcript from the UI's in-memory draft or streaming state.
func (a *App) SaveSessionExtraRoots(sessionID string, roots []string) error {
	if err := a.ensureInitialized(); err != nil {
		return err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return errors.New("session id is required")
	}
	if a.sessionsDir == "" {
		return errors.New("session storage is not initialized")
	}
	roots = normalizeExtraRoots(roots)
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	snapshot, err := readCompressedSessionSnapshot(a.sessionSnapshotPath(sessionID))
	if err == nil {
		snapshot = normalizeSessionSnapshot(snapshot, sessionID)
		snapshot.ExtraRoots = roots
		return a.writeSessionSnapshotLocked(snapshot)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// A legacy/index-only session has no snapshot to patch. Update the index
	// or fail rather than recreating a session that has been deleted.
	entries, err := a.readSessionIndexLocked()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.ID == sessionID {
			entry.ExtraRoots = roots
			return a.upsertSessionIndexLocked(entry)
		}
	}
	return os.ErrNotExist
}

type liveExtraRoots struct {
	roots  []string
	edited bool // An explicit composer edit supersedes any captured request list.
}

// seedSessionExtraRootsLocked publishes the request's list at admission only
// when no explicit edit has taken ownership. The composer can revoke a grant
// after a request captures its config but before the asynchronous start (or
// the API admission's disk write) completes. Never undo that revocation.
func (a *App) seedSessionExtraRootsLocked(sessionID string, roots []string) []string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return roots
	}
	current := a.sessionExtraRoots[sessionID]
	if !current.edited {
		current.roots = normalizeExtraRoots(roots)
		a.sessionExtraRoots[sessionID] = current
	}
	return slices.Clone(current.roots)
}

// publishSessionExtraRoots writes the session's live root list. An empty list is
// a real state ("no extra roots"), not a missing one, so it is stored as such:
// the run path must be able to tell "the user removed every root" from "nothing
// was ever published" (the latter keeps the request's list).
func (a *App) publishSessionExtraRoots(sessionID string, roots []string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	normalized := normalizeExtraRoots(roots)
	a.mu.Lock()
	a.sessionExtraRoots[sessionID] = liveExtraRoots{roots: normalized, edited: true}
	a.mu.Unlock()
}

// cfgWithLiveExtraRoots returns cfg carrying the session's live extra roots.
// Sessions that never published a list keep whatever the request carried.
func (a *App) cfgWithLiveExtraRoots(sessionID string, cfg ConfigState) ConfigState {
	if strings.TrimSpace(sessionID) == "" {
		return cfg
	}
	a.mu.Lock()
	record, ok := a.sessionExtraRoots[sessionID]
	roots := slices.Clone(record.roots)
	a.mu.Unlock()
	if !ok {
		return cfg
	}
	cfg.ExtraRoots = roots
	return cfg
}

// normalizeExtraRoots is the canonical form of an extra-roots list: the fence's
// spelling (slash form), no blanks, no duplicates. Both the live record and the
// turn notice go through it, so "the same roots" is one string — otherwise a
// reordered or re-spelled list would read as a change and inject a notice.
func normalizeExtraRoots(roots []string) []string {
	// 空列表必须是 [] 而不是 nil：通知里要把它序列化成 []，否则「没有附加工作区」
	// 会退化成缺失字段。
	out := make([]string, 0, len(roots))
	seen := make(map[string]bool, len(roots))
	for _, root := range roots {
		root = pathutil.NormalizeWorkspacePath(root)
		if root == "" {
			continue
		}
		root = filepath.ToSlash(filepath.Clean(root))
		if seen[root] {
			continue
		}
		seen[root] = true
		out = append(out, root)
	}
	return out
}
