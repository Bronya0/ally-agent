// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestWorkspacePromptsSwitchWritesOnlyTheUIPreference(t *testing.T) {
	a := settingsSaveFixture(t)
	a.settings.Modules = map[string]int{"settingsGeneral": settingsGeneralSection("对话行为")}
	tt := settingsLayoutTester(a, 1060, 960)
	t.Cleanup(tt.Close)
	for _, disabled := range []bool{true, false} {
		sw, ok := tt.AccessByRole(ui.RoleSwitch, locales.Text("显示常用开场"))
		if !ok {
			t.Fatal("workspace opening suggestions switch not visible")
		}
		r := sw.Bounds
		tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
		tt.Frame()
		if a.prefs.DisableWorkspacePrompts != disabled {
			t.Fatalf("UI preference disabled = %t, want %t", a.prefs.DisableWorkspacePrompts, disabled)
		}
		if !a.prefsPending || a.settingsConfigPending() {
			t.Fatal("suggestions switch must be staged as a UI preference, not a server setting")
		}
	}
}
