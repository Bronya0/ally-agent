package uikit

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// CompactNotice is the single-line diagnostic variant, with the full
// original text accessible through a tooltip (and the error copy action).
func CompactNotice(tone NoticeTone, message string, ink ...s.Color) {
	full := strings.TrimSpace(message)
	if full == "" && tone != NoticeDanger {
		return
	}
	if tone == NoticeDanger {
		ui.Row().Style(s.Width(s.Fill), s.Padding(4, 9), s.Gap(GapField), s.Radius(6),
			s.Background(s.Palette.Danger.Alpha(0.08)), s.BorderWidth(1), s.BorderColor(s.Palette.Danger.Alpha(0.2))).Children(func() {
			ErrorText(message).Style(s.FontSize(FontTiny))
		})
		return
	}
	c := ui.Current()
	color := s.Palette.Warning
	switch tone {
	case NoticeInfo:
		color = s.Palette.Accent
	case NoticeOK:
		color = s.Palette.Success
	case NoticeWarn:
	default:
		color = SecondaryInk(ink)
	}
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(5, 10), s.Radius(RadiusSmall), s.Background(color.Alpha(0.06))).Children(func() {
		shown := strings.Join(strings.Fields(full), " ")
		OverflowTooltip(ui.Text(shown).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(FontSmall), s.TextColor(func() s.Color {
			t := c.Theme()
			return t.Resolve(color).Mix(SecondaryInkOf(t, ink...), 0.5)
		})), shown, full)
	})
}
