// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"ally-dev/internal/tools/pathutil"
	"golang.org/x/sync/errgroup"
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
	progress := migrationProgress(ctx)
	store, err := openSessionDatabaseWithProgress(root, progress)
	if err != nil {
		return err
	}
	marker := filepath.Join(root, "migration-v1.complete")
	var plan migrationCleanup
	raw, err := os.ReadFile(marker)
	if errors.Is(err, os.ErrNotExist) {
		progress.begin(MigrationPreparing, 0)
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
	// The index is recency-sorted, often alternating unrelated workspaces.
	// Import grouped by database to retain its SQLite cache and avoid
	// repeatedly closing and checkpointing evicted workspace connections.
	slices.SortStableFunc(entries, func(x, y SessionIndexEntry) int {
		return cmp.Compare(x.Workspace, y.Workspace)
	})
	// Databases are independent. Keep each workspace sequential and bound
	// concurrent import I/O, including durable SQLite commits.
	migrationProgress(ctx).begin(MigrationSessions, len(entries))
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(4)
	for len(entries) > 0 && ctx.Err() == nil {
		n := 1
		for n < len(entries) && entries[n].Workspace == entries[0].Workspace {
			n++
		}
		batch := entries[:n]
		entries = entries[n:]
		group.Go(func() error { return a.migrateWorkspaceSessions(ctx, store, batch) })
	}
	if err := group.Wait(); err != nil {
		return err
	}
	if len(entries) != 0 {
		return ctx.Err()
	}
	if !store.allImportsVerified() {
		return errors.New("unverified session import remains")
	}
	return nil
}

// Bound both records and decoded payload held during a migration transaction;
// exceptional large sessions are imported on their own.
const migrationBatchMax = 8
const migrationBatchBytes = 16 << 20

type migrationSession struct {
	entry    SessionIndexEntry
	record   diskSessionRecord
	run      apiRunRecord
	prepared *databaseRecord
	size     int
}

func (a *App) loadMigrationSession(entry SessionIndexEntry) (migrationSession, error) {
	id := entry.ID
	record, err := a.readSessionRecord(id)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return migrationSession{}, fmt.Errorf("session %s: %w", id, err)
	}
	if len(record.History) == 0 {
		history, modified := a.readLegacySessionHistory(id)
		if len(history) != 0 {
			record.History = history
			record.HistoryUpdatedAt = modified
			record.HasHistory = true
		} else if present, e := a.legacySessionHistoryExists(id); present || e != nil {
			return migrationSession{}, fmt.Errorf("unreadable legacy history: %s", id)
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
		return migrationSession{}, fmt.Errorf("run %s: %w", id, err)
	}
	entry.Workspace = pathutil.NormalizeWorkspacePath(entry.Workspace)
	item := migrationSession{entry: entry, record: record, run: run}
	if record.Snapshot != nil || len(record.History) != 0 {
		prepared, err := prepareDatabaseRecord(record, databaseAll)
		if err != nil {
			return migrationSession{}, fmt.Errorf("prepare import %s: %w", id, err)
		}
		item.prepared = prepared
		item.size = len(record.History) + len(prepared.state) + len(prepared.replay)
		if env, ok := prepared.snapshot.(string); ok {
			item.size += len(env)
		}
		for _, rows := range [][]databaseRow{prepared.ui, prepared.model} {
			for _, r := range rows {
				item.size += 256 + len(r.payload) + len(r.body) + len(r.purpose) + len(r.resources) + len(r.receipt)
			}
		}
	}
	return item, nil
}

func (a *App) migrateWorkspaceSessions(ctx context.Context, store *sessionDatabase, entries []SessionIndexEntry) error {
	progress := migrationProgress(ctx)
	var pending []migrationSession
	var bytes int
	flush := func() error {
		if len(pending) == 0 {
			return nil
		}
		if err := store.importFreshSessions(pending); err != nil {
			return err
		}
		if err := verifyMigrationBatch(store, pending); err != nil {
			return err
		}
		progress.advance(len(pending))
		clear(pending)
		pending = pending[:0]
		bytes = 0
		return nil
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		existing, exists := store.route(entry.ID)
		// Never overwrite individually verified imports or newer live writes.
		if exists && existing.verified {
			progress.advance(1)
			continue
		}
		item, err := a.loadMigrationSession(entry)
		if err != nil {
			return err
		}
		if len(pending) > 0 && (exists || pending[0].entry.Workspace != item.entry.Workspace || len(pending) == migrationBatchMax || bytes+item.size > migrationBatchBytes) {
			if err := flush(); err != nil {
				return err
			}
		}
		if exists {
			// Recover an interrupted import using the normal save/move path.
			var record *diskSessionRecord
			if item.prepared != nil {
				record = &item.record
			}
			if err := store.save(entry.ID, item.entry.Workspace, &item.entry, record, &item.run, databaseSaveOptions{parts: databaseAll, importing: true}); err != nil {
				return err
			}
			if err := verifyMigrationBatch(store, []migrationSession{item}); err != nil {
				return err
			}
			progress.advance(1)
			continue
		}
		pending = append(pending, item)
		bytes += item.size
	}
	return flush()
}

// Commit raw imports first, then verify actual committed rows. A failed
// verification never stamps the batch or permits deletion of legacy files.
func verifyMigrationBatch(store *sessionDatabase, batch []migrationSession) error {
	verified := make([]string, 0, len(batch))
	for _, item := range batch {
		id, record, run := item.entry.ID, item.record, item.run
		if record.Snapshot != nil || len(record.History) != 0 {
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
		verified = append(verified, id)
	}
	return store.markImported(verified)
}

func (s *sessionDatabase) importFreshSessions(batch []migrationSession) error {
	target, err := s.workspace(batch[0].entry.Workspace)
	if err != nil {
		return err
	}
	routes := make([]databaseSession, len(batch))
	target.writeMu.Lock()
	err = sqliteWrite(target.db, "workspace migration batch", func(tx *sqliteWriteTx) error {
		for i, item := range batch {
			meta := item.entry
			roots, err := json.Marshal(meta.ExtraRoots)
			if err != nil {
				return err
			}
			if err := writeSessionMetadata(tx, meta, string(roots), 1, false); err != nil {
				return err
			}
			route := databaseSession{workspace: target, entry: meta, epoch: 1}
			if item.prepared != nil {
				if err := item.prepared.write(tx, meta.ID, &route.projections); err != nil {
					return err
				}
				route.hasHistory = item.prepared.hasHistory
			}
			if err := writeDatabaseRun(tx, meta.ID, item.run); err != nil {
				return err
			}
			routes[i] = route
		}
		return nil
	})
	target.writeMu.Unlock()
	if err != nil {
		return err
	}
	s.mu.Lock()
	for _, route := range routes {
		s.routes[route.entry.ID] = route
	}
	s.revision += uint64(len(routes))
	s.mu.Unlock()
	return nil
}

func sameDatabaseJSON(a, b any) bool {
	left, err := json.Marshal(a)
	if err != nil {
		return false
	}
	right, err := json.Marshal(b)
	if err != nil {
		return false
	}
	if bytes.Equal(left, right) {
		return true
	}
	decode := func(raw []byte) (any, error) {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var out any
		err := dec.Decode(&out)
		return out, err
	}
	x, e := decode(left)
	y, f := decode(right)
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
