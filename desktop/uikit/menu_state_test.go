package uikit

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestMenuButtonLockClosesAnOpenMenu(t *testing.T) {
	open, locked := ui.NewSignal(true), ui.NewSignal(false)
	calls := 0
	tt := chineseTester(func() {
		c := ui.Current()
		c.DisableAnimations()

		MenuButtonSignal(open, MenuOptions{Width: 200}, func(b ui.Element) {
			b.Label("trigger").Style(s.Width(60), s.Height(28)).Disabled(locked).DimDisabled(false)
		}, func(m *ui.MenuParts) {
			MenuItem(m, "action", "action", MenuItemOptions{}).OnClick(func() { calls++ })
		})
	}, 400, 300)
	if !tt.HasText("action") {
		t.Fatal("idle menu missing")
	}
	locked.Set(true)
	open.Set(false)
	tt.Frame()
	if open.Peek() || tt.HasText("action") {
		t.Fatal("locking the trigger left an actionable menu visible")
	}
	tt.ClickAt(ui.Point{X: 30, Y: 14})
	tt.Key(0, ui.KeyDown)
	if open.Peek() || calls != 0 {
		t.Fatal("locked menu activated")
	}
	locked.Set(false)
	tt.Frame()
	if err := tt.Click("trigger"); err != nil {
		t.Fatal(err)
	}
	if !open.Peek() || !tt.HasText("action") {
		t.Fatal("menu did not recover after unlocking")
	}
}
