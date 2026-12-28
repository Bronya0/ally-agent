package uikit

import (
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestWorkspaceTabStatusActivatesNativeTab(t *testing.T) {
	selected := ui.NewSignal(0)
	tt := chineseTester(func() {
		tabs := ui.TabsBase(selected)
		tabs.List.Children(func() {
			tabs.Tab().Label("other")
			WorkspaceTabOn(tabs.Tab(), "apisec", "/w/apisec", func() bool { return selected.Get() == 1 },
				func() bool { return true }, func() bool { return true }, nil, func() {}).Label("workspace-tab")
		})
	}, 300, 100)
	defer tt.Close()
	tab, ok := tt.Find("workspace-tab")
	if !ok {
		t.Fatal("tab not found")
	}
	tt.ClickAt(ui.Point{X: tab.X + 10, Y: tab.Y + tab.H/2})
	if selected.Peek() != 1 {
		t.Fatal("clicking the busy tab's status area did not activate the tab")
	}
}

func TestWorkspaceTabShakyClickStillSelectsAndIntentionalDragReorders(t *testing.T) {
	selected := ui.NewSignal(0)
	rows := ui.NewSignalFunc([]string{"first", "second", "third"}, slices.Equal[[]string, string])
	starts := 0
	tt := chineseTester(func() {
		tabs := ui.TabsBase(selected)
		tabs.Reorder(func(from, to int) {
			rows.Set(ui.MoveItems(rows.Peek(), []int{from}, to))
		})
		tabs.List.Children(func() {
			ui.For(rows.Get, func(label string) string { return label }, func(label string) {
				row := tabs.Tab().OnDragging(func(start bool) {
					if start {
						starts++
					}
				})
				WorkspaceTabOn(row, label, label, func() bool { return rows.Get()[selected.Get()] == label }, func() bool { return false }, func() bool { return false }, nil, func() {}).Label("tab-" + label)
			})
		})
	}, 400, 100)
	t.Cleanup(tt.Close)
	second, ok := tt.Find("tab-second")
	if !ok {
		t.Fatal("second tab not found")
	}
	from := ui.Point{X: second.X + 16, Y: second.Y + second.H/2}
	smallMove := ui.Point{X: from.X + 5, Y: from.Y}
	tt.Drag(from, smallMove)
	if starts != 0 || selected.Peek() != 1 || !slices.Equal(rows.Peek(), []string{"first", "second", "third"}) {
		t.Fatalf("small movement should select second without reordering/drag: starts=%d, selection=%d, rows=%v", starts, selected.Peek(), rows.Peek())
	}
	third, ok := tt.Find("tab-third")
	if !ok {
		t.Fatal("third tab not found")
	}
	tt.Drag(from, ui.Point{X: third.X + third.W - 2, Y: from.Y})
	if starts != 1 || !slices.Equal(rows.Peek(), []string{"first", "third", "second"}) {
		t.Fatalf("intentional drag did not reorder: starts=%d rows=%v", starts, rows.Peek())
	}
}
