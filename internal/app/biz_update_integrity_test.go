// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func updateTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateReceiptDetectsChangesAndCrossVersionReuse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.zip")
	updateTestFile(t, path, "downloaded contents")
	if err := saveUpdateReceiptContext(t.Context(), path, "v2.0.0", "Ally-v2.0.0-windows-x64.zip"); err != nil {
		t.Fatal(err)
	}
	if err := verifyUpdateReceipt(path, "v2.0.0", "Ally-v2.0.0-windows-x64.zip"); err != nil {
		t.Fatal(err)
	}
	if err := verifyUpdateReceipt(path, "v3.0.0", "Ally-v3.0.0-windows-x64.zip"); err == nil {
		t.Fatal("cross-version receipt accepted")
	}
	updateTestFile(t, path, "tampered!! contents") // Same byte count, different hash.
	if err := verifyUpdateReceipt(path, "v2.0.0", "Ally-v2.0.0-windows-x64.zip"); err == nil {
		t.Fatal("modified archive accepted")
	}
}

func TestUpdateCheckIgnoresIncompleteStaging(t *testing.T) {
	t.Setenv("ALLY_DATA_DIR", t.TempDir())
	const older, latest = "v2.0.0", "v2.1.0"
	for i, tag := range []string{older, latest} {
		path := updateAssetPath(tag)
		updateTestFile(t, path, "archive")
		if runtime.GOOS != "darwin" {
			path = filepath.Join(updateStagedDir(tag), "Ally.exe")
			updateTestFile(t, path, "staged")
		}
		// An older release can have a newer mtime after a retry or migration.
		when := time.Unix(int64(100-i), 0)
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
	}
	save := func(tag string) {
		t.Helper()
		if err := saveUpdateReceiptContext(t.Context(), updateAssetPath(tag), tag, expectedAssetName(tag)); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		got := new(App).buildUpdateResult(ConfigState{}, latest)
		if got.StagedVersion != want {
			t.Fatalf("staged version %q, want %q", got.StagedVersion, want)
		}
	}
	check("") // Interrupted after download but before writing the receipt.
	save(older)
	check(older)
	save(latest)
	check(latest)
	updateTestFile(t, updateAssetPath(latest), "short")
	check(older)
}

func TestUpdateCheckDoesNotReadvertiseKnownBadArchive(t *testing.T) {
	t.Setenv("ALLY_DATA_DIR", t.TempDir())
	const tag = "v2.1.0"
	path := updateAssetPath(tag)
	updateTestFile(t, path, "archive")
	if runtime.GOOS != "darwin" {
		updateTestFile(t, filepath.Join(updateStagedDir(tag), "Ally.exe"), "staged")
	}
	if err := saveUpdateReceiptContext(t.Context(), path, tag, expectedAssetName(tag)); err != nil {
		t.Fatal(err)
	}
	updateTestFile(t, path, "changed") // Same size; only apply-time hashing can detect it.
	if err := verifyStagedUpdate(tag); err == nil {
		t.Fatal("modified archive accepted")
	}
	if got := new(App).buildUpdateResult(ConfigState{}, tag).StagedVersion; got != "" {
		t.Fatalf("update still marked ready after digest failure: %q", got)
	}
}

func TestUpdateRejectsMagicOnlyExecutablesAndDMGs(t *testing.T) {
	root := t.TempDir()
	pe := filepath.Join(root, "Ally.exe")
	data := make([]byte, 128)
	copy(data, "MZ")
	data[0x3c] = 64
	copy(data[64:], "PE\x00\x00")
	if err := os.WriteFile(pe, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateStagedExecutable(pe); err == nil {
		t.Fatal("header-only PE accepted")
	}
	dmg := filepath.Join(root, "download.dmg")
	data = make([]byte, 1<<20)
	copy(data[len(data)-512:], "koly")
	if err := os.WriteFile(dmg, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateStagedDMG(dmg); err == nil {
		t.Fatal("header-only DMG accepted")
	}
	app := filepath.Join(root, "Ally.app")
	updateTestFile(t, filepath.Join(app, "Contents", "Info.plist"), "invalid metadata")
	data = make([]byte, 64)
	copy(data, []byte{0xfe, 0xed, 0xfa, 0xcf})
	exe := filepath.Join(app, "Contents", "MacOS", "Ally")
	if err := os.MkdirAll(filepath.Dir(exe), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := validateMacUpdateBundle(app, ""); err == nil {
		t.Fatal("header-only app accepted")
	}
}
