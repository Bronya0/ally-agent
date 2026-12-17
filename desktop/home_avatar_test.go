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
