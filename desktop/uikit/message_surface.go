package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// MessageBubbleOptions describes a compact, selectable message surface. Its
// content and optional actions remain fully defined by the host.
type MessageBubbleOptions struct {
	Key                            any
	Label, BodyLabel, ActionsLabel string
	MaxWidthPercent                float32
	DarkBackground                 s.Color
	ConfigureBody                  func(ui.Element)
}

// MessageBubble reserves the action row at all times and hides its controls
// visually until the pointer or focus enters the complete message. The
// hidden callback lets callers leave actions accessible but ignore pointer input.
func MessageBubble(o MessageBubbleOptions, body func(), actions func(hidden func() bool)) ui.Element {
	c := ui.Current()
	if o.MaxWidthPercent <= 0 {
		o.MaxWidthPercent = 85
	}
	message := ui.Column().Key(o.Key).Label(o.Label).Style(s.AlignSelf(s.End), s.Align(s.End), s.MaxWidth(s.Percent(o.MaxWidthPercent)), s.MinWidth(0), s.Gap(GapTight))
	return message.Children(func() {
		bubble := ui.Column().Key("bubble").Label(o.BodyLabel).Selectable().Style(s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Padding(10, 16), s.Radius(16),
			s.Background(func() s.Color {
				t := c.Theme()
				if !t.Dark {
					return t.Accent.Alpha(0.10)
				}
				if o.DarkBackground.A != 0 {
					return o.DarkBackground
				}
				return t.SurfaceHover
			}))
		if o.ConfigureBody != nil {
			o.ConfigureBody(bubble)
		}
		bubble.Children(func() {
			ui.Column().Style(s.MinWidth(0), s.Gap(GapInline)).Children(body)
		})
		if actions != nil {
			show := HoverOrFocus(message)
			HoverFooter(HoverFooterOptions{Key: "actions", Label: o.ActionsLabel, Height: 26, Gap: GapTight, Show: show}, func() {
				actions(func() bool { return !show() })
			})
		}
	})
}

// TranscriptRow is an unframed message row with a stable observer for
// trailing action or statistics slots.
func TranscriptRow(key any, body func(show func() bool)) ui.Element {
	row := ui.Column().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(PadCard))
	show := HoverOrFocus(row)
	return row.Children(func() { body(show) })
}

type HoverFooterOptions struct {
	Key         any
	Label       string
	Height, Gap float32
	Fill        bool
	Show        func() bool
}

// HoverFooter fades affordances without removing their layout space. The
// caller decides whether an individual hidden affordance should accept input.
func HoverFooter(o HoverFooterOptions, build func()) ui.Element {
	row := ui.Row().Key(o.Key).Style(s.Height(o.Height), s.Gap(o.Gap))
	if o.Label != "" {
		row.Label(o.Label)
	}
	if o.Fill {
		row.Style(s.Width(s.Fill), s.Align(s.Center))
	} else {
		row.Style(s.NoShrink(true))
	}
	show := o.Show
	if show == nil {
		show = HoverOrFocus(row)
	}
	return HoverFade(row, func() float32 {
		if show() {
			return 1
		}
		return 0
	}).Children(build)
}

// SuggestionChip exposes the full label through its tooltip and activation
// while letting native single-line layout shorten it to the available width.
func SuggestionChip(key any, label, tip string, action func()) ui.Element {
	b, text := ButtonWithOptions(key, label, ButtonGhost, true, nil, ActionOptions{Round: true})
	text.Style(s.FontSize(FontSmall), s.TextColor(SecondaryInk(nil)), s.MinWidth(0))
	b.Label(tip).Style(s.MinWidth(0), s.MaxWidth(s.Percent(100)), s.Padding(0, ButtonPadXSmall))
	return Tooltip(b, tip).OnClick(func() {
		if b.Valid() && action != nil {
			action()
		}
	})
}
