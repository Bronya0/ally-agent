// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"errors"
	"strings"
	"testing"

	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestMainChromeKeepsDragAndComposerFooterReachable(t *testing.T) {
	chat := &conversation{ID: "chat", Workspace: t.TempDir(), ContextTokens: 3200,
		Messages: []map[string]any{{"role": "assistant", "content": strings.Repeat("Conversation paragraph.\n\n", 30)}}}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), explorer: true, tabs: []*conversation{chat}}
	tt := ui.NewTester(a.view, 1000, 620)
	t.Cleanup(tt.Close)
	tt.Drag(ui.Point{X: 630, Y: 22}, ui.Point{X: 640, Y: 22})
	if tt.WindowDrags() != 1 {
		t.Errorf("the title bar's empty space did not start a window drag")
	}
	if err := tt.Click(locales.Text("打开工作区历史")); err != nil {
		t.Error(err)
	} else if !tt.HasText(locales.Text("临时工作区")) {
		t.Error("title bar history button did not open its menu")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Resize(900, 560)
	chat.ContextTokens = 8300
	chat.publishFooter()
	tt.Frame()
	if !tt.HasText(fmtK(chat.ContextTokens)) {
		t.Error("the conversation's updated token count is missing")
	}
	if err := tt.Click(locales.Text("查看和切换历史会话")); err != nil {
		t.Error(err)
	} else if !a.current().uiState().SessionsOpen.Peek() {
		t.Error("composer footer did not receive the click")
	}
}

func TestRefreshingAndClosingMarkdownKeepsTheCurrentEditor(t *testing.T) {
	root := t.TempDir()
	newFile := func(text string) *workspaceFile {
		return &workspaceFile{Path: "notes.md", Editor: &editor.State{Buffer: editor.NewBuffer(text)}}
	}
	file := newFile("# First draft")
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), explorer: true,
		tabs: []*conversation{{ID: "chat", Workspace: root}}, workspaceFiles: map[string]*workspaceFile{workspaceKey(root): file}}
	tt := ui.NewTester(a.view, 1000, 620)
	t.Cleanup(tt.Close)
	click := func(action string) {
		t.Helper()
		if err := tt.Click(locales.Text(action)); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	for _, preview := range []bool{false, true} {
		if preview {
			click("预览")
		}
		// The file read is in flight; presses reach the real toolbar while
		// the completion is held here so there is no test-time I/O race.
		request, ctx := a.beginEditorFileLoad(editorScope{root: root}, file.Path)
		click("刷新")
		click("刷新")
		if ctx.Err() != nil || !a.finishEditorFileLoad(request) {
			t.Fatal("repeated refresh interrupted the pending read")
		}
		next := newFile("# Reloaded markdown")
		a.installWorkspaceFile(editorScope{root: root}, next, file, 0, nil)
		a.refreshWorkspaceFile(editorScope{root: root}, file, 0) // a late action from the replaced toolbar
		tt.Frame()
		if a.activeFile() != next || next.MarkupPreview != preview || !a.workspaceFileCurrent(editorScope{root: root}, next) {
			t.Fatal("refresh lost the current file or changed its mode")
		}
		file = next
	}
	if !tt.HasText("Reloaded markdown") {
		t.Fatal("preview did not use the reloaded file")
	}
	a.notifySuccess(locales.Text("文件已刷新"))
	tt.Frame()
	click("关闭编辑器")
	if a.activeFile() != nil || !tt.HasText(locales.Text("消息输入框")) {
		t.Fatal("closing preview did not restore the conversation")
	}
}

func TestRefreshingHiddenEditorPreservesSelectionAndMode(t *testing.T) {
	old := markdownPaneFile("notes.md", "OLD")
	root, a, state := previewPaneFixture(t, old, markdownPaneFile("right.md", "RIGHT"))
	a.tabs = []*conversation{{Workspace: root}}
	other := markdownPaneFile("new.md", "OTHER")
	a.editorDocuments(editorScope{root: root})[editorDocumentKey(other.Path)] = other
	a.selectEditorDocument(editorScope{root: root}, other.Path, 0, true)

	next := markdownPaneFile(old.Path, "RELOADED")
	next.MarkupPreview = false
	a.installWorkspaceFile(editorScope{root: root}, next, old, 0, nil)
	if a.activeFile() != other || state.Groups[0].Active != other.Path || !next.MarkupPreview {
		t.Fatal("a background refresh changed selection or lost the old tab's preview mode")
	}
	a.selectEditorDocument(editorScope{root: root}, old.Path, 0, false)
	if a.activeFile() != next || old.Editor != nil {
		t.Fatal("reselecting a refreshed tab retained the released editor")
	}
}

func TestRetryUnreadableHTMLRequiresSourceBeforeEditing(t *testing.T) {
	root := t.TempDir()
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), explorer: true, tabs: []*conversation{{Workspace: root}}}
	a.handleFileLoadError(editorScope{root: root}, "broken.html", workspaceFileHTML, errors.New("failed read"), 0, a.filesF.InfoGeneration, nil)
	failed := a.activeFile()
	if failed == nil || editorShown(failed) || !failed.loadFailed {
		t.Fatal("source read error exposed an empty, editable file")
	}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		a.editorLayoutView(editorScope{root: root}, a.editorState(editorScope{root: root}).Layout)
	}, 900, 500)
	t.Cleanup(tt.Close)
	pending, ctx := a.beginEditorFileLoad(editorScope{root: root}, failed.Path)
	if err := tt.Click(locales.Text("重试预览")); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil || !a.finishEditorFileLoad(pending) || failed.PreviewError == "" || tt.HasExactText(locales.Text("预览")) {
		t.Fatal("retry while reading replaced the error with an empty preview")
	}
	next := &workspaceFile{Path: failed.Path, Editor: &editor.State{Buffer: editor.NewBuffer("<p>OK</p>")}}
	a.installWorkspaceFile(editorScope{root: root}, next, failed, 0, nil)
	tt.Frame()
	if a.activeFile() != next || !editorShown(next) || tt.HasText("failed read") {
		t.Fatal("successful retry did not restore the editor")
	}
}

func TestSettingsRailSwitchesTheMountedSection(t *testing.T) {
	a := settingsLayoutFixture()
	a.ready = true
	tt := ui.NewTester(a.view, 1000, 620)
	t.Cleanup(tt.Close)
	if err := tt.Click(locales.Text("关于")); err != nil {
		t.Fatal(err)
	}
	if !tt.HasExactText(locales.Text("关于 Ally")) {
		t.Fatal("the settings rail changed selection without showing the section")
	}
	if err := tt.Click(locales.Text("通用")); err != nil {
		t.Fatal(err)
	}
	if tt.HasExactText(locales.Text("关于 Ally")) {
		t.Fatal("returning to General left the About section mounted")
	}
	if err := tt.Click(locales.Text("网络")); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(locales.Text("手动代理")); err != nil {
		t.Fatal(err)
	}
	if !tt.HasExactText(locales.Text("代理地址")) {
		t.Fatal("the manual proxy option did not reveal its address input")
	}
	if err := tt.Click(locales.Text("关闭代理")); err != nil {
		t.Fatal(err)
	}
	if tt.HasExactText(locales.Text("代理地址")) {
		t.Fatal("turning the proxy off left the manual field mounted")
	}
}

func TestSavedEditorRejectsOlderConfirmedRefresh(t *testing.T) {
	root := t.TempDir()
	file := &workspaceFile{Path: "notes.txt", Editor: &editor.State{Buffer: editor.NewBuffer("old"), Label: "notes editor"}}
	a := &desktop{prefs: defaultPrefs(), workspaceFiles: map[string]*workspaceFile{workspaceKey(root): file}}
	tt := ui.NewTester(func() { a.fileEditor(file, editorScope{root: root}, 0) }, 800, 400)
	t.Cleanup(tt.Close)
	if err := tt.Click("notes editor"); err != nil {
		t.Fatal(err)
	}
	tt.Type("edit")
	tt.Frame()
	assertActionDisabled(t, tt, "保存", false)
	// The user confirmed refresh, then saved before the older read returned.
	version := file.Editor.Buffer.Version()
	if !a.workspaceFileLoadStillCurrent(editorScope{root: root}, file.Path, file, version, true) {
		t.Fatal("confirmed reload of an unchanged dirty buffer was rejected")
	}
	a.setWorkspaceFileSaving(file, true)
	file.Editor.Buffer.MarkSaved()
	a.setWorkspaceFileSaving(file, false)
	if a.workspaceFileLoadStillCurrent(editorScope{root: root}, file.Path, file, version, true) {
		t.Fatal("a stale refresh can replace the saved editor with pre-save text")
	}
	if !a.workspaceFileLoadStillCurrent(editorScope{root: root}, file.Path, file, version, false) {
		t.Fatal("a new refresh after saving should still work")
	}
}
