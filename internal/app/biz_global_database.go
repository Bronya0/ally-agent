// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ally-dev/internal/tools/read"
)

const globalDatabaseName = "ally.db"
const globalDatabaseID = 0x414C4C47
const globalDatabaseVersion = 2

// Settings are low-volume, opaque module documents. Their existing typed
// validators and merge rules remain authoritative. Workloads with independent
// records have their own tables. No global session or message data lives here.
const globalDatabaseSchema = `
CREATE TABLE settings (
 key TEXT PRIMARY KEY NOT NULL,
 value TEXT NOT NULL CHECK(json_valid(value) AND json_type(value)='object'),
 updated_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TABLE scheduled_tasks (
 id TEXT PRIMARY KEY NOT NULL,
 value TEXT NOT NULL CHECK(json_valid(value) AND json_type(value,'$.id')='text' AND json_extract(value,'$.id')=id)
) STRICT, WITHOUT ROWID;
CREATE TABLE heartbeat_config (
 singleton INTEGER PRIMARY KEY CHECK(singleton=1),
 minutes INTEGER NOT NULL CHECK(minutes>0)
) STRICT;
CREATE TABLE heartbeat_models (
 model_key TEXT PRIMARY KEY NOT NULL,
 position INTEGER NOT NULL UNIQUE CHECK(position>=0),
 latency_ms INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
CREATE TABLE heartbeat_samples (
 model_key TEXT NOT NULL REFERENCES heartbeat_models(model_key) ON DELETE CASCADE,
 seq INTEGER NOT NULL CHECK(seq>=0),
 sampled_at INTEGER NOT NULL CHECK(sampled_at>=0),
 available INTEGER NOT NULL CHECK(available IN (0,1)),
 PRIMARY KEY(model_key,seq)
) STRICT, WITHOUT ROWID;
CREATE TABLE token_usage (
 day TEXT NOT NULL,
 seq INTEGER NOT NULL CHECK(seq>=0),
 ts INTEGER NOT NULL,
 model TEXT NOT NULL,
 workspace TEXT NOT NULL,
 session_id TEXT NOT NULL,
 run_id TEXT NOT NULL,
 input_tokens INTEGER NOT NULL CHECK(input_tokens>=0),
 output_tokens INTEGER NOT NULL CHECK(output_tokens>=0),
 cache_hit_tokens INTEGER NOT NULL CHECK(cache_hit_tokens>=0),
 cache_miss_tokens INTEGER NOT NULL CHECK(cache_miss_tokens>=0),
 cache_write_tokens INTEGER NOT NULL CHECK(cache_write_tokens>=0),
 requests INTEGER NOT NULL CHECK(requests>0),
 PRIMARY KEY(day,seq)
) STRICT, WITHOUT ROWID;
`

// The frontend and existing API/MCP helpers have path-based interfaces. Share
// the runtime's single database handle rather than reopening a pool per write.
// Only runtimes holding the directory lock may publish a writable connection.
var globalDatabaseHandles = struct {
	sync.RWMutex
	stores map[string]*sql.DB
}{stores: map[string]*sql.DB{}}

func globalDatabasePath(root string) string {
	p, err := filepath.Abs(filepath.Join(root, globalDatabaseName))
	if err != nil {
		return filepath.Join(root, globalDatabaseName)
	}
	return p
}

func activeGlobalDatabase(root string) *sql.DB {
	globalDatabaseHandles.RLock()
	defer globalDatabaseHandles.RUnlock()
	return globalDatabaseHandles.stores[globalDatabasePath(root)]
}

func globalDatabaseDSN(path string, readOnly bool) string { return allySQLiteDSN(path, true, readOnly) }

func verifyGlobalDatabaseIdentity(db *sql.DB) error {
	var version, id int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if err := db.QueryRow("PRAGMA application_id").Scan(&id); err != nil {
		return err
	}
	if (version != globalDatabaseVersion && version != 1) || id != globalDatabaseID {
		return fmt.Errorf("unsupported Ally global database identity/version: %d/%d", id, version)
	}
	return nil
}

func openGlobalDatabase(root string) (*sql.DB, error) {
	path := globalDatabasePath(root)
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		if err = f.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("global database must be a regular file")
	}
	if err = os.Chmod(path, 0600); err != nil {
		return nil, err
	}
	db, err := openAllySQLite(path, true, false)
	if err != nil {
		return nil, err
	}
	// Small, brief transactions serialize the few independent global writers.
	// This does not serialize any workspace session writes.
	fail := func(e error) (*sql.DB, error) { _ = db.Close(); return nil, e }
	var version, id int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return fail(err)
	}
	if err = db.QueryRow("PRAGMA application_id").Scan(&id); err != nil {
		return fail(err)
	}
	if version == 0 && id == 0 {
		var count int
		if err = db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'").Scan(&count); err != nil {
			return fail(err)
		}
		if count != 0 {
			return fail(errors.New("unrecognized existing global database"))
		}
		if _, err = db.Exec("PRAGMA auto_vacuum=INCREMENTAL"); err != nil {
			return fail(err)
		}
		// Schema, copied records and completion identity are committed together.
		// A crash or a malformed source leaves nothing imported; retry is safe.
		if err = migrateGlobalDatabase(db, root); err != nil {
			return fail(err)
		}
	} else if err = verifyGlobalDatabaseIdentity(db); err != nil {
		return fail(err)
	} else if version == 1 {
		if err = sqliteWrite(db, "global schema upgrade", func(tx *sqliteWriteTx) error { _, e := tx.Exec("PRAGMA user_version=2"); return e }); err != nil {
			return fail(err)
		}
	}
	if err = enableAllyWAL(db); err != nil {
		return fail(err)
	}
	if version != globalDatabaseVersion {
		if _, err = db.Exec("PRAGMA optimize"); err != nil {
			return fail(err)
		}
	}
	return db, nil
}

func (a *App) initializeGlobalDatabase() error {
	if a.globalDB != nil {
		return nil
	}
	if a.runtime.lock == nil {
		return errors.New("global database requires the data directory lock")
	}
	root := a.AppDataDir()
	db, err := openGlobalDatabase(root)
	if err != nil {
		return fmt.Errorf("open global database: %w", err)
	}
	globalDatabaseHandles.Lock()
	globalDatabaseHandles.stores[globalDatabasePath(root)] = db
	globalDatabaseHandles.Unlock()
	a.globalDB = db
	return nil
}

func (a *App) closeGlobalDatabase() error {
	if a.globalDB == nil {
		return nil
	}
	db := a.globalDB
	globalDatabaseHandles.Lock()
	delete(globalDatabaseHandles.stores, globalDatabasePath(a.AppDataDir()))
	globalDatabaseHandles.Unlock()
	a.globalDB = nil
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := sqliteMaintain(ctx, db, true)
	return errors.Join(err, db.Close())
}

var globalDocumentKeys = map[string]string{
	"config.json": "config", "mcp.json": "mcp", "api.json": "api",
	"ssh_clusters.json": "ssh_clusters", "native-ui.json": "native_ui",
}

func readGlobalSetting(db *sql.DB, key string) ([]byte, error) {
	var raw string
	ctx, cancel := context.WithTimeout(context.Background(), sqliteReadTimeout)
	defer cancel()
	err := db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, os.ErrNotExist
	}
	return []byte(raw), err
}

type globalExecer interface {
	Exec(string, ...any) (sql.Result, error)
}

func writeGlobalSetting(db globalExecer, key string, raw []byte) error {
	if !json.Valid(raw) || bytes.TrimSpace(raw)[0] != '{' {
		return errors.New("invalid global setting JSON")
	}
	_, err := db.Exec(`INSERT INTO settings(key,value,updated_at) VALUES(?,?,?)
 ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at WHERE settings.value<>excluded.value`, key, string(raw), time.Now().UnixMilli())
	return err
}

// ReadGlobalDocument preserves the existing frontend/manager document contract.
// After migration the retained legacy files are never consulted, even when a
// setting is absent. Outside runtime a CLI diagnostic can read the committed DB.
func ReadGlobalDocument(path string) ([]byte, error) {
	key, ok := globalDocumentKeys[filepath.Base(path)]
	if !ok {
		return os.ReadFile(path)
	}
	root := filepath.Dir(path)
	if db := activeGlobalDatabase(root); db != nil {
		return readGlobalSetting(db, key)
	}
	dbPath := globalDatabasePath(root)
	if _, err := os.Lstat(dbPath); errors.Is(err, os.ErrNotExist) {
		return os.ReadFile(path)
	} else if err != nil {
		return nil, err
	}
	db, err := openAllySQLite(dbPath, true, true)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if err = verifyGlobalDatabaseIdentity(db); err != nil {
		return nil, err
	}
	return readGlobalSetting(db, key)
}

func globalDocumentMigrated(path string) bool {
	if _, ok := globalDocumentKeys[filepath.Base(path)]; !ok {
		return false
	}
	_, err := os.Lstat(globalDatabasePath(filepath.Dir(path)))
	return !errors.Is(err, os.ErrNotExist)
}

// WriteGlobalDocument keeps file mode only for callers outside a runtime with
// no database (including legacy tests). Once migrated, a missing runtime must
// never accidentally rewrite the legacy copy.
func WriteGlobalDocument(path string, raw []byte) error {
	key, ok := globalDocumentKeys[filepath.Base(path)]
	if ok {
		if db := activeGlobalDatabase(filepath.Dir(path)); db != nil {
			return sqliteWrite(db, "global setting", func(tx *sqliteWriteTx) error { return writeGlobalSetting(tx, key, raw) })
		}
		if globalDocumentMigrated(path) {
			return errors.New("global database is not open for writing")
		}
	}
	if key == "ssh_clusters" {
		return read.SafeWritePreparedFile(path, raw, 0600)
	}
	if key == "native_ui" {
		return read.SafeWriteFile(path, raw, 0600)
	}
	return writeAtomicBytes(path, raw, 0600)
}

func validateGlobalDocument(name string, raw []byte) error {
	raw = bytesTrimUTF8BOM(raw)
	if !json.Valid(raw) || len(bytes.TrimSpace(raw)) == 0 || bytes.TrimSpace(raw)[0] != '{' {
		return errors.New("expected JSON object")
	}
	var target any
	switch name {
	case "config.json":
		target = new(ConfigState)
	case "api.json":
		target = new(apiSettings)
	case "ssh_clusters.json":
		target = new(sshClusterStore)
	case "mcp.json":
		_, err := normalizeMcpConfigJSON(string(raw))
		return err
	default:
		return nil // frontend validates its own typed preferences.
	}
	return json.Unmarshal(raw, target)
}

func migrateGlobalDatabase(db *sql.DB, root string) error {
	plan, err := captureMigrationSources(root, true)
	if err != nil {
		return err
	}
	return sqliteWrite(db, "global legacy migration", func(tx *sqliteWriteTx) error {
		if _, err = tx.Exec(globalDatabaseSchema); err != nil {
			return err
		}
		for name, key := range globalDocumentKeys {
			path := filepath.Join(root, name)
			raw, e := os.ReadFile(path)
			if errors.Is(e, os.ErrNotExist) {
				if _, e = os.Lstat(path); errors.Is(e, os.ErrNotExist) {
					continue
				}
			}
			if e != nil {
				return fmt.Errorf("migrate %s: %w", name, e)
			}
			if e = validateGlobalDocument(name, raw); e != nil {
				return fmt.Errorf("migrate %s: invalid document: %w", name, e)
			}
			raw = bytesTrimUTF8BOM(raw)
			if e = writeGlobalSetting(tx, key, raw); e != nil {
				return e
			}
			var got string
			if e = tx.QueryRow("SELECT value FROM settings WHERE key=?", key).Scan(&got); e != nil {
				return e
			}
			if !bytes.Equal(raw, []byte(got)) {
				return fmt.Errorf("migration verification failed: %s", name)
			}
		}
		if err = migrateGlobalRecords(tx, root); err != nil {
			return err
		}
		if len(plan.Files) > 0 {
			raw, e := json.Marshal(plan)
			if e != nil {
				return e
			}
			if e = writeGlobalSetting(tx, globalMigrationCleanupKey, raw); e != nil {
				return e
			}
		}
		if _, err = tx.Exec(fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=%d", globalDatabaseID, globalDatabaseVersion)); err != nil {
			return err
		}
		return nil
	})
}
