package uikit

import (
	"math"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func horizontalScrollTester(t *testing.T) (*ui.Tester, *ui.ScrollState, *int) {
	t.Helper()
	state := ui.NewScrollState()
	bubbled := 0
	tt := chineseTester(func() {
		ui.Column().OnScroll(func(ui.ScrollEvent) bool {
			bubbled++
			return true
		}).Children(func() {
			HorizontalScroller(state).Style(s.Width(200), s.Height(40)).Children(func() {
				ui.Box().Style(s.Width(600), s.Height(30), s.NoShrink(true))
			})
		})
	}, 220, 80)
	t.Cleanup(tt.Close)
	if state.MaxX() < 300 {
		t.Fatalf("horizontal fixture does not overflow: %v", state.MaxX())
	}
	return tt, state, &bubbled
}

func TestHorizontalScrollerAccumulatesWheelDuringAnimation(t *testing.T) {
	tt, st, bubbled := horizontalScrollTester(t)
	point := ui.Point{X: 100, Y: 20}
	// These notches arrive in consecutive frames, before the old glide
	// finishes. Both must contribute their full distance.
	tt.Wheel(point, 0, 20, false, 0)
	tt.Wheel(point, 0, 20, false, 0)
	x, _, ok := st.Target()
	if !ok || math.Abs(float64(x-120)) > 0.01 {
		t.Fatalf("two wheel notches should target 120 DIPs, got %v (pending %v)", x, ok)
	}
	tt.Advance(time.Second)
	if math.Abs(float64(st.X()-120)) > 0.5 || *bubbled != 0 {
		t.Fatalf("wheel landed at %v, bubbled %d", st.X(), *bubbled)
	}
	// Until arriving at the edge, even further wheel events belong here.
	tt.Wheel(point, 0, 1000, false, 0)
	tt.Wheel(point, 0, 20, false, 0)
	if *bubbled != 0 {
		t.Fatal("wheel leaked to parent before arriving at the edge")
	}
	tt.Advance(time.Second)
	if math.Abs(float64(st.X()-st.MaxX())) > 0.5 {
		t.Fatalf("did not reach right edge: %v / %v", st.X(), st.MaxX())
	}
	tt.Wheel(point, 0, 20, false, 0)
	if *bubbled != 1 {
		x, y, ok := st.Target()
		t.Fatalf("edge wheel should pass to parent, got %d; X=%.8f MaxX=%.8f target=%.8f,%.8f %v", *bubbled, st.X(), st.MaxX(), x, y, ok)
	}
	// A reverse notch must return control to the horizontal scroller.
	tt.Wheel(point, 0, -20, false, 0)
	tt.Advance(time.Second)
	if st.X() >= st.MaxX() || *bubbled != 1 {
		t.Fatalf("reverse wheel did not scroll the lane: x=%v, bubbled=%v", st.X(), *bubbled)
	}
}

func TestPanTabStripAccumulatesBeforeFrame(t *testing.T) {
	tt, st, _ := horizontalScrollTester(t)
	g := &TabGesture{DX: -25}
	PanTabStrip(st, g)
	if g.DX != 0 {
		t.Fatal("consumed delta retained")
	}
	g.DX = -35
	PanTabStrip(st, g)
	x, _, ok := st.Target()
	if !ok || x != 60 {
		t.Fatalf("pan should accumulate -25 and -35, got target %v (%v)", x, ok)
	}
	tt.Advance(time.Second)
	if math.Abs(float64(st.X()-60)) > 0.5 {
		t.Fatalf("landed at %v", st.X())
	}
}

func TestHorizontalScrollerLeavesHorizontalAndShiftWheelNative(t *testing.T) {
	st := ui.NewScrollState()
	tt := chineseTester(func() {
		HorizontalScroller(st).Style(s.Width(200), s.Height(40)).Children(func() {
			ui.Box().Style(s.Width(600), s.Height(30), s.NoShrink(true))
		})
	}, 220, 80)
	t.Cleanup(tt.Close)
	point := ui.Point{X: 100, Y: 20}
	tt.Scroll(point, 30, 0)
	// UIKit's vertical-to-horizontal handler must leave explicit
	// horizontal movement to the native scroller, with no queued glide.
	if _, _, ok := st.Target(); ok || math.Abs(float64(st.X()-30)) > 0.5 {
		t.Fatalf("horizontal wheel was intercepted: target=%v, X=%v", ok, st.X())
	}
	tt.Wheel(point, 0, 20, true, ui.Shift)
	if _, _, ok := st.Target(); ok || math.Abs(float64(st.X()-50)) > 0.5 {
		t.Fatalf("Shift wheel was intercepted: target=%v, X=%v", ok, st.X())
	}
}

func TestHorizontalScrollerReverseUsesPendingTarget(t *testing.T) {
	tt, st, _ := horizontalScrollTester(t)
	point := ui.Point{X: 100, Y: 20}
	tt.Wheel(point, 0, 40, false, 0)
	tt.Wheel(point, 0, -10, false, 0)
	x, _, ok := st.Target()
	if !ok || x != 90 {
		t.Fatalf("reverse notch must subtract from the pending 120 DIP target, got %v (%v)", x, ok)
	}
	tt.Advance(2 * time.Second)
	if math.Abs(float64(st.X()-90)) > 0.5 {
		t.Fatalf("reverse notch landed at %v", st.X())
	}
}
