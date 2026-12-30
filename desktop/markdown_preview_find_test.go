// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown/parser"
)

func TestMarkdownPreviewFindUsesRenderedText(t *testing.T) {
	var st markdownPreviewFind
	source := "# 中文 **Ally**\n\n[Ally](hidden-url)\n\n| Name | Value |\n| --- | --- |\n| a | Ally |\n\n```go\nAlly\n```\n\n```mermaid\nAlly\n```"
	st.match(source, " ally ", 0)
	if st.total != 4 || len(st.hits) != 4 {
		t.Fatalf("find should count heading, link text, table cell and code, not diagram source: %+v", st.hits)
	}
	st.match(source, "中文 ally", parser.Default)
	if st.total != 1 {
		t.Fatal("formatted text broke a literal query")
	}
	st.match(source, "hidden-url", 0)
	if st.total != 0 {
		t.Fatal("found an invisible link destination")
	}
	st.match("Replacement text", "Ally", 0)
	if st.total != 0 {
		t.Fatal("file replacement reused old matches")
	}
}

func TestMarkdownPreviewFindExcerptTracksOccurrence(t *testing.T) {
	var st markdownPreviewFind
	st.match("第一处 ÄLLY 中间，第二处 Älly 结尾", "älly", 0)
	before, found, after := st.findExcerpt(0)
	if before != "第一处 " || found != "ÄLLY" || !strings.HasPrefix(after, " 中间") {
		t.Fatalf("first excerpt = %q %q %q", before, found, after)
	}
	before, found, after = st.findExcerpt(1)
	if !strings.HasSuffix(before, "第二处 ") || found != "Älly" || after != " 结尾" {
		t.Fatalf("second excerpt = %q %q %q", before, found, after)
	}
	st.match("no match", "älly", 0)
	if _, found, _ := st.findExcerpt(0); found != "" {
		t.Fatalf("unexpected excerpt: %q", found)
	}
}

func TestMarkdownPreviewFindIsolatedAcrossFileTabs(t *testing.T) {
	root := t.TempDir()
	conv := &conversation{ID: "markdown-find", Workspace: root}
	a := &desktop{ready: true, page: "chat", explorer: true, prefs: defaultPrefs(), tabs: []*conversation{conv}}
	padding := strings.Repeat("Spacer line.\n\n", 65)
	first := &workspaceFile{Path: "first.md", Editor: &editor.State{Buffer: editor.NewBuffer("# First\n\nOne needle.\n\n" + padding + "Second needle.\n\n" + padding)}}
	second := &workspaceFile{Path: "second.md", Editor: &editor.State{Buffer: editor.NewBuffer("# Second\n\nHaystack alpha.\n\nHaystack bravo.\n\nHaystack charlie.")}}
	a.installWorkspaceFile(editorScope{root: root}, first, nil, 0, nil)
	a.installWorkspaceFile(editorScope{root: root}, second, nil, 0, nil)
	tt := ui.NewTester(a.view, 1100, 650)
	t.Cleanup(tt.Close)
	selectTab := func(path string) {
		t.Helper()
		if err := tt.Click(locales.Text("文件标签 ") + path); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	firstFind := a.fileMarkdownFind(editorScope{root: root}, 0, first)
	secondFind := a.fileMarkdownFind(editorScope{root: root}, 0, second)
	wantMatch := func(st *markdownPreviewFind, pos, total int) {
		t.Helper()
		if !st.open.Peek() || st.bar == nil || st.current.Peek()+1 != pos || st.total != total {
			t.Fatalf("mounted=%t match=%d/%d, want %d/%d", st.bar != nil, st.current.Peek()+1, st.total, pos, total)
		}
	}
	selectTab(first.Path)
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("needle")
	wantMatch(firstFind, 1, 2)
	if conv.uiState().Search.Open.Peek() {
		t.Fatal("Markdown find opened transcript find instead")
	}
	tt.Key(0, ui.KeyEnter)
	tt.Advance(time.Second)
	wantMatch(firstFind, 2, 2)
	spot, found := tt.Find("Second needle.")
	if !found || spot.Y < 0 || spot.Y+spot.H > 650 || a.fileMarkdownFind(editorScope{root: root}, 0, first).scroll.Y() <= 0 {
		t.Fatalf("matched paragraph did not scroll into view: %+v, found=%t", spot, found)
	}

	selectTab(second.Path)
	if secondFind.open.Peek() || firstFind.bar != nil {
		t.Fatal("second tab inherited the first tab's search")
	}
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("haystack")
	wantMatch(secondFind, 1, 3)
	tt.Key(ui.Shift, ui.KeyEnter)
	wantMatch(secondFind, 3, 3)

	selectTab(first.Path)
	wantMatch(firstFind, 2, 2)
	if firstFind.query.Peek() != "needle" || secondFind.query.Peek() != "haystack" {
		t.Fatal("tab switch changed a retained query")
	}
	// Move off the tab so its tooltip does not consume Escape first.
	tt.MoveTo(ui.Point{X: 500, Y: 500})
	tt.Advance(time.Second)
	tt.Key(0, ui.KeyEscape)
	if firstFind.open.Peek() || !secondFind.open.Peek() {
		t.Fatalf("Escape must close only the selected tab's search: first=%t, second=%t", firstFind.open.Peek(), secondFind.open.Peek())
	}
	selectTab(second.Path)
	wantMatch(secondFind, 3, 3)
	selectTab(first.Path)
	tt.Key(ui.Cmd, ui.KeyF)
	wantMatch(firstFind, 2, 2)
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("Second")
	wantMatch(firstFind, 1, 1)
	if firstFind.query.Peek() != "Second" {
		t.Fatal("repeated find did not select the existing query")
	}
	tt.Key(0, ui.KeyEscape)
	if firstFind.open.Peek() || firstFind.blocks != nil || !secondFind.open.Peek() {
		t.Fatal("Escape in the search input must close only that input")
	}
}

func TestMarkdownPreviewFindSameFileInTwoPanes(t *testing.T) {
	root := t.TempDir()
	a := &desktop{ready: true, page: "chat", explorer: true, tabs: []*conversation{{ID: "preview", Workspace: root}}}
	file := &workspaceFile{Path: "notes.md", Editor: &editor.State{Buffer: editor.NewBuffer("# note\n\n" + strings.Repeat("Spacer.\n\n", 100) + "Distant match.\n\n" + strings.Repeat("Spacer.\n\n", 100))}}
	a.installWorkspaceFile(editorScope{root: root}, file, nil, 0, nil)
	a.splitEditorGroup(editorScope{root: root}, splitRight)
	right := a.editorGroupIndex(editorScope{root: root})
	if right == 0 {
		t.Fatal("editor did not split")
	}
	a.selectEditorDocument(editorScope{root: root}, file.Path, right, true)
	leftFind := a.fileMarkdownFind(editorScope{root: root}, 0, file)
	rightFind := a.fileMarkdownFind(editorScope{root: root}, right, file)
	tt := ui.NewTester(a.view, 1100, 650)
	t.Cleanup(tt.Close)
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("Distant match")
	tt.Advance(time.Second)
	if leftFind.open.Peek() || leftFind.query.Peek() != "" || leftFind.scroll.Y() != 0 ||
		rightFind.query.Peek() != "Distant match" || rightFind.scroll.Y() <= 0 {
		t.Fatalf("two copies shared search or scroll: left %v/%v, right %v/%v",
			leftFind.query.Peek(), leftFind.scroll.Y(), rightFind.query.Peek(), rightFind.scroll.Y())
	}
	a.selectEditorDocument(editorScope{root: root}, file.Path, 0, false)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("Spacer")
	if runtime.GOOS == "darwin" {
		tt.Key(ui.Cmd, ui.KeyG)
	} else {
		tt.Key(0, ui.KeyF3)
	}
	if leftFind.current.Peek() != 1 || rightFind.bar != nil || rightFind.query.Peek() != "Distant match" {
		t.Fatal("find next must follow the active pane without replacing the other query")
	}
	a.selectEditorDocument(editorScope{root: root}, file.Path, right, false)
	tt.Frame()
	if rightFind.bar == nil || rightFind.total != 1 || leftFind.bar != nil {
		t.Fatal("switching panes did not restore the active search")
	}
	a.closeEditorTab(editorScope{root: root}, file.Path, 0)
	if a.editorDocument(editorScope{root: root}, file.Path) != file || a.fileMarkdownFind(editorScope{root: root}, right, file) != rightFind {
		t.Fatal("closing one copy removed another pane's search")
	}
}
