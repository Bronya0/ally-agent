package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	PagePadding float32 = 24
	PageWidth   float32 = 1024
	PageGap     float32 = 16
)

// PageScroll is a full available-height viewport. The owner decides when
// changing content also replaces its ScrollState and resets position.
func PageScroll(state *ui.ScrollState) ui.Element {
	return ui.ScrollView().TrackScroll(state).Style(s.Grow(1), s.MinHeight(0))
}

type PanelPageOptions struct {
	Title, Subtitle string
	Icon            *ui.SVG
	Accessory       func()
	HeaderActions   func()
	Fixed           bool
	Scroll          *ui.ScrollState
}

// PanelPage gives scroll-owned pages and fixed-header management pages a
// common title, padding and content spacing. The fixed variant leaves the
// inner content free to choose its own scroll viewport.
func PanelPage(o PanelPageOptions, body func()) {
	content := func() {
		if o.Title != "" {
			pageHeading(o)
		}
		body()
	}
	frame := s.Of(s.Width(s.Fill), s.MaxWidth(PageWidth+2*PagePadding), s.AlignSelf(s.Center), s.MinWidth(0),
		s.Gap(PageGap), s.Padding(PagePadding+GapField, PagePadding, PagePadding))
	if o.Fixed {
		ui.Column().Style(frame, s.Grow(1), s.MinHeight(0)).Children(content)
		return
	}
	PageScroll(o.Scroll).Children(func() {
		ui.Column().Style(frame).Children(content)
	})
}
