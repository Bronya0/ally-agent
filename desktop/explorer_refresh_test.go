package desktop

import (
	backend "ally-dev/internal/app"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo"
)

func TestExplorerKeepsLiteralBackslashInNativeListingAndSearch(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("backslash is a path separator on Windows")
	}
	const dir = "docs\\work"
	const child = dir + "/notes.md"
	const other = "docs/work/notes.md"
	a := &desktop{}
	a.prepareFileTree(t.TempDir())
	entries := []backend.FileEntry{{Path: dir, Dir: true}, {Path: "docs", Dir: true}}
	a.applyFileTreeEntries("", entries)
	a.expandedFiles().Add(dir)
	a.applyFileTreeEntries(dir, []backend.FileEntry{{Path: child}})
	a.applyFileTreeEntries("docs/work", []backend.FileEntry{{Path: other}})
	a.applyFileTreeEntries("", append(slices.Clone(entries), backend.FileEntry{Path: "extra.txt"}))
	if !a.expandedFiles().Has(dir) || !slices.Equal(a.fileTreeKids(dir), []string{child}) ||
		!slices.Equal(a.fileTreeKids("docs/work"), []string{other}) || a.fileIndex.nodes[dir].depth != 0 ||
		fileParent(child) != dir || fileParent(dir) != "." {
		t.Fatalf("literal and nested paths collided: roots=%q literal=%q nested=%q", a.fileIndex.roots, a.fileTreeKids(dir), a.fileTreeKids("docs/work"))
	}
	_, children, _ := explorerSearchTree([]backend.FileEntry{{Path: child}, {Path: other}})
	if literal, nested := children[dir], children["docs/work"]; len(literal) != 1 || literal[0].Path != child || len(nested) != 1 || nested[0].Path != other {
		t.Fatalf("search synthetic parents merged two native paths: %v", children)
	}
}

func TestExplorerFolderRequestListsWhitespaceDirectoryNotRoot(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("use literal POSIX directory names")
	}
	home := t.TempDir()
	t.Setenv("ALLY_DATA_DIR", home)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const dir = " \u00a0"
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, dir), 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir + "/child.txt", "root-only.txt"} {
		if err := os.WriteFile(filepath.Join(root, path), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	core := backend.NewApp()
	result, err := core.ListFiles(backend.ListFilesRequest{Workspace: root, Path: explorerFolderListPath(dir), MaxDepth: 1})
	if err != nil || len(result.Entries) != 1 || result.Entries[0].Path != dir+"/child.txt" {
		t.Fatalf("expanded directory should list only its child: entries=%v err=%v", result.Entries, err)
	}
	if explorerFolderListPath("") != "" || explorerFolderListPath(" dir ") != " dir " {
		t.Fatal("root request or nonblank path changed")
	}
}

func TestExplorerRefreshOnlyWhileOpen(t *testing.T) {
	// An empty workspace still prepares the tree but launches no disk worker.
	a := &desktop{
		core: &backend.App{}, win: &mygo.Window{}, tabs: []*conversation{{ID: "chat"}},
		mainWindowHidden: true, // No native window loop for resuming document previews.
	}
	a.refreshFiles()
	if a.fileEpoch != 0 || a.fileLoading != nil {
		t.Fatal("hidden explorer started a refresh")
	}
	a.setExplorerOpen(true)
	if a.fileLoading == nil {
		t.Fatal("opening the explorer did not prepare a fresh tree")
	}
	a.setExplorerOpen(false)
	epoch := a.fileEpoch
	a.refreshFiles()
	if a.fileEpoch != epoch || a.fileLoading != nil {
		t.Fatal("refresh restarted after closing the explorer")
	}
}

func TestExplorerRefreshPreservesExpandedDirectories(t *testing.T) {
	root := t.TempDir()
	a := &desktop{}
	a.prepareFileTree(root)
	a.files = []backend.FileEntry{{Path: "src", Dir: true}, {Path: "closed", Dir: true}}
	a.expandedFiles().Add("src")
	a.expandedFiles().Add("src/nested")
	a.fileChildren["src"] = []backend.FileEntry{{Path: "src/nested", Dir: true}}
	a.fileChildren["src/nested"] = []backend.FileEntry{{Path: "src/nested/old.go"}}
	a.fileChildren["closed"] = []backend.FileEntry{{Path: "closed/stale.go"}}
	a.fileLoading["src"] = &explorerFolderRead{}
	a.reindexFileTree()

	a.prepareFileTree(root)
	if !a.expandedFiles().Has("src") || !a.expandedFiles().Has("src/nested") || len(a.files) != 2 || len(a.fileChildren["src/nested"]) != 1 {
		t.Fatal("refresh collapsed or blanked the visible tree")
	}
	if _, cached := a.fileChildren["closed"]; cached || len(a.fileLoading) != 0 {
		t.Fatal("refresh retained a stale collapsed listing or pending read")
	}
	a.applyFileTreeEntries("", []backend.FileEntry{{Path: "src", Dir: true}, {Path: "new.txt"}})
	a.applyFileTreeEntries("src", []backend.FileEntry{{Path: "src/nested", Dir: true}})
	a.applyFileTreeEntries("src/nested", []backend.FileEntry{{Path: "src/nested/new.go"}})
	if !a.expandedFiles().Has("src/nested") || a.fileChildren["src/nested"][0].Path != "src/nested/new.go" {
		t.Fatal("refresh failed to update nested contents while keeping them expanded")
	}
	// A collapse made while the refresh is pending must win over the response.
	a.expandedFiles().Delete("src")
	a.applyFileTreeEntries("", a.files)
	if a.expandedFiles().Has("src") {
		t.Fatal("refresh undid a user collapse")
	}
	if a.fileBranchOpen("src/nested") {
		t.Fatal("remembered expansion below a collapsed ancestor would trigger IO")
	}
	a.expandedFiles().Add("src")
	if !a.fileBranchOpen("src/nested") || a.fileBranchOpen("closed") {
		t.Fatal("refresh must read only visible expanded branches")
	}
}

func TestExplorerRefreshRemovesDeletedBranchesAndResetsWorkspace(t *testing.T) {
	a := &desktop{}
	a.prepareFileTree(t.TempDir())
	a.files = []backend.FileEntry{{Path: "gone", Dir: true}, {Path: "gone-other", Dir: true}}
	for _, path := range []string{"gone", "gone/nested", "gone-other"} {
		a.expandedFiles().Add(path)
		a.fileChildren[path] = []backend.FileEntry{{Path: path + "/old.txt"}}
		a.fileLoading[path] = &explorerFolderRead{}
	}
	a.reindexFileTree()
	// Replacing a directory with a file removes its old subtree as well.
	a.applyFileTreeEntries("", []backend.FileEntry{{Path: "gone"}, {Path: "gone-other", Dir: true}})
	for _, path := range []string{"gone", "gone/nested"} {
		if a.expandedFiles().Has(path) || a.fileChildren[path] != nil || a.fileLoading[path] != nil {
			t.Fatalf("deleted branch retained: %s", path)
		}
	}
	if !a.expandedFiles().Has("gone-other") {
		t.Fatal("removed an unrelated directory with the same prefix")
	}
	a.prepareFileTree(t.TempDir())
	if len(a.files)+a.expandedFiles().Len()+len(a.fileChildren)+len(a.fileLoading) != 0 {
		t.Fatal("workspace switch retained another workspace's tree")
	}
}

func TestExplorerFolderRefreshRetainsRowsUntilReplacement(t *testing.T) {
	a := &desktop{}
	a.prepareFileTree(t.TempDir())
	a.applyFileTreeEntries("", []backend.FileEntry{{Path: "src", Dir: true}})
	a.applyFileTreeEntries("src", []backend.FileEntry{{Path: "src/old.go"}})
	a.refreshFolder("src")
	if kids := a.fileTreeKids("src"); len(kids) != 1 || kids[0] != "src/old.go" {
		t.Fatalf("rows while refreshing: %v", kids)
	}
	a.applyFileTreeEntries("src", nil)
	if kids, loaded := a.fileIndex.kids["src"]; !loaded || len(kids) != 0 {
		t.Fatalf("empty directory not published: %v", kids)
	}
}

func TestExplorerRefreshRemovesCollapsedBranchListings(t *testing.T) {
	a := &desktop{}
	a.prepareFileTree(t.TempDir())
	a.applyFileTreeEntries("", []backend.FileEntry{{Path: "gone", Dir: true}, {Path: "gone-other", Dir: true}})
	a.applyFileTreeEntries("gone", []backend.FileEntry{{Path: "gone/nested", Dir: true}})
	a.applyFileTreeEntries("gone/nested", []backend.FileEntry{{Path: "gone/nested/old.txt"}})
	a.applyFileTreeEntries("gone-other", []backend.FileEntry{{Path: "gone-other/keep.txt"}})
	// Both listings remain cached after the user collapses the directories.
	a.applyFileTreeEntries("", []backend.FileEntry{{Path: "gone"}, {Path: "gone-other", Dir: true}})
	if kids := a.fileTreeKids("gone"); kids != nil {
		t.Fatalf("regular file retained a disclosure arrow and stale children: %v", kids)
	}
	for _, path := range []string{"gone", "gone/nested"} {
		if _, cached := a.fileChildren[path]; cached {
			t.Fatalf("removed collapsed branch retained its listing: %s", path)
		}
	}
	if kids := a.fileTreeKids("gone-other"); len(kids) != 1 || kids[0] != "gone-other/keep.txt" {
		t.Fatalf("unrelated collapsed listing was lost: %v", kids)
	}
	// Recreating the directory must start with an unloaded branch.
	a.applyFileTreeEntries("", []backend.FileEntry{{Path: "gone", Dir: true}, {Path: "gone-other", Dir: true}})
	if kids := a.fileTreeKids("gone"); kids == nil || len(kids) != 0 {
		t.Fatalf("recreated directory inherited the deleted tree: %v", kids)
	}
}

func TestExplorerFolderReadIgnoresReplacedRequest(t *testing.T) {
	for _, oldErr := range []error{nil, errors.New("old directory was removed")} {
		name := "success"
		if oldErr != nil {
			name = "failure"
		}
		t.Run(name, func(t *testing.T) {
			a := &desktop{}
			a.prepareFileTree(t.TempDir())
			entries := []backend.FileEntry{{Path: "src", Dir: true}}
			a.applyFileTreeEntries("", entries)
			a.expandedFiles().Add("src")
			old := &explorerFolderRead{epoch: a.fileEpoch}
			a.fileLoading["src"] = old
			a.applyFileTreeEntries("", nil)
			a.applyFileTreeEntries("", entries)
			a.expandedFiles().Add("src")
			current := &explorerFolderRead{epoch: a.fileEpoch}
			a.fileLoading["src"] = current
			a.finishFolderChildren("src", old, backend.ListFilesResult{Entries: []backend.FileEntry{{Path: "src/old.txt"}}}, oldErr, false)
			if a.fileLoading["src"] != current || !a.expandedFiles().Has("src") {
				t.Fatal("old response cleared the replacement read or collapsed its directory")
			}
			if _, loaded := a.fileChildren["src"]; loaded {
				t.Fatal("old response published a deleted directory's children")
			}
			a.finishFolderChildren("src", current, backend.ListFilesResult{Entries: []backend.FileEntry{{Path: "src/new.txt"}}}, nil, false)
			if kids := a.fileTreeKids("src"); len(kids) != 1 || kids[0] != "src/new.txt" || a.fileLoading["src"] != nil {
				t.Fatalf("replacement read did not publish and finish: %v", kids)
			}
		})
	}
}
