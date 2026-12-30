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

func TestSubagentToolSettingsAreIndependentAndPersist(t *testing.T) {
	a := settingsSaveFixture(t)
	a.toolInventory = []backend.ToolDefinitionSummary{
		{Name: "read"}, {Name: "calculate"}, {Name: "ToolExec"}, {Name: "ToolSearch"},
		{Name: "image_generate", AvailabilityReason: "Missing image model"}, {Name: "ask"},
		{Name: "mcp-demo", Source: "mcp"},
	}
	a.contextToolsOpen, a.contextSubagentToolsOpen = true, true
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Current().DisableAnimations()
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			a.settingsBuiltinTools()
			a.settingsSubagentTools()
		})
	}, 1100, 1400)
	defer tt.Close()
	child := locales.Text("子代理工具")
	childLabel := func(name string) string { return child + " · " + name }
	switchFor := func(label string) ui.AccessInfo {
		t.Helper()
		info, ok := tt.AccessByRole(ui.RoleSwitch, label)
		if !ok {
			t.Fatalf("missing switch %q", label)
		}
		return info
	}
	expect := func(label string, checked, disabled bool) {
		t.Helper()
		info := switchFor(label)
		if info.Checked != checked || info.Disabled != disabled {
			t.Fatalf("%q check/disable got %t/%t want %t/%t", label, info.Checked, info.Disabled, checked, disabled)
		}
	}
	click := func(label string) {
		t.Helper()
		tt.ClickAt(switchFor(label).Bounds.Center())
		tt.Frame()
	}
	expect(childLabel("ask"), true, false)
	click(childLabel("ask"))
	expect(childLabel("ask"), false, false)
	expect("ask", true, false)
	click(childLabel("ask"))
	click("ask")
	expect(childLabel("ask"), false, true)
	click("ask")
	expect(childLabel("ask"), true, false)
	expect(childLabel("image_generate"), false, true)
	if _, ok := tt.AccessByRole(ui.RoleSwitch, childLabel("mcp-demo")); ok {
		t.Fatal("target-specific MCP permission leaked into the child tool grid")
	}
	click(childLabel("read"))
	expect("read", true, false)
	expect(childLabel("read"), false, false)
	if _, ok := tt.AccessByRole(ui.RoleSwitch, childLabel("list_files")); ok {
		t.Fatal("retired list_files tool is still visible")
	}
	click("read")
	expect(childLabel("read"), false, true)
	if !slices.Equal(a.configDraft.SubagentDisabledTools, []string{"read"}) {
		t.Fatalf("main switch rewrote saved child choices: %v", a.configDraft.SubagentDisabledTools)
	}
	click(childLabel("ToolExec"))
	expect(childLabel("ToolSearch"), false, true)
	if slices.Contains(a.configDraft.SubagentDisabledTools, "toolsearch") {
		t.Fatal("disabled executor overwrote independent search preference")
	}
	click(childLabel("ToolExec"))
	expect(childLabel("ToolSearch"), true, false)
	click(childLabel("calculate"))
	plan := a.prepareSettingsCommit()
	result := plan.persist(a.core)
	if err := result.err(); err != nil {
		t.Fatal(err)
	}
	cfg := result.config
	if cfg == nil || !slices.Equal(cfg.DisabledTools, []string{"read"}) ||
		len(cfg.SubagentDisabledTools) != 2 || !slices.Contains(cfg.SubagentDisabledTools, "read") || !slices.Contains(cfg.SubagentDisabledTools, "calculate") {
		t.Fatalf("independent tool settings did not survive native save: %+v", cfg)
	}

	a.applySettingsSave(plan, result)

	// The master doesn't expand main permissions or unpersist blocked choices.
	click(child)
	expect(child, false, false)
	expect(childLabel("read"), false, true)
	click(child)
	expect(child, true, false)
	expect(childLabel("calculate"), true, false)
	expect(childLabel("read"), false, true)
	if !slices.Equal(a.configDraft.SubagentDisabledTools, []string{"read"}) {
		t.Fatalf("child master modified a blocked preference: %v", a.configDraft.SubagentDisabledTools)
	}
	click("read")
	click(childLabel("read"))
	expect(childLabel("read"), true, false)
	result = a.prepareSettingsCommit().persist(a.core)
	if err := result.err(); err != nil {
		t.Fatal(err)
	}
	if result.config == nil || len(result.config.DisabledTools) != 0 || len(result.config.SubagentDisabledTools) != 0 {
		t.Fatal("clearing the independent lists did not survive native save")
	}
}
