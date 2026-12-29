package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ScrollToolbarOptions describes a single-row toolbar with a horizontally
// scrollable pair of action groups and an optional fixed trailing slot.
type ScrollToolbarOptions struct {
	Key, LaneKey       any
	Gap, MinLaneHeight float32
	// Scroll is optional; when set, it preserves scroll position and maps vertical wheel input into the horizontal lane.
	Scroll *ui.ScrollState
}

// ScrollToolbar keeps the trailing controls outside the moving lane. Native
// grid tracks reserve the fixed second group and shrink the first to its
// minimum content width before overflowing into horizontal scrolling.
func ScrollToolbar(o ScrollToolbarOptions, first, second func(width func() float32), trailing func()) ui.Element {
	return ui.Row().Key(o.Key).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Gap(o.Gap), s.Align(s.Start)).
		Children(func() {
			lane := HorizontalScroller(o.Scroll).Key(o.LaneKey).Style(s.Basis(0), s.Grow(1), s.MinWidth(0), s.MinHeight(o.MinLaneHeight), s.Align(s.Center)).Scrollbars(false)
			lane.Children(func() {
				width := LayoutWidth()
				// The content box itself must grow when the tracks overflow,
				// otherwise the native scroller cannot reach those controls.
				ui.Box().Style(s.Width(width), s.MinWidth(s.MinContent), s.NoShrink(true), s.Gap(o.Gap), s.Align(s.Center),
					s.Columns(s.Tracks(s.Fr(1).MinContent(), s.FitContent()))).Children(func() {
					group := s.Of(s.NoShrink(true), s.Gap(o.Gap), s.Align(s.Center))
					ui.Row().Style(group).Children(func() {
						available := LayoutWidth()
						if first != nil {
							first(available)
						}
					})
					// Badges keep their natural width even when labels can truncate.
					ui.Row().Style(group, s.Width(s.MaxContent)).Children(func() {
						if second != nil {
							second(width)
						}
					})
				})
			})
			if trailing != nil {
				trailing()
			}
		})
}
