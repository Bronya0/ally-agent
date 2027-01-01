// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"
	"time"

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
	tt.Advance(150 * time.Millisecond)
	if search := &conv.uiState().Search; !search.Open.Peek() || search.Query != "demo" {
		t.Fatal("Find did not go to the keyboard-selected chat pane")
	}
	tt.Key(0, ui.KeyEscape)
	if conv.uiState().Search.Open.Peek() || conv.CancelRequested || conv.Draft != "draft" || !tt.Focused(locales.Text("消息输入框")) {
		t.Fatal("Escape did not dismiss search and restore the draft without canceling the run")
	}
}

func TestSidePaneResizePreservesContentAndPreferredWidths(t *testing.T) {
	root := t.TempDir()
	conv := &conversation{ID: "pane-widths", Workspace: root, Messages: []map[string]any{{"role": "assistant", "content": "A workspace review."}}}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), explorer: true, tabs: []*conversation{conv}}
	a.prefs.RailExpanded = true
	a.prefs.RailWidth, a.prefs.TreeWidth = 360, 600
	tt := ui.NewTester(a.view, 1920, 720)
	t.Cleanup(tt.Close)
	label := locales.Text("消息输入框")
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Type("keep this draft")
	tt.SetScale(1.5)
	for _, width := range []float32{1920, 900, 1280, 1920} {
		tt.Resize(width, 720)
		header, headerOK := tt.Find(locales.Text("标题栏侧栏区"))
		tree, treeOK := tt.Find(locales.Text("工作区文件列表"))
		input, inputOK := tt.Find(label)
		split, splitOK := tt.AccessByRole(ui.RoleSplitter, locales.Text("导航侧栏宽度"))
		if !headerOK || !treeOK || !inputOK || !splitOK {
			t.Fatal("missing mounted pane")
		}
		if !nearWidth(header.X+header.W, split.Bounds.Center().X) || input.X < header.X+header.W || input.X+input.W > tree.X+1 {
			t.Fatalf("width %.0f: header, divider and chat misaligned: %v / %v / %v / %v", width, header, split.Bounds, input, tree)
		}
		if tree.X-header.W < workspaceMinWidth-2 || input.W < workspaceMinWidth-60 {
			t.Fatalf("width %.0f: side panes squeezed the conversation: input %v, tree %v", width, input, tree)
		}
		if a.prefs.RailWidth != 360 || a.prefs.TreeWidth != 600 {
			t.Fatal("temporary window resize overwrote the chosen side pane widths")
		}
		if width == 1920 && (!nearWidth(header.W, 361) || !nearWidth(tree.W, 600)) {
			t.Fatalf("the large window did not restore the requested widths: %v / %v", header, tree)
		}
		if conv.Draft != "keep this draft" || !tt.Focused(label) {
			t.Fatal("resizing side panes lost the draft or focus")
		}
	}
	// Ordinary drag continues to update the saved width, and the header
	// follows during the same frame rather than after a second rebuild.
	tt.Drag(ui.Point{X: 360, Y: 240}, ui.Point{X: 280, Y: 240})
	header, _ := tt.Find(locales.Text("标题栏侧栏区"))
	if a.prefs.RailWidth >= 360 || !nearWidth(header.W, a.prefs.RailWidth+paneDividerWidth) {
		t.Fatalf("rail drag stopped updating header and preference: %v / %.0f", header, a.prefs.RailWidth)
	}
	before := a.prefs.RailWidth
	if err := tt.Focus(locales.Text("导航侧栏宽度")); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyLeft)
	if a.prefs.RailWidth >= before {
		t.Fatal("keyboard could not resize the navigation divider")
	}
	if err := tt.Focus(locales.Text("文件栏宽度")); err != nil {
		t.Fatal(err)
	}
	before = a.prefs.TreeWidth
	tt.Key(0, ui.KeyRight)
	if a.prefs.TreeWidth == before {
		tt.Key(0, ui.KeyLeft)
	}
	if a.prefs.TreeWidth == before {
		t.Fatal("keyboard could not resize the file divider")
	}
}

func TestNarrowChatEditorSplitKeepsBothPanesUsable(t *testing.T) {
	root := t.TempDir()
	conv := &conversation{ID: "pane-editor", Workspace: root, Messages: []map[string]any{{"role": "assistant", "content": "Review the editor."}}}
	file := &workspaceFile{Path: "file.go", Editor: &editor.State{Buffer: editor.NewBuffer("package demo")}}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), explorer: true, tabs: []*conversation{conv}, workspaceFiles: map[string]*workspaceFile{workspaceKey(root): file}}
	a.prefs.RailExpanded = true
	a.prefs.RailWidth, a.prefs.TreeWidth = 360, 600
	state := a.editorState(editorScopeForTab(conv))
	state.ChatVisible = true
	tt := ui.NewTester(a.view, 1920, 720)
	t.Cleanup(tt.Close)
	tt.Resize(900, 720)
	tree, treeOK := tt.Find(locales.Text("工作区文件列表"))
	input, inputOK := tt.Find(locales.Text("消息输入框"))
	header, headerOK := tt.Find(locales.Text("标题栏侧栏区"))
	if !treeOK || !inputOK || !headerOK {
		t.Fatal("missing pane")
	}
	var editorLeft float32
	for _, control := range tt.AccessAll() {
		if control.Role == ui.RoleSplitter && control.Bounds.Center().X > header.W+2 && control.Bounds.Center().X < tree.X-2 {
			editorLeft = control.Bounds.Center().X
		}
	}
	if editorLeft == 0 || tree.X-editorLeft < 180 || input.W < 200 || input.X+input.W > editorLeft+1 {
		t.Fatalf("editor/chat split collapsed at minimum window width: input=%v editorLeft=%.0f tree=%v", input, editorLeft, tree)
	}
	if state.ChatWidth != chatEditorDefaultWidth {
		t.Fatal("temporary resize overwrote the chat/editor split preference")
	}
	if err := tt.Click(locales.Text("消息输入框")); err != nil {
		t.Fatal(err)
	}
	tt.Type("draft")
	tt.Resize(1920, 720)
	if conv.Draft != "draft" || !tt.Focused(locales.Text("消息输入框")) {
		t.Fatal("restoring the wide split interrupted the chat")
	}
}

func TestRailReservesTreeSpaceOnlyWhileTreeVisible(t *testing.T) {
	conv := &conversation{ID: "pane-route", Workspace: t.TempDir()}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), explorer: true, tabs: []*conversation{conv}}
	a.prefs.RailExpanded = true
	a.prefs.RailWidth = 360
	a.prefs.TreeWidth = 600
	tt := ui.NewTester(a.view, 900, 720)
	t.Cleanup(tt.Close)
	check := func(wide bool) {
		tt.Frame()
		header, ok := tt.Find(locales.Text("标题栏侧栏区"))
		split, splitOK := tt.AccessByRole(ui.RoleSplitter, locales.Text("导航侧栏宽度"))
		if !ok || !splitOK || !nearWidth(header.W, split.Bounds.Center().X) {
			t.Fatalf("header/divider mismatch: %v/%v", header, split)
		}
		if wide && !nearWidth(header.W, 361) || !wide && header.W >= 300 {
			t.Fatalf("rail width for tree visible=%v: %v", !wide, header)
		}
		if a.prefs.RailWidth != 360 || a.prefs.TreeWidth != 600 {
			t.Fatal("route change overwrote saved widths")
		}
	}
	check(false)
	a.explorer = false
	a.publishRoute()
	check(true)
	a.explorer = true
	a.publishRoute()
	check(false)
	a.page = "models"
	a.publishRoute()
	check(true)
	a.page = "chat"
	a.publishRoute()
	check(false)
}
