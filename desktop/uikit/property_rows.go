package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// PropertyRowOptions leaves formatting and copy callbacks to the host; the
// native row provides the fixed label column, flexible value and action slot.
type PropertyRowOptions struct {
	LabelWidth float32
	Monospace  string
	Action     func()
}

// PropertyRow renders a single-line property value with full-text tooltip.
func PropertyRow(label, value string, o PropertyRowOptions) ui.Element {
	width := o.LabelWidth
	if width <= 0 {
		width = 96
	}
	return ui.Row().Style(s.Gap(GapField), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Width(width)).Children(func() { FieldLabel(label) })
		text := ui.Text(value).Style(s.FontSize(FontTiny), s.Grow(1), s.SingleLine(true)).Selectable()
		if o.Monospace != "" {
			text.Style(s.Font(o.Monospace))
		}
		text.TooltipTruncated()
		if o.Action != nil {
			o.Action()
		}
	})
}

// PropertySection provides a section heading and stable row spacing; its
// children choose which values to display.
func PropertySection(title string, build func(), ink ...s.Color) ui.Element {
	return ui.Column().Style(s.Gap(3)).Children(func() {
		ui.Text(title).Style(s.FontSize(FontTiny), s.TextColor(SecondaryInk(ink)))
		Divider()
		build()
	})
}
