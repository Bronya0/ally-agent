// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"testing"

	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestDraggingWorkspaceTabKeepsActiveConversation(t *testing.T) {
	root := t.TempDir()
	first := &conversation{ID: "first", Workspace: root}
	active := &conversation{ID: "active", Workspace: root}
	last := &conversation{ID: "last", Workspace: root}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{first, active, last}, active: 1}
	tt := ui.NewTester(a.view, 1000, 600)
	t.Cleanup(tt.Close)
	label := locales.Text("工作区标签 ")
	from, fromOK := tt.Find(label + first.ID)
	to, toOK := tt.Find(label + last.ID)
	if !fromOK || !toOK {
		t.Fatal("workspace tabs were not laid out")
	}
	list := active.mountedChatList()
	start, end := from.Center(), ui.Point{X: to.X + to.W*0.75, Y: to.Y + to.H/2}
	tt.Press(start, 0)
	tt.MoveTo(ui.Point{X: (start.X + end.X) / 2, Y: start.Y})
	tt.MoveTo(end)
	tt.Release(end)
	if !slices.Equal(a.tabs, []*conversation{active, last, first}) {
		t.Fatalf("drag from %v to %v: order %s %s %s", from, to, a.tabs[0].ID, a.tabs[1].ID, a.tabs[2].ID)
	}
	if a.current() != active || active.mountedChatList() != list {
		t.Fatal("dragging a background tab switched or remounted the active chat")
	}
}
