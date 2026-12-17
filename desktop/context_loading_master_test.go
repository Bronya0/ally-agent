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
	if !a.settings.ContextLoadingConfirmOpen.Peek() || !a.configDraft.ContextEnabled(first.ID) {
		t.Fatal("individual off changed state before confirmation")
	}
	if err := tt.Click(locales.Text("仍然关闭")); err != nil {
		t.Fatal(err)
	}
	check("last off", none)
	click(title)
	check("all on", all)
	if !slices.Equal(a.configDraft.DisabledContext, []string{unknown}) {
		t.Fatalf("master changed the unrelated ID: %v", a.configDraft.DisabledContext)
	}
}
