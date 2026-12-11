// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

// A dragged tab has to mark where it would land. The strip keeps the target
// and asks the tabs to paint, so the bar follows the press across tabs a
// rebuilt strip would otherwise lose.
func TestDraggingWorkspaceTabMarksTheDropTarget(t *testing.T) {
	root := t.TempDir()
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(),
		tabs: []*conversation{
			{ID: "first", Workspace: root},
			{ID: "second", Workspace: root},
			{ID: "third", Workspace: root},
		}}
	tt := ui.NewTester(a.view, 1000, 600)
	t.Cleanup(tt.Close)
	label := locales.Text("工作区标签 ")
	from, ok := tt.Find(label + "first")
	if !ok {
		t.Fatal("first tab was not laid out")
	}
	to, ok := tt.Find(label + "third")
	if !ok {
		t.Fatal("third tab was not laid out")
	}
	start := ui.Point{X: from.X + from.W/2, Y: from.Y + from.H/2}
	end := ui.Point{X: to.X + to.W - 2, Y: to.Y + to.H/2}
	strip := a.tabStripOf("header-tabs")
	tt.Press(start, 0)
	tt.MoveTo(end)
	if idx := strip.dropIndex().Get(); idx < 0 {
		t.Fatal("dragging did not mark a drop target")
	}
	tt.Release(end)
	if idx := strip.dropIndex().Get(); idx != -1 {
		t.Fatalf("drop target after release = %d, want -1", idx)
	}
	if a.tabs[0].ID == "first" {
		t.Fatal("the dragged tab did not move")
	}
}
