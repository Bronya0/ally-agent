package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"testing"
	"time"
)

func TestRightTooltipReturnsInteractiveAnchor(t *testing.T) {
	for _, tip := range []string{"", "提示"} {
		t.Run(tip, func(t *testing.T) {
			clicked := 0
			tt := chineseTester(func() {
				RightTooltip(ui.ButtonBase().Key("anchor").Label("按钮").Style(s.Width(80), s.Height(32)), tip).OnClick(func() { clicked++ })
			}, 240, 120)
			if err := tt.Click("按钮"); err != nil {
				t.Fatal(err)
			}
			if clicked != 1 {
				t.Fatalf("clicked %d times", clicked)
			}
		})
	}
}

func TestDisabledButtonShowsTooltipWithoutClicking(t *testing.T) {
	clicked := false
	tt := chineseTester(func() {
		ui.Column().Style(s.Padding(20)).Children(func() {
			Tooltip(ui.ButtonBase().Key("disabled").Style(s.Width(80), s.Height(32)).Label("操作").Disabled(true), "请等待").OnClick(func() { clicked = true })
		})
	}, 300, 160)
	r, ok := tt.Find("操作")
	if !ok {
		t.Fatal("button missing")
	}
	tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	tt.Advance(700 * time.Millisecond)
	if _, ok := tt.Find("请等待"); !ok {
		t.Fatal("disabled button tooltip missing")
	}
	if err := tt.Click("操作"); err != nil {
		t.Fatal(err)
	}
	if clicked {
		t.Fatal("disabled button was activated")
	}
}

func TestTooltipDoesNotStealHoverInShortWindow(t *testing.T) {
	const text = "A long command tooltip that wraps across several lines. A long command tooltip that wraps across several lines. A long command tooltip that wraps across several lines."
	tt := chineseTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(20)).Selectable().Children(func() {
			b := ui.ButtonBase().Key("anchor").Style(s.Width(150), s.Height(24)).Label("anchor")
			Tooltip(b, text)
		})
	}, 360, 85)
	r, _ := tt.Find("anchor")
	tt.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	tt.Advance(time.Second)
	for i := 0; i < 60; i++ {
		tt.Advance(33 * time.Millisecond)
		tt.Frame()
		if _, ok := tt.Find(text); !ok {
			t.Fatalf("tooltip lost hover on redraw %d", i)
		}
	}
}

// A fitting summary provides no new information in a tooltip; the same
// summary must remain readable when the available width clips it.
func TestRepeatedTextTooltipOnlyWhenClipped(t *testing.T) {
	for _, render := range []struct {
		name string
		text func(string) ui.Element
	}{
		{"activity", func(label string) ui.Element { return ActivitySummary(label, label, s.Palette.Text) }},
		{"metadata", func(label string) ui.Element { return EllipsisText(label, EllipsisOptions{}) }},
		{"tag", func(label string) ui.Element { return ColorTag(label, TagOptions{Small: true}) }},
	} {
		t.Run(render.name, func(t *testing.T) {
			const label = "A longer tool description"
			width := ui.NewSignal(float32(240))
			tt := chineseTester(func() {
				ui.Column().Style(s.Padding(40), s.Align(s.Start)).Children(func() {
					render.text(label).Style(s.Width(width.Get))
				})
			}, 400, 180)
			defer tt.Close()
			r, ok := tt.Find(label)
			if !ok {
				t.Fatal("missing summary")
			}
			count := func() int {
				n := 0
				for _, text := range tt.Texts() {
					if text == label {
						n++
					}
				}
				return n
			}
			tt.MoveTo(r.Center())
			tt.Advance(time.Second)
			if count() != 1 {
				t.Fatal("complete summary shows redundant tooltip")
			}
			tt.MoveTo(ui.Point{X: 390, Y: 170})
			width.Set(65)
			tt.Frame()
			r, _ = tt.Find(label)
			tt.MoveTo(r.Center())
			tt.Advance(time.Second)
			if count() != 2 {
				t.Fatal("clipped summary lost its full-text tooltip")
			}
		})
	}
}
