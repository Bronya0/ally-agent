package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const PaneToolbarInset float32 = 3
const PaneToolbarHeight = ControlHeight + 2*PaneToolbarInset

// PaneToolbar keeps flexible title/action contents inside the horizontally
// scrolling lane, while the fixed right slot (e.g. Close) stays reachable.
// The caller supplies the lane key, its retained scroll state when needed, and
// the actual action callbacks; the shell maintains its geometry and clipping.
// A nil state is scoped to this mount; pass a retained state to preserve the
// position across deliberate unmounts or remounts.
func PaneToolbar(key string, state *ui.ScrollState, actions, fixedRight func()) ui.Element {
	if state == nil {
		state = ui.NewScrollState()
	}
	return ui.Row().Style(s.Height(PaneToolbarHeight), s.NoShrink(true), s.Padding(PaneToolbarInset, PadRow), s.Align(s.Center), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 1, 0)).Children(func() {
		lane := HorizontalScroller(state).Key(key).Scrollbars(false).
			Style(s.Basis(0), s.Grow(1), s.MinWidth(0), s.Height(ControlHeight))
		size := lane.Size()
		lane.Children(func() {
			ui.Row().Style(s.MinWidth(func() float32 { return size.Get().Width }), s.NoShrink(true), s.Align(s.Center)).Children(actions)
		})
		if fixedRight != nil {
			fixedRight()
		}
	})
}

// PaneToolbarTitle has a known flexible width; actions retain their native
// sizes, and full text is available without affecting the lane's geometry.
func PaneToolbarTitle[V ui.StringValue](key string, label V, tip string) ui.Element {
	return Tooltip(ui.Text(label).Key(key).Style(s.FontSize(FontSmall), s.Basis(0), s.Grow(1), s.SingleLine(true), s.MinWidth(0)), tip)
}

type PaneBarOptions struct {
	Height, PadX, Gap                              float32
	TopBorder, BottomBorder, AlignCenter, NoShrink bool
}

// PaneBar is a single-line shell for shorter top/bottom toolbars. The caller
// places the search field or actions without repeating line, inset and gap.
func PaneBar(o PaneBarOptions, build func()) ui.Element {
	bar := ui.Row().Style(s.Height(o.Height), s.Padding(0, o.PadX), s.BorderColor(s.Palette.Border))
	if o.TopBorder || o.BottomBorder {
		var top, bottom float32
		if o.TopBorder {
			top = 1
		}
		if o.BottomBorder {
			bottom = 1
		}
		bar.Style(s.BorderWidth(top, 0, bottom, 0))
	}
	if o.AlignCenter {
		bar.Style(s.Align(s.Center))
	}
	if o.NoShrink {
		bar.Style(s.NoShrink(true))
	}
	if o.Gap > 0 {
		bar.Style(s.Gap(o.Gap))
	}
	return bar.Children(build)
}
