package uikit

import (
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
