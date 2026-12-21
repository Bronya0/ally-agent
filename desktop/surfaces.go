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

// Composer pickers share native dismissal and track the width and position of
// the row they belong to, without changing transcript layout.
func (a *desktop) composerPopover(anchor ui.Element, open *surfaceState, label string, height float32, revision *ui.Signal[uint64], build func(ui.Element), onDismiss ...func()) {
	uikit.PickerPopover(anchor, open.signal(onDismiss...), label, height, func(panel ui.Element) {
		ui.DynamicOn(revision.Get, func(uint64) { build(panel) })
	})
}

// ---- Badges --------------------------------------------------------------

// Ally maps domain states to the kit's generic semantic tones; the kit owns
// badge and indicator presentation.
type pillTone = uikit.Tone

const (
	pillNeutral = uikit.Default
	pillAccent  = uikit.Primary
	pillOK      = uikit.Success
	pillWarn    = uikit.Warning
	pillDanger  = uikit.Error
	pillInfo    = uikit.Info
)

func pillColor(tone pillTone, ink ...s.Color) s.Color {
	if tone == pillInfo {
		return uikit.SecondaryInk(ink) // Keep the existing neutral info text.
	}
	return uikit.StatusInk(tone, ink...)
}

func pill(text string, tone pillTone) ui.Element {
	return uikit.ColorTag(text, uikit.TagOptions{Tone: tone, Small: true, Round: true, Borderless: true})
}

func pillDot(tone pillTone) ui.Element { return uikit.StatusDot(pillDotColor(tone), 7) }

func pillDotColor(tone pillTone) s.Color {
	if tone == pillInfo && ui.Untrack(ui.Current().Theme).Dark {
		return pillColor(tone)
	}
	return uikit.IndicatorInk(tone)
}
