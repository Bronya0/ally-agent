// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// TestEditorFindTakesTheShortcutWhileAFileIsOpen: the transcript search used to
// open behind the file panel, where it could not be seen until the document was
// closed. With an editor on screen, Ctrl+F belongs to that editor.
func TestEditorFindTakesTheShortcutWhileAFileIsOpen(t *testing.T) {
	workspace := t.TempDir()
	conv := &conversation{ID: "editor-find", Workspace: workspace}
	file := &workspaceFile{Path: "demo.go", Editor: &editor.State{Buffer: editor.NewBuffer("demo demo\n")}}
	a := &desktop{ready: true, page: "chat", explorer: true, tabs: []*conversation{conv}}
	a.workspaceFiles = map[string]*workspaceFile{workspaceKey(workspace): file}

	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.globalShortcuts()

		editor.View(file.Editor).Key("editor-demo").Style(s.Grow(1), s.MinWidth(0))
	}, 900, 500)
	tester.Key(ui.Cmd, ui.KeyF)
	tester.Frame()

	if conv.uiState().Search.Open.Peek() {
		t.Fatal("Ctrl+F opened the transcript search behind the file panel")
	}
	if a.focusValue().Peek() != "" {
		t.Fatalf("focus = %q, want the editor's own find field", a.focusValue().Peek())
	}
	// The bar took the keyboard: what is typed goes into its query, and the
	// editor reports the matches of that query.
	tester.Type("demo")
	tester.Frame()
	if count, _ := file.Editor.FindMatches(); count != 2 {
		t.Fatalf("find matches = %d, want 2: the editor's find bar did not open", count)
	}
}

// TestPreviewPanelKeepsTheTranscriptSearch: a preview draws no editor, so the
// key must not be lost to a find bar built behind it; the transcript search
// still opens there, as it does without a file panel.
func TestPreviewPanelKeepsTheTranscriptSearch(t *testing.T) {
	workspace := t.TempDir()
	conv := &conversation{ID: "preview-find", Workspace: workspace}
	file := &workspaceFile{Path: "shot.png", PreviewPath: "shot.png", Editor: &editor.State{Buffer: editor.NewBuffer("")}}
	a := &desktop{ready: true, page: "chat", explorer: true, tabs: []*conversation{conv}}
	a.workspaceFiles = map[string]*workspaceFile{workspaceKey(workspace): file}

	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.globalShortcuts()
		if conv.uiState().Search.Open.Peek() {
			a.chatSearchBar(conv)
		}
		a.composer(conv)
	}, 900, 500)
	tester.Key(ui.Cmd, ui.KeyF)

	if !conv.uiState().Search.Open.Peek() {
		t.Fatal("Ctrl+F must still open the transcript search over a preview")
	}
}

func TestRetainedWindowRoutesEditorAndChatShortcutsAfterSelection(t *testing.T) {
	root := t.TempDir()
	conv := &conversation{ID: "editor-switch", Workspace: root, Busy: true}
	file := &workspaceFile{Path: "reopen.txt", Editor: &editor.State{Buffer: editor.NewBuffer("demo")}}
	a := &desktop{ready: true, prefs: defaultPrefs(), page: "chat", explorer: true, tabs: []*conversation{conv},
		workspaceFiles: map[string]*workspaceFile{workspaceKey(root): file}}
	a.editorState(editorScope{root: root}).ChatOnly = true
	tt := ui.NewTester(a.view, 1100, 580)
	t.Cleanup(tt.Close)
	tt.Frame()
	a.openFile(file.Path, workspaceFileLoadOptions{})
	tt.Frame()
	if !tt.HasText(file.Path) {
		t.Error("opening a cached editor did not switch the mounted chat-only view")
	}
	tt.Key(0, ui.KeyEscape)
	if conv.CancelRequested {
		t.Error("Escape in a newly opened editor canceled the hidden conversation")
		conv.CancelRequested = false
	}
	if err := tt.Click(locales.Text("工作区标签 ") + conv.ID); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText(locales.Text("消息输入框")) || tt.HasText(file.Path) {
		t.Error("clicking the active workspace tab did not restore the chat")
	}
	tt.Key(ui.Cmd, ui.KeyF)
	if !conv.uiState().Search.Open.Peek() {
		t.Error("find was routed to the hidden editor instead of the visible chat")
	}
	tt.Key(0, ui.KeyEscape)
	if conv.CancelRequested || conv.uiState().Search.Open.Peek() {
		t.Error("Escape should close transcript search without canceling the run")
	}
	tt.KeyRepeat(0, ui.KeyEscape)
	if conv.CancelRequested {
		t.Fatal("holding Escape must not fall through into a run interrupt")
	}
	tt.Key(0, ui.KeyEscape)
	if !conv.CancelRequested {
		t.Error("a second Escape should cancel the run")
	}
	if err := tt.Click(locales.Text("会话与编辑器并排")); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText(locales.Text("只显示编辑器")) {
		t.Error("layout toggle label did not update in the retained file tree")
	}
}
