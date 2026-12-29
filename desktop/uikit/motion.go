package uikit

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// All retained transitions honor the window's motion preferences.
const (
	HoverDuration      = 140 * time.Millisecond
	railPreviewDelay   = 300 * time.Millisecond
	OverlayDuration    = 180 * time.Millisecond
	DisclosureDuration = 200 * time.Millisecond
	ThinkingCycle      = 1300 * time.Millisecond
	ActivityShineSweep = 2000 * time.Millisecond
	ActivityShineCycle = 3000 * time.Millisecond
	ActivityShineDelay = 1000 * time.Millisecond
	ActivityShineFade  = 180 * time.Millisecond
	ThinkingStagger    = 208 * time.Millisecond
	TabReorderDuration = 190 * time.Millisecond
)

// Reveal uses the native conditional lifecycle. An exiting panel is painted
// by the transition and cannot keep focus or receive input.
func Reveal[V ui.BoolValue](open V, build func()) ui.Element {
	return reveal(open, build, s.Of(
		s.Enter(s.Collapse(true), s.Opacity(0)), s.Exit(s.Collapse(true), s.Opacity(0)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: DisclosureDuration, Ease: ui.EaseOut}, Size: true, Opacity: true}),
	))
}

// RevealStill is Reveal without motion, for a panel that lives in the
// transcript's list: the list measures a row as it mounts and keeps that
// height, so a panel growing from a transition was clipped away there.
func RevealStill[V ui.BoolValue](open V, build func()) ui.Element {
	return reveal(open, build, s.Attr{})
}

func reveal[V ui.BoolValue](open V, build func(), motion s.Attr) ui.Element {
	return ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true)).Children(func() {
		ui.Show(open, func() {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Overflow(s.ClipY), motion).Children(build)
		})
	})
}

// FadeReveal avoids animating the layout of a tall, scrolling panel.
func FadeReveal[V ui.BoolValue](open V, build func()) ui.Element {
	return ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Grow(1)).Children(func() {
		ui.Show(open, func() {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Grow(1), s.Enter(s.Opacity(0)), s.Exit(s.Opacity(0)),
				ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: DisclosureDuration, Ease: ui.EaseOut}, Opacity: true}),
			).Children(build)
		})
	})
}

// FadeIn keeps a newly inserted panel at its final size from the first
// frame. Removing it is immediate so it never paints over reflowed text.
func FadeIn() s.Attr {
	return s.Of(s.Enter(s.Opacity(0)), ui.Animate(&ui.Transition{Animation: ShortGlide(), Opacity: true}))
}

// FadeInOut is for overlays. On a dialog panel MyGo also fades the backdrop.
func FadeInOut() s.Attr {
	return s.Of(FadeIn(), s.Exit(s.Opacity(0)))
}

// ShortGlide is for local movement, not restoring a view or seeking history.
func ShortGlide() ui.Animation {
	return ui.Animation{Duration: OverlayDuration, Ease: ui.EaseOut}
}

func DisclosureTurn() s.Attr {
	return ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: DisclosureDuration, Ease: ui.EaseOut}, Pose: true})
}

// StillMotion takes a snapshot of the preferred motion setting. A Draw
// callback should use Painter.ReduceMotion to respond to live changes.
func StillMotion() bool {
	return ui.Untrack(func() bool { return ui.Current().Preferences().ReduceMotion })
}

// HoverVisibility keeps the slot mounted. A row rebuilt under a stationary
// pointer must not replay an entrance transition as hover is restored.
func HoverVisibility(e ui.Element, show func() bool) ui.Element {
	return e.Style(s.Opacity(func() float32 {
		if show() {
			return 1
		}
		return 0
	}))
}
