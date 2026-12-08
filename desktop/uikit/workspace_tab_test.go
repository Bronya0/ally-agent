package uikit

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestWorkspaceTabStatusAndPaddingActivate(t *testing.T) {
	for _, busy := range []bool{false, true} {
		t.Run(fmt.Sprintf("busy=%t", busy), func(t *testing.T) {
			selected := 0
			tt := chineseTester(func() {
				ui.Column().Style(style.Padding(10)).Children(func() {

					WorkspaceTab("apisec", "/w/apisec", false, busy, true, nil, func() { selected++ }, func() {}, nil).Label("workspace-tab")
				})
			}, 300, 100)
			tab, ok := tt.Find("workspace-tab")
			if !ok {
				t.Fatal("tab not found")
			}
			for i, point := range [][2]float32{
				{tab.X + 1, tab.Y + tab.H/2},         // left padding
				{tab.X + 10, tab.Y + tab.H/2},        // status dot, including when transparent
				{tab.X + 15, tab.Y + tab.H/2},        // gap before the title
				{tab.X + tab.W/2, tab.Y + 1},         // top edge
				{tab.X + tab.W/2, tab.Y + tab.H - 1}, // bottom underline
				{tab.X + tab.W - 1, tab.Y + tab.H/2}, // right padding
			} {
				tt.ClickAt(ui.Point{X: point[0], Y: point[1]})
				if selected != i+1 {
					t.Fatalf("click at %v did not activate exactly once: got %d activations, want %d", point, selected, i+1)
				}
			}
		})
	}
}
