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
