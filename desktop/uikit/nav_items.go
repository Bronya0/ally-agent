package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Navigation chrome has shared geometry in both expanded and collapsed modes.
const (
	NavRowHeight         float32 = 32
	NavBadgeSize         float32 = 32
	NavRowRadius                 = RadiusSmall
	NavBadgeRadius               = RadiusSmall
	NavIconSize          float32 = 19
	NavCollapsedIconSize float32 = 20
	NavInset             float32 = 6
	NavFontSize                  = FontBody
	NavToggleIconSize    float32 = 16
	CaptionHeight                = 44
)

var navLabelInk = s.LightDark(s.Palette.Text, s.Palette.Text.Alpha(0.89))

type NavItemOptions struct {
	Expanded, Active bool
	Icon             *ui.SVG
	Trailing         func()
	Secondary        []s.Color
}

// NavItem owns an independent button; choose NavItemOn when a menu owns
// the trigger, so MyGo retains the menu's own pointer and focus semantics.
func NavItem(id, label string, o NavItemOptions) ui.Element {
	b := NavItemOn(ui.ButtonBase().Key(id), label, o)
	if !o.Expanded {
		RightTooltip(b, label)
	}
	return b
}

func NavItemOn(b ui.Element, label string, o NavItemOptions) ui.Element {
	b.Style(s.Height(NavRowHeight), s.Justify(s.Start), s.Radius(NavRowRadius)).Label(label).Style(s.Cursor(s.CursorPointer))
	if o.Expanded {
		b.Style(s.Width(s.Fill))
	} else {
		b.Style(s.Width(NavBadgeSize), s.Height(NavBadgeSize), s.Align(s.Center), s.Justify(s.Center))
	}
	fill, color := s.Transparent, navLabelInk
	iconColor := SecondaryInk(o.Secondary)
	if o.Active {
		fill, iconColor = s.Palette.Accent.Alpha(0.14), s.Palette.Accent
	} else {
		b.Style(s.Hover(s.Background(s.Palette.SurfaceHover)))
	}
	glyph := func(size float32) {
		if o.Icon != nil {
			ui.Icon(o.Icon).Style(s.Width(size), s.Height(size), s.NoShrink(true), s.TextColor(iconColor))
		}
	}
	b.Style(s.Background(fill), s.TextColor(color), ColorTransition())
	return b.Children(func() {
		if !o.Expanded {
			ui.Row().Style(s.Width(NavBadgeSize), s.Height(NavBadgeSize), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Radius(NavBadgeRadius)).Children(func() {
				glyph(NavCollapsedIconSize)
			})
			return
		}
		ui.Row().Style(s.Width(s.Fill), s.Padding(0, NavInset), s.Gap(GapField), s.Align(s.Center)).Children(func() {
			glyph(NavIconSize)
			ui.Text(label).Style(s.FontSize(NavFontSize), s.SingleLine(true), s.Grow(1), s.MinWidth(0)).TooltipTruncated()
			if o.Trailing != nil {
				o.Trailing()
			}
		})
	})
}

func NavRailToggle(id, tip string, icon *ui.SVG, action func(), ink ...s.Color) ui.Element {
	b := Tooltip(ui.ButtonBase().Key(id).Style(s.Width(NavBadgeSize), s.Height(NavBadgeSize), s.AlignSelf(s.Center), s.Align(s.Center), s.Justify(s.Center), s.Radius(NavBadgeRadius)).Label(tip), tip).
		Style(s.TextColor(SecondaryInk(ink)), s.Cursor(s.CursorPointer)).OnClick(action)
	b.Style(s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)))
	return b.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(NavToggleIconSize), s.Height(NavToggleIconSize), s.NoShrink(true))
		}
	})
}

// CaptionButton is a full-height native title-bar action. The opaque resting
// surface and painted bottom hairline keep the caption continuous on hover.
func CaptionButton(id, tip string, icon *ui.SVG, background s.Color, close bool, action func(), ink ...s.Color) ui.Element {
	b := Tooltip(ui.ButtonBase().Key(id).Style(s.Width(46), s.Height(s.Fill), s.MinHeight(CaptionHeight), s.NoShrink(true), s.Padding(0), s.BorderWidth(0), s.BorderColor(s.Transparent), s.Radius(0), s.Align(s.Center), s.Justify(s.Center)).Label(tip), tip).
		Style(s.Cursor(s.CursorPointer)).OnClick(action)
	fill, color := s.Palette.SurfaceHover, s.Palette.Text
	if close {
		fill, color = s.Hex("#e81123"), s.Hex("#ffffff")
	}
	b.Style(s.Background(background), s.TextColor(SecondaryInk(ink)), s.Hover(s.Background(fill), s.TextColor(color)), ColorTransition()).DrawOver(func(p *ui.Painter, r ui.Rect) {
		p.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - 1, W: r.W, H: 1}, s.Palette.Border, 0)
	})
	return b.Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(17), s.Height(17))
		}
	})
}

// HoverOrFocus owns one observer per row, reused by all of its action slots.
func HoverOrFocus(row ui.Element) func() bool {
	hover := ui.NewSignal(false)
	row.OnHover(hover.Set)
	return func() bool { return hover.Get() || row.FocusWithin() }
}

// RowActions floats controls above a row without shortening its label at rest.
func RowActions(row ui.Element, height, right float32, fill s.Color, build func(show func() bool)) {
	const actionHeight = 22
	bar := ui.Row().Style(s.Position(s.Absolute), s.Right(right), s.Top((height-actionHeight)/2), s.Height(actionHeight), s.Radius(4), s.Padding(0, 2), s.Gap(2), s.Align(s.Center))
	show := HoverOrFocus(row)
	bar.Style(s.Background(func() s.Color {
		if show() {
			return fill
		}
		return s.Transparent
	}))
	bar.Children(func() { build(show) })
}

// HoverAction disables invisible controls as well as fading them; an invisible
// action must not intercept pointer or keyboard activation.
func HoverAction(button ui.Element, show func() bool, disabled bool) {
	if disabled {
		HoverActionWhen(button, show, func() bool { return true })
	} else {
		HoverActionWhen(button, show, nil)
	}
}

// HoverActionWhen also observes a row-local disabled state without remounting
// the controls. nil means the action is enabled whenever visible.
func HoverActionWhen(button ui.Element, show, disabled func() bool) {
	button.Style(s.NoShrink(true)).Disabled(func() bool { return !show() || disabled != nil && disabled() })
	HoverFade(button, func() float32 {
		if show() {
			return 1
		}
		return 0
	})
}

// SidebarRow is the dense list-row surface used beneath navigation groups.
// The selection is a separate choice from label emphasis, so a group can be
// active without looking like its selected child.
func SidebarRow(key any, height, indent float32, selected bool, hover s.Color, tip string) ui.Element {
	row := ui.Row().Style(s.Height(height), s.Radius(NavRowRadius), s.Padding(0, NavInset, 0, NavInset+indent), s.Align(s.Center), s.Gap(GapInline))
	if indent > 0 {
		row.Draw(func(p *ui.Painter, r ui.Rect) {
			x := r.X + NavInset + (NavIconSize-1)/2
			p.Fill(ui.Rect{X: x, Y: r.Y, W: 1, H: r.H}, s.Palette.Border, 0)
		})
	}
	if key != nil {
		row.Key(key)
	}
	if selected {
		row.Style(s.Background(s.Palette.Accent.Alpha(0.12)))
	} else {
		row.Style(s.Background(s.Transparent), s.Hover(s.Background(hover)))
	}
	if tip != "" {
		RightTooltip(row, tip)
	}
	return row
}

// SidebarRowButton provides the primary action with a stable hit area; action
// overlays remain siblings and do not activate the primary button.
func SidebarRowButton(key, label string, minimumWidth bool, gap float32, action func(), content func()) ui.Element {
	b := ui.ButtonBase().Key(key).Style(s.Grow(1), s.Height(28), s.Justify(s.Start), s.Cursor(s.CursorPointer)).Label(label).OnClick(action)
	if minimumWidth {
		b.Style(s.MinWidth(0))
	}
	if gap > 0 {
		b.Style(s.Gap(gap))
	}
	return b.Children(content)
}

func SidebarRowLabel(label string, ink s.Color, fill bool) ui.Element {
	t := ui.Text(label).Style(s.FontSize(FontSmall), s.TextColor(ink), s.SingleLine(true), s.MinWidth(0), s.Shrink(1))
	if fill {
		t.Style(s.Grow(1))
	}
	return t.TooltipTruncated()
}

func SidebarRowIcon(icon *ui.SVG, ink s.Color) {
	ui.Box().Style(s.Width(NavIconSize), s.Height(NavIconSize), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		if icon != nil {
			ui.Icon(icon).Style(s.Width(NavIconSize), s.Height(NavIconSize), s.TextColor(ink))
		}
	})
}

func SidebarRowInk(dark bool, muted, text s.Color) s.Color {
	if !dark {
		return text
	}
	return muted
}
