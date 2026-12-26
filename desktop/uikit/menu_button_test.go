package uikit

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestMenuButtonWorksDuringAnimatedOpening(t *testing.T) {
	for _, dark := range []bool{false, true} {
		t.Run(map[bool]string{false: "light", true: "dark"}[dark], func(t *testing.T) {
			var open bool
			chosen := 0
			tt := chineseTester(func() {
				c := ui.Current()
				if dark {
					c.SetTheme(ui.DarkTheme())
				} else {
					c.SetTheme(ui.LightTheme())
				}
				ui.Column().Style(s.Padding(20)).Children(func() {

					MenuButton(&open, MenuOptions{Width: 180}, func(b ui.Element) {
						b.Label("打开菜单").Style(s.Width(100), s.Height(32)).Children(func() { ui.Text("打开菜单") })
					}, func(m *ui.MenuParts) {
						MenuItem(m, "item", "执行操作", MenuItemOptions{}).OnClick(func() { chosen++ })
					})
				})
			}, 400, 300)
			if err := tt.Click("打开菜单"); err != nil {
				t.Fatal(err)
			}
			if !open {
				t.Fatal("animated menu did not open")
			}
			tt.Advance(OverlayDuration / 2)
			if err := tt.Click("执行操作"); err != nil {
				t.Fatal(err)
			}
			if chosen != 1 || open {
				t.Fatalf("choice during opening: chosen=%d open=%v", chosen, open)
			}
			tt.Advance(OverlayDuration + time.Millisecond)
			if err := tt.Click("打开菜单"); err != nil {
				t.Fatal(err)
			}
			tt.Key(0, ui.KeyHome)
			tt.Key(0, ui.KeyEnter)
			if chosen != 2 || open {
				t.Fatalf("keyboard choice: chosen=%d open=%v", chosen, open)
			}
		})
	}
}

func TestMenuButtonWithReducedMotion(t *testing.T) {
	var open bool
	chosen := false
	tt := chineseTester(func() {

		MenuButton(&open, MenuOptions{Width: 180}, func(b ui.Element) {
			b.Label("打开").Style(s.Width(80), s.Height(30))
		}, func(m *ui.MenuParts) {
			MenuItem(m, "choice", "选项", MenuItemOptions{}).OnClick(func() { chosen = true })
		})
	}, 300, 200)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	tt.Frame()
	if err := tt.Click("打开"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("选项"); err != nil {
		t.Fatal(err)
	}
	if !chosen || open {
		t.Fatalf("reduced-motion menu: chosen=%v open=%v", chosen, open)
	}
}

func TestMenuButtonKeyboardSkipsDisabledAndRestoresFocus(t *testing.T) {
	var open bool

	var trigger ui.Element
	chosen := 0
	tt := chineseTester(func() {
		c := ui.Current()
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {

			MenuButton(&open, MenuOptions{Width: 200}, func(b ui.Element) {

				b.Ref(&trigger).Label("actions").Style(s.Width(60), s.Height(28)).Children(func() { ui.Text("actions") })
			}, func(m *ui.MenuParts) {
				MenuItem(m, "first", "first", MenuItemOptions{})
				MenuItem(m, "disabled", "disabled", MenuItemOptions{}).Disabled(true).OnClick(func() { t.Fatal("disabled item activated") })
				MenuItem(m, "last", "last", MenuItemOptions{}).OnClick(func() { chosen++ })
			})
		})
	}, 400, 300)
	if err := tt.Click("actions"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if open || chosen != 1 || tt.HasText("last") {
		t.Fatalf("keyboard choice did not close exactly once: open=%v chosen=%d", open, chosen)
	}
	// Focus returned to the trigger, so Down can open it again.
	tt.Key(0, ui.KeyDown)
	if !open || !tt.HasText("first") {
		t.Fatal("closing the menu lost its trigger's focus")
	}
	tt.Key(0, ui.KeyEscape)
	if open || chosen != 1 {
		t.Fatal("Escape changed the choice or left the menu open")
	}
}

func TestMenuButtonExternalOpenAndStableItemIdentity(t *testing.T) {
	open := true
	order := []string{"alpha", "beta"}
	chosen := ""
	tt := chineseTester(func() {
		c := ui.Current()
		c.DisableAnimations()

		MenuButton(&open, MenuOptions{Width: 200}, func(b ui.Element) { b.Label("items").Style(s.Width(60), s.Height(28)) }, func(m *ui.MenuParts) {
			for _, id := range order {
				id := id
				MenuItem(m, id, id, MenuItemOptions{}).OnClick(func() { chosen = id })
			}
		})
	}, 400, 300)
	if !tt.HasText("beta") {
		t.Fatal("externally opened menu did not show")
	}
	order = []string{"beta", "alpha"}
	tt.Frame()
	if err := tt.Click("beta"); err != nil {
		t.Fatal(err)
	}
	if chosen != "beta" || open {
		t.Fatalf("reordered menu chose %q, open=%v", chosen, open)
	}
	open = true
	tt.Frame()
	open = false
	tt.Frame()
	if tt.HasText("beta") {
		t.Fatal("external close did not remove the menu")
	}
}

func TestMenuItemLongSubtitleHasTooltipOnlyWhenClipped(t *testing.T) {
	const subtitle = "Provider model with a relatively long identifier"
	width := ui.NewSignal(float32(360))
	selected := 0
	tt := chineseTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(32), s.Align(s.Start)).Children(func() {
			MenuItemOn(ui.ButtonBase().Key("row"), "Model", MenuItemOptions{Subtitle: subtitle, Trailing: "high"}).
				Style(s.Width(width.Get)).OnClick(func() { selected++ })
		})
	}, 440, 220)
	t.Cleanup(tt.Close)
	count := func() int {
		n := 0
		for _, text := range tt.Texts() {
			if text == subtitle {
				n++
			}
		}
		return n
	}
	point := func() ui.Point {
		r, ok := tt.Find(subtitle)
		if !ok {
			t.Fatal("missing subtitle")
		}
		return r.Center()
	}
	tt.MoveTo(point())
	tt.Advance(time.Second)
	if count() != 1 {
		t.Fatal("fitting subtitle has redundant tooltip")
	}
	tt.MoveTo(ui.Point{X: 420, Y: 200})
	width.Set(160)
	tt.Frame()
	tt.MoveTo(point())
	tt.Advance(time.Second)
	if count() != 2 {
		t.Fatal("clipped subtitle has no tooltip")
	}
	if err := tt.Click("Model"); err != nil || selected != 1 {
		t.Fatalf("tooltip interfered with selection: %v (%d)", err, selected)
	}
}
