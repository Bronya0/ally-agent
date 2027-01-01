// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSettingsWorkspaceSessionRetentionInput(t *testing.T) {
	a := &desktop{}
	a.syncSettingsForm()
	if a.settings.SessionLimitInput != "200" || a.settingsConfigDraft().SessionRetentionLimit() != 200 {
		t.Fatal("missing default")
	}
	tt := ui.NewTester(func() { a.settingsSessionRetention() }, 650, 240)
	t.Cleanup(tt.Close)
	tt.SetLocale("zh-Hans")
	r, ok := tt.Find("每工作区会话数量")
	if !ok {
		t.Fatal("missing session retention field")
	}
	tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("12345678")
	if got := a.settingsConfigDraft().SessionRetentionLimit(); got != 12345678 {
		t.Fatalf("unbounded input = %d", got)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("0")
	if got := a.settingsConfigDraft().SessionRetentionLimit(); got != 0 {
		t.Fatalf("unlimited input = %d", got)
	}
	a.settings.SessionLimitInput = "-1"
	if got := a.settingsConfigDraft().SessionRetentionLimit(); got != 200 {
		t.Fatalf("invalid input changed retention = %d", got)
	}
}
