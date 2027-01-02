// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"ally-dev/internal/tools/pathutil"
	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
	_ "modernc.org/sqlite"
)

const sessionDBVersion = 2
const sessionDBApplicationID = 0x414c4c59 // ALLY

var errUninitializedSessionDatabase = errors.New("workspace database schema not initialized")

// The databases are authoritative; this process-local directory is rebuilt
// from their session metadata at startup, including API bare-ID routing.
type sessionDatabase struct {
	root       string
	mu         sync.RWMutex
	workspaces map[string]*workspaceDatabase
	routes     map[string]databaseSession
	stale      map[string][]*workspaceDatabase
	revision   uint64
	poolMu     sync.Mutex
	warm       []*workspaceDatabase
	opening    singleflight.Group
}

type workspaceDatabase struct {
	path    string
	db      *sql.DB
	writeMu sync.Mutex // one short writer transaction per workspace
}

type databaseParts uint8

const (
	databasePresentation databaseParts = 1 << iota
	databaseModel
	databaseAll = databasePresentation | databaseModel
)

type databaseSaveOptions struct {
	parts         databaseParts
	titleOnly     bool
	importing     bool
	archiveKnown  bool
	archiveDigest [32]byte
}
type databaseSession struct {
	workspace     *workspaceDatabase
	entry         SessionIndexEntry
	epoch         int64
	hasHistory    bool
	verified      bool
	projections   databaseProjectionStates
	archiveKnown  bool
	archiveDigest [32]byte
}

const sessionDatabaseSchema = `
CREATE TABLE workspace_meta (
  singleton INTEGER PRIMARY KEY CHECK(singleton=1), id TEXT NOT NULL UNIQUE, path TEXT NOT NULL
) STRICT;
CREATE TABLE sessions (
  id TEXT PRIMARY KEY, workspace TEXT NOT NULL, title TEXT NOT NULL,
  first_prompt TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  message_count INTEGER NOT NULL, context_tokens INTEGER NOT NULL,
  extra_roots TEXT NOT NULL, snapshot_json TEXT, epoch INTEGER NOT NULL DEFAULT 1, import_verified INTEGER NOT NULL DEFAULT 1
) STRICT;
CREATE INDEX sessions_updated ON sessions(updated_at DESC,id);
CREATE TABLE contexts (
  session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  scope TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 1,
  updated_at INTEGER NOT NULL, state_json TEXT NOT NULL DEFAULT '{}', replay_state BLOB,
  PRIMARY KEY(session_id,scope)
) STRICT;
-- Text bytes may be shared by distinct occurrences, never their identities.
CREATE TABLE texts (
  id INTEGER PRIMARY KEY, session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  digest BLOB NOT NULL, body TEXT NOT NULL,
  UNIQUE(session_id,digest), UNIQUE(session_id,id)
) STRICT;
CREATE TABLE records (
  id INTEGER PRIMARY KEY AUTOINCREMENT, uid TEXT NOT NULL UNIQUE,
  session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  scope TEXT NOT NULL DEFAULT 'main', projection TEXT NOT NULL, seq INTEGER NOT NULL, kind TEXT NOT NULL,
  text_id INTEGER, payload TEXT NOT NULL, payload_version INTEGER NOT NULL DEFAULT 1,
  fingerprint BLOB NOT NULL, recall INTEGER NOT NULL DEFAULT 0,
  purpose TEXT NOT NULL DEFAULT '', resources TEXT NOT NULL DEFAULT '', receipt TEXT NOT NULL DEFAULT '',
  UNIQUE(session_id,scope,projection,seq), UNIQUE(session_id,id),
  FOREIGN KEY(session_id,text_id) REFERENCES texts(session_id,id)
) STRICT;
CREATE INDEX records_text ON records(session_id,text_id);
CREATE TABLE context_items (
  session_id TEXT NOT NULL, scope TEXT NOT NULL, position INTEGER NOT NULL, record_id INTEGER NOT NULL,
  PRIMARY KEY(session_id,scope,position),
  FOREIGN KEY(session_id,scope) REFERENCES contexts(session_id,scope) ON DELETE CASCADE,
  FOREIGN KEY(session_id,record_id) REFERENCES records(session_id,id) ON DELETE CASCADE
) STRICT;
CREATE INDEX context_items_record ON context_items(session_id,record_id);
-- The existing API retains only the latest outcome and bounded idempotency
-- receipts. Preserve that contract without inventing unavailable run history.
CREATE TABLE runs (
  session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
  run_id TEXT NOT NULL, is_current INTEGER NOT NULL, status TEXT NOT NULL DEFAULT '', updated_at INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT '', reply TEXT NOT NULL DEFAULT '',
  input TEXT NOT NULL DEFAULT '', attachments TEXT NOT NULL DEFAULT '[]',
  request_key_hash TEXT, request_digest TEXT,
  CHECK(is_current IN (0,1))
) STRICT;
CREATE INDEX runs_session ON runs(session_id);
CREATE INDEX records_recall ON records(session_id,id DESC) WHERE recall=1;
CREATE INDEX records_model_archive ON records(session_id) WHERE scope='main' AND projection='model' AND kind='user' AND json_extract(payload,'$.name')='ally-archive';
CREATE UNIQUE INDEX runs_current ON runs(session_id) WHERE is_current=1;
CREATE UNIQUE INDEX runs_request_key ON runs(session_id,request_key_hash) WHERE request_key_hash IS NOT NULL;
CREATE VIRTUAL TABLE memory_fts USING fts5(body,purpose,resources,receipt,content='',contentless_delete=1,tokenize='trigram');
CREATE TRIGGER records_memory_delete AFTER DELETE ON records WHEN old.recall=1 BEGIN
  DELETE FROM memory_fts WHERE rowid=old.id;
END;
CREATE VIEW memory_source AS
 SELECT r.id,r.uid,r.session_id,r.seq,r.kind,
 CASE WHEN r.kind='assistant' THEN coalesce(t.body,'') ELSE '' END body,
 r.purpose,r.resources,r.receipt
 FROM records r LEFT JOIN texts t ON t.id=r.text_id WHERE r.recall=1;
`

func sessionWorkspacePath(workspace string) string {
	workspace = pathutil.NormalizeWorkspacePath(workspace)
	if workspace == "" {
		return ""
	}
	if abs, err := filepath.Abs(workspace); err == nil {
		return workspaceHandoffRootKey(filepath.Clean(abs))
	}
	return workspace
}

func sessionWorkspaceKey(workspace string) string {
	return storedWorkspaceKey(sessionWorkspacePath(workspace))
}
func storedWorkspaceKey(workspace string) string {
	sum := sha256.Sum256([]byte(workspace))
	return hex.EncodeToString(sum[:])
}

func openSessionDatabase(root string) (*sessionDatabase, error) {
	return openSessionDatabaseWithProgress(root, nil)
}

func openSessionDatabaseWithProgress(root string, progress *migrationReporter) (*sessionDatabase, error) {
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	s := &sessionDatabase{root: root, workspaces: map[string]*workspaceDatabase{}, routes: map[string]databaseSession{}, stale: map[string][]*workspaceDatabase{}}
	dirs, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	// Independent, metadata-only reads. Avoid batch barriers on slower
	// directories; bound active SQLite caches and merge deterministically.
	// Filter before counting so the displayed denominator is exact.
	workspaces := dirs[:0]
	for _, dir := range dirs {
		if !dir.IsDir() || len(dir.Name()) != 64 {
			continue
		}
		if _, err := hex.DecodeString(dir.Name()); err != nil {
			continue
		}
		workspaces = append(workspaces, dir)
	}
	progress.begin(MigrationWorkspaces, len(workspaces))
	results := make([]workspaceStartupScan, len(workspaces))
	var group errgroup.Group
	group.SetLimit(min(8, runtime.GOMAXPROCS(0)))
	for i, dir := range workspaces {
		group.Go(func() error {
			results[i] = scanWorkspaceIndex(root, dir.Name())
			if results[i].err == nil {
				progress.advance(1)
			}
			return nil
		})
	}
	_ = group.Wait()
	// Own all successfully opened handles before returning a scan/merge error.
	for i, result := range results {
		if result.db != nil {
			s.workspaces[workspaces[i].Name()] = result.db
		}
	}
	for _, result := range results {
		if result.err != nil {
			_ = s.close()
			return nil, result.err
		}
		if err := s.mergeRoutes(result.routes); err != nil {
			_ = s.close()
			return nil, err
		}
	}
	// mergeRoutes already identified older copies while choosing the highest
	// epoch. Only reopen databases that actually need interrupted-move cleanup.
	for id, copies := range s.stale {
		for _, w := range copies {
			if err := w.deleteSession(id); err != nil {
				s.close()
				return nil, err
			}
		}
	}
	clear(s.stale)
	return s, nil
}

type workspaceStartupScan struct {
	db     *workspaceDatabase
	routes []databaseSession
	err    error
}

func scanWorkspaceIndex(root, key string) workspaceStartupScan {
	path := filepath.Join(root, key, "sessions.db")
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return workspaceStartupScan{}
	} else if err != nil {
		return workspaceStartupScan{err: err}
	}
	w, err := openWorkspaceDatabase(path, "", false)
	if errors.Is(err, errUninitializedSessionDatabase) {
		return workspaceStartupScan{}
	}
	if err != nil {
		return workspaceStartupScan{err: fmt.Errorf("open workspace %s: %w", key, err)}
	}
	if storedWorkspaceKey(w.path) != key {
		_ = w.db.Close()
		return workspaceStartupScan{err: fmt.Errorf("workspace database identity does not match directory %s", key)}
	}
	routes, err := readWorkspaceRoutes(w)
	if err != nil {
		_ = w.db.Close()
		return workspaceStartupScan{err: err}
	}
	// Do not retain an idle connection/cache per workspace after this scan.
	w.db.SetMaxIdleConns(0)
	return workspaceStartupScan{db: w, routes: routes}
}

func openWorkspaceDatabase(path, workspace string, create bool) (*workspaceDatabase, error) {
	if create {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
		// SQLite otherwise creates a file using the process umask.
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			if err = f.Close(); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
	}
	db, err := openAllySQLite(path, false, false)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*workspaceDatabase, error) { _ = db.Close(); return nil, err }
	var version, appID int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return fail(err)
	}
	if err = db.QueryRow("PRAGMA application_id").Scan(&appID); err != nil {
		return fail(err)
	}
	if version == 0 && appID == 0 && !create {
		var count int
		if err = db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'").Scan(&count); err != nil {
			return fail(err)
		}
		if count == 0 {
			return fail(errUninitializedSessionDatabase)
		}
	}
	if version == 0 && appID == 0 && create {
		if _, err = db.Exec("PRAGMA auto_vacuum=INCREMENTAL"); err != nil {
			return fail(err)
		}
		tx, e := db.Begin()
		if e != nil {
			return fail(e)
		}
		_, e = tx.Exec(sessionDatabaseSchema)
		if e == nil {
			_, e = tx.Exec("INSERT INTO workspace_meta VALUES(1,?,?)", uuid.NewString(), workspace)
		}
		if e == nil {
			_, e = tx.Exec(fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=%d", sessionDBApplicationID, sessionDBVersion))
		}
		if e == nil {
			e = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
		if e != nil {
			return fail(e)
		}
	} else if appID == sessionDBApplicationID && version == 1 {
		if err = sqliteWrite(db, "workspace schema upgrade", func(tx *sqliteWriteTx) error {
			_, e := tx.Exec("CREATE INDEX IF NOT EXISTS runs_session ON runs(session_id); CREATE INDEX IF NOT EXISTS records_recall ON records(session_id,id DESC) WHERE recall=1; CREATE INDEX IF NOT EXISTS records_model_archive ON records(session_id) WHERE scope='main' AND projection='model' AND kind='user' AND json_extract(payload,'$.name')='ally-archive'; PRAGMA user_version=2")
			return e
		}); err != nil {
			return fail(err)
		}
	} else if version != sessionDBVersion || appID != sessionDBApplicationID {
		return fail(fmt.Errorf("unsupported Ally database identity/version: %d/%d", appID, version))
	}
	var stored string
	if err = db.QueryRow("SELECT path FROM workspace_meta WHERE singleton=1").Scan(&stored); err != nil {
		return fail(err)
	}
	if create && sessionWorkspacePath(stored) != sessionWorkspacePath(workspace) {
		return fail(errors.New("workspace database path identity mismatch"))
	}
	if err = enableAllyWAL(db); err != nil {
		return fail(err)
	}
	if version != sessionDBVersion {
		if _, err = db.Exec("PRAGMA optimize"); err != nil {
			return fail(err)
		}
	}
	return &workspaceDatabase{path: stored, db: db}, nil
}

// Maintain a small global idle-pool budget independently of active queries.
// Eviction closes idle handles immediately; in-flight transactions finish normally.
func (s *sessionDatabase) warmPool(w *workspaceDatabase) {
	if w == nil {
		return
	}
	s.poolMu.Lock()
	defer s.poolMu.Unlock()
	for i, p := range s.warm {
		if p == w {
			copy(s.warm[i:], s.warm[i+1:])
			s.warm[len(s.warm)-1] = w
			return
		}
	}
	w.db.SetMaxIdleConns(1)
	s.warm = append(s.warm, w)
	if len(s.warm) > maxWarmWorkspacePools {
		s.warm[0].db.SetMaxIdleConns(0)
		s.warm = s.warm[1:]
	}
}

func (s *sessionDatabase) workspace(workspace string) (*workspaceDatabase, error) {
	workspace = sessionWorkspacePath(workspace)
	key := storedWorkspaceKey(workspace)
	s.mu.RLock()
	w := s.workspaces[key]
	s.mu.RUnlock()
	if w == nil {
		// Open different databases independently, while callers for the same
		// path share one schema initialization.
		value, err, _ := s.opening.Do(key, func() (any, error) {
			s.mu.RLock()
			existing := s.workspaces[key]
			s.mu.RUnlock()
			if existing != nil {
				return existing, nil
			}
			opened, err := openWorkspaceDatabase(filepath.Join(s.root, key, "sessions.db"), workspace, true)
			if err != nil {
				return nil, err
			}
			s.mu.Lock()
			s.workspaces[key] = opened
			s.mu.Unlock()
			return opened, nil
		})
		if err != nil {
			return nil, err
		}
		w = value.(*workspaceDatabase)
	}
	s.warmPool(w)
	return w, nil
}

func (s *sessionDatabase) close() error {
	var err error
	for _, w := range s.workspaces {
		err = errors.Join(err, w.db.Close())
	}
	return err
}

func readWorkspaceRoutes(w *workspaceDatabase) ([]databaseSession, error) {
	rows, err := w.db.Query(`SELECT s.id,s.workspace,s.title,s.first_prompt,s.created_at,s.updated_at,s.message_count,
	s.context_tokens,s.extra_roots,s.snapshot_json IS NOT NULL,s.epoch,s.import_verified,
	EXISTS(SELECT 1 FROM contexts c WHERE c.session_id=s.id AND c.scope='main') FROM sessions s`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var routes []databaseSession
	for rows.Next() {
		var r databaseSession
		var roots string
		r.workspace = w
		e := &r.entry
		if err := rows.Scan(&e.ID, &e.Workspace, &e.Title, &e.FirstPrompt, &e.CreatedAt, &e.UpdatedAt, &e.MessageCount, &e.ContextTokens, &roots, &e.HasSnapshot, &r.epoch, &r.verified, &r.hasHistory); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(roots), &e.ExtraRoots); err != nil {
			return nil, err
		}
		routes = append(routes, r)
	}
	return routes, rows.Err()
}

func (s *sessionDatabase) mergeRoutes(routes []databaseSession) error {
	for _, r := range routes {
		id, w := r.entry.ID, r.workspace
		if prior, ok := s.routes[id]; ok {
			if prior.epoch == r.epoch {
				return fmt.Errorf("duplicate session ID %s at equal location epoch", id)
			}
			if prior.epoch > r.epoch {
				s.stale[id] = append(s.stale[id], w)
				continue
			}
			s.stale[id] = append(s.stale[id], prior.workspace)
		}
		s.routes[id] = r
	}
	return nil
}

func (s *sessionDatabase) route(id string) (databaseSession, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.routes[id]
	r.entry.ExtraRoots = cloneStringSlice(r.entry.ExtraRoots)
	return r, ok
}

func (s *sessionDatabase) list() ([]SessionIndexEntry, uint64) {
	s.mu.RLock()
	rows := make([]SessionIndexEntry, 0, len(s.routes))
	for _, r := range s.routes {
		e := r.entry
		e.ExtraRoots = cloneStringSlice(e.ExtraRoots)
		rows = append(rows, e)
	}
	revision := s.revision
	s.mu.RUnlock()
	return normalizeSessionIndexEntries(rows), revision
}

func (w *workspaceDatabase) deleteSession(id string) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), sqliteWriteTimeout)
	defer cancel()
	_, err := w.db.ExecContext(ctx, "DELETE FROM sessions WHERE id=?", id)
	return err
}

// A user deletion removes stale move copies before the authoritative row so a
// failed cleanup can never resurrect an older session on the next startup.
func (s *sessionDatabase) deleteSession(id string) error {
	r, ok := s.route(id)
	if !ok {
		return nil
	}
	s.mu.RLock()
	stale := append([]*workspaceDatabase(nil), s.stale[id]...)
	s.mu.RUnlock()
	for _, w := range stale {
		if w != r.workspace {
			if err := w.deleteSession(id); err != nil {
				return err
			}
		}
	}
	s.warmPool(r.workspace)
	if err := r.workspace.deleteSession(id); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.routes, id)
	delete(s.stale, id)
	s.revision++
	s.mu.Unlock()
	return nil
}

func (s *sessionDatabase) readRecord(id string, parts ...databaseParts) (diskSessionRecord, error) {
	r, ok := s.route(id)
	if !ok {
		return diskSessionRecord{}, os.ErrNotExist
	}
	s.warmPool(r.workspace)
	return r.workspace.readRecord(id, parts...)
}

func (w *workspaceDatabase) readRecord(id string, selected ...databaseParts) (diskSessionRecord, error) {
	parts := databaseAll
	if len(selected) > 0 {
		parts = selected[0]
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteReadTimeout)
	defer cancel()
	tx, err := w.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return diskSessionRecord{}, err
	}
	defer tx.Rollback()
	r := diskSessionRecord{Version: sessionRecordVersion}
	if parts&databasePresentation != 0 {
		var envelope sql.NullString
		if err = tx.QueryRowContext(ctx, "SELECT snapshot_json FROM sessions WHERE id=?", id).Scan(&envelope); errors.Is(err, sql.ErrNoRows) {
			return diskSessionRecord{}, os.ErrNotExist
		} else if err != nil {
			return diskSessionRecord{}, err
		}
		if envelope.Valid {
			var snapshot SessionSnapshot
			if err = json.Unmarshal([]byte(envelope.String), &snapshot); err != nil {
				return r, err
			}
			raw, err := readDatabaseRows(ctx, tx, id, "ui")
			if err != nil {
				return r, err
			}
			if err = json.Unmarshal(raw, &snapshot.Messages); err != nil {
				return r, err
			}
			r.Snapshot = &snapshot
		}
	}
	if parts&databaseModel != 0 {
		var state string
		var replay []byte
		err = tx.QueryRowContext(ctx, "SELECT updated_at,state_json,replay_state FROM contexts WHERE session_id=? AND scope='main'", id).Scan(&r.HistoryUpdatedAt, &state, &replay)
		if err == nil {
			r.HasHistory = true
			raw, e := readDatabaseRows(ctx, tx, id, "model")
			if e != nil {
				return r, e
			}
			r.History = raw
			if state != "{}" || len(replay) != 0 {
				r.History, e = restoreDatabaseHistoryState(raw, []byte(state), replay)
				if e != nil {
					return r, e
				}
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return r, err
		}
	}
	if r.Snapshot == nil && !r.HasHistory {
		return r, os.ErrNotExist
	}
	return r, tx.Commit()
}

func readDatabaseRows(ctx context.Context, tx *sql.Tx, id, projection string) (json.RawMessage, error) {
	q := "SELECT r.payload,t.body FROM records r LEFT JOIN texts t ON t.id=r.text_id WHERE r.session_id=? AND r.scope='main' AND r.projection=? ORDER BY r.seq"
	args := []any{id, projection}
	if projection == "model" {
		q = "SELECT r.payload,t.body FROM context_items c JOIN records r ON r.id=c.record_id LEFT JOIN texts t ON t.id=r.text_id WHERE c.session_id=? AND c.scope='main' ORDER BY c.position"
		args = []any{id}
	}
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []byte{'['}
	for rows.Next() {
		var payload string
		var body sql.NullString
		if err = rows.Scan(&payload, &body); err != nil {
			return nil, err
		}
		if len(payload) < 2 || payload[0] != '{' || payload[len(payload)-1] != '}' {
			return nil, errors.New("invalid database record payload")
		}
		if len(out) > 1 {
			out = append(out, ',')
		}
		if body.Valid {
			out = append(out, payload[:len(payload)-1]...)
			if len(payload) > 2 {
				out = append(out, ',')
			}
			out = append(out, []byte(`"content":`)...)
			encoded, e := json.Marshal(body.String)
			if e != nil {
				return nil, e
			}
			out = append(out, encoded...)
			out = append(out, '}')
		} else {
			out = append(out, payload...)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return append(out, ']'), nil
}

func restoreDatabaseHistoryState(history, state json.RawMessage, replay []byte) (json.RawMessage, error) {
	var rows []json.RawMessage
	if err := json.Unmarshal(history, &rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return history, nil
	}
	var first, extra map[string]json.RawMessage
	if err := json.Unmarshal(rows[0], &first); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(state, &extra); err != nil {
		return nil, err
	}
	for k, v := range extra {
		first[k] = v
	}
	if len(replay) > 0 {
		first[protectedModelStateField], _ = json.Marshal(replay)
	}
	raw, err := json.Marshal(first)
	if err != nil {
		return nil, err
	}
	rows[0] = raw
	return json.Marshal(rows)
}

func writeSessionMetadata(tx *sqliteWriteTx, meta SessionIndexEntry, roots string, epoch int64, verified bool) error {
	_, err := tx.Exec(`INSERT INTO sessions(id,workspace,title,first_prompt,created_at,updated_at,message_count,context_tokens,extra_roots,epoch,import_verified)
		VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET workspace=excluded.workspace,title=excluded.title,first_prompt=excluded.first_prompt,created_at=excluded.created_at,updated_at=excluded.updated_at,message_count=excluded.message_count,context_tokens=excluded.context_tokens,extra_roots=excluded.extra_roots,epoch=excluded.epoch,import_verified=excluded.import_verified
 WHERE sessions.workspace IS NOT excluded.workspace OR sessions.title IS NOT excluded.title OR sessions.first_prompt IS NOT excluded.first_prompt OR sessions.created_at IS NOT excluded.created_at OR sessions.updated_at IS NOT excluded.updated_at OR sessions.message_count IS NOT excluded.message_count OR sessions.context_tokens IS NOT excluded.context_tokens OR sessions.extra_roots IS NOT excluded.extra_roots OR sessions.epoch IS NOT excluded.epoch OR sessions.import_verified IS NOT excluded.import_verified`,
		meta.ID, meta.Workspace, meta.Title, meta.FirstPrompt, meta.CreatedAt, meta.UpdatedAt, meta.MessageCount, meta.ContextTokens, roots, epoch, verified)
	return err
}

// A session operation holds its existing per-ID lock in the app. Serialize only
// transactions targeting this database, not normalization or other workspaces.
func (s *sessionDatabase) save(id, workspace string, entry *SessionIndexEntry, record *diskSessionRecord, run *apiRunRecord, options ...databaseSaveOptions) error {
	opt := databaseSaveOptions{parts: databaseAll}
	if len(options) > 0 {
		opt = options[0]
		if opt.parts == 0 {
			opt.parts = databaseAll
		}
	}
	metadataOnly := entry != nil && record == nil && !opt.importing
	old, exists := s.route(id)
	meta := old.entry
	if entry != nil {
		meta = *entry
	} else if !exists {
		now := time.Now().UnixMilli()
		meta = SessionIndexEntry{ID: id, Workspace: workspace, Title: "Session", CreatedAt: now, UpdatedAt: now}
	}
	meta.ID = id
	if record != nil && entry == nil && !exists && record.Snapshot != nil {
		meta = sessionIndexEntryFromSnapshot(*record.Snapshot)
		meta.ID = id
	}
	if exists && entry == nil {
		meta.Workspace = old.entry.Workspace
	}
	if record == nil || opt.parts&databasePresentation == 0 {
		meta.HasSnapshot = exists && old.entry.HasSnapshot
	}
	meta.Workspace = pathutil.NormalizeWorkspacePath(meta.Workspace)
	target, err := s.workspace(meta.Workspace)
	if err != nil {
		return err
	}
	epoch := int64(1)
	if exists {
		epoch = old.epoch
	}
	moved := exists && target != old.workspace
	var copied []movedDatabaseRow
	var prior *databaseRecord
	var priorRevision int64 = 1
	if moved {
		epoch++
		previous, e := old.workspace.readRecord(id)
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
		if record == nil {
			record = &previous
			// The move already copies the context and its revision.
			opt.parts = databasePresentation
		}
		prior, e = prepareDatabaseRecord(previous, databaseModel)
		if e != nil {
			return e
		}
		if prior.hasHistory {
			if e = old.workspace.db.QueryRow("SELECT revision FROM contexts WHERE session_id=? AND scope='main'", id).Scan(&priorRevision); e != nil {
				return e
			}
		}
		copied, e = old.workspace.moveRows(id)
		if e != nil {
			return e
		}
		if run == nil {
			previous, e := old.workspace.readRun(id)
			if e != nil {
				return e
			}
			run = &previous
		}
	}
	var prepared *databaseRecord
	if record != nil {
		prepared, err = prepareDatabaseRecord(*record, opt.parts)
		if err != nil {
			return err
		}
		if opt.parts&databasePresentation != 0 {
			meta.HasSnapshot = record.Snapshot != nil
		}
	}
	roots, err := json.Marshal(meta.ExtraRoots)
	if err != nil {
		return err
	}
	states := old.projections
	if moved {
		states = databaseProjectionStates{}
	}
	target.writeMu.Lock()
	err = sqliteWrite(target.db, "workspace save", func(tx *sqliteWriteTx) error {
		var e error
		if moved {
			if _, e = tx.Exec("DELETE FROM sessions WHERE id=?", id); e != nil {
				return e
			}
		}
		e = writeSessionMetadata(tx, meta, string(roots), epoch, !opt.importing)
		if e != nil {
			return e
		}
		if moved {
			// Preserve stable record identities and compacted archives when
			// a session changes its primary workspace. The target row becomes
			// authoritative only once its whole transaction commits.
			if prior.hasHistory {
				if _, e = tx.Exec("INSERT INTO contexts(session_id,scope,revision,updated_at,state_json,replay_state) VALUES(?,'main',?,?,?,?)", id, priorRevision, prior.updatedAt, prior.state, prior.replay); e != nil {
					return e
				}
			}
			if len(copied) > 0 {
				writer, e := newDatabaseRowWriter(tx)
				if e != nil {
					return e
				}
				defer writer.close()
				for _, r := range copied {
					if e = writer.insert(id, r.scope, r.projection, r.seq, r.row, nil); e != nil {
						return e
					}
				}
			}
		}
		if prepared != nil {
			if e = prepared.write(tx, id, &states); e != nil {
				return e
			}
		}
		// Keep the snapshot envelope consistent with index-only edits without
		// rebuilding conversation rows or advancing the context revision.
		if metadataOnly && meta.HasSnapshot {
			if opt.titleOnly {
				_, e = tx.Exec("UPDATE sessions SET snapshot_json=json_set(snapshot_json,'$.title',?) WHERE id=?", meta.Title, id)
			} else {
				_, e = tx.Exec(`UPDATE sessions SET snapshot_json=json_set(snapshot_json,
					'$.title', ?, '$.workspace', ?, '$.extraRoots', json(?)) WHERE id=?`,
					meta.Title, meta.Workspace, string(roots), id)
			}
			if e != nil {
				return e
			}
		}
		if run != nil {
			if e = writeDatabaseRun(tx, id, *run); e != nil {
				return e
			}
		}
		return nil
	})
	target.writeMu.Unlock()
	if err != nil {
		return err
	}
	hasHistory := old.hasHistory
	archiveKnown, archiveDigest := old.archiveKnown, old.archiveDigest
	if record != nil && opt.parts&databaseModel != 0 {
		hasHistory = len(record.History) != 0
		archiveKnown, archiveDigest = opt.archiveKnown, opt.archiveDigest
	}
	s.mu.Lock()
	s.routes[id] = databaseSession{workspace: target, entry: meta, epoch: epoch, hasHistory: hasHistory, verified: !opt.importing, projections: states, archiveKnown: archiveKnown, archiveDigest: archiveDigest}
	s.revision++
	s.mu.Unlock()
	if moved {
		if err = old.workspace.deleteSession(id); err != nil {
			s.mu.Lock()
			s.stale[id] = append(s.stale[id], old.workspace)
			s.mu.Unlock()
			return fmt.Errorf("session moved; old copy cleanup: %w", err)
		}
	}
	return nil
}

func (s *sessionDatabase) readRun(id string) (apiRunRecord, error) {
	r, ok := s.route(id)
	if !ok {
		return apiRunRecord{}, nil
	}
	s.warmPool(r.workspace)
	return r.workspace.readRun(id)
}

func (w *workspaceDatabase) readRun(id string) (apiRunRecord, error) {
	var r apiRunRecord
	ctx, cancel := context.WithTimeout(context.Background(), sqliteReadTimeout)
	defer cancel()
	rows, err := w.db.QueryContext(ctx, "SELECT run_id,is_current,status,updated_at,error,reply,input,attachments,request_key_hash,request_digest FROM runs WHERE session_id=? ORDER BY rowid", id)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	for rows.Next() {
		var runID, input, attachments, status, runError, reply string
		var updated int64
		var current bool
		var key, digest sql.NullString
		if err = rows.Scan(&runID, &current, &status, &updated, &runError, &reply, &input, &attachments, &key, &digest); err != nil {
			return r, err
		}
		if current {
			r.Outcome = sessionRunOutcome{RunID: runID, Status: status, UpdatedAt: updated, Error: runError, Reply: reply}
			r.Input = input
			if err = json.Unmarshal([]byte(attachments), &r.Attachments); err != nil {
				return r, err
			}
		}
		if key.Valid {
			r.Receipts = append(r.Receipts, apiRunReceipt{Key: key.String, Digest: digest.String, RunID: runID})
		}
	}
	return r, rows.Err()
}

func writeDatabaseRun(tx *sqliteWriteTx, id string, r apiRunRecord) error {
	rows, err := tx.Query("SELECT rowid,run_id,request_key_hash,request_digest FROM runs WHERE session_id=? AND is_current=0 ORDER BY rowid", id)
	if err != nil {
		return err
	}
	var prior []apiRunReceipt
	var seqs []int64
	for rows.Next() {
		var key apiRunReceipt
		var seq int64
		if err = rows.Scan(&seq, &key.RunID, &key.Key, &key.Digest); err != nil {
			break
		}
		prior = append(prior, key)
		seqs = append(seqs, seq)
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return err
	}
	start, keep := retainedWindow(prior, r.Receipts)
	if keep == 0 && len(prior) > 0 {
		if _, err = tx.Exec("DELETE FROM runs WHERE session_id=? AND is_current=0", id); err != nil {
			return err
		}
	} else if keep > 0 {
		if start > 0 {
			if _, err = tx.Exec("DELETE FROM runs WHERE session_id=? AND is_current=0 AND rowid<?", id, seqs[start]); err != nil {
				return err
			}
		}
		if end := start + keep - 1; end < len(prior)-1 {
			if _, err = tx.Exec("DELETE FROM runs WHERE session_id=? AND is_current=0 AND rowid>?", id, seqs[end]); err != nil {
				return err
			}
		}
	}
	if keep < len(r.Receipts) {
		stmt, err := tx.Prepare("INSERT INTO runs(session_id,run_id,is_current,request_key_hash,request_digest) VALUES(?,?,0,?,?)")
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, receipt := range r.Receipts[keep:] {
			if _, err = stmt.ExecContext(tx.ctx, id, receipt.RunID, receipt.Key, receipt.Digest); err != nil {
				return err
			}
		}
	}
	if r.Outcome.RunID == "" {
		_, err = tx.Exec("DELETE FROM runs WHERE session_id=? AND is_current=1", id)
		return err
	}
	attachments, err := json.Marshal(r.Attachments)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO runs(session_id,run_id,is_current,status,updated_at,error,reply,input,attachments) VALUES(?,?,1,?,?,?,?,?,?)
 ON CONFLICT(session_id) WHERE is_current=1 DO UPDATE SET run_id=excluded.run_id,status=excluded.status,updated_at=excluded.updated_at,error=excluded.error,reply=excluded.reply,input=excluded.input,attachments=excluded.attachments
 WHERE runs.run_id IS NOT excluded.run_id OR runs.status IS NOT excluded.status OR runs.updated_at IS NOT excluded.updated_at OR runs.error IS NOT excluded.error OR runs.reply IS NOT excluded.reply OR runs.input IS NOT excluded.input OR runs.attachments IS NOT excluded.attachments`, id, r.Outcome.RunID, r.Outcome.Status, r.Outcome.UpdatedAt, r.Outcome.Error, r.Outcome.Reply, r.Input, string(attachments))
	return err
}

func (s *sessionDatabase) saveRun(id, workspace string, r apiRunRecord) error {
	return s.save(id, workspace, nil, nil, &r)
}

func (a *App) databaseWorkspace(id string) string {
	if a.sessionDB != nil {
		if r, ok := a.sessionDB.route(id); ok {
			return r.entry.Workspace
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if ws := a.sessionWorkspaces[id]; ws != "" {
		return ws
	}
	return a.config.Workspace
}

func (s *sessionDatabase) prompts(id string, limit int) ([]string, error) {
	r, ok := s.route(id)
	if !ok {
		return nil, os.ErrNotExist
	}
	s.warmPool(r.workspace)
	ctx, cancel := context.WithTimeout(context.Background(), sqliteReadTimeout)
	defer cancel()
	rows, err := r.workspace.db.QueryContext(ctx, "SELECT t.body FROM records r JOIN texts t ON t.id=r.text_id WHERE r.session_id=? AND r.scope='main' AND r.projection='ui' AND r.kind='user' AND t.body<>'' ORDER BY r.seq DESC LIMIT ?", id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0, limit)
	for rows.Next() {
		var body string
		if err = rows.Scan(&body); err != nil {
			return nil, err
		}
		out = append(out, body)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

func (s *sessionDatabase) recordIDs(history bool) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []string
	for id, r := range s.routes {
		if history && r.hasHistory || !history && r.entry.HasSnapshot {
			out = append(out, id)
		}
	}
	return out
}
func (s *sessionDatabase) historyModTime(id string) time.Time {
	r, ok := s.route(id)
	if !ok || !r.hasHistory {
		return time.Time{}
	}
	var ms int64
	if r.workspace.db.QueryRow("SELECT updated_at FROM contexts WHERE session_id=? AND scope='main'", id).Scan(&ms) != nil || ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// Stamp only IDs whose committed records and run receipts were read back and
// compared. A committed chunk survives interruption; unverified imports are
// retried from the retained legacy files.
func (s *sessionDatabase) markImported(ids []string) error {
	groups := make(map[*workspaceDatabase][]string)
	for _, id := range ids {
		r, ok := s.route(id)
		if !ok {
			return errors.New("imported session missing")
		}
		groups[r.workspace] = append(groups[r.workspace], id)
	}
	for w, group := range groups {
		s.warmPool(w)
		w.writeMu.Lock()
		err := sqliteWrite(w.db, "verify session imports", func(tx *sqliteWriteTx) error {
			stmt, err := tx.Prepare("UPDATE sessions SET import_verified=1 WHERE id=?")
			if err != nil {
				return err
			}
			defer stmt.Close()
			for _, id := range group {
				result, err := stmt.ExecContext(tx.ctx, id)
				if err != nil {
					return err
				}
				count, err := result.RowsAffected()
				if err != nil {
					return err
				}
				if count != 1 {
					return errors.New("imported session missing")
				}
			}
			return nil
		})
		w.writeMu.Unlock()
		if err != nil {
			return err
		}
		s.mu.Lock()
		for _, id := range group {
			r := s.routes[id]
			r.verified = true
			s.routes[id] = r
		}
		s.mu.Unlock()
	}
	return nil
}
func (s *sessionDatabase) allImportsVerified() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, r := range s.routes {
		if !r.verified {
			return false
		}
	}
	return true
}

// Maintenance is restricted to recently used workspaces, never opens all
// cold databases just to reclaim a handful of pages. Free-page ratios are
// durable across restarts; no transient "deleted" flag is needed.
func (s *sessionDatabase) maintain(ctx context.Context) error {
	s.poolMu.Lock()
	warm := append([]*workspaceDatabase(nil), s.warm...)
	s.poolMu.Unlock()
	for _, w := range warm {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if w.db.Stats().InUse != 0 || !w.writeMu.TryLock() {
			continue
		}
		err := sqliteMaintain(ctx, w.db, true)
		w.writeMu.Unlock()
		if err != nil {
			return err
		}
	}
	return nil
}
