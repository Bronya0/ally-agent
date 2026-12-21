package uikit

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// MenuFixedGroup puts headers or actions outside the menu's scrolling rows.
func MenuFixedGroup() ui.Element {
	return ui.Column().Style(s.Width(s.Fill), s.NoShrink(true))
}

// MenuScrollingRows is the scrollable middle of a MenuPanel with NoScroll.
// Its cap is the smaller of limit and the requested window percentage, minus
// room reserved for the fixed groups. The native parent can still shrink it.
func MenuScrollingRows(percent, limit, chrome float32) ui.Element {
	size := ui.Current().Size()
	return ui.ScrollView().Style(s.Width(s.Fill), s.MinHeight(0), s.MaxHeight(func() float32 {
		h := limit
		if win := size.Get().Height * percent / 100; win < h {
			h = win
		}
		return max(120, h-chrome)
	}))
}

const wheelHorizontalStep = 3

// HorizontalScroller turns a vertical wheel sideways and lets the enclosing
// scroll region handle it again at either edge. Touchpad pixels and explicit
// horizontal/Shift gestures retain the native handling.
func HorizontalScroller(st *ui.ScrollState) ui.Element {
	e := ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX))
	if st == nil {
		return e
	}
	return e.TrackScroll(st).OnScroll(func(ev ui.ScrollEvent) bool {
		if ev.DY == 0 || ev.DX != 0 || ev.Mods&ui.Shift != 0 || st.MaxX() <= 0 {
			return false
		}
		step := ev.DY
		if !ev.Precise {
			step *= wheelHorizontalStep
		}
		to := max(float32(0), min(st.X()+step, st.MaxX()))
		if to == st.X() {
			return false
		}
		st.ScrollTo(to, st.Y(), ui.Smooth)
		return true
	})
}

// TabScroller puts the scrollbar below the strip's clipped viewport, keeping
// the tabs' own height and hit area intact.
func TabScroller(st *ui.ScrollState) ui.Element {
	return HorizontalScroller(st).ScrollbarInsets(s.Pad(0, 0, -20, 0))
}

// PanTabStrip follows the drag immediately and consumes the accumulated delta.
// The owner retains the gesture and scroll state with the strip.
func PanTabStrip(st *ui.ScrollState, gesture *TabGesture) {
	if gesture == nil {
		return
	}
	defer func() { gesture.DX, gesture.DY = 0, 0 }()
	if st == nil || st.MaxX() <= 0 || gesture.DX == 0 {
		return
	}
	st.ScrollTo(st.X()-gesture.DX, st.Y(), ui.Animation{Duration: time.Millisecond})
}

// ScrollableTabStrip composes a clipping viewport around the tab strip; the
// supplied gesture remains owned by its host.
func ScrollableTabStrip(key any, st *ui.ScrollState, gesture *TabGesture, build func(*TabGesture)) {
	if gesture != nil {
		gesture.OnMove = func() { PanTabStrip(st, gesture) }
	}
	ui.Box().Key(key).Style(s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
		TabScroller(st).Style(s.Width(s.Fill)).Children(func() { build(gesture) })
	})
}
