// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"
	"time"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// railWithPlugins builds a rail with the built-in menus and given plugin pages.
func railWithPlugins(t *testing.T, plugins ...backend.PluginInfo) (*desktop, *ui.Tester) {
	t.Helper()
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), pluginsRevision: 1, plugins: plugins}
	a.prefs.RailExpanded = true
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(a.prefs.RailWidth), s.Height(s.Fill)).Children(func() { a.rail() })
	}, 620, 620)
	tester.Frame()
	return a, tester
}

func pluginPage(id, name string, group *backend.PluginGroup) backend.PluginInfo {
	return backend.PluginInfo{ID: id, Name: name, Mode: "plugin:" + id, Enabled: true, Valid: true, Group: group,
		Menu: backend.PluginMenu{Title: name}}
}

// openRailGroup opens the group flyout by hovering over its entry.
func openRailGroup(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	box, ok := tester.Find(label)
	if !ok {
		t.Fatalf("missing rail entry %q: %v", label, tester.Texts())
	}
	tester.MoveTo(ui.Point{X: box.X + box.W/2, Y: box.Y + box.H/2})
	tester.Frame()
	tester.Frame()
}

// A folded rail has no tree, so the header's workspace entry comes along and
// opens the same history: one button, one menu, either way.
func TestFoldedRailOpensTheWorkspaceMenu(t *testing.T) {
	root := t.TempDir()
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs()}
	a.prefs.RailExpanded = false
	a.prefs.RecentWorkspaces = []string{root}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.rail() })
	}, 460, 640)
	tester.Frame()
	if err := tester.Click(locales.Text("打开工作区历史")); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if _, ok := tester.Find(locales.Text("打开工作区 ") + root); !ok {
		t.Fatalf("the folded rail did not open the workspace history: %v", tester.Texts())
	}
}

// The rail's group entry opens the app's own panel rather than the operating
// system's menu, and Escape closes it.
func TestRailGroupOpensAppPanel(t *testing.T) {
	group := backend.PluginGroup{Key: "tools", Title: "工具箱"}
	a, tester := railWithPlugins(t, pluginPage("alpha", "插件甲", nil), pluginPage("beta", "插件乙", &group))
	if tester.HasText("插件甲") {
		t.Fatal("the group panel showed before the pointer reached the entry")
	}
	openRailGroup(t, tester, "能力")
	for _, name := range []string{"插件甲", "工具箱"} {
		if !tester.HasText(name) {
			t.Fatalf("missing %q in the group panel: %v", name, tester.Texts())
		}
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	tester.Advance(250 * time.Millisecond)
	if tester.HasText("插件甲") {
		t.Fatal("Escape did not close the group panel")
	}
	if a.page != "chat" {
		t.Fatalf("closing the panel changed the page to %q", a.page)
	}
}

// The menu follows the pointer: it stays while the pointer is inside the panel
// and goes as soon as the pointer leaves both the entry and the panel.
func TestRailGroupMenuFollowsThePointer(t *testing.T) {
	_, tester := railWithPlugins(t, pluginPage("alpha", "插件甲", nil))
	trigger, ok := tester.Find("能力")
	if !ok {
		t.Fatal("missing group trigger")
	}
	openRailGroup(t, tester, "能力")
	item, ok := tester.Find("技能")
	if !ok {
		t.Fatalf("the menu did not open: %v", tester.Texts())
	}
	if item.X <= trigger.X+trigger.W {
		t.Fatal("the group opened over the rail instead of beside it")
	}
	tester.MoveTo(ui.Point{X: item.X + item.W/2, Y: item.Y + item.H/2})
	tester.Frame()
	tester.Frame()
	if !tester.HasText("插件甲") {
		t.Fatal("moving into the panel closed the menu")
	}
	tester.MoveTo(ui.Point{X: 900, Y: 600})
	tester.Frame()
	tester.Advance(250 * time.Millisecond)
	if tester.HasText("插件甲") {
		t.Fatal("the menu stayed open after the pointer left")
	}
}

// A plugin that declares a group lists under that group's caption in the same
// panel: the rail keeps one entry for all plugin pages.
func TestPluginGroupSubmenuPicksPage(t *testing.T) {
	group := backend.PluginGroup{Key: "tools", Title: "工具箱"}
	a, tester := railWithPlugins(t, pluginPage("beta", "插件乙", &group), pluginPage("gamma", "插件丙", &group))
	a.prefs.RailExpanded = false
	tester.Frame()
	entry, ok := tester.Find(locales.Text("能力"))
	if !ok {
		t.Fatal("missing group trigger on the collapsed rail")
	}
	openRailGroup(t, tester, locales.Text("能力"))
	if err := tester.Click("插件丙"); err != nil {
		t.Fatalf("pick the plugin page: %v", err)
	}
	if a.page != "plugin:gamma" {
		t.Fatalf("picked page=%q", a.page)
	}
	if tester.HasText("插件丙") {
		t.Fatal("picking a page left the panel open")
	}
	// Moving onto the selected parent must open the menu without another
	// input event, a forced frame, or advancing the tooltip clock.
	tester.MoveTo(ui.Point{X: entry.X + entry.W/2, Y: entry.Y + entry.H/2})
	if !tester.HasText("插件丙") {
		t.Fatal("hovering the selected parent did not reopen its menu")
	}
}

func TestRailGroupClickPinsTheHoverMenu(t *testing.T) {
	_, tt := railWithPlugins(t, pluginPage("alpha", "插件甲", nil))
	t.Cleanup(tt.Close)
	openRailGroup(t, tt, "能力")
	if err := tt.Click("能力"); err != nil {
		t.Fatal(err)
	}
	tt.MoveTo(ui.Point{X: 610, Y: 610})
	tt.Advance(250 * time.Millisecond)
	if !tt.HasText("插件甲") {
		t.Fatal("a clicked group should stay open after the pointer leaves")
	}
	tt.Key(0, ui.KeyEscape)
	if tt.HasText("插件甲") {
		t.Fatal("Escape did not dismiss the pinned group")
	}
}
