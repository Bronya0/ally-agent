// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestContextLoadingMasterSwitchFollowsDraft(t *testing.T) {
	a := &desktop{
		config: backend.ConfigState{DisabledTools: []string{"calculate"}},
		toolInventory: []backend.ToolDefinitionSummary{
			{Name: "calculate"}, {Name: "wait"},
		},
		contextToolsOpen: true,
	}
	a.configDraft = a.config
	a.syncSettingsForm()
	a.settings.Modules = map[string]int{"settingsGeneral": settingsGeneralSection("上下文")}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.viewRegion("settings", a.settingsGeneral) })
	}, 1000, 2000)
	t.Cleanup(tt.Close)

	switchFor := func(label string) ui.AccessInfo {
		t.Helper()
		control, ok := tt.AccessByRole(ui.RoleSwitch, label)
		if !ok {
			t.Fatalf("missing switch %q", label)
		}
		return control
	}
	click := func(label string) {
		t.Helper()
		r := switchFor(label).Bounds
		if r.W <= 0 || r.H <= 0 {
			t.Fatalf("switch %q is outside the tester: %+v", label, r)
		}
		tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	}
	title := locales.Text("上下文加载")
	first := contextLoadingOptions[0]
	firstLabel := locales.Text(first.Label)
	check := func(phase string, want func(string) bool) {
		t.Helper()
		any := false
		for _, option := range contextLoadingOptions {
			on := want(option.ID)
			any = any || on
			if shown := switchFor(locales.Text(option.Label)).Checked; shown != on || a.configDraft.ContextEnabled(option.ID) != on {
				t.Errorf("%s: %q UI=%v, draft=%v, want=%v", phase, option.ID, shown, a.configDraft.ContextEnabled(option.ID), on)
			}
		}
		if shown := switchFor(title).Checked; shown != any {
			t.Errorf("%s: master is %v, want %v", phase, shown, any)
		}
		if switchFor("calculate").Checked || !switchFor("wait").Checked || !slices.Equal(a.configDraft.DisabledTools, []string{"calculate"}) {
			t.Errorf("%s: context controls changed the built-in tool switches or draft", phase)
		}
		if a.config.DisabledContext != nil {
			t.Errorf("%s: the settings draft was persisted before leaving Settings", phase)
		}
	}

	all := func(string) bool { return true }
	none := func(string) bool { return false }
	card, ok := tt.AccessByRole(ui.RoleGroup, title)
	header := switchFor(title).Bounds
	firstBounds := switchFor(firstLabel).Bounds
	if !ok || header.W <= 0 || header.X <= card.Bounds.X+card.Bounds.W/2 || header.Y+header.H > firstBounds.Y {
		t.Fatalf("master not in the upper-right heading: card=%+v master=%+v first=%+v", card.Bounds, header, firstBounds)
	}
	check("default", all)
	if a.configDraft.DisabledContext != nil {
		t.Fatal("render changed the nil default")
	}

	// Keep out-of-version IDs untouched when changing the switches shown here.
	const unknown = "future-context-source"
	a.configDraft.DisabledContext = []string{unknown}
	click(title)
	check("all off", none)
	if a.settings.ContextLoadingConfirmOpen.Peek() {
		t.Fatal("master off must apply in one action without the individual modal")
	}
	click(firstLabel)
	check("one on", func(id string) bool { return id == first.ID })
	click(firstLabel)
	if first.ID != backend.BuiltinSystemContext || a.settings.ContextLoadingConfirmOpen.Peek() || a.configDraft.ContextEnabled(first.ID) {
		t.Fatal("the first switch must directly turn off the built-in system context")
	}
	check("last off", none)
	click(title)
	check("all on", all)
	if !slices.Equal(a.configDraft.DisabledContext, []string{unknown}) {
		t.Fatalf("master changed the unrelated ID: %v", a.configDraft.DisabledContext)
	}
}

func TestBuiltinToolsMasterSwitchFollowsUnfilteredTools(t *testing.T) {
	saved := backend.ConfigState{
		DisabledTools:   []string{"wait", "future-tool", "mcp-demo"},
		DisabledContext: []string{contextLoadingOptions[0].ID},
	}
	a := &desktop{
		config: saved, configDraft: saved, contextToolsOpen: true, builtinToolSearch: "wait",
		toolInventory: []backend.ToolDefinitionSummary{
			{Name: "calculate"}, {Name: "wait"}, {Name: "read"}, {Name: "ToolExec"}, {Name: "ToolSearch"},
			{Name: "image_generate", AvailabilityReason: "Unavailable"},
			{Name: "mcp-demo", Source: "mcp"},
		},
	}
	tt := ui.NewTester(func() { a.settingsBuiltinTools() }, 1000, 700)
	t.Cleanup(tt.Close)

	master := locales.Text("内置工具 Schema")
	switchFor := func(label string) ui.AccessInfo {
		t.Helper()
		info, ok := tt.AccessByRole(ui.RoleSwitch, label)
		if !ok {
			t.Fatalf("missing switch %q", label)
		}
		return info
	}
	expect := func(label string, want bool) {
		t.Helper()
		if got := switchFor(label).Checked; got != want {
			t.Fatalf("switch %q = %v, want %v", label, got, want)
		}
	}
	click := func(label string) {
		t.Helper()
		tt.ClickAt(switchFor(label).Bounds.Center())
	}

	expect("wait", false)
	expect(master, true) // The only enabled optional tool is filtered out.
	click(master)
	expect(master, false)
	if !a.contextToolsOpen || a.builtinToolSearch != "wait" || !slices.Contains(a.configDraft.DisabledTools, "calculate") {
		t.Fatal("master action did not preserve the list view or missed a hidden tool")
	}

	a.builtinToolSearch = ""
	a.touchUI("settings-builtin-grid")
	tt.Frame()
	expect("read", false)
	expect("ToolExec", false)
	expect("ToolSearch", false)
	if !tt.HasText(locales.Text("执行 MCP 工具")) || !tt.HasText(locales.Text("查找 MCP 工具")) {
		t.Fatal("MCP action cards must display readable names alongside their tool IDs")
	}
	if !slices.Contains(a.configDraft.DisabledTools, "toolexec") || !slices.Contains(a.configDraft.DisabledTools, "toolsearch") {
		t.Fatal("master did not use the same IDs as persistence")
	}
	click("ToolExec")
	expect("ToolExec", true)
	expect("ToolSearch", false)
	click("ToolSearch")
	expect("ToolSearch", true)
	click("ToolExec")
	expect("ToolExec", false)
	expect("ToolSearch", false)
	if slices.Contains(a.configDraft.DisabledTools, "toolsearch") {
		t.Fatal("turning off ToolExec rewrote ToolSearch's own preference")
	}
	click("ToolExec")
	expect("ToolSearch", true)
	click("ToolSearch")
	expect("ToolSearch", false)
	click("ToolExec")
	expect("ToolExec", false)
	expect("image_generate", false)
	click("read")
	expect(master, true)
	expect("wait", false)
	click("read")
	expect(master, false)
	click(master)
	expect(master, true)
	expect("calculate", true)
	expect("wait", true)
	expect("read", true)
	expect("ToolExec", true)
	expect("ToolSearch", true)
	expect("image_generate", false)
	for _, id := range []string{"image_generate", "future-tool", "mcp-demo"} {
		if !slices.Contains(a.configDraft.DisabledTools, id) {
			t.Errorf("master changed unrelated or unavailable tool %q", id)
		}
	}
	if !slices.Equal(a.configDraft.DisabledContext, saved.DisabledContext) || !slices.Equal(a.config.DisabledTools, []string{"wait", "future-tool", "mcp-demo"}) {
		t.Fatal("tool controls altered context settings or the saved configuration")
	}
}
