// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	backend "ally-dev/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func settingsLayoutFixture() *desktop {
	cfg := backend.ConfigState{
		LLMRetries: 6, ToolConcurrency: 4, CompactTimeoutSeconds: 180,
		AutoCompactMethod: "recent", CompactThreshold: .6,
		CompactThresholdMode: backend.CompactThresholdModeTokens, CompactThresholdTokens: 350000,
		SendSessionIDHeader: boolPtr(true), SendXSessionIDHeader: boolPtr(true),
	}
	a := &desktop{prefs: defaultPrefs(), config: cfg, configDraft: cfg, page: "settings"}
	a.syncSettingsForm()
	a.settings.Modules = map[string]int{"settingsGeneral": 3}
	return a
}

func settingsLayoutTester(a *desktop, width, height int) *ui.Tester {
	return ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(padPage), s.Gap(gapPage)).Children(func() { a.viewRegion("settings", a.settingsGeneral) })
	}, float32(width), float32(height))
}

func settingsControlBounds(t *testing.T, tt *ui.Tester, role ui.AccessRole, name string) ui.Rect {
	t.Helper()
	info, ok := tt.AccessByRole(role, name)
	if !ok || info.Bounds.W <= 0 || info.Bounds.H <= 0 {
		t.Fatalf("missing control geometry for role %v %q: %+v", role, name, info)
	}
	return info.Bounds
}
