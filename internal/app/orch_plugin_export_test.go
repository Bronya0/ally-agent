// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"ally-dev/internal/tools/plugin"
)

func TestPluginExportKeepsDataBackupsOutsideInstallation(t *testing.T) {
	a, info := isolatedPluginApp(t)
	if err := a.PluginStoreSet(info.ID, `{"display":"compact"}`); err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	nested := filepath.Join(info.Dir, "backups", "export.zip")
	if err := a.writePluginExport(info.ID, info.Dir, true, nested); err == nil {
		t.Fatal("allowed a backup inside the directory that is repackaged on export")
	}
	if _, err := os.Stat(filepath.Dir(nested)); !os.IsNotExist(err) {
		t.Fatalf("rejected export changed the installation: %v", err)
	}
	installed := filepath.Join(info.Dir, plugin.PackageName)
	buildDemoPackage(t, installed)
	before, err := os.ReadFile(installed)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.writePluginExport(info.ID, info.Dir, true, installed); err == nil {
		t.Fatal("allowed replacing the original package with a data backup")
	}
	backup := filepath.Join(tmp, "backup.zip")
	if err := a.writePluginExport(info.ID, info.Dir, true, backup); err != nil {
		t.Fatal(err)
	}
	if pkg, err := plugin.InspectPackage(backup); err != nil || !plugin.ContainsFile(pkg.Files, plugin.DataName) {
		t.Fatalf("external backup missing settings: %v, %v", pkg.Files, err)
	}
	plain := filepath.Join(tmp, "plain.zip")
	if err := a.writePluginExport(info.ID, info.Dir, false, plain); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(plain); err != nil || !bytes.Equal(got, before) {
		t.Fatalf("default export no longer matches the original package: %v", err)
	}
}

func TestCopyFilePreservesDestinationOnFailure(t *testing.T) {
	root := t.TempDir()
	dest := filepath.Join(root, "export.zip")
	if err := os.WriteFile(dest, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Opening a directory succeeds on Unix, but copying its contents fails.
	if err := copyFile(t.TempDir(), dest); err == nil {
		t.Fatal("accepted a directory source")
	}
	if data, err := os.ReadFile(dest); err != nil || string(data) != "original" {
		t.Fatalf("failed export changed original: %q, %v", data, err)
	}
	app := &App{}
	if err := app.writePluginExport("demo", filepath.Join(t.TempDir(), "missing"), false, dest); err == nil {
		t.Fatal("accepted packaging a missing plugin directory")
	}
	if data, err := os.ReadFile(dest); err != nil || string(data) != "original" {
		t.Fatalf("failed packaging changed original: %q, %v", data, err)
	}
	source := filepath.Join(root, "source.zip")
	if err := os.WriteFile(source, []byte("replacement"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(source, dest); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(dest); err != nil || string(data) != "replacement" {
		t.Fatalf("successful export content: %q, %v", data, err)
	}
	if err := copyFile(dest, dest); err == nil {
		t.Fatal("accepted copying onto itself")
	}
	if data, err := os.ReadFile(dest); err != nil || string(data) != "replacement" {
		t.Fatalf("self-copy changed original: %q, %v", data, err)
	}
	matches, err := filepath.Glob(filepath.Join(root, ".ally-export-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("temporary exports remain: %v, %v", matches, err)
	}
}
