package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// CollapsibleCardOptions describes the chrome and host-owned state of a
// persistent disclosure card. HeaderExtras and body populate the slots.
type CollapsibleCardOptions struct {
	Key           any
	Title         string
	Open          *ui.Signal[bool]
	Hidden        func() bool
	Icon, Chevron *ui.SVG
	Ink           s.Color
	Subtitle      func() string
	HeaderExtras  func()
}

// CollapsibleCard keeps the body mounted while its height transitions. The
// caller owns content, state, and any scroll view in the body.
func CollapsibleCard(o CollapsibleCardOptions, body func()) ui.Element {
	hidden := o.Hidden
	if hidden == nil {
		hidden = func() bool { return false }
	}
	layout := s.Of(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), ui.Animate(&ui.Transition{Animation: ui.Smooth}))
	card := ui.Column().Key(o.Key).Style(layout, s.Collapse(hidden), s.Overflow(s.ClipY),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(RadiusCard), s.Background(s.Palette.Surface)).
		AccessHidden(hidden)
	return card.Children(func() {
		ui.CollapsibleBase(o.Open).Trigger.Label(o.Title).Style(s.Width(s.Fill), s.Height(30), s.Padding(0, 10), s.Cursor(s.CursorPointer)).
			Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(GapField)).Children(func() {
					if o.Icon != nil {
						ui.Icon(o.Icon).Style(s.Width(14), s.Height(14), s.NoShrink(true), s.TextColor(o.Ink))
					}
					ui.Text(o.Title).Style(s.FontSize(FontSmall), s.FontWeight(s.Bold), s.TextColor(o.Ink))
					if o.Subtitle != nil {
						ui.Text(o.Subtitle).Style(s.FontSize(FontTiny), s.TextColor(o.Ink))
					}
					if o.HeaderExtras != nil {
						o.HeaderExtras()
					} else {
						ui.Spacer()
					}
					if o.Chevron != nil {
						turn := ui.AnimateTo(func() float32 {
							if o.Open.Get() {
								return 0
							}
							return -90
						}, ui.Animation{Duration: DisclosureDuration, Ease: ui.EaseOut})
						ui.Icon(o.Chevron).Style(s.Width(13), s.Height(13), s.NoShrink(true), s.Rotate(turn.Get))
					}
				})
			})
		closed := func() bool { return !o.Open.Get() }
		ui.Column().Style(layout, s.Collapse(closed)).AccessHidden(closed).Children(body)
	})
}
