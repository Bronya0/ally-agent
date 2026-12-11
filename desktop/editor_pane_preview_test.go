package desktop

import (
	"testing"

	"ally-dev/internal/documentpreview"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func previewPaneFixture(t *testing.T, files ...*workspaceFile) (string, *desktop, *workspaceEditorState) {
	t.Helper()
	root := t.TempDir()
	key := workspaceKey(root)
	groups := map[int]*editorGroupState{}
	docs := map[string]*workspaceFile{}
	for i, file := range files {
		groups[i] = &editorGroupState{Tabs: []string{file.Path}, Active: file.Path}
		docs[editorDocumentKey(file.Path)] = file
	}
	layout := &editorLayoutNode{ID: 1, Direction: splitRight, SplitSize: 600,
		First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}}
	state := &workspaceEditorState{
		Groups: groups, Layout: layout, NextGroup: len(files), NextLayoutID: 2,
		ActiveGroup: 0, ChatWidth: 620,
	}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), explorer: true,
		workspaceFiles:             map[string]*workspaceFile{key: files[0]},
		editorDocumentsByWorkspace: map[string]map[string]*workspaceFile{key: docs},
		editorStates:               map[string]*workspaceEditorState{key: state},
	}
	return root, a, state
}

func markdownPaneFile(path, marker string) *workspaceFile {
	return &workspaceFile{Path: path, MarkupPreview: true,
		Editor: &editor.State{Buffer: editor.NewBuffer("# " + marker + "\n\nbody\n")}}
}

// Every pane draws its own Markdown: the native preview must not compete for
// the workspace's single embedded preview slot.
func TestEachPaneDrawsItsOwnMarkdownPreview(t *testing.T) {
	left := markdownPaneFile("left.md", "LEFT_PANE_MARKER")
	right := markdownPaneFile("right.md", "RIGHT_PANE_MARKER")
	root, a, state := previewPaneFixture(t, left, right)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.editorLayoutView(root, state.Layout)
	}, 1400, 800)
	tester.Frame()
	if !tester.HasText("LEFT_PANE_MARKER") || !tester.HasText("RIGHT_PANE_MARKER") {
		t.Fatalf("a pane did not draw its own markdown: left=%v right=%v",
			tester.HasText("LEFT_PANE_MARKER"), tester.HasText("RIGHT_PANE_MARKER"))
	}
}

// Parsed document previews live only for the documents a pane shows: a hidden
// tab is re-read when it is selected again, a visible one keeps its preview.
func TestOnlyShownPanesKeepParsedDocuments(t *testing.T) {
	doc := func(path string) *workspaceFile {
		return &workspaceFile{Path: path, Document: &documentpreview.Document{Paragraphs: []documentpreview.Paragraph{{Text: path}}}, Editor: emptyFileEditor()}
	}
	left, right, hidden := doc("left.docx"), doc("right.docx"), doc("hidden.docx")
	root, a, state := previewPaneFixture(t, left, right)
	state.Groups[0].Tabs = append(state.Groups[0].Tabs, hidden.Path)
	a.editorDocuments(root)[editorDocumentKey(hidden.Path)] = hidden

	a.selectEditorDocument(root, hidden.Path, 0, false)
	if hidden.Document == nil {
		t.Fatal("the newly shown document lost its preview")
	}
	if left.Document != nil {
		t.Fatal("the hidden document kept its parsed preview")
	}
	if right.Document == nil {
		t.Fatal("a visible pane lost its parsed preview")
	}
}

// The editor surfaces fill the pane: a region around a pane's content must not
// shrink it to the content's height.
func TestEditorPanesFillTheirPaneHeight(t *testing.T) {
	left := markdownPaneFile("left.md", "LEFT")
	right := markdownPaneFile("right.md", "RIGHT")
	root, a, state := previewPaneFixture(t, left, right)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			a.editorLayoutView(root, state.Layout)
		})
	}, 1400, 800)
	tester.Frame()
	for group, get := range state.GroupBounds {
		if r := get(); r.H < 700 {
			t.Fatalf("editor pane %d is %v tall, not the window's", group, r.H)
		}
	}
}
