// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeDataUpgradeDetectionAndPreparation(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ALLY_DATA_DIR", root)
	a := NewApp()
	if a.NativeDataUpgradePending() {
		t.Fatal("fresh installation shows upgrade")
	}
	if err := os.WriteFile(filepath.Join(root, "native-ui.json"), []byte(`{"appearance":"dark"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if !a.NativeDataUpgradePending() {
		t.Fatal("legacy data not detected")
	}
	if err := a.LockNativeDataDirectory(); err != nil {
		t.Fatal(err)
	}
	if a.globalDB != nil {
		t.Fatal("lock blocked on migration")
	}
	if err := a.PrepareNativeDataUpgrade(t.Context()); err != nil {
		t.Fatal(err)
	}
	if a.NativeDataUpgradePending() {
		t.Fatal("upgrade repeated")
	}
	if a.sessionDB == nil || a.globalDB == nil {
		t.Fatal("storage not prepared")
	}
	if err := a.ShutdownNative(); err != nil {
		t.Fatal(err)
	}
}

func TestNativeDataUpgradeReportsVerifiedProgress(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ALLY_DATA_DIR", root)
	a := NewApp()
	for i := 0; i < 3; i++ {
		ws := filepath.Join(root, fmt.Sprintf("project-%d", i%2))
		if err := a.SaveSession(SessionSnapshot{ID: fmt.Sprintf("legacy-%d", i), Workspace: ws, Title: "Legacy", Messages: []map[string]any{{"role": "user", "content": "hello"}}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.LockNativeDataDirectory(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.ShutdownNative(); err != nil {
			t.Error(err)
		}
	})
	var updates []MigrationProgress
	if err := a.PrepareNativeDataUpgrade(t.Context(), func(p MigrationProgress) { updates = append(updates, p) }); err != nil {
		t.Fatal(err)
	}
	var sessionsDone, databasesDone bool
	var prior MigrationProgress
	for _, p := range updates {
		if p.Done < 0 || p.Done > p.Total || p.Phase == prior.Phase && p.Done < prior.Done {
			t.Fatalf("invalid progress: %+v after %+v", p, prior)
		}
		if p.Phase == MigrationSessions && p.Done == 3 && p.Total == 3 {
			sessionsDone = true
		}
		if p.Phase == MigrationVerifying && p.Done == 3 && p.Total == 3 {
			databasesDone = true
		}
		prior = p
	}
	if !sessionsDone || !databasesDone || prior.Phase != MigrationCleaning {
		t.Fatalf("missing completed phase: %+v", updates)
	}
	entries, err := a.ListSessionIndex()
	if err != nil || len(entries) != 3 || a.NativeDataUpgradePending() {
		t.Fatalf("migration incomplete: %v %v", entries, err)
	}
}
