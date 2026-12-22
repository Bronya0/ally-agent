// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"image/color"
	"testing"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestClosingWorkspaceTabsUpdatesMountedHeader(t *testing.T) {
	root := t.TempDir()
	first := &conversation{ID: "first", Workspace: root}
	active := &conversation{ID: "active", Workspace: root}
	last := &conversation{ID: "last", Workspace: root}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(),
		tabs: []*conversation{first, active, last}, active: 1}
	tt := ui.NewTester(a.view, 1000, 600)
	t.Cleanup(tt.Close)
	label := func(tab *conversation) string { return locales.Text("工作区标签 ") + tab.ID }
	clickClose := func(tab *conversation) {
		t.Helper()
		if err := tt.Hover(label(tab)); err != nil {
			t.Fatal(err)
		}
		tt.Advance(uikit.HoverDuration)
		if err := tt.Click("Close tab"); err != nil {
			t.Fatal(err)
		}
	}
	list := active.mountedChatList()
	clickClose(first)
	if len(a.tabs) != 2 || a.current() != active {
		t.Fatal("the background close button did not close just its own tab")
	}
	if tt.HasExactText(label(first)) || active.mountedChatList() != list {
		t.Fatal("closing a background tab must remove it from the header without remounting the active chat")
	}
	clickClose(active)
	if len(a.tabs) != 1 || a.current() != last || tt.HasExactText(label(active)) || last.mountedChatList() == nil {
		t.Fatal("closing the active tab did not reveal and mount the remaining tab")
	}
}

func TestDeletingBackgroundSessionUpdatesMountedHeader(t *testing.T) {
	root := t.TempDir()
	active := &conversation{ID: "active", Workspace: root}
	removed := &conversation{ID: "removed", Workspace: root}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{active, removed}}
	tt := ui.NewTester(a.view, 1000, 600)
	t.Cleanup(tt.Close)
	list := active.mountedChatList()
	a.forgetSessions([]string{removed.ID})
	tt.Frame()
	prefix := locales.Text("工作区标签 ")
	if tt.HasExactText(prefix+removed.ID) || !tt.HasExactText(prefix+a.tabs[1].ID) {
		t.Fatal("deleting a background session did not replace its tab in the header")
	}
	if a.current() != active || active.mountedChatList() != list {
		t.Fatal("deleting a background session changed the active conversation")
	}
}

// Active workspace tabs, the empty homepage and the transcript should be one
// continuous window surface, not separately blended approximations.
func TestActiveWorkspaceTabMatchesChatSurface(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		t.Run(appearance, func(t *testing.T) {
			active := &conversation{ID: "surface", Workspace: t.TempDir()}
			a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{active}}
			a.prefs.Appearance = appearance
			a.prefs.Palette = paletteAmber
			tt := ui.NewTester(a.view, 1000, 600)
			t.Cleanup(tt.Close)
			tab, ok := tt.Find(locales.Text("工作区标签 ") + active.ID)
			if !ok {
				t.Fatal("active workspace tab not laid out")
			}
			sample := func(x, y float32) color.Color {
				img := tt.Image()
				return img.At(int(x*float32(img.Bounds().Dx())/1000), int(y*float32(img.Bounds().Dy())/600))
			}
			check := func(where string) {
				t.Helper()
				p := a.currentPalette().bg
				want := color.RGBA{R: p.R, G: p.G, B: p.B, A: p.A}
				tabColor := sample(tab.X+10, tab.Y+tab.H-4)
				bodyColor := sample(tab.X+10, tab.Y+tab.H+12)
				if tabColor != want || bodyColor != want {
					t.Errorf("%s surface mismatch: tab=%v body=%v want=%v (tab bounds %v)", where, tabColor, bodyColor, want, tab)
				}
			}
			check("home")
			active.Messages = []map[string]any{{"role": "user", "content": "A message"}}
			active.publishChatRows()
			tt.Frame()
			check("transcript")
		})
	}
}
