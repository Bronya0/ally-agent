package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// FormDialogOptions supplies the form's visible labels, preferred size, and
// optional dismissal affordance. The owner supplies the draft and callbacks.
type FormDialogOptions struct {
	PreferredHeight             float32
	Title, Subtitle, CloseLabel string
	CloseIcon                   *ui.SVG
	OnClose                     func()
	Toolbar                     func()
	Scroll                      *ui.ScrollState
}

// FormDialogPanel pins the title and actions while only the body scrolls.
// Use inside Dialog so the framework keeps focus and dismissal.
func FormDialogPanel(panel ui.Element, o FormDialogOptions, body, actions func()) {
	size := ui.Current().Size()
	panel.Label(o.Title).Style(s.Height(func() float32 {
		h := size.Get().Height
		return min(max(o.PreferredHeight, h*0.65), max(240, h*0.88))
	}))
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Selectable().Children(func() {
		ui.Row().Style(s.NoShrink(true), s.Gap(GapField), s.Align(s.Center), s.Padding(6, 8, PadList)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(GapTight)).Children(func() {
				ui.Text(o.Title).Style(s.FontSize(FontDialogTitle), s.FontWeight(s.Bold))
				if o.Subtitle != "" {
					FieldNote(o.Subtitle)
				}
			})
			if o.OnClose != nil {
				if o.CloseIcon != nil {
					IconButton("dialog-close", o.CloseLabel, o.CloseIcon, 28, IconQuiet, o.OnClose)
				} else {
					Action(o.CloseLabel, ActionOptions{Style: Quaternary, Small: true}).Key("dialog-close").OnClick(o.OnClose)
				}
			}
		})
		if o.Toolbar != nil {
			ui.Column().Style(s.NoShrink(true), s.Gap(GapField), s.Padding(0, 8, GapField)).Children(o.Toolbar)
		}
		scroll := ui.ScrollView().Style(s.Grow(1), s.MinHeight(0))
		if o.Scroll != nil {
			scroll.TrackScroll(o.Scroll)
		}
		scroll.Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(GapSection), s.Padding(0, 8, 10)).Children(body)
		})
		ui.Row().Style(s.NoShrink(true), s.Gap(GapField), s.Justify(s.End), s.Padding(GapSection, 8, 6), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border), s.Wrap(true)).Children(actions)
	})
}

// DialogBody provides a naturally sized, bounded body for short dialogs.
func DialogBody(build func()) {
	size := ui.Current().Size()
	ui.ScrollView().Style(s.MaxHeight(func() float32 { return max(120, size.Get().Height-92) })).Children(func() {
		ui.Column().Style(s.Gap(GapSection)).Selectable().Children(build)
	})
}

func DialogTitle(title, subtitle string) {
	ui.Row().Style(s.Align(s.Center)).Children(func() {
		ui.Column().Style(s.Gap(2)).Children(func() {
			ui.Text(title).Style(s.FontSize(FontDialogTitle), s.FontWeight(s.Bold))
			if subtitle != "" {
				FieldNote(subtitle)
			}
		})
		ui.Spacer()
	})
}

func DialogActions(build func()) {
	ui.Row().Style(s.Width(s.Fill), s.Gap(GapField), s.Justify(s.End), s.Wrap(true)).Children(build)
}

// FormField wraps a control in a keyed native field with a clickable caption.
// The field and its control stretch to their grid slot without changing focus.
func FormField(key any, label string, build func() ui.Element) ui.Element {
	return ui.Field(label, func() { build().Style(s.Width(s.Fill)) }).Key(key).
		Style(s.JustifySelf(s.Stretch), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true))
}

// RequiredFormField uses the kit caption treatment. Validation, required
// markers and messages remain caller-owned; the label names the control.
func RequiredFormField(key any, label string, build func() ui.Element) ui.Element {
	return ui.Column().Key(key).
		Style(s.Gap(GapTight), s.JustifySelf(s.Stretch), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
		caption := FieldLabelRequired(label)
		build().Style(s.Width(s.Fill)).LabelledBy(caption)
	})
}
