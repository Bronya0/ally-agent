// SPDX-License-Identifier: GPL-3.0-only
package desktop

// This file owns non-pressable chrome: panels, list rows, badges and banners.
// Pages compose these instead of writing Background / Border / Radius by hand,
// so every surface shares one hairline, one radius family and one hover fade —
// and everything here is a thin layer over a MyGo component, not a re-draw.

import (
	"ally-dev/desktop/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// surfaceBorder is the shared resting edge for panels, cards and chips: the same
// line colour the dividers use, so every surface is one material and no edge is
// brighter than the panel it sits on.
func surfaceBorder() s.Color {
	return s.Palette.Border
}
func surfaceFill() s.Color { return s.Palette.Surface }

// Composer pickers share native dismissal and float above the input without
// changing transcript layout. The whole composer anchor includes its trigger.
func (a *desktop) composerPopover(anchor ui.Element, open *bool, label string, height float32, revision *ui.Signal[uint64], build func(ui.Element)) {
	ui.PopoverBase(anchor, a.surfaceSignal(open), func(panel ui.Element) {
		bounds := anchor.Bounds()
		width := chatMaxWidth - 40
		if bounds.W > 40 {
			width = min(width, bounds.W-40)
		}
		popoverChrome(panel, width)
		panel.Label(label).KeepFocus().Style(s.Direction(s.Vertical), s.Padding(0), s.Gap(gapTight), s.Height(height), s.MaxHeight(s.Percent(85)), s.Overflow(s.Clip), uikit.PopupTransition())
		ui.DynamicOn(revision.Get, func(uint64) { build(panel) })
	}, ui.Placement{Side: ui.SideTop, Align: s.Center, Offset: 6})
}

// hoverRow paints the shared hover / selected tint on a row that already lays
// out its own content, without touching its padding or height. A selected row
// takes the accent tint the other one-of-N lists use: on the panel fill the
// hover tint is barely a shade lighter, which read as "nothing is selected" in
// a picker the arrow keys drive.
func hoverRow(e ui.Element, selected bool) ui.Element {
	if selected {
		return e.Style(s.Background(selectionFill(s.Palette.Accent)))
	}
	return e.Style(s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)))
}

// ---- Badges --------------------------------------------------------------

// pillTone is the semantic colour of a badge or status pill.
type pillTone int

const (
	pillNeutral pillTone = iota
	pillAccent
	pillOK
	pillWarn
	pillDanger
	pillInfo
)

// pillColor resolves a tone against the active theme.
func pillColor(tone pillTone, ink ...s.Color) s.Color {
	switch tone {
	case pillAccent:
		return s.Palette.Accent
	case pillOK:
		return toneColor("ok", ink...)
	case pillWarn:
		return toneColor("warn", ink...)
	case pillDanger:
		return toneColor("error", ink...)
	case pillInfo:
		return toneColor("info", ink...)
	}
	return uikit.SecondaryInk(ink)
}

// pill is the single badge: a capsule tinted from its tone, so statuses read
// the same on every page.
func pill(text string, tone pillTone) ui.Element {
	semantic := uikit.Default
	switch tone {
	case pillAccent:
		semantic = uikit.Primary
	case pillOK:
		semantic = uikit.Success
	case pillWarn:
		semantic = uikit.Warning
	case pillDanger:
		semantic = uikit.Error
	case pillInfo:
		semantic = uikit.Info
	}
	return uikit.ColorTag(text, uikit.TagOptions{Tone: semantic, Small: true, Round: true, Borderless: true})
}

// pillDot is the tiny state dot used next to a pill or a row label.
func pillDot(tone pillTone) ui.Element {

	return ui.Box().Style(s.Width(7), s.Height(7), s.NoShrink(true), s.Radius(4), s.Background(pillDotColor(tone)))
}

// Indicators are small solid marks, not text: keep light-mode fills clear
// instead of reusing the deeper ink required for readable status labels.
func pillDotColor(tone pillTone) s.Color {
	c := ui.Current()
	if ui.Untrack(c.Theme).Dark {
		return pillColor(tone)
	}
	switch tone {
	case pillOK:
		return s.Hex("#25a66b")
	case pillWarn:
		return s.Hex("#dfa029")
	case pillDanger:
		return s.Hex("#df5656")
	case pillAccent, pillInfo:
		return s.Palette.Accent
	default:
		return s.Hex("#aab0bb")
	}
}
