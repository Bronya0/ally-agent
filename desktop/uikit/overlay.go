package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Dialog adds Ally's chrome to the headless native dialog. Keep it mounted;
// callers can update its content without re-opening the layer or losing focus.
// Dialogs stay opaque; only short-lived menus and popups use PopupTransition.
func Dialog(open *ui.Signal[bool], width float32, build func(ui.Element)) {
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		DialogBackdrop(backdrop)
		DialogPanel(panel, width)
		build(panel)
	})
}

// DialogBackdrop is also used by the full-window image preview.
func DialogBackdrop(backdrop ui.Element) {
	backdrop.Style(s.Background(s.RGBA(0, 0, 0, 0.48)))
}

// DialogPanel styles the surface; the caller chooses whether it animates.
func DialogPanel(panel ui.Element, width float32) {
	size := ui.Current().Size()
	panel.Style(s.Width(func() float32 { w := size.Get().Width; return min(max(width, w*0.55), w*0.92) }),
		s.MaxWidth(func() float32 { return max(200, size.Get().Width-24) }), s.MaxHeight(func() float32 { return max(180, size.Get().Height*0.9) }))
	DialogChrome(panel, 14)
}

// DialogChrome applies the common surface without imposing dialog dimensions.
func DialogChrome(panel ui.Element, padding float32) {
	panel.Style(s.Padding(padding), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(RadiusCard),
		s.Shadow(s.BoxShadow{Y: 10, Blur: 30, Color: s.RGBA(0, 0, 0, 0.25)}))
}

// PopupTransition applies the same motion to menus, dialogs and popovers.
func PopupTransition() s.Attr {
	return s.Of(
		s.Enter(s.Opacity(0), s.Y(6)), s.Exit(s.Opacity(0), s.Y(4)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: OverlayDuration, Ease: ui.EaseOut}, Pose: true, Opacity: true}),
	)
}

// Popup styles native SelectBase and ComboboxBase lists. Ordinary options
// scroll on the bounded panel. Native virtual Items own their scrolling,
// so their callers override the panel's overflow with Clip.
func Popup(panel ui.Element) {
	panel.Style(s.Padding(GapInline), s.Gap(2), s.Radius(RadiusCard), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Background(s.Palette.Surface), s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Color: s.RGBA(0, 0, 0, 0.25)}),
		s.MaxHeight(320), s.Overflow(s.Scroll), PopupTransition())
}

type TooltipPlacement uint8

const (
	TooltipTop TooltipPlacement = iota
	TooltipBottom
	TooltipLeft
	TooltipRight
)

func Tooltip[V ui.StringValue](anchor ui.Element, text V) ui.Element {
	ui.TooltipBase(anchor, text, func(tip ui.Element) { tooltipBody(tip, text) })
	return anchor
}

// OverflowTooltip keeps full text available without showing a repeated label.
func OverflowTooltip(anchor ui.Element, shown, full string) ui.Element {
	if full == "" || shown == full || shown == "("+full+")" {
		return anchor.TooltipTruncated()
	}
	return Tooltip(anchor, full)
}

func RightTooltip(anchor ui.Element, text string) ui.Element {
	return TooltipWithPlacement(anchor, text, TooltipRight)
}

func tooltipStyle() s.Attr {
	return s.Of(s.MaxWidth(320), s.Padding(GapTight, GapField), s.Radius(RadiusSmall),
		s.Background(s.LightDark(s.Hex("#27272b"), s.Hex("#ededf0"))),
		s.TextColor(s.LightDark(s.Hex("#f4f4f5"), s.Hex("#27272b"))),
		s.Shadow(s.BoxShadow{Y: 2, Blur: 8, Color: s.RGBA(0, 0, 0, 0.18)}),
		s.Enter(s.Opacity(0)), s.Exit(s.Opacity(0)), ui.Animate(&ui.Transition{
			Animation: ui.Animation{Duration: OverlayDuration, Ease: ui.EaseOut}, Opacity: true,
		}))
}

func tooltipBody[V ui.StringValue](panel ui.Element, text V) {
	panel.Role(ui.RoleTooltip).Style(tooltipStyle()).PassThrough(true)
	ui.Text(text).Style(s.FontSize(FontSmall)).Unselectable()
}

// Native tooltips place themselves over their anchor; TooltipPlacement sets
// where TooltipBase puts them.
func TooltipWithPlacement(anchor ui.Element, text string, placement TooltipPlacement) ui.Element {
	if text == "" {
		return anchor
	}
	side, offset := ui.SideTop, float32(6)
	switch placement {
	case TooltipBottom:
		side, offset = ui.SideBottom, 8
	case TooltipLeft:
		side, offset = ui.SideLeft, 8
	case TooltipRight:
		side, offset = ui.SideRight, 8
	}
	return Tooltip(anchor, text).TooltipPlacement(ui.Placement{Side: side, Align: s.Center, Offset: offset})
}
