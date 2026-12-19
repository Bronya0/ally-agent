package desktop

import (
	"errors"
	"testing"

	"ally-dev/locales"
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
		workspaceFiles:       map[string]*workspaceFile{key: files[0]},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{key: docs},
		editorStates:         map[string]*workspaceEditorState{key: state},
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
		a.editorLayoutView(editorScope{root: root}, state.Layout)
	}, 1400, 800)
	tester.Frame()
	if !tester.HasText("LEFT_PANE_MARKER") || !tester.HasText("RIGHT_PANE_MARKER") {
		t.Fatalf("a pane did not draw its own markdown: left=%v right=%v",
			tester.HasText("LEFT_PANE_MARKER"), tester.HasText("RIGHT_PANE_MARKER"))
	}
}

func TestRemovedEditorPaneDropsViewState(t *testing.T) {
	for _, op := range []string{"close", "merge"} {
		t.Run(op, func(t *testing.T) {
			left, right := markdownPaneFile("left.md", "LEFT"), markdownPaneFile("right.md", "RIGHT")
			root, a, state := previewPaneFixture(t, left, right)
			tester := ui.NewTester(func() {
				ui.Current().SetTheme(a.theme())
				ui.Current().DisableAnimations()
				a.viewRegion("active-file", func() { a.editorLayoutView(editorScope{root: root}, state.Layout) })
			}, 1200, 600)
			tester.Frame()
			source, target := editorGroupRegion(editorScope{root: root}, 0), editorGroupRegion(editorScope{root: root}, 1)
			revision, scroll := a.viewRevisions[target], state.Groups[1].strip.scroll
			if a.viewRevisions[source] == nil || revision == nil || scroll == nil {
				t.Fatal("both panes must be mounted")
			}
			if op == "close" {
				a.closeEditorTab(editorScope{root: root}, left.Path, 0)
			} else {
				a.mergeEditorTabIntoGroup(editorScope{root: root}, 0, 1, left.Path)
			}
			tester.Frame()
			if a.viewRevisions[source] != nil || len(a.tabStrips) != 0 {
				t.Fatal("retired pane left desktop-level state behind")
			}
			if a.viewRevisions[target] != revision || state.Groups[1].strip.scroll != scroll {
				t.Fatal("removing a pane reset the remaining pane")
			}
			a.releaseWorkspaceFile(editorScope{root: root})
			if a.viewRevisions[target] != nil {
				t.Fatal("closed workspace retained its last pane revision")
			}
		})
	}
}

// Parsed document previews live only for the documents a pane shows: a hidden
// tab is re-read when it is selected again, a visible one keeps its preview.
func TestOnlyShownPanesKeepParsedDocuments(t *testing.T) {
	doc := func(path string) *workspaceFile {
		return &workspaceFile{Path: path, PreviewHTML: "<p>" + path + "</p>", Editor: emptyFileEditor()}
	}
	left, right, hidden := doc("left.docx"), doc("right.docx"), doc("hidden.docx")
	root, a, state := previewPaneFixture(t, left, right)
	state.Groups[0].Tabs = append(state.Groups[0].Tabs, hidden.Path)
	a.editorDocuments(editorScope{root: root})[editorDocumentKey(hidden.Path)] = hidden

	a.selectEditorDocument(editorScope{root: root}, hidden.Path, 0, false)
	if hidden.PreviewHTML == "" {
		t.Fatal("the newly shown document lost its preview")
	}
	if left.PreviewHTML != "" {
		t.Fatal("the hidden document kept its parsed preview")
	}
	if right.PreviewHTML == "" {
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
			a.editorLayoutView(editorScope{root: root}, state.Layout)
		})
	}, 1400, 800)
	tester.Frame()
	for group, get := range state.GroupBounds {
		if r := get(); r.H < 700 {
			t.Fatalf("editor pane %d is %v tall, not the window's", group, r.H)
		}
	}
}

func TestDocumentTabRestorePublishesWithoutStealingFocus(t *testing.T) {
	file := &workspaceFile{Path: "report.docx", Editor: emptyFileEditor(), PreviewHTML: "<p>previous</p>"}
	other := markdownPaneFile("other.md", "SECOND_PANE")
	root, a, state := previewPaneFixture(t, file, other)
	notes := markdownPaneFile("notes.md", "NOTES")
	state.Groups[0].Tabs = append(state.Groups[0].Tabs, notes.Path)
	a.editorDocuments(editorScope{root: root})[editorDocumentKey(notes.Path)] = notes
	a.selectEditorDocument(editorScope{root: root}, notes.Path, 0, false)
	if file.PreviewHTML != "" {
		t.Fatal("hidden document held content")
	}
	a.selectEditorDocument(editorScope{root: root}, file.Path, 0, false)
	if editorShown(file) {
		t.Fatal("loading Word preview exposed the empty editor")
	}
	pending, ctx := a.beginEditorFileLoad(editorScope{root: root}, file.Path)
	a.selectEditorDocument(editorScope{root: root}, notes.Path, 0, false)
	if ctx.Err() == nil || a.finishEditorFileLoad(pending) {
		t.Fatal("hidden load was not canceled")
	}
	a.selectEditorDocument(editorScope{root: root}, file.Path, 0, false)
	a.selectEditorDocument(editorScope{root: root}, other.Path, 1, false)
	tester := ui.NewTester(func() { ui.Current().SetTheme(a.theme()); a.editorLayoutView(editorScope{root: root}, state.Layout) }, 1200, 620)
	t.Cleanup(tester.Close)
	if !a.workspaceFileLoadStillCurrent(editorScope{root: root}, file.Path, file, file.Editor.Buffer.Version(), false) {
		t.Fatal("existing tab rejected its reload")
	}
	a.publishDocumentPreview(editorScope{root: root}, file, nil, errors.New("load failed"))
	tester.Frame()
	if !tester.HasText(locales.Text("用系统应用打开")) || !tester.HasText("load failed") || file.PreviewHTML != "" || editorShown(file) {
		t.Fatal("read error did not show a system-open action without another renderer")
	}
	loaded := &workspaceFile{PreviewHTML: "<p>RESTORED_WORD</p>"}
	a.publishDocumentPreview(editorScope{root: root}, file, loaded, nil)
	if file.PreviewHTML != "<p>RESTORED_WORD</p>" || file.PreviewError != "" || state.ActiveGroup != 1 || a.editorDocument(editorScope{root: root}, file.Path) != file {
		t.Fatal("restored preview lost data, displaced focus or replaced the tab")
	}
	a.selectEditorDocument(editorScope{root: root}, notes.Path, 0, false)
	a.publishDocumentPreview(editorScope{root: root}, file, &workspaceFile{PreviewHTML: "<p>late</p>"}, nil)
	if file.PreviewHTML != "" || state.Groups[0].Active != notes.Path {
		t.Fatal("late result restored a hidden preview")
	}
}

func TestClosingExplorerReleasesDocumentResources(t *testing.T) {
	file := &workspaceFile{Path: "report.docx", Editor: emptyFileEditor(), PreviewHTML: "<p>word content</p>"}
	root, a, _ := previewPaneFixture(t, file, markdownPaneFile("notes.md", "SECOND_PANE"))
	_, ctx := a.beginEditorFileLoad(editorScope{root: root}, file.Path)
	a.setExplorerOpen(false)
	if ctx.Err() == nil || file.PreviewHTML != "" || a.editorDocument(editorScope{root: root}, file.Path) != file {
		t.Fatal("closing explorer should free Office resources but preserve the tab")
	}
}

func TestMarkdownSourceDoesNotReleaseAnotherPanePreview(t *testing.T) {
	left := markdownPaneFile("notes.md", "Text")
	right := &workspaceFile{Path: "report.xlsx", Editor: emptyFileEditor(), PreviewHTML: "sheet"}
	root, a, state := previewPaneFixture(t, left, right)
	a.tabs = []*conversation{{Workspace: root}}
	state.PreviewGroup, state.PreviewGroupSet, state.PreviewFile = 1, true, right.Path
	key := workspacePreviewTestKey(root, right.Path)
	surface := &fakeWorkspacePreview{body: right.PreviewHTML}
	a.workspacePreview.mounted = map[string]*mountedWorkspacePreview{workspaceKey(root): {key: key, surface: surface}}
	t.Cleanup(a.workspacePreview.release)
	a.toggleWorkspaceFileMarkupPreview(editorScope{root: root}, 0, left)
	if left.MarkupPreview || a.workspacePreview.mountedFor(key) != surface || surface.destroys != 0 || surface.resets != 0 {
		t.Fatal("editing Markdown in a different pane retired the visible worksheet")
	}
}

func TestAsyncPreviewFailureUpdatesPaneAndAllowsRetry(t *testing.T) {
	file := &workspaceFile{Path: "graph.svg", PreviewHTML: "svg", Editor: emptyFileEditor()}
	root, a, state := previewPaneFixture(t, file, markdownPaneFile("right.md", "Text"))
	a.tabs = []*conversation{{Workspace: root}}
	tester := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		a.editorLayoutView(editorScope{root: root}, state.Layout)
	}, 1200, 620)
	t.Cleanup(tester.Close)
	tester.Frame()
	key := workspacePreviewTestKey(root, file.Path)
	p, _ := queuedPreview(t, &fakePreviewBrowser{})
	a.workspacePreview.mounted = map[string]*mountedWorkspacePreview{workspaceKey(root): {key: key, surface: p}}
	a.watchWorkspacePreviewFailure(p, file, key)
	p.failContent(p.state.generation, errors.New("decode failed"), false)
	a.touchUI("preview")
	tester.Frame()
	if !tester.HasText("decode failed") || !tester.HasText(locales.Text("重试预览")) {
		t.Error("WebView failure left the retained editor blank")
	}
	if a.workspacePreview.mountedFor(key) != nil || p.IsDestroyed() {
		t.Fatal("failed page still counted as mounted, or healthy native slot discarded")
	}
	if err := tester.Click(locales.Text("重试预览")); err != nil {
		t.Fatal(err)
	}
	loads := 0
	if err := a.workspacePreview.mount(key, false, func() (workspacePreviewSurface, error) {
		t.Fatal("retry created another surface")
		return nil, nil
	}, func(workspacePreviewSurface) error { loads++; return nil }); err != nil || loads != 1 || file.PreviewError != "" {
		t.Fatal("retry did not load the document")
	}
}

func TestClosingRetiredOfficeTabReleasesOnlyItsOwnSurface(t *testing.T) {
	file := &workspaceFile{Path: "report.docx", PreviewHTML: "report", Editor: emptyFileEditor()}
	other := &workspaceFile{Path: "clip.mp4", PreviewPath: "clip.mp4", Editor: emptyFileEditor()}
	root, a, state := previewPaneFixture(t, file, other)
	a.tabs = []*conversation{{Workspace: root}}
	key, videoKey := workspacePreviewTestKey(root, file.Path), workspacePreviewTestKey(root, other.Path)
	office, video := &fakeWorkspacePreview{}, &fakeWorkspacePreview{}
	a.workspacePreview.mounted = map[string]*mountedWorkspacePreview{workspaceKey(root): {key: key, surface: office}}
	a.selectEditorDocument(editorScope{root: root}, other.Path, 1, false)
	a.workspacePreview.videos = map[string]*mountedWorkspacePreview{workspaceKey(root): {key: videoKey, surface: video}}
	t.Cleanup(a.workspacePreview.release)
	if !state.PreviewGroupSet || state.PreviewGroup != 1 || office.resets != 1 {
		t.Fatal("setup: switching to video did not retire office page")
	}
	a.releaseWorkspaceDocument(editorScope{root: root}, file)
	if office.destroys != 1 || a.workspacePreview.mounted[workspaceKey(root)] != nil || a.workspacePreview.mountedFor(videoKey) != video {
		t.Fatal("closing retired Office tab leaked its slot or interrupted the current video")
	}
}

func TestOfficePreviewResumesInItsPaneAfterWindowOrDialogHidesIt(t *testing.T) {
	file := &workspaceFile{Path: "book.xlsx", PreviewHTML: "loaded", Editor: emptyFileEditor()}
	root, a, state := previewPaneFixture(t, markdownPaneFile("text.md", "Text"), file)
	a.tabs = []*conversation{{Workspace: root}}
	state.PreviewGroup, state.PreviewGroupSet, state.PreviewFile = 1, true, file.Path
	owner := a.viewRevision(editorGroupRegion(editorScope{root: root}, 1))
	other := a.viewRevision(editorGroupRegion(editorScope{root: root}, 0))
	key := workspacePreviewTestKey(root, file.Path)
	mount := func() {
		a.workspacePreview.mounted = map[string]*mountedWorkspacePreview{workspaceKey(root): {key: key, surface: &fakeWorkspacePreview{}}}
	}
	t.Cleanup(a.workspacePreview.release)
	mount()
	a.resumeWorkspaceFilePreview()
	if owner.Peek() != 0 {
		t.Fatal("restoration disturbed an already mounted preview")
	}
	a.mainWindowHidden = true
	a.hideFilePreview()
	a.resumeWorkspaceFilePreview()
	if owner.Peek() != 0 || a.workspacePreview.mountedFor(key) != nil {
		t.Fatal("hidden preview was remounted")
	}
	a.mainWindowShown()
	if owner.Peek() != 1 || other.Peek() != 0 {
		t.Fatal("showing the window did not restore the dropped Office preview in place")
	}
	mount()
	a.hideFilePreview()
	a.filesF.InfoOpen.Set(true)
	a.resumeWorkspaceFilePreview()
	if owner.Peek() != 1 {
		t.Fatal("property dialog still covers the preview")
	}
	a.closeFileInfo()
	if owner.Peek() != 2 || other.Peek() != 0 {
		t.Fatal("dismissing properties did not restore the Office preview")
	}
	// Escape dismisses a native dialog by changing its signal *before*
	// invoking the dismissal hook. Chat focus keeps both split panes visible.
	state.ChatVisible, state.ChatOnly = true, true
	a.filesF.InfoOpen.Set(true)
	a.filesF.InfoOpen.viewValue.Set(false)
	a.closeFileInfo()
	if owner.Peek() != 3 {
		t.Fatal("native dismissal failed to restore the visible split pane")
	}
	file.PreviewError = "failed"
	a.resumeWorkspaceFilePreview()
	if owner.Peek() != 3 {
		t.Fatal("failed preview was retried without input")
	}
}

func TestLateOpenInOtherPaneKeepsFocusedPreview(t *testing.T) {
	left := &workspaceFile{Path: "graph.svg", PreviewHTML: "graph", Editor: emptyFileEditor()}
	root, a, state := previewPaneFixture(t, left, markdownPaneFile("right.md", "NOTES"))
	a.tabs = []*conversation{{Workspace: root}}
	a.selectEditorDocument(editorScope{root: root}, left.Path, 0, false)
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		a.viewRegion("active-file", func() { a.editorLayoutView(editorScope{root: root}, state.Layout) })
	}, 1350, 620)
	t.Cleanup(tt.Close)
	tt.Frame()
	// A read started on the right finishes after the user returned to the left.
	right := &workspaceFile{Path: "report.docx", PreviewHTML: "report", Editor: emptyFileEditor()}
	a.installWorkspaceFile(editorScope{root: root}, right, nil, 1, nil)
	tt.Frame()
	if !tt.HasText(right.Path) || a.activeFile() != left || !a.workspacePreviewFileAllowed(editorScope{root: root}, left, 0) ||
		!tt.HasText(locales.Text("该工作区一次只能显示一个内嵌预览，请选中此文件组查看。")) {
		t.Fatal("background read displaced the selected preview instead of showing a placeholder in the other pane")
	}
	a.focusEditorGroup(editorScope{root: root}, 1)
	tt.Frame()
	if !a.workspacePreviewFileAllowed(editorScope{root: root}, right, 1) || a.workspacePreviewFileAllowed(editorScope{root: root}, left, 0) {
		t.Fatal("selecting the newly loaded document did not transfer preview ownership")
	}
}
