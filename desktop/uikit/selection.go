package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ChoiceChipOn styles an existing button or radio trigger without replacing
// its selection semantics. swatch adds a small preview of the choice's tone.
func ChoiceChipOn(el ui.Element, key any, text string, tone s.Color, swatch bool) ui.Element {
	return el.Key(key).Label(text).Style(s.Height(ButtonHeightSmall), s.Padding(0, 8), s.Gap(GapTight),
		s.Radius(CompactControlRadius), s.Cursor(s.CursorPointer), ChoiceColors(tone)).Children(func() {
		if swatch {
			StatusDot(tone, 8)
		}
		ui.Text(text).Style(s.FontSize(FontSmall), s.SingleLine(true)).Unselectable()
	})
}

// SelectionRow uses a reserved accent rail, keeping its label at the same
// position when navigating a vertical list. Selection is supplied by the host.
func SelectionRow(key any, text string, selected bool, ink ...s.Color) ui.Element {
	b := ui.ButtonBase().Key(key).Style(s.Width(s.Fill), s.Height(ButtonHeightSmall+2), s.Padding(0, 8), s.Justify(s.Start),
		s.Radius(CompactControlRadius), s.Cursor(s.CursorPointer)).Label(text)
	fill, color := s.Transparent, SecondaryInk(ink)
	if selected {
		fill, color = SelectedFill(s.Palette.Accent), s.Palette.Accent
	} else {
		b.Style(s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))
	}
	b.Style(s.Background(fill), s.TextColor(color))
	return b.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(GapField), s.Align(s.Center)).Children(func() {
			rail := ui.Box().Style(s.Width(3), s.Height(13), s.NoShrink(true), s.Radius(2))
			if selected {
				rail.Style(s.Background(color))
			}
			glyph := ui.Text(text).Style(s.FontSize(FontSmall), s.TextColor(color), s.SingleLine(true))
			if selected {
				glyph.Style(s.FontWeight(600))
			}
		})
	})
}
