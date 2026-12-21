package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// CodePreviewOptions describe a read-only output viewport; the caller
// supplies the body (typically CodePreviewLines) and decides expansion.
type CodePreviewOptions struct {
	Key      any
	Label    string
	Expanded bool
	Height   float32
	Maximum  bool
}

func CodePreview(o CodePreviewOptions, body func()) ui.Element {
	if !o.Expanded {
		return ui.Box().Key(o.Key).Label(o.Label).Style(s.Width(s.Fill), s.MinWidth(0), s.MaxHeight(150), s.Overflow(s.Clip), s.Background(s.Palette.Background), s.Radius(RadiusSmall)).Children(body)
	}
	scroll := ui.ScrollView().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true),
		s.Background(s.Palette.Background), s.Radius(RadiusSmall), s.Overflow(s.ScrollBoth)).Key(o.Key).Label(o.Label)
	if o.Maximum {
		scroll.Style(s.MaxHeight(o.Height))
	} else {
		scroll.Style(s.Height(o.Height))
	}
	return scroll.Children(body)
}

// CodePreviewLines displays pre-highlighted spans without wrapping. Keep
// tokenization, language detection and caching with the host.
func CodePreviewLines(spans []ui.Span, font string, size float32) ui.Element {
	return ui.Spans(spans).Style(s.AlignSelf(s.Start), s.TextAlign(s.Start), s.Font(font), s.FontSize(size),
		s.NoShrink(true), s.Padding(2, 8, 4, 0), s.NoWrap(true)).Selectable()
}
