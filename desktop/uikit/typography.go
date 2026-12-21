package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TitleRole distinguishes titles by their place in the visual hierarchy.
type TitleRole uint8

const (
	TitleItem TitleRole = iota
	TitleSection
	TitleDialog
	TitleHeading
	TitleDisplay
)

// TitleText accepts the same literal or reactive text as ui.Text. It owns
// typography, not surrounding alignment, available width or accessibility role.
func TitleText[V ui.StringValue](text V, role TitleRole) ui.Element {
	size := FontBody
	switch role {
	case TitleSection:
		size = FontSection
	case TitleDialog:
		size = FontDialogTitle
	case TitleHeading:
		size = FontHeading
	case TitleDisplay:
		size = FontDisplay
	}
	return ui.Text(text).Style(s.FontSize(size), s.FontWeight(s.Bold))
}

// SupportingText is a muted paragraph rather than a compact field caption.
// It uses a relaxed line height and can be selected for copying.
func SupportingText[V ui.StringValue](text V, ink ...s.Color) ui.Element {
	return ui.Text(text).Style(s.FontSize(FontSmall), s.TextColor(SecondaryInk(ink)), s.LineHeight(1.5)).Selectable()
}

// CodeText presents literals such as paths, commands or addresses; the host
// may supply its platform-specific monospace font stack.
type CodeTextOptions struct {
	Font                       string
	Compact, Selectable, Muted bool
	Ink                        []s.Color
}

func CodeText[V ui.StringValue](text V, o CodeTextOptions) ui.Element {
	size := FontSmall
	if o.Compact {
		size = FontTiny
	}
	font := o.Font
	if font == "" {
		font = "Consolas, Menlo, DejaVu Sans Mono, Liberation Mono, Courier New, monospace"
	}
	label := ui.Text(text).Style(s.FontSize(size), s.Font(font))
	if o.Muted {
		label.Style(s.TextColor(SecondaryInk(o.Ink)))
	}
	if o.Selectable {
		label.Selectable()
	}
	return label
}

// CommandValue renders a literal in a subtle read-only surface with a trailing
// copy action (or other caller-owned controls). The caller owns the clipboard
// and feedback; this component does not modify the value.
func CommandValue(command, font string, action func()) ui.Element {
	return ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(GapField), s.Padding(4, 8), s.Radius(RadiusSmall), s.Background(s.Palette.SurfaceHover)).Children(func() {
		CodeText(command, CodeTextOptions{Font: font, Compact: true, Selectable: true}).Style(s.Grow(1), s.MinWidth(0))
		if action != nil {
			action()
		}
	})
}
