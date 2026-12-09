package uikit

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestTabStylesNavigationAndStableLayout(t *testing.T) {
	for _, style := range []TabStyle{TabLine, TabSegmented} {
		for _, secondary := range []bool{false, true} {
			selected, changes := 0, 0
			tt := chineseTester(func() {
				ui.Column().Children(func() {

					TabsWithOptions(&selected, TabOptions{Style: style, Secondary: secondary}, "First", "Second", "Third").OnChange(func() { changes++ })
				})
			}, 420, 100)
			before, _ := tt.Find("Second")
			if err := tt.Click("Second"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			after, _ := tt.Find("Second")
			if selected != 1 || changes != 1 || before != after {
				t.Fatalf("style %d secondary=%v unstable selection: %d %d %v %v", style, secondary, selected, changes, before, after)
			}
			tt.Key(0, ui.KeyRight)
			tt.Frame()
			if selected != 2 || changes != 2 {
				t.Fatal("keyboard navigation failed")
			}
			tt.Key(0, ui.KeyHome)
			tt.Frame()
			if selected != 0 {
				t.Fatal("Home failed")
			}
		}
	}
}

func TestNativeTabsSelectionAndKeyboard(t *testing.T) {
	selected, changes := 0, 0
	tt := chineseTester(func() {

		TabsWithOptions(&selected, TabOptions{Style: TabNative}, "First", "Second", "Third").OnChange(func() { changes++ })
	}, 420, 100)
	if err := tt.Click("Second"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if selected != 1 || changes != 1 {
		t.Fatalf("click: selected=%d changes=%d", selected, changes)
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if selected != 2 || changes != 2 {
		t.Fatalf("keyboard: selected=%d changes=%d", selected, changes)
	}
}

func TestTabsSignalRetainsSelectionAndKeyboardFocusOnThemeChange(t *testing.T) {
	selected := ui.NewSignal(0)
	changes := 0
	var ctx *ui.Context
	tt := chineseTester(func() {
		ctx = ui.Current()
		TabsSignal(selected, TabOptions{Style: DefaultTabStyle}, "First", "Second", "Third").OnChange(func() { changes++ })
	}, 420, 100)
	t.Cleanup(tt.Close)
	if err := tt.Click("Second"); err != nil {
		t.Fatal(err)
	}
	// Leave the pointer on the selected tab when changing the appearance.
	theme := ui.DarkTheme()
	if ctx.Theme().Dark {
		theme = ui.LightTheme()
	}
	ctx.SetTheme(theme)
	tt.Frame()
	tab, ok := tt.AccessByRole(ui.RoleTab, "Second")
	if !ok || !tab.Selected || selected.Peek() != 1 || changes != 1 {
		t.Fatal("changing the theme changed the selected tab or fired another action")
	}
	tt.Key(0, ui.KeyRight)
	if selected.Peek() != 2 || changes != 2 {
		t.Fatal("the tab lost keyboard focus after the theme change")
	}
}
