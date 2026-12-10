package desktop

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Turning any optional source off must go through the same warning: the draft
// stays untouched until the reader confirms, and escape or cancel keeps it on.
func TestContextLoadingDisableConfirmation(t *testing.T) {
	a := &desktop{}
	a.syncSettingsForm()
	a.settings.Modules = map[string]int{"settingsGeneral": settingsGeneralSection("上下文")}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.viewRegion("settings", a.settingsGeneral) })
	}, 1000, 1400)

	const id, label = "user_instructions", "用户级指令"
	enabled := func() bool { return a.configDraft.ContextEnabled(id) }
	clickSwitch := func() {
		t.Helper()
		control, ok := tt.AccessByRole(ui.RoleSwitch, label)
		if !ok {
			t.Fatalf("missing switch %q", label)
		}
		r := control.Bounds
		tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	}

	clickSwitch()
	if !enabled() || !a.settings.ContextLoadingConfirmOpen.Peek() {
		t.Fatalf("disable must open the shared warning without changing the draft: enabled=%t open=%t", enabled(), a.settings.ContextLoadingConfirmOpen.Peek())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	if !enabled() || a.settings.ContextLoadingConfirmOpen.Peek() {
		t.Fatal("cancel changed the draft or left the dialog open")
	}
	clickSwitch()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !enabled() || a.settings.ContextLoadingConfirmOpen.Peek() {
		t.Fatal("escape changed the draft or left the dialog open")
	}
	clickSwitch()
	if err := tt.Click("仍然关闭"); err != nil {
		t.Fatal(err)
	}
	if enabled() || a.settings.ContextLoadingConfirmOpen.Peek() {
		t.Fatal("confirmation did not turn the source off")
	}
	clickSwitch()
	if !enabled() || a.settings.ContextLoadingConfirmOpen.Peek() {
		t.Fatal("re-enabling should not ask again")
	}
}
