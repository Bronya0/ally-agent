// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const DefaultWorkspaceSessionLimit = 200

func (cfg ConfigState) SessionRetentionLimit() int {
	if cfg.WorkspaceSessionLimit == nil {
		return DefaultWorkspaceSessionLimit
	}
	return max(0, *cfg.WorkspaceSessionLimit)
}

func retentionWorkspaceKey(workspace string) string {
	if !filepath.IsAbs(workspace) {
		return ""
	}
	key := filepath.Clean(workspace)
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	return key
}

// Only run after the host has drained its writers and stopped admission.
// The complete index is maintained by normal writes and startup reconciliation.
// A skipped old record is an exception to the cap, not a reason to delete a newer one.
func (a *App) pruneWorkspaceSessions(ctx context.Context, protected map[string]bool) {
	a.mu.Lock()
	limit := a.config.SessionRetentionLimit()
	configErr := a.configLoadErr
	fallback := a.configFallback
	a.mu.Unlock()
	if limit == 0 || configErr != nil || fallback || ctx.Err() != nil {
		return
	}
	entries, err := a.ListSessionIndex()
	if err != nil {
		a.logAppError("session retention index read failed", "error", err.Error())
		return
	}
	// Count files, not orphaned or metadata-only index entries. One directory
	// enumeration avoids opening retained snapshots.
	persisted := make(map[string]bool, len(entries))
	for _, id := range a.diskSnapshotSessionIDs() {
		persisted[id] = true
	}
	for _, id := range a.diskHistorySessionIDs() {
		persisted[id] = true
	}
	counts := map[string]int{}
	for _, entry := range entries { // normalized newest-first
		if ctx.Err() != nil {
			return
		}
		key := retentionWorkspaceKey(entry.Workspace)
		if key == "" || !persisted[entry.ID] {
			continue
		}
		counts[key]++
		if counts[key] <= limit || protected[entry.ID] {
			continue
		}
		// Never infer a deletion from metadata alone. Keep unreadable or
		// ambiguous records and records with unsent drafts.
		record, err := a.readSessionRecord(entry.ID)
		if err == nil && record.Snapshot != nil {
			snapshot := record.Snapshot
			if snapshot.ID != entry.ID || retentionWorkspaceKey(snapshot.Workspace) != key ||
				snapshot.UpdatedAt > entry.UpdatedAt || record.HistoryUpdatedAt > entry.UpdatedAt || snapshot.Draft != "" {
				continue
			}
		} else if !entry.HasSnapshot && (errors.Is(err, os.ErrNotExist) || err == nil) {
			// Legacy/model-only records have no separate UI draft. Their
			// workspace is recorded in the index; require readable history.
			if err == nil {
				if !record.HasHistory || len(record.History) == 0 || record.HistoryUpdatedAt > entry.UpdatedAt {
					continue
				}
			} else {
				history, modified := a.readLegacySessionHistory(entry.ID)
				if len(history) == 0 || modified > entry.UpdatedAt {
					continue
				}
			}
		} else {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if err := a.DeleteSession(entry.ID); err != nil {
			a.logAppError("session retention skipped", "sessionId", entry.ID, "error", err.Error())
		}
	}
}
