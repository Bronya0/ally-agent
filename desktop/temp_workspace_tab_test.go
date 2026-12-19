// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui/editor"
)

func TestClosingWorkspaceTabBlocksWhileAnInactiveFileHasPendingChanges(t *testing.T) {
	for _, saving := range []bool{false, true} {
		name := "modified"
		if saving {
			name = "saving"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			key := workspaceKey(root)
			buffer := editor.NewBuffer("original")
			buffer.Set("unsaved edit")
			if saving {
				buffer.MarkSaved()
			}
			hidden := &workspaceFile{Path: "hidden.txt", Editor: &editor.State{Buffer: buffer}, Saving: newViewValue(saving)}
			active := &workspaceFile{Path: "active.txt", Editor: emptyFileEditor()}
			a := &desktop{
				ready: true, page: "plugin:test", prefs: defaultPrefs(),
				tabs:                 []*conversation{{ID: "closed", Workspace: root}, {ID: "kept", Workspace: t.TempDir()}},
				workspaceFiles:       map[string]*workspaceFile{key: active},
				editorDocumentsByTab: map[string]map[string]*workspaceFile{key: {editorDocumentKey(active.Path): active, editorDocumentKey(hidden.Path): hidden}},
			}
			a.detachWorkspaceTab(0)
			if len(a.tabs) != 2 || a.tabs[0].ID != "closed" || len(a.notifications) == 0 {
				t.Fatal("workspace tab closed or did not warn with a pending file")
			}
			if a.editorDocument(editorScope{root: root}, hidden.Path) != hidden || hidden.Editor == nil || hidden.Editor.Buffer != buffer || buffer.String() != "unsaved edit" || buffer.Modified() == saving {
				t.Fatal("closing a workspace discarded an inactive file with pending changes")
			}
		})
	}
}

func TestClosingLastTemporaryWorkspaceTabProtectsPendingFiles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ally-temp-review")
	key := workspaceKey(root)
	buffer := editor.NewBuffer("original")
	buffer.Set("pending edit")
	file := &workspaceFile{Path: "hidden.txt", Editor: &editor.State{Buffer: buffer}}
	a := &desktop{
		ready: true, page: "plugin:test", prefs: defaultPrefs(),
		tabs:                 []*conversation{{ID: "temporary", Workspace: root}, {ID: "other", Workspace: t.TempDir()}},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{key: {editorDocumentKey(file.Path): file}},
	}
	if removed := a.detachWorkspaceTab(0); removed != "" || len(a.tabs) != 2 || len(a.notifications) == 0 {
		t.Fatalf("closed a temporary workspace with pending edits: removed=%q tabs=%d", removed, len(a.tabs))
	}
	buffer.MarkSaved()
	if removed := a.detachWorkspaceTab(0); removed != root || len(a.tabs) != 1 || file.Editor != nil {
		t.Fatalf("saved temporary workspace did not close and release its files: removed=%q tabs=%d", removed, len(a.tabs))
	}
}

func TestClosingOneTabKeepsTheTemporaryWorkspaceOfItsSiblings(t *testing.T) {
	a := &desktop{
		ready: true,
		page:  "plugin:test",
		prefs: defaultPrefs(),
		tabs: []*conversation{
			{ID: "tab-1", Workspace: "ally-temp-shared"},
			{ID: "tab-2", Workspace: "ally-temp-shared"},
			{ID: "tab-3", Workspace: "ally-temp-other"},
		},
	}

	if root := a.detachWorkspaceTab(0); root != "" {
		t.Fatalf("closing a shared tab scheduled deletion of %q", root)
	}
	if len(a.tabs) != 2 || a.tabs[0].ID != "tab-2" {
		t.Fatalf("closing a tab should keep its sibling, tabs = %v", a.tabs)
	}
	if root := a.detachWorkspaceTab(0); root != "ally-temp-shared" {
		t.Fatalf("closing the last shared tab scheduled deletion of %q", root)
	}
	if len(a.tabs) != 1 || a.tabs[0].ID != "tab-3" {
		t.Fatalf("closing the last shared tab should keep the other workspace, tabs = %v", a.tabs)
	}
}
