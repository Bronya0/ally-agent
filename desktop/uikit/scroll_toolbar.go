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

// ScrollToolbar keeps the trailing controls outside the moving lane. The
// first group receives its available width, accounting for the second group;
// the second receives the lane width. Both choose what to show themselves.
func ScrollToolbar(o ScrollToolbarOptions, first, second func(width func() float32), trailing func()) ui.Element {
	return ui.Row().Key(o.Key).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Gap(o.Gap), s.Align(s.Start)).
		Children(func() {
			lane := HorizontalScroller(o.Scroll).Key(o.LaneKey).Style(s.Basis(0), s.Grow(1), s.MinWidth(0), s.MinHeight(o.MinLaneHeight), s.Align(s.Center)).Scrollbars(false)
			size := lane.Size()
			width := func() float32 { return size.Get().Width }
			lane.Children(func() {
				// When the groups fit, fill the viewport; when they do not,
				// preserve their natural widths so horizontal scrolling works.
				ui.Row().Style(s.MinWidth(width), s.NoShrink(true), s.Gap(o.Gap), s.Justify(s.SpaceBetween), s.Align(s.Center)).Children(func() {
					group := s.Of(s.NoShrink(true), s.Gap(o.Gap), s.Align(s.Center))
					left, right := ui.Row().Style(group), ui.Row().Style(group)
					rightSize := right.Size()
					left.Children(func() {
						if first != nil {
							first(func() float32 { return max(0, width()-rightSize.Get().Width-o.Gap) })
						}
					})
					right.Children(func() {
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
