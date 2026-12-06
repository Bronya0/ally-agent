// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

// railWithPlugins builds a rail holding the three built-in menus and the given
// plugin pages, so a test can open one of them the way a click does.
func railWithPlugins(t *testing.T, plugins ...backend.PluginInfo) (*desktop, *ui.Tester) {
	t.Helper()
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), pluginsRevision: 1, plugins: plugins}
	a.prefs.RailExpanded = true
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column(c).Fill().Children(func() { a.railBody(c, &a.prefs.RailWidth) })
	}, 420, 620)
	tester.Frame()
	return a, tester
}

func pluginPage(id, name string, group *backend.PluginGroup) backend.PluginInfo {
	return backend.PluginInfo{ID: id, Name: name, Mode: "plugin:" + id, Enabled: true, Valid: true, Group: group,
		Menu: backend.PluginMenu{Title: name}}
}

// openRailGroup holds the pointer over a rail group entry until its flyout
// shows: the menu follows the pointer, so a click is not what opens it.
func openRailGroup(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	box, ok := tester.Find(label)
	if !ok {
		t.Fatalf("missing rail entry %q: %v", label, tester.Texts())
	}
	tester.Move(box.X+box.W/2, box.Y+box.H/2)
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
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column(c).Fill().Children(func() { a.rail(c) })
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
	tester.Frame()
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
	openRailGroup(t, tester, "能力")
	item, ok := tester.Find("技能")
	if !ok {
		t.Fatalf("the menu did not open: %v", tester.Texts())
	}
	tester.Move(item.X+item.W/2, item.Y+item.H/2)
	tester.Frame()
	tester.Frame()
	if !tester.HasText("插件甲") {
		t.Fatal("moving into the panel closed the menu")
	}
	tester.Move(900, 600)
	tester.Frame()
	tester.Frame()
	if tester.HasText("插件甲") {
		t.Fatal("the menu stayed open after the pointer left")
	}
}

// A plugin that declares a group lists under that group's caption in the same
// panel: the rail keeps one entry for all plugin pages.
func TestPluginGroupSubmenuPicksPage(t *testing.T) {
	group := backend.PluginGroup{Key: "tools", Title: "工具箱"}
	a, tester := railWithPlugins(t, pluginPage("beta", "插件乙", &group), pluginPage("gamma", "插件丙", &group))
	openRailGroup(t, tester, "能力")
	if err := tester.Click("插件丙"); err != nil {
		t.Fatalf("pick the plugin page: %v", err)
	}
	tester.Frame()
	if a.page != "plugin:gamma" {
		t.Fatalf("picked page=%q", a.page)
	}
	tester.Frame()
	if tester.HasText("插件丙") {
		t.Fatal("picking a page left the panel open")
	}
}
