package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// AdaptiveInputCard keeps one input and its footer mounted when switching
// between a framed, integrated input and a loose inline input.
func AdaptiveInputCard(key any, integrated func() bool) ui.Element {
	c := ui.Current()
	return ui.Column().Key(key).Style(s.Gap(GapInline), ColorTransition(), s.Dynamic(func() s.Attr {
		if integrated == nil || !integrated() {
			return s.Attr{}
		}
		t := c.Theme()
		return s.Of(s.Padding(0, GapInline, GapInline), s.Radius(14),
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
			s.FocusWithin(s.BorderColor(t.Border.Mix(t.Accent, 0.32))))
	}))
}

// AdaptiveTextAreaOptions configures layout only. The host supplies the
// already-bound native text area, draft lifetime, placeholder and actions.
type AdaptiveTextAreaOptions struct {
	Integrated                       func() bool
	IntegratedHeight                 func() (minimum, maximum float32)
	InlineMinHeight, InlineMaxHeight float32
	OnFileDrop                       func([]string)
}

// AdaptiveTextAreaChrome retains the native input with its text, selection,
// focus and IME when the frame switches modes. File-drop highlighting uses
// the same theme border colors without creating a second click target.
func AdaptiveTextAreaChrome(input *ui.TextAreaElement, o AdaptiveTextAreaOptions) *ui.TextAreaElement {
	c := ui.Current()
	if o.InlineMinHeight <= 0 {
		o.InlineMinHeight = 58
	}
	if o.InlineMaxHeight <= 0 {
		o.InlineMaxHeight = 576
	}
	th := ui.Untrack(c.Theme)
	input.Style(s.Padding(th.Space(1.5), th.Space(2.5)),
		s.FontSize(FontBody), s.TextColor(s.Palette.Text), s.MinWidth(0), s.Grow(1), ColorTransition(),
		s.Dynamic(func() s.Attr {
			if o.Integrated != nil && o.Integrated() {
				minimum, maximum := o.InlineMinHeight, o.InlineMaxHeight
				if o.IntegratedHeight != nil {
					minimum, maximum = o.IntegratedHeight()
				}
				return s.Of(s.MinHeight(minimum), s.MaxHeight(maximum), s.Padding(GapSection, PadCard),
					s.Background(s.Transparent), s.BorderWidth(0))
			}
			t := c.Theme()
			return s.Of(s.MinHeight(o.InlineMinHeight), s.MaxHeight(o.InlineMaxHeight), s.Radius(CompactControlRadius),
				s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
				s.Focused(s.BorderColor(t.Border.Mix(t.Accent, 0.35))))
		}))
	if o.OnFileDrop != nil {
		over := ui.NewSignal(false)
		input.OnFileDrop(o.OnFileDrop).OnFileDragOver(over.Set).Style(s.Dynamic(func() s.Attr {
			if !over.Get() {
				return s.Attr{}
			}
			return s.Of(s.BorderWidth(1), s.BorderColor(s.Palette.Accent))
		}))
	}
	return input
}

// BoundedContent caps only an independently scrolling slot, leaving nearby
// editor controls and a containing card's height stable.
func BoundedContent(key any, maxHeight float32, build func()) ui.Element {
	return ui.ScrollView().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.MaxHeight(maxHeight), s.NoShrink(true)).Children(build)
}

// ChipLane wraps compact content, such as attachments or selected filters,
// without making its parent wider.
func ChipLane(key any, build func()) ui.Element {
	return ui.Row().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(GapInline), s.Wrap(true)).Children(build)
}
