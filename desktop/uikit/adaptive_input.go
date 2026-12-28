package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	adaptiveInputRadius               = RadiusLarge
	adaptiveInputHeaderHeight float32 = 68 // keeps the footer steady while the greeting responds to width
)

// AdaptiveInputCard keeps one input and its footer mounted when switching
// between a framed, integrated input and a loose inline input.
func AdaptiveInputCard(key any, integrated, fileHover func() bool) ui.Element {
	c := ui.Current()
	return ui.Column().Key(key).Style(ColorTransition(), s.Dynamic(func() s.Attr {
		if integrated == nil || !integrated() {
			return s.Attr{}
		}
		t := c.Theme()
		border := s.Palette.Border
		if fileHover != nil && fileHover() {
			border = s.Palette.Accent
		}
		shadow := float32(0.07)
		if t.Dark {
			shadow = 0.18
		}
		return s.Of(s.Radius(adaptiveInputRadius),
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(border),
			s.Shadow(s.BoxShadow{Y: 4, Blur: 16, Color: s.RGBA(0, 0, 0, shadow)}))
	}))
}

// InputHeaderMotif picks a quiet decorative line drawing, independently of
// the host's mode identifiers and actions.
type InputHeaderMotif uint8

const (
	HeaderOrbits InputHeaderMotif = iota
	HeaderBubbles
	HeaderCode
)

// AdaptiveInputHeader is the transparent greeting row inside an integrated
// input card. Switching the motif repaints only its background.
func AdaptiveInputHeader(key any, motif func() InputHeaderMotif) ui.Element {
	row := ui.Row().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Height(adaptiveInputHeaderHeight),
		s.Padding(GapField, PadCard), s.Gap(GapField), s.Align(s.Center))
	current := HeaderOrbits
	if motif != nil {
		ui.Watch(motif, func(next, _ InputHeaderMotif) {
			current = next
			row.Repaint()
		})
	}
	return row.Draw(func(p *ui.Painter, r ui.Rect) {
		// Keep the greeting free of decoration at narrow widths.
		if r.W < 520 {
			return
		}
		p.Clip(r, adaptiveInputRadius-1, func() {
			var path ui.Path
			x, y := r.X+r.W, r.Y+r.H/2
			switch current {
			case HeaderBubbles:
				headerBubble(&path, x-128, y-27, 88, 44)
				headerBubble(&path, x-86, y-10, 84, 40)
			case HeaderCode:
				x -= 85
				path.MoveTo(x-22, y-20).LineTo(x-48, y).LineTo(x-22, y+20)
				path.MoveTo(x+10, y-27).LineTo(x-10, y+27)
				path.MoveTo(x+22, y-20).LineTo(x+48, y).LineTo(x+22, y+20)
			default:
				for _, radius := range []float32{48, 75, 102} {
					path.Circle(x-38, r.Y+r.H+20, radius)
				}
			}
			p.StrokePath(&path, 1, s.Palette.Accent.Alpha(0.075))
		})
	})
}

func headerBubble(path *ui.Path, x, y, w, h float32) {
	const radius float32 = 12
	path.MoveTo(x+radius, y).LineTo(x+w-radius, y).
		QuadTo(x+w, y, x+w, y+radius).LineTo(x+w, y+h-radius).
		QuadTo(x+w, y+h, x+w-radius, y+h).LineTo(x+30, y+h).
		LineTo(x+14, y+h+10).LineTo(x+14, y+h).
		QuadTo(x, y+h, x, y+h-radius).LineTo(x, y+radius).
		QuadTo(x, y, x+radius, y).Close()
}

// AdaptiveInputBody keeps the original composer insets and spacing below a
// full-width header without remounting its input when integrated changes.
func AdaptiveInputBody(integrated func() bool) ui.Element {
	return ui.Column().Key("input-body").Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(GapInline),
		s.Dynamic(func() s.Attr {
			if integrated != nil && integrated() {
				return s.Padding(0, GapInline, GapInline)
			}
			return s.Attr{}
		}))
}

// AdaptiveTextAreaOptions configures layout only. The host supplies the
// already-bound native text area, draft lifetime, placeholder and actions.
type AdaptiveTextAreaOptions struct {
	Integrated                       func() bool
	IntegratedHeight                 func() (minimum, maximum float32)
	InlineMinHeight, InlineMaxHeight float32
	OnFileDrop                       func([]string)
	FileHover                        *ui.Signal[bool] // shared with the integrated card border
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
	hover := o.FileHover
	if o.OnFileDrop != nil {
		if hover == nil {
			hover = ui.NewSignal(false)
		}
		// Observe only the input, which actually accepts the drop. The
		// integrated card can reflect this without claiming its footer.
		input.OnFileDrop(o.OnFileDrop).OnFileDragHover(hover.Set)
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
			border, focused := s.Palette.Border, t.Border.Mix(t.Accent, 0.35)
			if hover != nil && hover.Get() {
				border, focused = s.Palette.Accent, s.Palette.Accent
			}
			return s.Of(s.MinHeight(o.InlineMinHeight), s.MaxHeight(o.InlineMaxHeight), s.Radius(CompactControlRadius),
				s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(border),
				s.Focused(s.BorderColor(focused)))
		}))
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
