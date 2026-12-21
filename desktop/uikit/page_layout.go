package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const PagePadding float32 = 22

// PageScroll is a full available-height viewport. The owner decides when
// changing content also replaces its ScrollState and resets position.
func PageScroll(state *ui.ScrollState) ui.Element {
	return ui.ScrollView().TrackScroll(state).Style(s.Grow(1), s.MinHeight(0))
}

type PanelPageOptions struct {
	Title, Subtitle string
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
			PageHeader(o.Title, o.Subtitle, o.HeaderActions)
		}
		body()
	}
	if o.Fixed {
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(GapSection), s.Padding(PagePadding, PagePadding, PagePadding+8)).Children(content)
		return
	}
	PageScroll(o.Scroll).Children(func() {
		ui.Column().Style(s.Padding(PagePadding, PagePadding, PagePadding+8), s.Gap(GapSection)).Children(content)
	})
}
