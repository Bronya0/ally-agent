package uikit

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// StatusDot draws only a status mark. Its color and accompanying accessible
// status text come from the caller; no application-specific status is inferred.
func StatusDot(color s.Color, size float32) ui.Element {
	return ui.Box().Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Radius(float32(math.Ceil(float64(size/2)))), s.Background(color))
}

// StatusInk is the theme's readable status text color. ToneColor provides the
// distinct softer action/tag palette; indicators use brighter solid ink.
func StatusInk(tone Tone, ink ...s.Color) s.Color {
	switch tone {
	case Primary:
		return s.Palette.Accent
	case Success:
		return s.Palette.Success
	case Warning:
		return s.Palette.Warning
	case Error:
		return s.Palette.Danger
	case Info:
		return s.Palette.Accent
	default:
		return SecondaryInk(ink)
	}
}

var (
	indicatorSuccess = s.LightDark(s.Hex("#25a66b"), s.Palette.Success)
	indicatorWarning = s.LightDark(s.Hex("#dfa029"), s.Palette.Warning)
	indicatorError   = s.LightDark(s.Hex("#df5656"), s.Palette.Danger)
	indicatorNeutral = s.LightDark(s.Hex("#aab0bb"), s.Hex("#909093"))
)

// IndicatorInk separates the small solid status marks from text colors.
// Return adaptive tokens rather than taking a snapshot of the current theme.
func IndicatorInk(tone Tone) s.Color {
	switch tone {
	case Success:
		return indicatorSuccess
	case Warning:
		return indicatorWarning
	case Error:
		return indicatorError
	case Primary, Info:
		return s.Palette.Accent
	default:
		return indicatorNeutral
	}
}

// FooterBadge renders a compact label/value action without knowing what the
// values represent or how they are calculated.
func FooterBadge(id, name, value string, color s.Color, tip string, action func(), ink ...s.Color) ui.Element {
	c := ui.Current()
	b := Tooltip(ui.ButtonBase().Key(id).Style(s.Height(24), s.Padding(1, GapTight), s.Radius(RadiusSmall)).Label(tip), tip).
		Style(s.Cursor(s.CursorPointer)).OnClick(action)
	b.Style(s.Background(s.Palette.Surface), s.Hover(s.Background(s.Palette.SurfaceHover)))
	b.Children(func() {
		ui.Row().Style(s.Gap(GapTight), s.Align(s.Center)).Children(func() {
			ui.Box().Style(s.Padding(1, GapTight), s.Radius(RadiusSmall), s.Background(func() s.Color {
				theme := c.Theme()
				return theme.Resolve(s.Palette.Surface).Mix(theme.Resolve(color), 0.18)
			})).Children(func() {
				ui.Text(name).Style(s.FontSize(FontTiny), s.FontWeight(s.Bold), s.TextColor(color))
			})
			ui.Text(value).Style(s.FontSize(FontTiny), s.TextColor(SecondaryInk(ink)))
		})
	})
	return b
}
