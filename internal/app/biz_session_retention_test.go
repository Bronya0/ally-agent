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

func TestWorkspaceSessionRetention(t *testing.T) {
	a := newIsolatedChatTestApp(t)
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
	rows := make([]SessionIndexEntry, 2101)
	for i := range rows {
		rows[i] = SessionIndexEntry{ID: fmt.Sprint(i), Workspace: a.config.Workspace, UpdatedAt: int64(i + 1)}
	}
	a.sessionIndexMu.Lock()
	err := a.writeNormalizedSessionIndexLocked(normalizeSessionIndexEntries(rows))
	a.sessionIndexMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := a.ListSessionIndex()
	if err != nil || len(entries) != len(rows) || entries[len(entries)-1].ID != "0" {
		t.Fatalf("index truncated: %d, %v", len(entries), err)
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

func TestWorkspaceSessionRetentionOnCleanShutdown(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	if err := a.acquireRuntimeLock(); err != nil {
		t.Fatal(err)
	}
	limit := 1
	a.config.WorkspaceSessionLimit = &limit
	for i, id := range []string{"old", "open", "new"} {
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
	if _, err := os.Stat(a.sessionSnapshotPath("old")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old session not removed on shutdown: %v", err)
	}
	for _, id := range []string{"open", "new"} {
		if _, err := os.Stat(a.sessionSnapshotPath(id)); err != nil {
			t.Fatalf("%s was not preserved: %v", id, err)
		}
	}
}
