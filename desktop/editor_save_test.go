// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/ui/editor"
)

func TestEditorSaveSnapshotTracksOnlyWrittenText(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	root := t.TempDir()
	const filename = "sample.txt"
	path := filepath.Join(root, filename)
	const original = "\xef\xbb\xbfalpha\r\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	read := func() backend.WorkspaceFileContent {
		t.Helper()
		snap, err := a.core.ReadWorkspaceFileAt(backend.WorkspacePathRequest{Workspace: root, Path: filename})
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	initial := read()
	buffer := editor.NewBuffer(initial.Content)
	file := &workspaceFile{Path: filename, Version: initial.Version, Editor: &editor.State{Buffer: buffer}}
	buffer.Edit(editor.Edit{Start: 0, End: 5, Text: "ALPHA"})
	post := make(chan func(), 1)
	save := func() {
		t.Helper()
		a.saveWorkspaceFileAsync(editorScope{root: root}, file, func(fn func()) { post <- fn })
		if !file.Saving.Peek() || !file.Editor.ReadOnly {
			t.Fatal("pending save did not lock the editor")
		}
	}
	complete := func() {
		t.Helper()
		select {
		case fn := <-post:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("save did not finish")
		}
		if file.Saving.Peek() || file.Editor.ReadOnly {
			t.Fatal("save did not unlock the editor")
		}
	}
	save()
	// A correction or joined edit received while the save is pending must
	// not be written accidentally or folded into the saved undo step.
	buffer.EditJoined(editor.Edit{Start: 5, End: 5, Text: "!"})
	complete()
	if data, err := os.ReadFile(path); err != nil || string(data) != "\xef\xbb\xbfALPHA\r\n" {
		t.Fatalf("save must keep captured text, BOM and CRLF: %q, %v", data, err)
	}
	if file.Version == initial.Version || file.Version != read().Version || buffer.String() != "ALPHA!\n" || !buffer.Modified() {
		t.Fatal("save completion lost the later edit or its dirty state")
	}
	if !buffer.Undo() || buffer.String() != "ALPHA\n" || buffer.Modified() {
		t.Fatalf("undo to the saved snapshot must be clean: text=%q modified=%t", buffer.String(), buffer.Modified())
	}
	if !buffer.Redo() || buffer.String() != "ALPHA!\n" || !buffer.Modified() {
		t.Fatal("redo must restore the unsaved edit")
	}

	save()
	// A stale completion must not update a different buffer, even if its
	// current text happens to match the requested save.
	replacement := editor.NewBuffer("replacement baseline")
	replacement.Set(buffer.String())
	file.Editor = &editor.State{Buffer: replacement}
	file.Version = "replacement-version"
	complete()
	if !replacement.Modified() || file.Version != "replacement-version" || replacement.String() != "ALPHA!\n" {
		t.Fatal("stale save completion affected the replacement editor")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "\xef\xbb\xbfALPHA!\r\n" {
		t.Fatalf("in-flight save no longer reached its original file: %q, %v", data, err)
	}
}
