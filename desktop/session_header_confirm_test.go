package desktop

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSessionHeaderDisableConfirmation(t *testing.T) {
	for _, header := range []string{"session-id", "x-session-id"} {
		t.Run(header, func(t *testing.T) {
			a := &desktop{}
			a.syncSettingsForm()
			a.settings.Modules = map[string]int{"settingsGeneral": 3}
			tt := ui.NewTester(func() {
				c := ui.Current()
				c.SetTheme(a.theme())
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.viewRegion("settings", a.settingsGeneral) })
			}, 1000, 1400)
			target := &a.settings.SendSessionID
			other := &a.settings.SendXSessionID
			if header == "x-session-id" {
				target, other = other, target
			}
			label := "自动发送 " + header
			clickSwitch := func() {
				t.Helper()
				control, ok := tt.AccessByRole(ui.RoleSwitch, label)
				if !ok {
					t.Fatalf("missing switch %q", label)
				}
				r := control.Bounds
				tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
			}
			open := func() {
				t.Helper()
				clickSwitch()
				if !*target || !*other || !a.settings.SessionHeaderConfirmOpen.Peek() {
					t.Fatalf("disable must open confirmation without changing either header: target=%t other=%t open=%t", *target, *other, a.settings.SessionHeaderConfirmOpen.Peek())
				}
			}
			open()
			if err := tt.Click("取消"); err != nil {
				t.Fatal(err)
			}
			if !*target || a.settings.SessionHeaderConfirmOpen.Peek() {
				t.Fatal("cancel changed the setting or left the dialog open")
			}
			open()
			tt.Key(0, ui.KeyEscape)
			tt.Frame()
			if !*target || a.settings.SessionHeaderConfirmOpen.Peek() {
				t.Fatal("escape changed the setting or left the dialog open")
			}
			open()
			if err := tt.Click("继续关闭"); err != nil {
				t.Fatal(err)
			}
			if *target || !*other || a.settings.SessionHeaderConfirmOpen.Peek() {
				t.Fatal("confirmation did not disable only the selected header")
			}
			a.saveSettings()
			if header == "session-id" && (*a.configDraft.SendSessionIDHeader || !*a.configDraft.SendXSessionIDHeader) ||
				header == "x-session-id" && (!*a.configDraft.SendSessionIDHeader || *a.configDraft.SendXSessionIDHeader) {
				t.Fatal("saving did not preserve the independent header settings")
			}
			clickSwitch()
			if !*target || a.settings.SessionHeaderConfirmOpen.Peek() {
				t.Fatal("re-enabling should not require confirmation")
			}
		})
	}
}
