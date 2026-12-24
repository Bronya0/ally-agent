package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ActivityHeader is the compact, borderless event row. The caller owns the
// children, status meaning, accessibility label and any disclosure action.
func ActivityHeader(key any, label string, interactive bool) ui.Element {
	var row ui.Element
	if interactive {
		row = ui.ButtonBase().Style(s.Cursor(s.CursorPointer))
	} else {
		row = ui.Row().Style(s.NoShrink(true))
	}
	return row.Key(key).Label(label).Style(s.Width(s.Fill), s.MinWidth(0), s.Height(24), s.Gap(GapTight), s.Align(s.Center), s.Justify(s.Start))
}

// ActivityBranchHeader adds indentation and a compact padding to a clickable
// event row. An inset of zero keeps the caller's existing tree alignment.
func ActivityBranchHeader(key any, label string, inset, trailing, gap float32) ui.Element {
	return ActivityHeader(key, label, true).Style(s.Padding(1, trailing, 1, inset), s.Gap(gap))
}

// ActivityTitle displays a non-wrapping event name; ActivitySummary clips the
// detail to its available space and exposes the full content on hover.
func ActivityTitle(text string, ink s.Color) ui.Element {
	return ui.Text(text).Style(s.FontSize(FontSubtitle), s.TextColor(ink), s.NoShrink(true), s.LineHeight(1.4), s.NoWrap(true))
}
func ActivitySummary(text, full string, ink s.Color) ui.Element {
	label := ui.Text(text).Style(s.FontSize(FontSubtitle), s.TextColor(ink), s.LineHeight(1.4), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
	return OverflowTooltip(label, text, full)
}
func ActivityMetadata[V ui.StringValue](text V, size float32, ink s.Color) ui.Element {
	return ui.Text(text).Style(s.FontSize(size), s.TextColor(ink), s.NoShrink(true), s.NoWrap(true))
}

// ActivityGutter draws a marker to the left without reserving width.
func ActivityGutter(build func()) ui.Element {
	return ui.Box().Style(s.Position(s.Absolute), s.Left(-16), s.Top(0), s.Width(16), s.Height(s.Percent(100)), s.Align(s.Center), s.Justify(s.Center)).Children(build)
}

// ActivityStatus renders an accessible status mark. Active marks animate at
// paint time only, keeping layout unchanged and honoring reduced motion.
func ActivityStatus(label string, color s.Color, active bool) ui.Element {
	mark := ui.Box().Style(s.Width(16), s.Height(16), s.Align(s.Center), s.Justify(s.Center)).Label(label).Children(func() {
		if active {
			PulsingStatusDot(color, 6)
		} else {
			StatusDot(color, 6)
		}
	})
	return Tooltip(mark, label)
}
func PulsingStatusDot(color s.Color, size float32) ui.Element {
	return ui.Box().Style(s.Width(size), s.Height(size)).Draw(func(p *ui.Painter, r ui.Rect) {
		level := float32(0.75)
		if !p.ReduceMotion() {
			p.AnimationFrameRate(30)
			tri := float64(p.Now().UnixMilli()%1200) / 600
			if tri > 1 {
				tri = 2 - tri
			}
			t := float32(tri)
			if t < 0.5 {
				t = 4 * t * t * t
			} else {
				u := 2 - 2*t
				t = 1 - u*u*u/2
			}
			level = 0.3 + 0.7*t
		}
		p.Fill(r, color.Alpha(level), size/2)
	})
}

// BranchMarker is the compact monospace connector for a flat tree row.
func BranchMarker(prefix, font string, ink s.Color) ui.Element {
	return ui.Text(prefix).Style(s.Font(font), s.FontSize(FontSmall), s.TextColor(ink), s.NoShrink(true))
}

// PathDetailRow renders a selectable one-line detail in a branch hierarchy.
func PathDetailRow(prefix, text, font string, inset float32, ink s.Color) ui.Element {
	return ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(0, 0, 0, inset), s.Gap(GapTight)).Children(func() {
		BranchMarker(prefix, font, ink)
		ui.Text(text).Style(s.Font(font), s.FontSize(FontSubtitle), s.LineHeight(1.4), s.TextColor(ink), s.MinWidth(0), s.SingleLine(true)).Selectable()
	})
}

// CompactDetailRow preserves the fixed caption and truncates the value in
// narrow cards, with its full text available on hover.
func CompactDetailRow(label, value string, width float32, color s.Color) ui.Element {
	return ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(GapField), s.Align(s.Center)).Children(func() {
		ActivityMetadata(label, FontTiny, color).Style(s.Width(width))
		ui.Text(value).Style(s.FontSize(FontSmall), s.TextColor(color), s.Grow(1), s.MinWidth(0), s.SingleLine(true)).TooltipTruncated()
	})
}
