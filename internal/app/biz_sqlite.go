// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"ally-dev/internal/tools/pathutil"
)

const sqliteReadTimeout = 30 * time.Second
const sqliteWriteTimeout = 60 * time.Second
const sqliteSlowWrite = 250 * time.Millisecond
const maxWarmWorkspacePools = 12

// Connection-local parameters must be applied to every physical connection,
// including those created after idle eviction. FULL is intentional: both
// databases contain non-reconstructible user data.
func allySQLiteDSN(path string, global, readOnly bool) string {
	p := filepath.ToSlash(path)
	if pathutil.IsWindows {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	q := u.Query()
	mode := "rw"
	if readOnly {
		mode = "ro"
	}
	q.Set("mode", mode)
	for _, pragma := range []string{"foreign_keys(1)", "busy_timeout(5000)", "synchronous(FULL)", "cache_size(-2000)", "wal_autocheckpoint(1000)"} {
		q.Add("_pragma", pragma)
	}
	limit := 32 << 20
	if global {
		limit = 16 << 20
	}
	q.Add("_pragma", fmt.Sprintf("journal_size_limit(%d)", limit))
	u.RawQuery = q.Encode()
	return u.String()
}

func openAllySQLite(path string, global, readOnly bool) (*sql.DB, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("Ally database must be a regular file")
	}
	db, err := sql.Open("sqlite", allySQLiteDSN(path, global, readOnly))
	if err != nil {
		return nil, err
	}
	if global || readOnly {
		db.SetMaxOpenConns(1)
	} else {
		db.SetMaxOpenConns(3)
	}
	db.SetMaxIdleConns(1)
	if !global {
		db.SetConnMaxIdleTime(30 * time.Second)
	}
	return db, nil
}

func enableAllyWAL(db *sql.DB) error {
	var mode string
	if err := db.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode); err != nil {
		return err
	}
	if mode != "wal" {
		return fmt.Errorf("could not enable WAL: %s", mode)
	}
	return nil
}

// Only writers use this type. Its default methods use the transaction's
// deadline, not context.Background; rows and prepared statements still have
// ordinary database/sql ownership.
type sqliteWriteTx struct {
	*sql.Tx
	ctx context.Context
}

func (t *sqliteWriteTx) Exec(q string, args ...any) (sql.Result, error) {
	return t.Tx.ExecContext(t.ctx, q, args...)
}
func (t *sqliteWriteTx) Query(q string, args ...any) (*sql.Rows, error) {
	return t.Tx.QueryContext(t.ctx, q, args...)
}
func (t *sqliteWriteTx) QueryRow(q string, args ...any) *sql.Row {
	return t.Tx.QueryRowContext(t.ctx, q, args...)
}
func (t *sqliteWriteTx) Prepare(q string) (*sql.Stmt, error) { return t.Tx.PrepareContext(t.ctx, q) }

func sqliteWrite(db *sql.DB, label string, run func(*sqliteWriteTx) error) (err error) {
	start := time.Now()
	defer func() {
		if elapsed := time.Since(start); elapsed >= sqliteSlowWrite || err != nil {
			log.Printf("SQLite %s: %s, error=%v", label, elapsed.Round(time.Millisecond), err)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), sqliteWriteTimeout)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = run(&sqliteWriteTx{tx, ctx}); err != nil {
		return err
	}
	return tx.Commit()
}

func sqliteIntegrity(ctx context.Context, db *sql.DB, fts bool) error {
	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return err
	}
	for rows.Next() {
		var result string
		if err = rows.Scan(&result); err != nil || result != "ok" {
			_ = rows.Close()
			if err != nil {
				return err
			}
			return fmt.Errorf("SQLite integrity check: %s", result)
		}
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var violations int
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil {
		return err
	}
	if violations != 0 {
		return fmt.Errorf("SQLite foreign key violations: %d", violations)
	}
	if fts {
		_, err = db.ExecContext(ctx, "INSERT INTO memory_fts(memory_fts) VALUES('integrity-check')")
	}
	return err
}

func sqliteMaintain(ctx context.Context, db *sql.DB, vacuum bool) error {
	if _, err := db.ExecContext(ctx, "PRAGMA optimize"); err != nil {
		return err
	}
	if vacuum {
		var pages, free int64
		if err := db.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pages); err != nil {
			return err
		}
		if err := db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&free); err != nil {
			return err
		}
		if free >= 512 && (free*10 >= pages || free >= 16384) {
			if _, err := db.ExecContext(ctx, "PRAGMA incremental_vacuum(1024)"); err != nil {
				return err
			}
		}
	}
	// PASSIVE never waits for readers; automatic checkpoint remains enabled.
	var busy, frames, done int
	return db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &done)
}

func sqliteStatementContext(tx any) context.Context {
	if t, ok := tx.(*sqliteWriteTx); ok {
		return t.ctx
	}
	return context.Background()
}
