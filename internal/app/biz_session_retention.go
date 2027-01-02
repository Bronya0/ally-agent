// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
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

const deferredSessionRetentionKey = "deferred_session_retention"

// Record the last clean shutdown's protection set. The next runtime performs
// deletion in an idle background pass, not while closing or starting.
func (a *App) deferSessionRetention(protected map[string]bool) error {
	if a.globalDB == nil {
		return nil
	}
	// A quick open/close may precede the idle pass. Keep the prior protection
	// set until that work has actually been consumed.
	if previous, err := readGlobalSetting(a.globalDB, deferredSessionRetentionKey); err == nil {
		var pending map[string]bool
		if err = json.Unmarshal(previous, &pending); err != nil {
			return err
		}
		for id := range pending {
			protected[id] = true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	raw, err := json.Marshal(protected)
	if err != nil {
		return err
	}
	return sqliteWrite(a.globalDB, "defer session retention", func(tx *sqliteWriteTx) error {
		return writeGlobalSetting(tx, deferredSessionRetentionKey, raw)
	})
}

func (a *App) sessionRetentionIdle() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.stopping && len(a.runs) == 0 && len(a.compactingCancels) == 0
}

// Return false while interrupted work should be retried in a later idle pass.
func (a *App) runDeferredSessionRetention(ctx context.Context) bool {
	if a.globalDB == nil {
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	raw, err := readGlobalSetting(a.globalDB, deferredSessionRetentionKey)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	var protected map[string]bool
	if err == nil {
		err = json.Unmarshal(raw, &protected)
	}
	if err != nil {
		a.logAppError("deferred session retention read failed", "error", err.Error())
		return false
	}
	if !a.pruneWorkspaceSessions(ctx, protected) || ctx.Err() != nil {
		return false
	}
	if _, err = a.globalDB.ExecContext(ctx, "DELETE FROM settings WHERE key=?", deferredSessionRetentionKey); err != nil {
		a.logAppError("deferred session retention completion failed", "error", err.Error())
		return false
	}
	return true
}

// The complete index is maintained by normal writes and startup reconciliation.
// Claim only untouched record locks and keep each lock through validation/delete.
// A skipped old record is an exception to the cap, not a reason to delete a newer one.
func (a *App) pruneWorkspaceSessions(ctx context.Context, protected map[string]bool) bool {
	a.mu.Lock()
	limit := a.config.SessionRetentionLimit()
	configErr := a.configLoadErr
	fallback := a.configFallback
	a.mu.Unlock()
	if ctx.Err() != nil {
		return false
	}
	if limit == 0 || configErr != nil || fallback {
		return true
	}
	entries, err := a.ListSessionIndex()
	if err != nil {
		a.logAppError("session retention index read failed", "error", err.Error())
		return false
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
	deleted := false
	defer func() {
		if deleted {
			a.notifyNativeSessionIndex()
		}
	}()
	for _, entry := range entries { // normalized newest-first
		if ctx.Err() != nil {
			return false
		}
		key := retentionWorkspaceKey(entry.Workspace)
		if key == "" || !persisted[entry.ID] {
			continue
		}
		counts[key]++
		if counts[key] <= limit || protected[entry.ID] {
			continue
		}
		// Yield maintenance if foreground work starts or the cap has been edited.
		a.mu.Lock()
		idle := !a.stopping && len(a.runs) == 0 && len(a.compactingCancels) == 0 &&
			a.config.SessionRetentionLimit() == limit && !a.configFallback && a.configLoadErr == nil
		a.mu.Unlock()
		if !idle {
			return false
		}
		if a.pruneUntouchedSession(ctx, entry, key) {
			deleted = true
		}
	}
	return true
}

func (a *App) pruneUntouchedSession(ctx context.Context, entry SessionIndexEntry, key string) bool {
	unlock := a.sessionRecordsMu.tryRetentionLock(entry.ID)
	if unlock == nil {
		return false
	}
	defer unlock()
	// Recheck the exact index row after claiming the lock: a save may have
	// completed before the inventory was captured in this pass.
	current, found, err := a.sessionIndexEntry(entry.ID)
	if err != nil || !found || current.UpdatedAt != entry.UpdatedAt ||
		retentionWorkspaceKey(current.Workspace) != key || ctx.Err() != nil {
		return false
	}
	// Never infer a deletion from metadata alone. Keep unreadable or
	// ambiguous records and records with unsent drafts.
	record, err := a.readSessionRecord(entry.ID)
	if err == nil && record.Snapshot != nil {
		snapshot := record.Snapshot
		if snapshot.ID != entry.ID || retentionWorkspaceKey(snapshot.Workspace) != key ||
			snapshot.UpdatedAt > entry.UpdatedAt || record.HistoryUpdatedAt > entry.UpdatedAt || snapshot.Draft != "" {
			return false
		}
	} else if !entry.HasSnapshot && (errors.Is(err, os.ErrNotExist) || err == nil) {
		// Legacy/model-only records have no separate UI draft. Their
		// workspace is recorded in the index; require readable history.
		if err == nil {
			if !record.HasHistory || len(record.History) == 0 || record.HistoryUpdatedAt > entry.UpdatedAt {
				return false
			}
		} else {
			history, modified := a.readLegacySessionHistory(entry.ID)
			if len(history) == 0 || modified > entry.UpdatedAt {
				return false
			}
		}
	} else {
		return false
	}
	if ctx.Err() != nil || a.sessionRecordsMu.retentionAccessed(entry.ID) {
		return false
	}
	if err := a.releaseSessionRecord(entry.ID, true, time.Time{}, true); err != nil {
		// A run/compaction or API admission legitimately may win the race.
		if !errors.Is(err, errSessionBusy) && !errors.Is(err, errSessionRunning) && !errors.Is(err, errSessionCompacting) {
			a.logAppError("session retention skipped", "sessionId", entry.ID, "error", err.Error())
		}
		return false
	}
	return true
}
