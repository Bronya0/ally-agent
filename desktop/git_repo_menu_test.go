package desktop

import (
	"strings"
	"testing"

	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestGitRepoMenuRetainsBranchAndStatusContent(t *testing.T) {
	open := ui.NewSignal(true)
	chosen := ""
	repo := backend.GitRepoItem{Path: "repo-id", Name: "repository", Branch: "feature", Ahead: 2, Added: 3, Deleted: 1}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme((&desktop{}).theme())
		c.DisableAnimations()

		uikit.MenuButtonSignal(open, uikit.MenuOptions{Width: 320}, func(b ui.Element) {

			b.Label("repos").Style(s.Width(60), s.Height(28))
		}, func(m *ui.MenuParts) {
			gitRepoMenuItem(m.Item().Key(repo.Path), repo).OnClick(func() { chosen = repo.Path })
		})
	}, 600, 400)
	for _, text := range []string{"repository", "feature", "↑2", "+3", "−1"} {
		if !tt.HasText(text) {
			t.Fatalf("repository menu lost %q: %v", text, tt.Texts())
		}
	}
	open.Set(false)
	tt.Frame()
	repo.Branch = "main"
	open.Set(true)
	tt.Frame()
	if tt.HasText("feature") || !tt.HasText("main") {
		t.Fatal("branch changes did not reach the same repository row")
	}
	if err := tt.Click("repository/main"); err != nil {
		t.Fatal(err)
	}
	if chosen != repo.Path || open.Peek() {
		t.Fatalf("repository selection failed: chosen=%q open=%v", chosen, open.Peek())
	}
}

func TestGitDiffCompletionAndSelectionKeepTheFileTree(t *testing.T) {
	a := &desktop{ready: true, prefs: defaultPrefs(), page: "chat"}
	a.filesF.GitBusy, a.filesF.GitGeneration = true, 2
	a.filesF.GitOpen.Set(true)
	tt := ui.NewTester(a.view, 1000, 650)
	t.Cleanup(tt.Close)
	if !tt.HasText("正在加载 diff") {
		t.Fatal("the dialog did not show a pending load")
	}
	dialogOpen := func() bool {
		_, ok := tt.AccessByRole(ui.RoleDialog, "Git 改动")
		return ok
	}
	if !dialogOpen() {
		t.Fatal("the pending diff is not an accessible dialog")
	}
	if err := tt.Focus("关闭"); err != nil {
		t.Fatal(err)
	}
	if a.finishGitDiff(1, backend.GitDiffResult{Error: "stale"}) {
		t.Fatal("an obsolete request overwrote the active diff")
	}
	a.finishGitDiff(2, backend.GitDiffResult{IsRepo: true, Files: []backend.GitDiffFile{
		{Path: "folder/inside.txt", Status: "M"},
		{Path: "changed.txt", Status: "M", Diff: `@@ -41 +83 @@
-old entry
+new entry`},
	}})
	tt.Frame()
	if !dialogOpen() || !tt.Focused("关闭") {
		t.Fatal("loading the diff dismissed the open dialog or lost keyboard focus")
	}
	if tt.HasText("正在加载 diff") || !tt.HasExactText("inside.txt") {
		t.Fatalf("the result did not replace loading: %v", tt.Texts())
	}
	if err := tt.Click("folder"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("changed.txt"); err != nil {
		t.Fatal(err)
	}
	added, ok := tt.AccessByRole(ui.RoleInsertion, "new entry")
	if !ok || !strings.Contains(added.Description, "83") || tt.HasExactText("inside.txt") {
		t.Fatalf("selecting a file did not show its diff or reset the tree: %+v / %v", added, tt.Texts())
	}
	if removed, ok := tt.AccessByRole(ui.RoleDeletion, "old entry"); !ok || !strings.Contains(removed.Description, "41") {
		t.Fatalf("deleted line lost its original line number: %+v", removed)
	}
	if field, ok := tt.AccessByRole(ui.RoleTextField, "New text"); !ok || !field.ReadOnly {
		t.Fatalf("diff text is not read-only: %+v", field)
	}
	if err := tt.Focus("New text"); err != nil {
		t.Fatal(err)
	}
	tt.Type("should not edit")
	if _, ok := tt.AccessByRole(ui.RoleInsertion, "new entry"); !ok {
		t.Fatal("typing changed a read-only diff")
	}
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleGroup, "Find"); !ok {
		t.Fatalf("native find bar did not open: %v", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("new entry")
	tt.Frame()
	tt.Frame()
	if !tt.HasText("1 of 1") {
		t.Fatalf("find should match the changed text: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if _, open := tt.AccessByRole(ui.RoleGroup, "Find"); open || !dialogOpen() {
		t.Fatal("Escape must close Find without dismissing the diff dialog")
	}
	if err := tt.Click("关闭"); err != nil {
		t.Fatal(err)
	}
	if a.filesF.GitOpen.Peek() || a.filesF.GitGeneration != 3 || dialogOpen() {
		t.Fatal("Close did not dismiss the diff and invalidate the request")
	}
}

func TestGitTreeSeparatesSameNameChanges(t *testing.T) {
	// git rm --cached notes leaves a staged deletion alongside an
	// untracked file. Replacing "doc" by a directory also shares a name.
	files := []backend.GitDiffFile{
		{Path: "doc", Status: "deleted"},
		{Path: "doc/intro", Status: "untracked"},
		{Path: "notes", Status: "deleted", Diff: "@@ -1 +0,0 @@\n-original"},
		{Path: "notes", Status: "untracked", Diff: "@@ -0,0 +1 @@\n+replacement"},
	}
	tree := buildGitTree(files)
	if len(tree) != 4 || tree[0].index != -1 || len(tree[0].children) != 1 || tree[0].children[0].index != 1 ||
		tree[1].index != 0 || tree[2].index != 2 || tree[3].index != 3 {
		t.Fatalf("changes were merged by path: %+v", tree)
	}
	a := &desktop{ready: true, prefs: defaultPrefs(), page: "chat"}
	a.filesF.GitOpen.Set(true)
	a.filesF.GitTree = tree
	a.filesF.GitData = backend.GitDiffResult{IsRepo: true, Files: files}
	tt := ui.NewTester(a.view, 1000, 650)
	t.Cleanup(tt.Close)
	for i, want := range []string{"original", "replacement"} {
		a.gitDiffChoice().Set(tree[i+2].path)
		tt.Frame()
		role := []ui.AccessRole{ui.RoleDeletion, ui.RoleInsertion}[i]
		if _, ok := tt.AccessByRole(role, want); !ok || !tt.HasExactText("intro") {
			t.Fatalf("missing %q or directory contents: %v", want, tt.Texts())
		}
	}
}

func TestComposerGitRepoPopupSurvivesUnrelatedFooterRefresh(t *testing.T) {
	conv := &conversation{ID: "git-footer", Workspace: t.TempDir(), Model: "provider / model"}
	state := conv.uiState()
	state.FooterLoaded, state.GitLoaded = true, true
	state.Git = backend.GitStatus{IsMultiRepo: true, Repos: []backend.GitRepoItem{{Name: "first-repo", Path: "first", Branch: "main"}, {Name: "second-repo", Path: "second", Branch: "dev"}}}
	a := &desktop{prefs: defaultPrefs()}
	tt := ui.NewTester(func() { ui.Current().SetTheme(a.theme()); ui.Current().DisableAnimations(); a.composer(conv) }, 1200, 600)
	t.Cleanup(tt.Close)
	if err := tt.Click("查看 Git 改动 · 2 repos"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("first-repo") || !tt.HasText("second-repo") {
		t.Fatalf("repository chooser did not open: %v", tt.Texts())
	}
	conv.publishFooter()
	tt.Frame()
	if !tt.HasText("first-repo") {
		t.Fatal("an unrelated footer refresh dismissed Git repository chooser")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText("first-repo") {
		t.Fatal("Escape did not dismiss open Git popup")
	}
	state.Git = backend.GitStatus{IsMultiRepo: true, Repos: []backend.GitRepoItem{{Name: "new-repo", Path: "new", Branch: "changed"}, {Name: "second-repo", Path: "second", Branch: "dev"}}}
	conv.publishFooter()
	tt.Frame()
	if err := tt.Click("查看 Git 改动 · 2 repos"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("new-repo") || tt.HasText("first-repo") {
		t.Fatal("changed repository list was not rendered")
	}
}
