// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
)

const sessionMigrationComplete = "verified-v2\n"

// Temporary migration boundary. Both hosts call this before admitting work.
// The marker is committed only after all imported records have been read back.
// Its pending cleanup plan survives a crash between verification and deletion.
func (a *App) initializeSessionDatabase(ctx context.Context) error {
	if a.sessionDB != nil {
		return nil
	}
	root := filepath.Join(a.AppDataDir(), "workspaces")
	store, err := openSessionDatabase(root)
	if err != nil {
		return err
	}
	marker := filepath.Join(root, "migration-v1.complete")
	var plan migrationCleanup
	raw, err := os.ReadFile(marker)
	if errors.Is(err, os.ErrNotExist) {
		plan, err = captureMigrationSources(a.AppDataDir(), false)
		if err == nil {
			err = a.migrateLegacySessions(ctx, store)
		}
		if err == nil {
			err = verifySessionCleanupPlan(store, plan)
		}
		if err == nil && !store.allImportsVerified() {
			err = errors.New("unverified session import remains")
		}
		if err == nil {
			raw, err = json.Marshal(plan)
			if err == nil {
				err = writeAtomicBytesWithSync(marker, raw, 0600, true)
			}
		}
	} else if err == nil && string(raw) != "verified\n" && string(raw) != sessionMigrationComplete {
		err = json.Unmarshal(raw, &plan)
	}
	if err == nil && !store.allImportsVerified() {
		err = errors.New("unverified session import remains")
	}
	if err == nil {
		err = verifySessionCleanupPlan(store, plan)
	}
	if err == nil {
		err = a.finishMigrationCleanup(ctx, store, plan)
		if err == nil && string(raw) != sessionMigrationComplete {
			err = writeAtomicBytesWithSync(marker, []byte(sessionMigrationComplete), 0600, true)
		}
	}
	if err != nil {
		_ = store.close()
		return fmt.Errorf("session database migration: %w", err)
	}
	a.sessionDB = store
	return nil
}

func (a *App) migrateLegacySessions(ctx context.Context, store *sessionDatabase) error {
	a.sessionIndexMu.Lock()
	entries, err := a.readSessionIndexLocked()
	if err == nil {
		if cache, e := a.sessionIndexCacheLocked(); e != nil {
			err = e
		} else if cache != nil && cache.unreadable != nil {
			err = fmt.Errorf("legacy session index cannot be verified: %w", cache.unreadable)
		}
	}
	a.sessionIndexMu.Unlock()
	if err != nil {
		return err
	}
	entries, _, err = a.reconcileSessionEntries(ctx, entries)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, entry := range entries {
		known[entry.ID] = true
	}
	for _, id := range diskSessionIDs(filepath.Join(a.sessionsDir, "runs"), ".json") {
		if !known[id] {
			entries = append(entries, normalizeSessionIndexEntry(SessionIndexEntry{ID: id, Title: "Session"}))
		}
	}
	for _, entry := range entries {
		if err = ctx.Err(); err != nil {
			return err
		}
		id := entry.ID
		// Verified imports and later live writes must never be overwritten if
		// the marker disappeared, or a previous migration already completed
		// this individual session.
		if existing, ok := store.route(id); ok && existing.verified {
			continue
		}
		record, err := a.readSessionRecord(id)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("session %s: %w", id, err)
		}
		if len(record.History) == 0 {
			history, modified := a.readLegacySessionHistory(id)
			if len(history) != 0 {
				record.History = history
				record.HistoryUpdatedAt = modified
				record.HasHistory = true
			} else if present, e := a.legacySessionHistoryExists(id); present || e != nil {
				return fmt.Errorf("unreadable legacy history: %s", id)
			}
		}
		record.Version = sessionRecordVersion
		if record.Snapshot != nil {
			// The authoritative workspace/index can be newer than an old UI
			// record. Keep both original metadata values for faithful recovery.
			if entry.Workspace == "" {
				entry.Workspace = record.Snapshot.Workspace
			}
		}
		entry.HasSnapshot = record.Snapshot != nil
		run, err := a.readAPIRun(id)
		if err != nil {
			return fmt.Errorf("run %s: %w", id, err)
		}
		var recordPtr *diskSessionRecord
		if record.Snapshot != nil || len(record.History) != 0 {
			recordPtr = &record
		}
		if err = store.save(id, entry.Workspace, &entry, recordPtr, &run, databaseSaveOptions{parts: databaseAll, importing: true}); err != nil {
			return fmt.Errorf("import %s: %w", id, err)
		}
		if recordPtr != nil {
			migrated, e := store.readRecord(id)
			if e != nil {
				return e
			}
			if e = verifyMigratedSession(record, migrated); e != nil {
				return fmt.Errorf("verify %s: %w", id, e)
			}
		}
		got, e := store.readRun(id)
		if e != nil {
			return e
		}
		if !sameDatabaseJSON(run, got) {
			return fmt.Errorf("verify run %s: outcome or receipts differ", id)
		}
		if err = store.markImported(id); err != nil {
			return err
		}
	}
	if !store.allImportsVerified() {
		return errors.New("unverified session import remains")
	}
	return nil
}

func sameDatabaseJSON(a, b any) bool {
	decode := func(value any) (any, error) {
		raw, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var out any
		err = dec.Decode(&out)
		return out, err
	}
	x, e := decode(a)
	y, f := decode(b)
	return e == nil && f == nil && reflect.DeepEqual(x, y)
}

func verifyMigratedSession(old, new diskSessionRecord) error {
	if (old.Snapshot == nil) != (new.Snapshot == nil) || len(old.History) == 0 != (len(new.History) == 0) || old.HistoryUpdatedAt != new.HistoryUpdatedAt {
		return errors.New("record header differs")
	}
	if old.Snapshot != nil {
		x, e := old.presentation()
		y, f := new.presentation()
		if e != nil || f != nil {
			return errors.Join(e, f)
		}
		// nil and empty lists have identical presentation semantics.
		if len(x.Messages) == 0 {
			x.Messages = nil
		}
		if len(y.Messages) == 0 {
			y.Messages = nil
		}
		if !sameDatabaseJSON(x, y) {
			return errors.New("presentation differs")
		}
	}
	if len(old.History) != 0 && !sameDatabaseJSON(old.History, new.History) {
		return errors.New("provider history differs")
	}
	return nil
}

// RunSessionMigration is also available as a standalone maintenance command.
// It never starts the agent, calls a model, or prunes old conversations.
func RunSessionMigration() int {
	attachHeadlessConsole()
	a := NewApp()
	if err := a.acquireRuntimeLock(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer a.runtime.lock.Unlock()
	if err := a.initializeGlobalDatabase(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer a.closeGlobalDatabase()
	a.sessionsDir = filepath.Join(a.AppDataDir(), "sessions")
	a.historiesDir = filepath.Join(a.AppDataDir(), "histories")
	if err := a.initializeSessionDatabase(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer a.sessionDB.close()
	entries, _ := a.sessionDB.list()
	fmt.Printf("Global settings and session migration verified: %d sessions. Verified legacy source files removed.\n", len(entries))
	return 0
}

func (a *App) removeLegacyIndexEntry(id string) error {
	a.sessionIndexMu.Lock()
	defer a.sessionIndexMu.Unlock()
	entries, err := a.readSessionIndexLocked()
	if err != nil {
		return err
	}
	next := slices.DeleteFunc(entries, func(e SessionIndexEntry) bool { return e.ID == id })
	if len(next) == len(entries) {
		return nil
	}
	return a.writeNormalizedSessionIndexLocked(next)
}
