package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui/editor"
)

func TestExplorerDeleteBlocksDirtyOrSavingEditorsAcrossTabs(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "dir"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "dir", "notes.txt")
	if err := os.WriteFile(path, []byte("saved"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs()}
	first, second := &conversation{ID: "first", Workspace: root}, &conversation{ID: "second", Workspace: root}
	a.appendWorkspaceTab(first)
	a.appendWorkspaceTab(second)
	scope := editorScopeForTab(second)
	file := &workspaceFile{Path: "dir/notes.txt", Editor: &editor.State{Buffer: editor.NewBuffer("saved")}}
	a.installWorkspaceFile(scope, file, nil, 0, nil)
	file.Editor.Buffer.Set("unsaved")
	if a.canDeleteExplorerPath(root, "dir") || a.canDeleteExplorerPath(root, file.Path) {
		t.Fatal("delete accepted a dirty buffer in another tab")
	}
	if !a.canDeleteExplorerPath(root, "directory") {
		t.Fatal("unrelated sibling blocked by prefix")
	}
	// Call the real tree entry only after the preflight has proven it cannot
	// open a native destructive-confirmation dialog.
	a.deleteFileEntry(backend.FileEntry{Path: "dir", Name: "dir", Dir: true})
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "saved" {
		t.Fatalf("blocked delete touched the actual file: %q %v", data, err)
	}
	if len(a.notifications) == 0 || !strings.Contains(a.notifications[len(a.notifications)-1].toast.Title, locales.Text("存在未保存的文件修改")) {
		t.Fatal("no reason given for blocking delete")
	}
	file.Editor.Buffer.Reset("saved")
	file.Saving.Set(true)
	if a.canDeleteExplorerPath(root, "dir") {
		t.Fatal("delete accepted a saving buffer")
	}
	file.Saving.Set(false)
	if !a.canDeleteExplorerPath(root, "dir") {
		t.Fatal("clean file unnecessarily blocked")
	}
}

func TestExplorerDeleteBlocksNestedWorkspaceDirtyEditor(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sub, "notes.txt")
	if err := os.WriteFile(path, []byte("saved"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs()}
	parent, child := &conversation{ID: "parent", Workspace: root}, &conversation{ID: "child", Workspace: sub}
	a.appendWorkspaceTab(parent)
	a.appendWorkspaceTab(child)
	file := &workspaceFile{Path: "notes.txt", Editor: &editor.State{Buffer: editor.NewBuffer("saved")}}
	a.installWorkspaceFile(editorScopeForTab(child), file, nil, 0, nil)
	file.Editor.Buffer.Set("unsaved in child workspace")
	if a.canDeleteExplorerPath(root, "sub") || a.canDeleteExplorerPath(root, "sub/notes.txt") {
		t.Fatal("parent workspace delete accepted dirty file opened in nested workspace")
	}
	if !a.canDeleteExplorerPath(root, "sub-other") {
		t.Fatal("unrelated path blocked")
	}
	file.Editor.Buffer.Reset("saved")
	file.Saving.Set(true)
	if a.canDeleteExplorerPath(root, "sub") {
		t.Fatal("parent delete accepted active child save")
	}
	file.Saving.Set(false)
	if !a.canDeleteExplorerPath(root, "sub") {
		t.Fatal("clean child file blocked delete")
	}
	// Reverse direction: a child workspace can target a file open through its
	// parent's relative path, too.
	parentFile := &workspaceFile{Path: "sub/notes.txt", Editor: &editor.State{Buffer: editor.NewBuffer("saved")}}
	a.installWorkspaceFile(editorScopeForTab(parent), parentFile, nil, 0, nil)
	parentFile.Editor.Buffer.Set("unsaved in parent workspace")
	if a.canDeleteExplorerPath(sub, "notes.txt") {
		t.Fatal("child workspace missed parent's dirty physical file")
	}
}
