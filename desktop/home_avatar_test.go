// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestHomeComposerAvatarStaysInteractiveWithoutDuplicatingInHistory(t *testing.T) {
	tab := &conversation{ID: "avatar-corner", Workspace: t.TempDir()}
	a := &desktop{ready: true, page: "chat", tabs: []*conversation{tab}, prefs: defaultPrefs()}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.chatColumn(460) })
	}, 460, 520)
	t.Cleanup(tt.Close)
	tt.Frame()
	if err := tt.Click(locales.Text("欢迎页头像")); err != nil {
		t.Fatal(err)
	}
	if !a.petals.Peek() {
		t.Fatal("the home composer mascot lost its click action")
	}
	tab.Messages = append(tab.Messages, map[string]any{"role": "user", "content": "hello"})
	tab.publishChatRows()
	tt.Frame()
	if err := tt.Click(locales.Text("欢迎页头像")); err != nil {
		t.Fatal(err)
	}
	if a.petals.Peek() {
		t.Fatal("the conversation mascot lost its click action")
	}
}

func TestWelcomeAvatarSwitchPersistsAndUpdatesChat(t *testing.T) {
	a := settingsSaveFixture(t)
	a.settings.Modules = map[string]int{"settingsGeneral": settingsGeneralSection("外观")}
	tab := &conversation{ID: "avatar-toggle", Workspace: t.TempDir()}
	a.ready, a.tabs = true, []*conversation{tab}
	settingsOpen := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Show(settingsOpen.Get, a.settingsGeneral)
			ui.Show(func() bool { return !settingsOpen.Get() }, func() { a.chatColumn(960) })
		})
	}, 1060, 960)
	t.Cleanup(tt.Close)

	avatar := locales.Text("欢迎页头像")
	for _, hidden := range []bool{true, false} {
		label := locales.Text("显示欢迎页形象")
		switchBounds := settingsControlBounds(t, tt, ui.RoleSwitch, label)
		tt.ClickAt(switchBounds.Center())
		if a.prefs.HideWelcomeAvatar != hidden || !a.prefsPending || a.settingsConfigPending() {
			t.Fatalf("switch must stage only the welcome avatar preference (hidden=%t)", hidden)
		}
		// The headless tester has no native window; flush just the preference
		// through the same writer used when leaving Settings.
		a.committingSettings = true
		if err := <-a.savePrefs(); err != nil {
			t.Fatal(err)
		}
		a.committingSettings = false
		reopened := &desktop{core: a.core}
		reopened.loadPrefs()
		if reopened.welcomeAvatarHidden.Peek() != hidden {
			t.Fatalf("reloaded visibility did not persist (hidden=%t)", hidden)
		}
		if reopened.prefs.Avatar != a.prefs.Avatar || reopened.prefs.Pet.Enabled != a.prefs.Pet.Enabled {
			t.Fatal("switch changed the selected avatar or desktop pet preference")
		}
		if len(tab.Messages) != 0 {
			tab.Messages = nil
			tab.publishChatRows()
		}
		a.page = "chat"
		settingsOpen.Set(false)
		tt.Frame()
		if _, visible := tt.AccessByRole(ui.RoleButton, avatar); visible == hidden {
			t.Fatalf("new chat avatar visible=%t with hidden=%t", visible, hidden)
		}
		tab.Messages = []map[string]any{{"role": "user", "content": "hello"}}
		tab.publishChatRows()
		tt.Frame()
		if _, visible := tt.AccessByRole(ui.RoleButton, avatar); visible == hidden {
			t.Fatalf("conversation welcome avatar visible=%t with hidden=%t", visible, hidden)
		}
		a.page = "settings"
		settingsOpen.Set(true)
		tt.Frame()
	}
}

func TestWelcomeAvatarRemainsAKeyboardButton(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	tt := ui.NewTester(func() { a.welcomeAvatar(128) }, 220, 200)
	t.Cleanup(tt.Close)
	name := locales.Text("欢迎页头像")
	button, ok := tt.AccessByRole(ui.RoleButton, name)
	if !ok {
		t.Fatal("welcome mascot is no longer exposed as a button")
	}
	tt.MoveTo(button.Bounds.Center())
	if tt.Cursor() != s.CursorPointer {
		t.Fatal("the transparent mascot no longer shows its pointer affordance")
	}
	tt.Key(0, ui.KeyTab)
	if !tt.Focused(name) {
		t.Fatal("the welcome mascot was not reachable by keyboard")
	}
	tt.Key(0, ui.KeyEnter)
	if !a.petals.Peek() {
		t.Fatal("keyboard activation did not invoke the mascot action")
	}
}
