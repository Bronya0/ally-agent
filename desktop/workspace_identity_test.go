// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui/editor"
)

func TestWorkspaceKeyCasePolicy(t *testing.T) {
	parent := t.TempDir()
	upper := filepath.Join(parent, "Project")
	lower := filepath.Join(parent, "project")
	for _, tt := range []struct {
		goos string
		same bool
	}{{"windows", true}, {"darwin", true}, {"linux", false}} {
		t.Run(tt.goos, func(t *testing.T) {
			key := workspaceKeyForOS(upper, tt.goos)
			if same := key == workspaceKeyForOS(lower, tt.goos); same != tt.same {
				t.Fatalf("case-only roots match = %v; want %v", same, tt.same)
			}
			if key != workspaceKeyForOS(upper+string(filepath.Separator), tt.goos) {
				t.Fatal("a trailing separator changed the workspace identity")
			}
		})
	}
}

func TestCaseDistinctLinuxWorkspacesKeepTheirOwnEditorAndHistory(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the desktop intentionally folds case on Windows and macOS")
	}
	parent := t.TempDir()
	first, second := filepath.Join(parent, "Project"), filepath.Join(parent, "project")
	for _, dir := range []string{first, second} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	a := &desktop{page: "chat", tabs: []*conversation{{ID: "upper", Workspace: first}, {ID: "lower", Workspace: second}}}
	upper := &workspaceFile{Path: "README.md", Editor: &editor.State{Buffer: editor.NewBuffer("upper")}}
	lower := &workspaceFile{Path: "README.md", Editor: &editor.State{Buffer: editor.NewBuffer("lower")}}
	a.activateWorkspaceTab(0)
	a.installWorkspaceFile(editorScope{root: first}, upper, nil, 0, nil)
	a.activateWorkspaceTab(1)
	if a.activeFile() != nil {
		t.Fatal("the second workspace inherited the first workspace's editor")
	}
	a.installWorkspaceFile(editorScope{root: second}, lower, nil, 0, nil)
	if a.activeFile() != lower {
		t.Fatal("the second workspace did not show its own document")
	}
	a.activateWorkspaceTab(0)
	if a.activeFile() != upper {
		t.Fatal("the first workspace lost its original document on switch")
	}
	if got := a.workspaceHistoryRoots(); !slices.Equal(got, []string{first, second}) {
		t.Fatalf("workspace history = %q, want both case-distinct workspaces", got)
	}
}
