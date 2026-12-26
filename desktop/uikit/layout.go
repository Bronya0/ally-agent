package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// LayoutWidth reports the parent width during layout, before the frame is
// painted. Use inside a width-constrained container when a descendant needs
// that width on its first frame. The observer takes no space in the flow.
func LayoutWidth() func() float32 {
	width := ui.NewSignal(float32(0))
	ui.Box().Style(s.Position(s.Absolute), s.Width(s.Fill), s.Height(0), s.Left(0), s.Top(0)).
		PassThrough(true).AccessHidden(true).Placer(widthObserver{width})
	return width.Get
}

type widthObserver struct{ width *ui.Signal[float32] }

func (widthObserver) ContentSize() (float32, float32) { return 0, 0 }
func (o widthObserver) Place(w, _ float32)            { o.width.Set(w) }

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

// SplitHandleWidth widens the native divider's hit area without widening its
// visible 1 DIP separator. The extra room is only two DIPs per side above the
// native 6 DIP handle, so nearby controls stay usable.
const SplitHandleWidth float32 = 10

// horizontalTarget follows the last requested position while MyGo is still
// laying out or gliding there. X is the position of the last rendered frame:
// accumulating new gestures from that would lose input between frames.
func horizontalTarget(st *ui.ScrollState) (x, y float32) {
	if x, y, ok := st.Target(); ok {
		return max(0, min(x, st.MaxX())), y
	}
	return st.X(), st.Y()
}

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
		x, y := horizontalTarget(st)
		to := max(float32(0), min(x+step, st.MaxX()))
		if to == x {
			// Keep the wheel here until the pending glide reaches the
			// boundary to within half a DIP. Its subpixel spring tail
			// must not trap wheel input that belongs to the parent.
			return st.X() < to-0.5 || st.X() > to+0.5
		}
		st.ScrollTo(to, y, ui.Smooth)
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
	x, y := horizontalTarget(st)
	st.ScrollTo(max(float32(0), min(x-gesture.DX, st.MaxX())), y)
}

// ScrollableTabStrip composes a clipping viewport around the tab strip; the
// supplied gesture remains owned by its host.
func ScrollableTabStrip(key any, st *ui.ScrollState, gesture *TabGesture, build func(*TabGesture)) ui.Element {
	if gesture != nil {
		gesture.OnMove = func() { PanTabStrip(st, gesture) }
	}
	return ui.Box().Key(key).Style(s.Width(s.Fill), s.Overflow(s.Clip)).Children(func() {
		TabScroller(st).Style(s.Width(s.Fill)).Children(func() { build(gesture) })
	})
}
