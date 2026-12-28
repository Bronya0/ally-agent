package uikit

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	diffMarkerWidth    float32 = 10
	diffFontSize       float32 = 13.5
	summaryTextOpacity         = 0.92
	DiffLineHeight     float32 = 20
)

// Fixed colors are adaptive native theme tokens, created once. A large
// diff should not install three theme observers per line just to choose the
// light/dark side of a fixed pair.
var (
	diffContextInk  = s.LightDark(s.Hex("#3a3f45"), s.Hex("#d4d4d4"))
	diffRemovedFill = s.LightDark(s.RGBA(220, 38, 38, 0.09), s.RGBA(232, 84, 84, 0.10))
	diffRemovedInk  = s.LightDark(s.Hex("#a33a3a"), s.Hex("#f0b5b5"))
	diffAddedFill   = s.LightDark(s.RGBA(22, 163, 74, 0.10), s.RGBA(78, 200, 126, 0.10))
	diffAddedInk    = s.LightDark(s.Hex("#14683c"), s.Hex("#8fd4b4"))
)

func diffColors(changed, removed bool) (s.Color, s.Color) {
	if !changed {
		return s.Transparent, diffContextInk
	}
	if removed {
		return diffRemovedFill, diffRemovedInk
	}
	return diffAddedFill, diffAddedInk
}

// DiffRow renders one already-parsed line with aligned marker and number
// columns. Parsing, line folding, and viewport ownership stay with the caller.
func DiffRow(marker, body, font string, changed bool, number int, numberWidth float32, noWrap bool, ink ...s.Color) {
	if body == "" {
		body = " "
	}
	label := " "
	if number > 0 {
		label = strconv.Itoa(number)
	}
	// Keep text and selection mounted across theme changes. Only the affected
	// paints depend on theme; layout and the parsed text are unchanged.
	fill, color := diffColors(changed, strings.Contains(marker, "-"))
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.MinHeight(22), s.Padding(1, 8), s.Gap(GapTight), s.Align(s.Center), s.Background(fill)).Children(func() {
		ui.Text(marker).Style(s.Width(diffMarkerWidth*float32(len(marker))), s.NoShrink(true), s.Font(font), s.FontSize(diffFontSize), s.FixedLineHeight(DiffLineHeight), s.TextColor(color)).Unselectable()
		ui.Text(label).Style(s.Width(numberWidth), s.NoShrink(true), s.TextAlign(s.End), s.Font(font), s.FontSize(FontSmall), s.FixedLineHeight(DiffLineHeight), s.TextColor(SecondaryInk(ink))).Unselectable()
		text := ui.Text(body).Style(s.Font(font), s.FontSize(diffFontSize), s.FixedLineHeight(DiffLineHeight), s.TextColor(color)).Selectable()
		if noWrap {
			text.Style(s.NoShrink(true), s.NoWrap(true))
		} else {
			text.Style(s.Grow(1), s.MinWidth(0))
		}
	})
}

// DiffSummaryRow shares DiffRow's colors in both chat diff states.
// Sampled previews hide the line numbers by passing zero width.
func DiffSummaryRow(line, font string, number int, width float32) {
	if line == "" {
		return
	}
	role := ui.RoleNone
	opacity := float32(summaryTextOpacity)
	switch line[0] {
	case '+':
		role = ui.RoleInsertion
	case '-':
		role = ui.RoleDeletion
	default:
		opacity = 0.70
	}
	fill, ink := diffColors(role != ui.RoleNone, role == ui.RoleDeletion)
	body := line[1:]
	ui.Row().Style(s.Width(s.Fill), s.Height(DiffLineHeight), s.NoShrink(true), s.Align(s.Center), s.Gap(8), s.Background(fill)).Children(func() {
		if width > 0 && number > 0 {
			ui.Text(strconv.Itoa(number)).Style(s.Width(width), s.TextAlign(s.End), s.Font(font), s.FontSize(FontSmall), s.TextColor(s.Palette.TextMuted), s.NoShrink(true)).Unselectable()
		}
		ui.Text(line[:1]).Style(s.Width(diffMarkerWidth), s.Font(font), s.FontSize(diffFontSize), s.TextColor(ink), s.Opacity(summaryTextOpacity), s.NoShrink(true)).Unselectable()
		text := ui.Text(body).Style(s.Font(font), s.FontSize(diffFontSize), s.TextColor(ink), s.Opacity(opacity), s.NoShrink(true), s.NoWrap(true), s.FixedLineHeight(DiffLineHeight)).Selectable()
		if role != ui.RoleNone {
			text.Role(role).Label(body)
		}
	})
}
