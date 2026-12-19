// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"net/http/httptest"
	"testing"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo"
)

func TestOfficePreviewRouting(t *testing.T) {
	for _, name := range []string{"report.DocX", "book.XLSX"} {
		file := &workspaceFile{Path: name, Editor: emptyFileEditor()}
		kind := workspaceFileKindForPath(name)
		if !kind.isOfficeDocument() || !kind.isPreviewOnly() || editorShown(file) || !fileNeedsWebView(file) {
			t.Fatalf("%s should reserve the preview slot before loading without opening the code editor", name)
		}
	}
	for _, name := range []string{"old.doc", "old.XLS", "macro.xlsm", "show.pptx"} {
		if workspaceFileKindForPath(name) != workspaceFileProperties {
			t.Fatalf("%s lost its properties/system-open fallback", name)
		}
	}

}

func TestOfficePreviewRefreshReusesSurfaceAndDropsHiddenData(t *testing.T) {
	file := &workspaceFile{Path: "book.xlsx", Editor: emptyFileEditor(), PreviewHTML: "first"}
	other := markdownPaneFile("readme.md", "other pane")
	root, a, state := previewPaneFixture(t, file, other)
	key := workspacePreviewTestKey(root, file.Path)
	surface := &fakeWorkspacePreview{body: "first"}
	a.workspacePreview.mounted = map[string]*mountedWorkspacePreview{workspaceKey(root): {key: key, surface: surface}}
	a.publishDocumentPreview(editorScope{root: root}, file, &workspaceFile{PreviewHTML: "second"}, nil)
	if file.PreviewHTML != "second" || a.workspacePreview.mountedFor(key) != nil || surface.resets != 1 || surface.destroys != 0 {
		t.Fatal("refresh retained the previous document or rebuilt the WebView")
	}
	if err := a.workspacePreview.mount(key, false, func() (workspacePreviewSurface, error) {
		t.Fatal("refresh created a second WebView")
		return nil, nil
	}, func(p workspacePreviewSurface) error {
		p.LoadHTML(file.PreviewHTML)
		return nil
	}); err != nil || surface.body != "second" {
		t.Fatalf("refreshed data not mounted: %v", err)
	}
	_, ctx := a.beginEditorFileLoad(editorScope{root: root}, file.Path)
	a.dropWorkspaceOfficePreviews(editorScope{root: root})
	if file.PreviewHTML != "" || ctx.Err() == nil || state.Groups[0].Active != file.Path {
		t.Fatal("workspace switch must drop data and cancel pending work without dropping the tab")
	}
}

func TestOfficePreviewFollowsWorkspaceWithUnsavedDraft(t *testing.T) {
	for _, action := range []string{"close", "switch-from-search", "switch-via-models", "switch", "close-sibling"} {
		t.Run(action, func(t *testing.T) {
			a := explorerTabs(t)
			root := a.current().Workspace
			a.tabs[0].editorTabID = "office"
			a.tabs[1].editorTabID = "sibling"
			scope := editorScopeForTab(a.current())
			draft := &workspaceFile{Path: "draft.txt", Editor: emptyFileEditor()}
			draft.Editor.Buffer.Set("unsaved")
			book := &workspaceFile{Path: "book.xlsx", Editor: emptyFileEditor(), PreviewHTML: "old"}
			a.installWorkspaceFile(scope, draft, nil, 0, nil)
			a.installWorkspaceFile(scope, book, nil, 0, nil)
			_, ctx := a.beginEditorFileLoad(scope, book.Path)
			switch action {
			case "close":
				a.detachWorkspaceTab(0)
			case "switch-from-search":
				a.filesF.Search.Query = "book"
				a.activateTab(1)
			case "switch-via-models":
				a.ready = true
				a.filesF.Search.Query = "book"
				a.changePage("models")
				a.activateWorkspaceTab(1)
			case "switch":
				a.activateTab(1)
			case "close-sibling":
				a.tabs[1].Workspace = root
				a.detachWorkspaceTab(1)
			}
			if a.editorDocument(scope, draft.Path) != draft || draft.Editor.Buffer.String() != "unsaved" || !draft.Editor.Buffer.Modified() || a.editorDocument(scope, book.Path) != book {
				t.Fatal("lost the unsaved draft or its sibling tab")
			}
			if action == "close" || action == "close-sibling" {
				if action == "close" && len(a.tabs) != 2 {
					t.Fatal("a tab with an unsaved buffer was closed")
				}
				if book.PreviewHTML != "old" || ctx.Err() != nil {
					t.Fatal("closing a sibling dropped the active workspace's Office preview")
				}
			} else if book.PreviewHTML != "" || ctx.Err() == nil {
				t.Fatal("the previous workspace retained its Office snapshot or pending read")
			}
		})
	}
}

func TestLateTextOpenCannotRestartHiddenOfficeRead(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ALLY_DATA_DIR", home)
	book := &workspaceFile{Path: "book.xlsx", Editor: emptyFileEditor(), PreviewHTML: "loaded"}
	root, a, _ := previewPaneFixture(t, book, markdownPaneFile("text.md", "text"))
	a.tabs = []*conversation{{ID: "A", Workspace: root}, {ID: "B", Workspace: t.TempDir()}}
	a.activateTab(0)
	a.activateTab(1)
	a.core, a.win = backend.NewApp(), &mygo.Window{}
	defer a.cancelEditorFileLoads(editorScope{root: root})
	// A separate text read in the right pane may finish after the switch.
	a.installWorkspaceFile(editorScope{root: root}, markdownPaneFile("late.md", "late"), nil, 1, nil)
	if book.PreviewHTML != "" || a.editorFileLoads[editorFileLoadKey(editorScope{root: root}, book.Path)] != nil {
		t.Fatal("a background pane restored an Office preview in the previous workspace")
	}
}

func TestOfficePreviewUsesRevocableLocalDocument(t *testing.T) {
	browser := &fakePreviewBrowser{}
	p, queue := queuedPreview(t, browser)
	if err := p.loadOfficeDocument("<p>workbook</p>"); err != nil {
		t.Fatal(err)
	}
	pumpPreview(t, queue, func() bool { return p.state.ready })
	url := browser.url
	request := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		servePreviewDocument(w, httptest.NewRequest("GET", url, nil))
		return w
	}
	if w := request(); w.Code != 200 || w.Body.String() != "<p>workbook</p>" {
		t.Fatal("office HTML was not served through the local protocol")
	}
	root, other := t.TempDir(), t.TempDir()
	officeKey := workspacePreviewTestKey(root, "book.xlsx")
	imageKey := workspacePreviewTestKey(other, "frame.jpg")
	image := &fakeWorkspacePreview{}
	life := workspacePreviewLifecycle{mounted: map[string]*mountedWorkspacePreview{
		workspaceKey(root):  {key: officeKey, surface: p},
		workspaceKey(other): {key: imageKey, surface: image},
	}}
	life.releaseOfficeSurfaces()
	if request().Code != 404 || life.mountedFor(officeKey) != nil || life.mountedFor(imageKey) != image {
		t.Fatal("hiding the Office preview did not revoke its URL or disturbed another preview")
	}
}
