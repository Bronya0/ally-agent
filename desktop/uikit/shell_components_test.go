package uikit

import (
	"fmt"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var shellTestIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16"><path d="M2 8h12" stroke="currentColor"/></svg>`))

func TestPaneToolbarClipsActionsButKeepsCloseFixed(t *testing.T) {
	state := ui.NewScrollState()
	hits := 0
	tt := chineseTester(func() {
		ui.Current().DisableAnimations()
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			PaneToolbar("lane", state, func() {
				PaneToolbarTitle("title", "Long title", "Long title")
				for i := range 7 {
					i := i
					ui.ButtonBase().Key(i).Label(fmt.Sprintf("action%v", i)).Style(s.Width(72), s.Height(28), s.NoShrink(true)).
						OnClick(func() { hits = i + 1 }).Children(func() { ui.Text(fmt.Sprint(i)) })
				}
			}, func() {
				CaptionButton("close", "close", shellTestIcon, s.Palette.Background, false, func() { hits = -1 })
			})
		})
	}, 260, 160)
	t.Cleanup(tt.Close)
	closeBefore, ok := tt.AccessNamed("close")
	if !ok || closeBefore.Offscreen || closeBefore.Bounds.X+closeBefore.Bounds.W > 260 {
		t.Fatalf("fixed action clipped: %+v", closeBefore)
	}
	start, ok := tt.AccessNamed("action0")
	if !ok || start.Offscreen {
		t.Fatal("start not visible")
	}
	tt.Scroll(start.Bounds.Center(), 0, 2000)
	tt.Advance(time.Second)
	last, ok := tt.AccessNamed("action6")
	if !ok || last.Offscreen {
		t.Fatal("last action not revealed")
	}
	closeAfter, ok := tt.AccessNamed("close")
	if !ok || closeBefore.Bounds != closeAfter.Bounds {
		t.Fatal("fixed action moved after scrolling")
	}
	tt.ClickAt(last.Bounds.Center())
	if hits != 7 {
		t.Fatalf("expected final action, got %d", hits)
	}
	tt.ClickAt(closeAfter.Bounds.Center())
	if hits != -1 {
		t.Fatal("fixed action not clickable")
	}
}

func TestNavItemExpandedAndCollapsedKeepButtonAction(t *testing.T) {
	for _, expanded := range []bool{true, false} {
		t.Run(fmt.Sprintf("expanded=%t", expanded), func(t *testing.T) {
			hits := 0
			tt := chineseTester(func() {
				ui.Current().DisableAnimations()
				ui.Column().Style(s.Width(200)).Children(func() {
					NavItem("nav", "Library", NavItemOptions{Expanded: expanded, Active: true, Icon: shellTestIcon}).OnClick(func() { hits++ })
				})
			}, 300, 200)
			t.Cleanup(tt.Close)
			b, ok := tt.AccessNamed("Library")
			if !ok {
				t.Fatal("missing button")
			}
			if !expanded && (b.Bounds.W != NavBadgeSize || b.Bounds.H != NavBadgeSize) {
				t.Fatalf("collapsed entry not square: %+v", b.Bounds)
			}
			if err := tt.Click("Library"); err != nil {
				t.Fatal(err)
			}
			if hits != 1 {
				t.Fatalf("action called %d times", hits)
			}
		})
	}
}

func TestPropertyRowKeepsCopyActionAndValue(t *testing.T) {
	hits := 0
	tt := chineseTester(func() {
		PropertySection("DETAILS", func() {
			PropertyRow("Path", "/fixture/long/path", PropertyRowOptions{Action: func() {
				IconButtonSized("copy", "Copy", shellTestIcon, 18, 12, IconQuiet, func() { hits++ })
			}})
		})
	}, 300, 220)
	t.Cleanup(tt.Close)
	label, ok := tt.Find("Path")
	if !ok {
		t.Fatal("missing label")
	}
	value, ok := tt.Find("/fixture/long/path")
	if !ok || value.X < label.X+label.W {
		t.Fatal("missing property value or overlapped label")
	}
	if err := tt.Click("Copy"); err != nil {
		t.Fatal(err)
	}
	if hits != 1 {
		t.Fatal("action not called")
	}
}

func TestSidebarSectionHeaderActionsRemainIndependent(t *testing.T) {
	toggles, adds := 0, 0
	tt := chineseTester(func() {
		NavigationRail(true, 45, s.Palette.Background, s.Palette.Border, func() {
			NavigationSection("section", func() {
				SidebarSectionHeader("section", "Workspace", NavInset, shellTestIcon, func() { toggles++ }, func(show func() bool) {
					HoverAction(IconButton("add", "Add", shellTestIcon, 22, IconQuiet, func() { adds++ }), show, false)
				})
			})
		})
	}, 260, 200)
	t.Cleanup(tt.Close)
	if err := tt.Click("Add"); err != nil {
		t.Fatal(err)
	}
	if toggles != 0 || adds != 1 {
		t.Fatalf("action toggled section: %d/%d", toggles, adds)
	}
	if err := tt.Click("Workspace"); err != nil {
		t.Fatal(err)
	}
	if toggles != 1 || adds != 1 {
		t.Fatalf("toggle activated add: %d/%d", toggles, adds)
	}
}

func TestTitleBarKeepsLeadingWidthAndControlsReachable(t *testing.T) {
	hits := 0
	tt := chineseTester(func() {
		WindowSurface(func() {
			TitleBar(s.Palette.Background, s.Palette.Border, func() float32 { return 100 }, func() {
				TitleBarLeading("leading", "Brand", func() float32 { return 100 }, 6, func() { ui.Text("Brand") })
				TitleBarTabs(func() {
					ui.ButtonBase().Label("Tab").Style(s.Width(70), s.Height(s.Fill)).OnClick(func() { hits++ }).Children(func() { ui.Text("Tab") })
				})
				CaptionButton("close", "Close", shellTestIcon, s.Palette.Background, true, func() { hits += 10 })
			})
		})
	}, 330, 200)
	t.Cleanup(tt.Close)
	b, ok := tt.AccessNamed("Tab")
	if !ok || b.Offscreen || b.Bounds.X < 100 {
		t.Fatalf("tab overlaps leading area: %+v", b)
	}
	c, ok := tt.AccessNamed("Close")
	if !ok || c.Offscreen || c.Bounds.X+c.Bounds.W > 330 {
		t.Fatalf("caption clipped: %+v", c)
	}
	if err := tt.Click("Tab"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Close"); err != nil {
		t.Fatal(err)
	}
	if hits != 11 {
		t.Fatalf("button action failed: %d", hits)
	}
}

func TestTitleBarTracksNativeInsetsWithoutRemountingContents(t *testing.T) {
	mounts := 0
	tt := chineseTester(func() {
		WindowSurface(func() {
			TitleBar(s.Palette.Background, s.Palette.Border, func() float32 { return 100 }, func() {
				mounts++
				TitleBarLeading("leading", "Brand", func() float32 { return 100 }, 6, func() { ui.Text("Brand") })
				TitleBarTabs(func() {
					ui.ButtonBase().Label("Tab").Style(s.Width(70), s.Height(s.Fill)).Children(func() { ui.Text("Tab") })
				})
			})
		})
	}, 400, 200)
	t.Cleanup(tt.Close)
	before, ok := tt.AccessNamed("Tab")
	if !ok {
		t.Fatal("missing tab")
	}
	tt.SetTitleBar(ui.TitleBar{Height: 52, Left: 78, Right: 30, Bottom: 30})
	after, ok := tt.AccessNamed("Tab")
	if !ok || after.Bounds.X != before.Bounds.X+78 || after.Bounds.H != 52 {
		t.Fatalf("native inset not applied: before=%+v after=%+v", before.Bounds, after.Bounds)
	}
	if mounts != 1 {
		t.Fatalf("inset change rebuilt content %d times", mounts)
	}
	tt.SetTitleBar(ui.TitleBar{})
	back, ok := tt.AccessNamed("Tab")
	if !ok || back.Bounds != before.Bounds {
		t.Fatalf("native inset not cleared: before=%+v after=%+v", before.Bounds, back.Bounds)
	}
}

func TestPageHeaderKeepsActionVisibleBesideLongTitle(t *testing.T) {
	hits := 0
	tt := chineseTester(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			PageHeader("An exceptionally long title that should not push actions outside the pane", "A long explanation for this page's role", func() {
				ui.ButtonBase().Label("Add").Style(s.Width(48), s.Height(28), s.NoShrink(true)).OnClick(func() { hits++ }).Children(func() { ui.Text("Add") })
			})
		})
	}, 240, 200)
	t.Cleanup(tt.Close)
	action, ok := tt.AccessNamed("Add")
	if !ok || action.Offscreen || action.Bounds.X+action.Bounds.W > 240 {
		t.Fatalf("header action clipped: %+v", action.Bounds)
	}
	if err := tt.Click("Add"); err != nil {
		t.Fatal(err)
	}
	if hits != 1 {
		t.Fatal("action didn't fire")
	}
}

func TestIndentedTreeRowExposesNativeExpansionState(t *testing.T) {
	expanded := ui.NewSet[string]()
	tt := chineseTester(func() {
		QuietTree([]string{"folder", "other"}, func(v string) string { return v }, func(v string) []string {
			if v == "folder" {
				return []string{"child"}
			}
			return nil
		}, func(v string, row ui.TreeRow) {
			IndentedTreeRow(row, v, IndentedTreeRowOptions{Depth: row.Depth(), Branch: row.HasChildren(), Expanded: row.Expanded})
		}, 23, s.Palette.Accent).Expanded(expanded).Prefix(func(ui.TreeRow) {}).RowLabel(func(v string) string { return v })
	}, 260, 180)
	t.Cleanup(tt.Close)
	check := func(want bool) {
		t.Helper()
		node, ok := tt.AccessByRole(ui.RoleTreeItem, "folder")
		if !ok || !node.Expandable || node.Expanded != want {
			t.Fatalf("expansion state: %+v, want %v", node, want)
		}
	}
	check(false)
	expanded.Add("folder")
	tt.Frame()
	check(true)
	if child, ok := tt.AccessByRole(ui.RoleTreeItem, "child"); !ok || child.Expandable {
		t.Fatalf("child accessibility: %+v", child)
	}
	expanded.Delete("folder")
	tt.Frame()
	check(false)
}

func TestSidebarSectionHeaderKeyboardRevealsActions(t *testing.T) {
	adds, toggles := 0, 0
	tt := chineseTester(func() {
		SidebarSectionHeader("section", "Workspace", NavInset, shellTestIcon, func() { toggles++ }, func(show func() bool) {
			HoverAction(IconButton("add", "Add", shellTestIcon, 22, IconQuiet, func() { adds++ }), show, false)
		})
	}, 210, 120)
	t.Cleanup(tt.Close)
	tt.MoveTo(ui.Point{X: 205, Y: 100})
	tt.Key(0, ui.KeyTab)
	if !tt.Focused("Workspace") {
		t.Fatal("workspace heading not keyboard focusable")
	}
	tt.Key(0, ui.KeyTab)
	if !tt.Focused("Add") {
		t.Fatal("hidden action not revealed by keyboard focus")
	}
	tt.Key(0, ui.KeyEnter)
	if adds != 1 || toggles != 0 {
		t.Fatalf("keyboard action returned %d/%d", adds, toggles)
	}
}
