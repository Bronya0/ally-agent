// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestMCPPoolOpensFromItsChip(t *testing.T) {
	a := &desktop{}
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		a.mcpPoolChip()
	}, 600, 400)
	t.Cleanup(tt.Close)
	label := locales.Text("MCP 工具池")
	if err := tt.Click(label + " " + a.mcpPoolLabel()); err != nil {
		t.Fatal(err)
	}
	if !tt.HasExactText(label) {
		t.Fatal("the chip did not open its tool pool")
	}
	tt.Key(0, ui.KeyEscape)
	if a.mcpF.PoolOpen.Peek() || tt.HasExactText(label) {
		t.Fatal("Escape did not close the tool pool")
	}
}

func TestPluginDeleteConfirmationOpensAndCancels(t *testing.T) {
	a := &desktop{ready: true, page: "plugins", prefs: defaultPrefs(), plugins: []backend.PluginInfo{{ID: "calendar", Name: "Calendar", Valid: true}}}
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		a.view()
	}, 1000, 620)
	t.Cleanup(tt.Close)

	if err := tt.Click(locales.Text("删除")); err != nil {
		t.Fatal(err)
	}
	if !a.pluginsF.DeleteOpen.Peek() || !tt.HasExactText(locales.Text("删除插件 ")+"Calendar") {
		t.Fatal("clicking Delete did not open the confirmation for the plugin")
	}
	if err := tt.Click(locales.Text("取消")); err != nil {
		t.Fatal(err)
	}
	if a.pluginsF.DeleteOpen.Peek() || len(a.plugins) != 1 || !tt.HasExactText("Calendar") {
		t.Fatal("cancel did not dismiss the dialog without changing the list")
	}
}
