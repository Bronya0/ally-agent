// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMigrationCleanupRetriesAndPreservesReplacedSources(t *testing.T) {
	root := t.TempDir()
	writeGlobalFixture(t, root, "config.json", map[string]any{"x": 1})
	writeGlobalFixture(t, root, "mcp.json", map[string]any{"mcpServers": map[string]any{}})
	writeGlobalFixture(t, root, "exported-mcp.json", map[string]any{"x": 1})
	plan, err := captureMigrationSources(root, true)
	if err != nil || len(plan.Files) != 2 {
		t.Fatal(len(plan.Files), err)
	}
	writeGlobalFixture(t, root, "mcp.json", map[string]any{"mcpServers": map[string]any{}, "new": true})
	if err = cleanMigrationSources(root, plan); err == nil {
		t.Fatal("changed source was accepted")
	}
	for _, name := range []string{"config.json", "mcp.json", "exported-mcp.json"} {
		if _, err = os.Stat(filepath.Join(root, name)); err != nil {
			t.Fatal(name, err)
		}
	}
	// Simulate a crash after one verified removal. The durable manifest still
	// references it; a subsequent cleanup must not fail on the missing file.
	writeGlobalFixture(t, root, "mcp.json", map[string]any{"mcpServers": map[string]any{}})
	if err = os.Remove(filepath.Join(root, "config.json")); err != nil {
		t.Fatal(err)
	}
	if err = cleanMigrationSources(root, plan); err != nil {
		t.Fatal(err)
	}
	if err = cleanMigrationSources(root, plan); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(root, "mcp.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(root, "exported-mcp.json")); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationCleanupWaitsForBothDatabases(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ALLY_DATA_DIR", root)
	a := NewApp()
	writeGlobalFixture(t, root, "api.json", apiSettings{Token: "fixture-only"})
	if err := a.acquireRuntimeLock(); err != nil {
		t.Fatal(err)
	}
	defer a.runtime.lock.Unlock()
	if err := a.initializeGlobalDatabase(); err != nil {
		t.Fatal(err)
	}
	defer a.closeGlobalDatabase()
	if err := a.ensureInitialized(); err != nil {
		t.Fatal(err)
	}
	broken := a.sessionSnapshotPath("broken")
	if err := os.MkdirAll(filepath.Dir(broken), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(broken, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.initializeSessionDatabase(t.Context()); err == nil {
		t.Fatal("bad source migrated")
	}
	if _, err := os.Stat(filepath.Join(root, "api.json")); err != nil {
		t.Fatal("global source removed despite session failure", err)
	}
	// Correct the broken file and retry through the same entry point.
	var err error
	if err = os.Remove(broken); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err = a.SaveSession(SessionSnapshot{ID: "broken", Workspace: t.TempDir(), Messages: []map[string]any{{"role": "assistant", "content": "restored"}}}); err != nil {
		t.Fatal(err)
	}
	if err = a.initializeSessionDatabase(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer a.sessionDB.close()
	for _, path := range []string{filepath.Join(root, "api.json"), broken} {
		if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("verified source survived", path, err)
		}
	}
	if got, err := a.LoadSession("broken"); err != nil || len(got.Messages) != 1 {
		t.Fatal(got, err)
	}
}
