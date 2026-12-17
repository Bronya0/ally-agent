// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConflictingDotfileKeepsHiddenBasename(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{".gitignore", ".gitignore (2)", "plain.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{".gitignore": ".gitignore (3)", "plain.txt": "plain (2).txt"} {
		if got := filepath.Base(nonConflictingDestPath(dir, name)); got != want {
			t.Errorf("conflict name for %q = %q, want %q", name, got, want)
		}
	}
}

func TestClipboardFilesOnlyPreservesConflictsAndBoundary(t *testing.T) {
	a := newApiTestApp(t)
	root, sourceDir := t.TempDir(), t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sourceDir, "file.txt")
	if err := os.WriteFile(file, []byte("incoming"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "file.txt"), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	request := CopyFilesIntoWorkspaceRequest{TargetDir: "target", Sources: []string{sourceDir, file}, FilesOnly: true}
	result, err := a.copyFilesIntoWorkspaceWithConfig(ConfigState{Workspace: root}, request)
	if err != nil || len(result.Copied) != 1 || len(result.Failed) != 0 || result.Copied[0] != "target/file (2).txt" {
		t.Fatalf("file-only clipboard paste = %+v, %v", result, err)
	}
	for name, want := range map[string]string{"file.txt": "original", "file (2).txt": "incoming"} {
		data, err := os.ReadFile(filepath.Join(target, name))
		if err != nil || string(data) != want {
			t.Fatalf("%s = %q, %v", name, data, err)
		}
	}
	request.TargetDir = "../outside"
	if _, err := a.copyFilesIntoWorkspaceWithConfig(ConfigState{Workspace: root}, request); err == nil {
		t.Fatal("clipboard paste escaped the workspace")
	}
}

func TestCopyDroppedDirectoryResolvesParentAliasesBeforeSelfCheck(t *testing.T) {
	t.Parallel()
	a := newApiTestApp(t)
	base := t.TempDir()
	root := filepath.Join(base, "real")
	for _, rel := range []string{"source/target", "destination"} {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(rel)), 0755); err != nil {
			t.Fatal(err)
		}
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "source", "file.txt"), []byte("contents"), 0600); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(alias, "source")
	cfg := ConfigState{Workspace: root}
	result, err := a.copyFilesIntoWorkspaceWithConfig(cfg, CopyFilesIntoWorkspaceRequest{Sources: []string{source}, TargetDir: "source/target"})
	if err != nil || len(result.Copied) != 0 || len(result.Failed) != 1 || !strings.Contains(result.Failed[0].Error, "cannot copy a directory into itself") {
		t.Fatalf("self-copy through a parent alias was not rejected up front: %+v %v", result, err)
	}
	entries, err := os.ReadDir(filepath.Join(root, "source", "target"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("rejected copy left a recursive partial tree: %v %v", entries, err)
	}
	// Alias spelling alone must not prevent copying into an unrelated directory.
	cfg.Workspace = alias
	result, err = a.copyFilesIntoWorkspaceWithConfig(cfg, CopyFilesIntoWorkspaceRequest{Sources: []string{source}, TargetDir: "destination"})
	if err != nil || len(result.Copied) != 1 || len(result.Failed) != 0 {
		t.Fatalf("valid copy through a parent alias failed: %+v %v", result, err)
	}
	if result.Copied[0] != "destination/source" {
		t.Fatalf("workspace alias leaked into the returned relative path: %q", result.Copied[0])
	}
	data, err := os.ReadFile(filepath.Join(root, "destination", "source", "file.txt"))
	if err != nil || string(data) != "contents" {
		t.Fatalf("copied data changed: %q %v", data, err)
	}
}

func TestExplorerMoveGuardsAndConflicts(t *testing.T) {
	a := newApiTestApp(t)
	root := t.TempDir()
	for _, name := range []string{"src/sub", "dest"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".", "../outside", root} {
		if _, err := a.PrepareExplorerCut(root, name); err == nil {
			t.Fatalf("allowed %q", name)
		}
	}
	dir, err := a.PrepareExplorerCut(root, "src")
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"../outside", "src", "src/sub", root} {
		if _, err := a.MoveExplorerEntry(dir, target, nil); err == nil {
			t.Fatalf("accepted %q", target)
		}
	}
	if got, err := a.MoveExplorerEntry(dir, "", nil); err != nil || got != "src" {
		t.Fatalf("same parent: %q %v", got, err)
	}
	write := func(rel, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, rel), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("src/a.txt", "original")
	write("dest/a.txt", "existing")
	cut, err := a.PrepareExplorerCut(root, "src/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := renameExplorerExclusive(filepath.Join(root, "src/a.txt"), filepath.Join(root, "dest/a.txt")); err == nil {
		t.Fatal("overwrote destination")
	}
	if _, err := a.MoveExplorerEntry(cut, "dest", []string{"dest/a (2).txt"}); err == nil {
		t.Fatal("replaced open buffer")
	}
	if got, err := a.MoveExplorerEntry(cut, "dest", nil); err != nil || got != "dest/a (2).txt" {
		t.Fatalf("move: %q %v", got, err)
	}
	write("src/a.txt", "replacement")
	if _, err := a.MoveExplorerEntry(cut, "dest", nil); err == nil {
		t.Fatal("moved replacement")
	}
	for name, want := range map[string]string{"dest/a.txt": "existing", "dest/a (2).txt": "original", "src/a.txt": "replacement"} {
		if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != want {
			t.Fatalf("%s: %q %v", name, got, err)
		}
	}
}

func TestRenamePathRefusesAnotherEntryForSameFile(t *testing.T) {
	a := newApiTestApp(t)
	for _, tc := range []struct {
		name string
		link func(string, string) error
	}{
		{"symbolic", os.Symlink},
		{"hard", os.Link},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			source := filepath.Join(root, "original.txt")
			alias := filepath.Join(root, "alias.txt")
			if err := os.WriteFile(source, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := tc.link(source, alias); err != nil {
				t.Skipf("links unavailable: %v", err)
			}
			cfg := ConfigState{Workspace: root}
			got, err := a.renamePathWithConfig(cfg, RenamePathRequest{Path: "original.txt", NewName: "alias.txt"})
			if err == nil || toolErrorCode(err) != "E_EXISTS" {
				t.Fatalf("rename onto a different existing entry = %q, %v; want E_EXISTS", got, err)
			}
			for _, p := range []string{source, alias} {
				if data, err := os.ReadFile(p); err != nil || string(data) != "keep" {
					t.Fatalf("%s changed: %q, %v", p, data, err)
				}
			}
		})
	}
}

func TestExplorerUsesExactSelectedPaths(t *testing.T) {
	a := newApiTestApp(t)
	root, incoming := t.TempDir(), t.TempDir()
	for _, name := range []string{"docs", " docs"} {
		if err := os.Mkdir(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name, "note.txt"), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	renamed, err := a.RenamePath(RenamePathRequest{Workspace: root, Path: " docs/note.txt", NewName: "new.txt"})
	if err != nil || renamed != " docs/new.txt" {
		t.Errorf("rename selected the wrong entry: %q, %v", renamed, err)
	}
	for rel, want := range map[string]string{"docs/note.txt": "docs", " docs/new.txt": " docs"} {
		if got, err := os.ReadFile(filepath.Join(root, rel)); err != nil || string(got) != want {
			t.Errorf("%q = %q, %v", rel, got, err)
		}
	}

	// A non-breaking space is a valid filename suffix even on Windows.
	source := filepath.Join(incoming, "report.txt")
	for _, suffix := range []string{"", "\u00a0"} {
		if err := os.WriteFile(source+suffix, []byte("report"+suffix), 0600); err != nil {
			t.Fatal(err)
		}
	}
	result, err := a.CopyFilesIntoWorkspace(CopyFilesIntoWorkspaceRequest{
		Workspace: root, TargetDir: " docs", Sources: []string{source + "\u00a0"},
	})
	if err != nil || len(result.Copied) != 1 || result.Copied[0] != " docs/report.txt\u00a0" {
		t.Fatalf("copy selected a different file or destination: %+v, %v", result, err)
	}
	if got, err := os.ReadFile(filepath.Join(root, result.Copied[0])); err != nil || string(got) != "report\u00a0" {
		t.Fatalf("copied %q, %v", got, err)
	}
}
