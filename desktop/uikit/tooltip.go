package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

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
func RightTooltip(anchor ui.Element, text string) ui.Element {
	return TooltipWithPlacement(anchor, text, TooltipRight)
}

func tooltipStyle() s.Attr {
	return s.Of(s.MaxWidth(320), s.Padding(5, 9), s.Radius(4),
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
	ui.TooltipBase(anchor, text, func(tip ui.Element) { tooltipBody(tip, text) })
	anchor.TooltipPlacement(ui.Placement{Side: side, Align: s.Center, Offset: offset})
	return anchor
}
