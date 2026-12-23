package uikit

import (
	"math"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Native Split.Handle modifies only hit-testing, not the width reserved by the
// divider; the pane controls immediately outside that band still receive clicks.
func TestSplitHandleWiderDragPreservesPaneControl(t *testing.T) {
	for _, vertical := range []bool{false, true} {
		name := "horizontal"
		if vertical {
			name = "vertical"
		}
		t.Run(name, func(t *testing.T) {
			size := ui.NewSignal(float32(100))
			clicks := 0
			tt := chineseTester(func() {
				first := func() {
					ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
						ui.ButtonBase().Label("first-control").Style(s.Width(s.Fill), s.Height(s.Fill)).OnClick(func() { clicks++ })
					})
				}
				second := func() {
					ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
						ui.ButtonBase().Label("second-control").Style(s.Width(s.Fill), s.Height(s.Fill)).OnClick(func() { clicks++ })
					})
				}
				var split *ui.SplitElement
				if vertical {
					split = ui.SplitVertical(size, first, second)
				} else {
					split = ui.Split(size, first, second)
				}
				split.Handle(SplitHandleWidth).Style(s.Width(s.Fill), s.Height(s.Fill))
			}, 240, 240)
			t.Cleanup(tt.Close)
			first, ok := tt.Find("first-control")
			if !ok {
				t.Fatal("missing first pane")
			}
			second, ok := tt.Find("second-control")
			if !ok {
				t.Fatal("missing second pane")
			}
			gap := second.X - first.X - first.W
			if vertical {
				gap = second.Y - first.Y - first.H
			}
			if math.Abs(float64(gap-1)) > 0.5 {
				t.Fatalf("native separator should still occupy one DIP, gap=%v", gap)
			}
			edge := first.X + first.W + gap/2
			if vertical {
				edge = first.Y + first.H + gap/2
			}
			// A drag starting 4 DIPs beside the divider lies beyond the old 6 DIP native hit band.
			start, end := ui.Point{X: edge - 4, Y: 50}, ui.Point{X: edge + 16, Y: 50}
			near := ui.Point{X: edge - 7, Y: 50}
			if vertical {
				start, end, near = ui.Point{X: 50, Y: edge - 4}, ui.Point{X: 50, Y: edge + 16}, ui.Point{X: 50, Y: edge - 7}
			}
			tt.ClickAt(near)
			if clicks != 1 {
				t.Fatal("nearby pane control lost its click")
			}
			tt.Drag(start, end)
			if math.Abs(float64(size.Peek()-120)) > 0.5 || clicks != 1 {
				t.Fatalf("expanded handle did not resize by 20 DIPs: size=%v clicks=%d", size.Peek(), clicks)
			}
		})
	}
}
