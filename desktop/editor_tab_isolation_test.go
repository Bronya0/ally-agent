// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"context"
	"testing"

	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func duplicateWorkspaceTabs(t *testing.T) (*desktop, editorScope, editorScope) {
	t.Helper()
	root := t.TempDir()
	one := &conversation{ID: "A", Workspace: root, editorTabID: "slot-a"}
	two := &conversation{ID: "B", Workspace: root, editorTabID: "slot-b"}
	a := &desktop{ready: true, page: "chat", explorer: true, prefs: defaultPrefs(), tabs: []*conversation{one, two}}
	return a, editorScopeForTab(one), editorScopeForTab(two)
}

func TestSameWorkspaceTabRestoresMarkdownInNativeUI(t *testing.T) {
	a, one, two := duplicateWorkspaceTabs(t)
	view := ui.NewTester(a.view, 1200, 720)
	t.Cleanup(view.Close)
	top := func(id string) string { return locales.Text("工作区标签 ") + id }
	fileTab := locales.Text("文件标签 ") + "notes.md"
	click := func(id string) {
		t.Helper()
		if err := view.Click(top(id)); err != nil {
			t.Fatal(err)
		}
	}
	open := func(scope editorScope, text string) *workspaceFile {
		file := &workspaceFile{Path: "notes.md", Editor: &editor.State{Buffer: editor.NewBuffer(text)}}
		a.installWorkspaceFile(scope, file, nil, 0, nil)
		return file
	}
	first := open(one, "# first tab")
	view.Frame()
	if _, ok := view.AccessByRole(ui.RoleTab, fileTab); !ok {
		t.Fatal("first Markdown tab missing")
	}
	find := a.fileMarkdownFind(one, 0, first)
	find.query.Set("first")
	click("B")
	if _, ok := view.AccessByRole(ui.RoleTab, fileTab); ok || a.activeFile() != nil {
		t.Fatal("second workspace tab inherited the first Markdown view")
	}
	second := open(two, "# second tab")
	a.toggleWorkspaceFileMarkupPreview(two, 0, second)
	view.Frame()
	if a.activeFile() != second || second.MarkupPreview || !first.MarkupPreview {
		t.Fatal("source/preview toggle crossed the tab boundary")
	}
	click("A")
	if _, ok := view.AccessByRole(ui.RoleTab, fileTab); !ok || a.activeFile() != first || !first.MarkupPreview || a.editorState(one).ChatOnly {
		t.Fatal("switching back lost the first tab's Markdown preview")
	}
	if first.Editor.Buffer.String() != "# first tab" || a.fileMarkdownFind(one, 0, first) != find || find.query.Peek() != "first" {
		t.Fatal("the first tab's document or find state was replaced")
	}
	click("B")
	if a.activeFile() != second || second.MarkupPreview {
		t.Fatal("second tab did not restore its own source view")
	}
}

func TestSameWorkspaceFileLoadsKeepTabAndPaneOwners(t *testing.T) {
	a, one, two := duplicateWorkspaceTabs(t)
	a.page = "plugin:test"
	openA := a.beginEditorOpen(one, 0)
	loadingA, ctxA := a.beginEditorFileLoad(one, "notes.md")
	loadingA.pane = openA.pane
	a.activateTab(1)
	openB := a.beginEditorOpen(two, 0)
	loadingB, ctxB := a.beginEditorFileLoad(two, "notes.md")
	loadingB.pane = openB.pane
	if ctxA.Err() != nil || ctxB.Err() != nil {
		t.Fatal("same file loads in separate tabs canceled each other")
	}
	a.detachWorkspaceTab(0)
	if ctxA.Err() == nil || a.finishEditorFileLoad(loadingA) || ctxB.Err() != nil || a.activeFile() != nil {
		t.Fatal("closing one tab failed to cancel only its own pending read")
	}
	if !a.finishEditorFileLoad(loadingB) {
		t.Fatal("sibling tab's read was lost")
	}
	file := &workspaceFile{Path: "notes.md", Editor: emptyFileEditor()}
	a.installWorkspaceFile(two, file, nil, 0, openB)
	a.splitEditorGroup(two, splitRight)
	group := a.editorGroupIndex(two)
	intent := a.beginEditorOpen(two, group)
	retired, ctx := a.beginEditorFileLoad(two, "late.md")
	retired.pane = intent.pane
	a.closeEditorGroup(two, group)
	if ctx.Err() == nil || a.finishEditorFileLoad(retired) {
		t.Fatal("retired pane kept its first file load")
	}
	a.installWorkspaceFile(two, &workspaceFile{Path: "late.md", Editor: emptyFileEditor()}, nil, group, intent)
	if a.editorDocument(two, "late.md") != nil || a.activeFile() != file {
		t.Fatal("late file moved into the surviving pane")
	}
}

func TestSameWorkspaceFileChangesReachBothEditorTabs(t *testing.T) {
	a, one, two := duplicateWorkspaceTabs(t)
	a.page = "plugin:test"
	x := &workspaceFile{Path: "dir/notes.md", Editor: emptyFileEditor()}
	y := &workspaceFile{Path: "dir/notes.md", Editor: emptyFileEditor()}
	a.installWorkspaceFile(one, x, nil, 0, nil)
	a.installWorkspaceFile(two, y, nil, 0, nil)
	a.relocateExplorerDocuments(one.root, "dir", "elsewhere")
	if a.editorDocument(one, "elsewhere/notes.md") != x || a.editorDocument(two, "elsewhere/notes.md") != y {
		t.Fatal("moving a physical file did not update both sets of open tabs")
	}
	a.explorerPathChanged(one.root, "elsewhere/notes.md")
	if a.hasEditorFiles(one) || a.hasEditorFiles(two) {
		t.Fatal("a deleted file remained open in another tab")
	}
}

func TestEditorSlotKeepsFilesWhenReplacingConversationButNotWhenOpeningAnotherTab(t *testing.T) {
	a, one, _ := duplicateWorkspaceTabs(t)
	old := a.current()
	old.Messages = []map[string]any{{"role": "user", "content": "old session"}}
	file := &workspaceFile{Path: "draft.md", Editor: emptyFileEditor()}
	file.Editor.Buffer.Set("unsaved")
	a.installWorkspaceFile(one, file, nil, 0, nil)
	a.newSession()
	if a.current() == old || !one.owns(a.current()) || a.activeFile() != file || !file.Editor.Buffer.Modified() {
		t.Fatal("replacing the conversation in the same tab orphaned its editor")
	}
	a.current().Messages = []map[string]any{{"role": "user", "content": "new session"}}
	a.showSession(old)
	if a.current() != old || one.owns(a.current()) || a.activeFile() != nil {
		t.Fatal("reopening a remembered session in a different tab reused its former editor slot")
	}
	a.activateTab(0)
	if a.activeFile() != file || !file.Editor.Buffer.Modified() {
		t.Fatal("opening another tab removed the existing tab's unsaved buffer")
	}
}

func TestExplicitSessionChoiceRevealsChatAndKeepsEditor(t *testing.T) {
	a, scope, _ := duplicateWorkspaceTabs(t)
	old := a.current()
	file := &workspaceFile{Path: "draft.txt", Editor: emptyFileEditor()}
	file.Editor.Buffer.Set("unsaved")
	a.installWorkspaceFile(scope, file, nil, 0, nil)
	view := ui.NewTester(a.view, 1200, 720)
	t.Cleanup(view.Close)
	composer := locales.Text("消息输入框")
	if view.HasText(composer) || !view.HasText(file.Path) {
		t.Fatal("expected the editor alone before selecting a conversation")
	}
	view.Key(ui.Cmd, ui.KeyN)
	if a.current() == old || !view.HasText(composer) {
		t.Fatal("new session did not reveal its composer")
	}
	saved := &conversation{ID: "saved", Workspace: scope.root}
	for _, choose := range []func(){func() { a.showSession(saved) }, func() { a.openSession(saved.ID) }} {
		a.showEditorOnly(scope)
		view.Frame()
		choose()
		view.Frame()
		if a.current() != saved || !view.HasText(composer) || a.activeFile() != file || !file.Editor.Buffer.Modified() {
			t.Fatal("choosing history must show chat and retain the unsaved editor")
		}
	}
}

func TestSameWorkspaceTabDoesNotInheritExplorerSearch(t *testing.T) {
	a, _, _ := duplicateWorkspaceTabs(t)
	a.activateTab(0)
	a.files = []backend.FileEntry{{Path: "ordinary.md"}}
	a.rememberFileTree()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.filesF.Search = explorerSearch{Query: "private", Busy: true, Cancel: cancel}
	a.files = []backend.FileEntry{{Path: "private.md"}}
	for _, openSibling := range []func(){func() { a.activateTab(1) }, func() { a.detachWorkspaceTab(0) }} {
		openSibling()
		if ctx.Err() == nil || a.filesF.Search.Query != "" || len(a.files) != 1 || a.files[0].Path != "ordinary.md" {
			t.Fatal("a same-directory sibling inherited the previous tab's live resource search")
		}
		if len(a.tabs) > 1 {
			a.activateTab(0)
			ctx, cancel = context.WithCancel(context.Background())
			defer cancel()
			a.filesF.Search = explorerSearch{Query: "private", Busy: true, Cancel: cancel}
			a.files = []backend.FileEntry{{Path: "private.md"}}
		}
	}
}

func TestHTMLSourceToggleReleasesOnlyItsOwnTopLevelTab(t *testing.T) {
	a, one, two := duplicateWorkspaceTabs(t)
	a.page = "plugin:test"
	x := &workspaceFile{Path: "test.html", Editor: emptyFileEditor(), MarkupPreview: true}
	y := &workspaceFile{Path: "test.html", Editor: emptyFileEditor(), MarkupPreview: true}
	a.installWorkspaceFile(one, x, nil, 0, nil)
	a.installWorkspaceFile(two, y, nil, 0, nil)
	first, second := &fakeWorkspacePreview{}, &fakeWorkspacePreview{}
	key1, key2 := workspaceFilePreviewKeyFor(one, x), workspaceFilePreviewKeyFor(two, y)
	a.workspacePreview.mounted = map[string]*mountedWorkspacePreview{
		one.key(): {key: key1, surface: first},
		two.key(): {key: key2, surface: second},
	}
	a.activateTab(1)
	a.toggleWorkspaceFileMarkupPreview(one, 0, x)
	if x.MarkupPreview || !y.MarkupPreview || first.destroys != 1 || second.destroys != 0 || a.workspacePreview.mountedFor(key2) != second {
		t.Fatal("toggling HTML source affected the currently active sibling instead of its owner")
	}
}
