package desktop

import (
	"context"
	"fmt"

	"testing"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/ui"
)

func explorerTabs(t *testing.T) *desktop {
	t.Helper()
	a := &desktop{page: "chat", explorer: true, prefs: defaultPrefs(), tabs: []*conversation{
		{ID: "A", Workspace: t.TempDir()}, {ID: "B", Workspace: t.TempDir()},
	}}
	a.activateTab(0)
	return a
}

func TestExplorerTabSwitchRestoresTreeAndScroll(t *testing.T) {
	a := explorerTabs(t)
	a.files = []backend.FileEntry{{Path: "src", Dir: true}}
	a.expandedFiles().Add("src")
	a.fileChildren["src"] = []backend.FileEntry{{Path: "src/one.go"}}
	a.reindexFileTree()
	a.fileScroll.ScrollTo(0, 100)
	first, epoch := a.fileScroll, a.fileEpoch
	a.fileLoading = map[string]*explorerFolderRead{"src": {}}
	a.activateTab(1)
	second := a.fileScroll
	if second == first || a.fileEpoch <= epoch || len(a.fileLoading) != 0 || a.expandedFiles().Len() != 0 {
		t.Fatal("another workspace inherited active tree state")
	}
	a.files = []backend.FileEntry{{Path: "docs", Dir: true}}
	a.expandedFiles().Add("docs")
	a.reindexFileTree()
	a.activateTab(0)
	if a.fileScroll != first || !a.expandedFiles().Has("src") || a.expandedFiles().Has("docs") || len(a.fileChildren["src"]) != 1 {
		t.Fatal("workspace lost its tree or its scroll state")
	}
	a.activateTab(1)
	if a.fileScroll != second || !a.expandedFiles().Has("docs") || a.expandedFiles().Has("src") {
		t.Fatal("returning to the second workspace lost its tree state")
	}
}

func TestExplorerSearchSwitchKeepsOrdinaryTree(t *testing.T) {
	a := explorerTabs(t)
	a.files = []backend.FileEntry{{Path: "normal", Dir: true}}
	a.expandedFiles().Add("normal")
	a.fileChildren["normal"] = []backend.FileEntry{{Path: "normal/file.go"}}
	a.reindexFileTree()
	ordinaryScroll := a.fileScroll
	ordinaryScroll.ScrollTo(0, 120)
	a.rememberFileTree() // The search entry point saves this before replacing rows.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.filesF.Search = explorerSearch{Query: "needle", Busy: true, Cancel: cancel}
	entries, children, opened := explorerSearchTree([]backend.FileEntry{{Path: "search/needle.go"}})
	a.files, a.fileChildren = entries, children

	a.resetFileOutline()
	for path := range opened {
		a.expandedFiles().Add(path)
	}
	a.reindexFileTree()

	a.fileScroll = ui.NewScrollState()
	a.activateTab(1)
	if ctx.Err() == nil || a.filesF.Search.Query != "" || a.filesF.Search.Busy {
		t.Fatal("workspace switch retained a search or its pending callback")
	}
	a.activateTab(0)
	if len(a.files) != 1 || a.files[0].Path != "normal" || !a.expandedFiles().Has("normal") || a.expandedFiles().Has("search") || a.fileScroll != ordinaryScroll {
		t.Fatal("search results replaced the remembered ordinary tree")
	}
}

func TestExplorerTreeReleasedOnlyAfterLastWorkspaceTab(t *testing.T) {
	for _, index := range []int{0, 1} {
		t.Run(fmt.Sprint(index), func(t *testing.T) {
			a := explorerTabs(t)
			root := a.tabs[index].Workspace
			a.activateTab(index)
			a.files = []backend.FileEntry{{Path: "src", Dir: true}}
			a.expandedFiles().Add("src")
			a.rememberFileTree()
			a.activateTab(0)
			a.page = "plugin:test"
			a.closeWorkspaceTab(index)
			if a.workspaceTrees[workspaceKey(root)] != nil {
				t.Fatal("closing the last workspace tab retained its tree")
			}
			a.tabs = append(a.tabs, &conversation{ID: "reopened", Workspace: root})
			a.activateTab(len(a.tabs) - 1)
			if a.expandedFiles().Has("src") || len(a.files) != 0 {
				t.Fatal("closed workspace was re-cached during tab activation")
			}
		})
	}
	a := explorerTabs(t)
	root := a.tabs[0].Workspace
	a.files = []backend.FileEntry{{Path: "src", Dir: true}}
	a.expandedFiles().Add("src")
	a.tabs = append(a.tabs, &conversation{ID: "sibling", Workspace: root})
	a.activateTab(2)
	if !a.expandedFiles().Has("src") {
		t.Fatal("same-workspace tab switch reset the tree")
	}
	a.page = "plugin:test"
	a.closeWorkspaceTab(0)
	if !a.expandedFiles().Has("src") {
		t.Fatal("closing a sibling tab cleared a workspace still open")
	}
}
