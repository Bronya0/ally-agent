package desktop

import (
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
	dialogID := func() uint64 {
		for _, node := range tt.Access().Nodes {
			if node.Role == ui.RoleDialog {
				return node.ID
			}
		}
		return 0
	}
	id := dialogID()
	if id == 0 {
		t.Fatal("the pending diff is not an accessible dialog")
	}
	if a.finishGitDiff(1, backend.GitDiffResult{Error: "stale"}) {
		t.Fatal("an obsolete request overwrote the active diff")
	}
	a.finishGitDiff(2, backend.GitDiffResult{IsRepo: true, Files: []backend.GitDiffFile{
		{Path: "folder/inside.txt", Status: "M"},
		{Path: "changed.txt", Status: "M", Diff: `@@ -1 +1 @@
-old entry
+new entry`},
	}})
	tt.Frame()
	if dialogID() != id {
		t.Fatal("loading the diff replaced the open dialog")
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
	if !tt.HasText("new entry") || tt.HasExactText("inside.txt") {
		t.Fatalf("selecting a file did not show its diff or reset the tree: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	if a.filesF.GitOpen.Peek() || a.filesF.GitGeneration != 3 || dialogID() != 0 {
		t.Fatal("Escape did not dismiss the diff and invalidate the request")
	}
}
