// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSessionDatabaseRetention(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	limit := 2
	a.config.WorkspaceSessionLimit = &limit
	root := a.config.Workspace
	other := filepath.Join(t.TempDir(), "other")
	save := func(id, workspace, draft string, at int64) {
		t.Helper()
		if err := a.SaveSession(SessionSnapshot{
			ID: id, Workspace: workspace, Draft: draft, CreatedAt: at, UpdatedAt: at,
			Messages: []map[string]any{{"role": "assistant", "content": "saved"}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	save("old", root, "", 1)
	save("draft", root, "unsent", 2)
	save("open", root, "", 3)
	save("running", root, "", 4)
	save("new1", root, "", 5)
	save("new2", root, "", 6)
	save("other1", other, "", 1)
	save("other2", other, "", 2)
	save("unknown", "", "", 1)
	a.runSessions["run"] = "running"
	// The old session has both legacy and current records and per-session images.
	if err := os.WriteFile(a.historyDiskPaths("old")[1], []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	imageDir := filepath.Join(a.imagesDir(), imageSessionKey("old"))
	if err := os.MkdirAll(imageDir, 0700); err != nil {
		t.Fatal(err)
	}
	a.pruneWorkspaceSessions(context.Background(), map[string]bool{"open": true})
	if _, err := a.LoadSession("old"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old SQLite session survived retention: %v", err)
	}
	for _, path := range []string{a.sessionSnapshotPath("old"), a.historyDiskPaths("old")[1], imageDir} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("old resource still present: %s, %v", path, err)
		}
	}
	for _, id := range []string{"draft", "open", "running", "new1", "new2", "other1", "other2", "unknown"} {
		if _, err := a.LoadSession(id); err != nil {
			t.Fatalf("protected record %s: %v", id, err)
		}
	}
	rows, err := a.ListSessionIndex()
	if err != nil || len(rows) != 8 {
		t.Fatalf("index count = %d, %v", len(rows), err)
	}
	limit = 0
	save("another", root, "", 7)
	a.pruneWorkspaceSessions(context.Background(), nil)
	if _, err := a.LoadSession("new1"); err != nil {
		t.Fatal("unlimited setting removed a session", err)
	}
}

func TestCompleteSessionIndex(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	w, err := a.sessionDB.workspace(a.config.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	if err = sqliteWrite(w.db, "test seed index", func(tx *sqliteWriteTx) error {
		stmt, err := tx.Prepare("INSERT INTO sessions(id,workspace,title,first_prompt,created_at,updated_at,message_count,context_tokens,extra_roots) VALUES(?,?,?,?,?,?,0,0,'[]')")
		if err != nil {
			return err
		}
		defer stmt.Close()
		for i := range 2101 {
			if _, err = stmt.ExecContext(tx.ctx, fmt.Sprint(i), a.config.Workspace, "", "", i+1, i+1); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = a.sessionDB.close(); err != nil {
		t.Fatal(err)
	}
	a.sessionDB, err = openSessionDatabase(filepath.Join(a.AppDataDir(), "workspaces"))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := a.ListSessionIndex()
	if err != nil || len(rows) != 2101 || rows[0].ID != "2100" || rows[len(rows)-1].ID != "0" {
		t.Fatal("index truncated or misordered", len(rows), err)
	}
}

func TestWorkspaceSessionLimitAPI(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := a.apiMux()
	rec, payload := apiRequest(t, h, "GET", "/api/v1/settings", "", "")
	if got := apiRequireOK(t, rec, payload)["workspaceSessionLimit"]; got != float64(200) {
		t.Fatalf("default = %v", got)
	}
	for _, limit := range []int{12345678, 0, 42} {
		rec, payload = apiRequest(t, h, "PUT", "/api/v1/settings", "", fmt.Sprintf(`{"workspaceSessionLimit":%d}`, limit))
		if got := apiRequireOK(t, rec, payload)["workspaceSessionLimit"]; got != float64(limit) {
			t.Fatalf("limit = %v, want %d", got, limit)
		}
		stored, err := readConfigFile(a.configPath)
		if err != nil || stored.SessionRetentionLimit() != limit {
			t.Fatalf("persisted: %d, %v", stored.SessionRetentionLimit(), err)
		}
	}
	rec, _ = apiRequest(t, h, "PUT", "/api/v1/settings", "", `{"workspaceSessionLimit":-1}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("negative limit accepted: %d", rec.Code)
	}
	rec, payload = apiRequest(t, h, "PUT", "/api/v1/settings", "", `{"llmRetries":1}`)
	if got := apiRequireOK(t, rec, payload)["workspaceSessionLimit"]; got != float64(42) {
		t.Fatalf("omitted limit changed: %v", got)
	}
}

func TestWorkspaceSessionRetentionDeferredUntilIdle(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	if err := a.acquireRuntimeLock(); err != nil {
		t.Fatal(err)
	}
	if err := a.initializeGlobalDatabase(); err != nil {
		t.Fatal(err)
	}
	limit := 1
	a.config.WorkspaceSessionLimit = &limit
	for i, id := range []string{"old", "opened-now", "modified-now", "active-now", "open", "new"} {
		if err := a.SaveSession(SessionSnapshot{ID: id, Workspace: a.config.Workspace, CreatedAt: int64(i + 1), UpdatedAt: int64(i + 1)}); err != nil {
			t.Fatal(err)
		}
	}
	// An index-only placeholder is not a persisted session and cannot evict the newest one.
	if err := a.SaveSessionIndex(SessionIndexEntry{ID: "placeholder", Workspace: a.config.Workspace, UpdatedAt: 10}); err != nil {
		t.Fatal(err)
	}
	if err := a.stopRuntime(5*time.Second, "open"); err != nil {
		t.Fatal(err)
	}
	store, err := openSessionDatabase(filepath.Join(a.AppDataDir(), "workspaces"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := store.route("old"); !ok {
		t.Fatal("old session was deleted during shutdown rather than deferred")
	}
	if err := store.close(); err != nil {
		t.Fatal(err)
	}
	// Start a fresh runtime using the same storage and test configuration.
	b := newAppState(a.AppDataDir())
	b.initialized = true
	b.config, b.configPath = a.config, a.configPath
	b.sessionsDir, b.historiesDir = a.sessionsDir, a.historiesDir
	if err := b.startRuntime(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.stopRuntime(time.Second) })
	if _, ok := b.sessionDB.route("old"); !ok {
		t.Fatal("startup blocked on retention instead of deferring it")
	}
	if _, err := b.LoadSession("opened-now"); err != nil {
		t.Fatal(err)
	}
	if err := b.SaveSession(SessionSnapshot{ID: "modified-now", Workspace: b.config.Workspace, CreatedAt: 3, UpdatedAt: 3}); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	b.runSessions["active-run"] = "active-now"
	b.mu.Unlock()
	// Invoke the exact worker operation without waiting for the timer.
	b.runDeferredSessionRetention(t.Context())
	b.mu.Lock()
	delete(b.runSessions, "active-run")
	b.mu.Unlock()
	if _, ok := b.sessionDB.route("old"); ok {
		t.Fatal("old session not removed during idle retention")
	}
	if _, err := readGlobalSetting(b.globalDB, deferredSessionRetentionKey); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("completed retention was not consumed: %v", err)
	}
	for _, id := range []string{"open", "new", "opened-now", "modified-now", "active-now"} {
		if _, ok := b.sessionDB.route(id); !ok {
			t.Fatalf("%s was not preserved", id)
		}
	}
}
