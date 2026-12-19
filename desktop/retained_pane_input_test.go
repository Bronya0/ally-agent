// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestResizedSidePanesKeepToolbarActionsReachable(t *testing.T) {
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), explorer: true,
		tabs: []*conversation{{ID: "chat", Workspace: t.TempDir()}}}
	a.prefs.RailExpanded = true
	const width = 1220
	tt := ui.NewTester(a.view, width, 720)
	t.Cleanup(tt.Close)

	// Drag both dividers inwards without a remount. The panel contents used
	// to keep their original widths and leave these buttons outside the clip.
	rail, tree := a.prefs.RailWidth, a.prefs.TreeWidth
	tt.Drag(ui.Point{X: rail, Y: 240}, ui.Point{X: rail - 60, Y: 240})
	tt.Drag(ui.Point{X: width - tree - 1, Y: 240}, ui.Point{X: width - tree + 99, Y: 240})
	if a.prefs.RailWidth >= rail || a.prefs.TreeWidth >= tree {
		t.Fatal("the dividers did not shrink both side panes")
	}
	if err := tt.Click(locales.Text("搜索") + " · " + locales.Text("工作区")); err != nil || !a.railWSSearch.open {
		t.Errorf("workspace search unreachable after narrowing the rail: %v", err)
	}
	if err := tt.Click(locales.Text("关闭文件栏")); err != nil || a.explorer {
		t.Errorf("file tree close button unreachable after narrowing the pane: %v", err)
	}
}

func TestSplitChatKeyboardFocusRoutesFindAndEscape(t *testing.T) {
	root := t.TempDir()
	conv := &conversation{ID: "chat", Workspace: root, Busy: true}
	file := &workspaceFile{Path: "file.go", Editor: &editor.State{Buffer: editor.NewBuffer("demo")}}
	a := &desktop{ready: true, prefs: defaultPrefs(), page: "chat", explorer: true, tabs: []*conversation{conv},
		workspaceFiles: map[string]*workspaceFile{workspaceKey(root): file}}
	a.editorState(editorScope{root: root}).ChatVisible = true
	tt := ui.NewTester(a.view, 1380, 720)
	t.Cleanup(tt.Close)

	// Enter the composer without a pointer press, as when tabbing from the tree.
	if err := tt.Focus(locales.Text("消息输入框")); err != nil {
		t.Fatal(err)
	}
	tt.Type("draft")
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("demo")
	if search := &conv.uiState().Search; !search.Open.Peek() || search.Query != "demo" {
		t.Fatal("Find did not go to the keyboard-selected chat pane")
	}
	tt.Key(0, ui.KeyEscape)
	if conv.uiState().Search.Open.Peek() || conv.CancelRequested || conv.Draft != "draft" || !tt.Focused(locales.Text("消息输入框")) {
		t.Fatal("Escape did not dismiss search and restore the draft without canceling the run")
	}
}
