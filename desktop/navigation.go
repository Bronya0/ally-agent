// SPDX-License-Identifier: GPL-3.0-only
package desktop

// This file owns navigation chrome: title-bar controls, sidebar entries and
// workspace tabs. They all share one active treatment (accent tint + accent
// ink), one hover tint and the same fade, so a page never assembles its own
// selected state.

import (
	"ally-dev/desktop/uikit"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// windowCloseHover is the platform-standard red for the close control.
var windowCloseHover = s.Hex("#e81123")

// windowButton is a caption-bar control (minimize / maximize / close).
func windowButton(id, tip, icon string, background s.Color, close bool, action func(), ink ...s.Color) ui.Element {
	b := uikit.Tooltip(ui.ButtonBase().Key(id).Style(s.Width(46), s.Height(s.Fill), s.MinHeight(headerBarHeight), s.NoShrink(true), s.Padding(0), s.BorderWidth(0), s.BorderColor(s.Transparent), s.Radius(0), s.Align(s.Center), s.Justify(s.Center)).Label(tip), tip).
		Style(s.Cursor(s.CursorPointer)).OnClick(action)
	// Caption controls must always paint an opaque surface. A transparent
	// resting target can expose stale/native backing pixels during hover fades.
	fill, color := s.Palette.SurfaceHover, s.Palette.Text
	if close {
		fill, color = windowCloseHover, s.Hex("#ffffff")
	}
	b.Style(s.Background(background), s.TextColor(uikit.SecondaryInk(ink)), s.Hover(s.Background(fill), s.TextColor(color)), uikit.ColorTransition()).DrawOver(func(p *ui.Painter, r ui.Rect) {
		p.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}, s.Palette.Border, 0)
	})
	return b.Children(func() { iconGlyph(icon, 17) })
}

// navItem is one sidebar entry: a 34px row when the rail is expanded, a square
// badge when it is collapsed. Active entries get the accent tint and ink.
func navItem(id, label, iconName string, expanded, active bool, trailing func(), ink ...s.Color) ui.Element {
	b := navItemOn(ui.ButtonBase().Key(id), label, iconName, expanded, active, trailing, ink...)
	if !expanded {
		uikit.RightTooltip(b, label)
	}
	return b
}

// navItemOn draws one sidebar entry. The active entry wears the accent tint and
// keeps its label in the primary ink: an accent label on a warm tint read as a
// warning colour. Only callers without a hover-open menu add a tooltip.
func navItemOn(b ui.Element, label, iconName string, expanded, active bool, trailing func(), ink ...s.Color) ui.Element {

	b.Style(s.Height(heightRailItem)).Style(s.Justify(s.Start)).
		Style(s.Radius(radiusControl)).Label(label).Style(s.Cursor(s.CursorPointer))
	if expanded {

		b.Style(s.Width(s.Fill))
	} else {
		// A square badge, not a row: the collapsed rail is as wide as the entry is
		// tall, so an active entry reads as a square. Sizing both sides from one
		// token keeps it that way whatever the rail width becomes.

		b.Style(s.Width(heightRailItemCollapsed), s.Height(heightRailItemCollapsed)).Style(s.Align(s.Center), s.Justify(s.Center))
	}
	fill, color := s.Transparent, uikit.SecondaryInk(ink)
	iconColor := color

	switch {
	case active:
		fill, color, iconColor = s.Palette.Accent.Alpha(0.09), s.Palette.Text, s.Palette.Accent
	default:
		b.Style(s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))
	}

	b.Style(s.Background(fill), s.TextColor(color), uikit.ColorTransition())
	return b.Children(func() {
		if !expanded {
			ui.Row().Style(s.Width(heightRailItemCollapsed), s.Height(heightRailItemCollapsed), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(radiusRailBadge)).Children(func() {
				railIcon(iconName, sizeRailIconCollapsed).Style(s.TextColor(iconColor))
			})
			return
		}

		ui.Row().Style(s.Width(s.Fill), s.Padding(0, railContentInset()), s.Gap(10), s.Align(s.Center)).Children(func() {
			railIcon(iconName, sizeRailIcon).Style(s.TextColor(iconColor))
			text := ui.Text(label).Style(s.FontSize(fontRailLabel), s.TextColor(color), s.SingleLine(true))
			if active {

				text.Style(s.FontWeight(600))
			}
			if trailing != nil {

				text.Style(s.Grow(1)).Style(s.MinWidth(0))
				trailing()
			}
		})
	})
}

// railGutter keeps the expanded rail's content on the column the collapsed
// badges draw their icons in: a badge centres a 20 icon at 12 from the rail's
// edge (2 padding + 4 for the 32 square inside 40 + 6 half of the icon), and the
// expanded rail's own 6 padding leaves 6 to add.
const railGutter float32 = 6

// railContentInset is the rail's content column. It no longer depends on the
// rail's width: extra room belongs on the right, and a left inset that grew with
// it moved the icons out of the column the collapsed rail draws them in.
func railContentInset() float32 { return railGutter }
