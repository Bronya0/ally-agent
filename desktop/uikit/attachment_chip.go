package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// AttachmentChipOptions presents a file or image already owned by the host.
// The host loads/retains the bitmap and handles removal.
type AttachmentChipOptions struct {
	Key                    any
	Label                  string
	Name, DisplayName      string
	Error, DisplayError    string
	Bitmap                 *ui.Bitmap
	RemoveKey, RemoveLabel string
	RemoveIcon             *ui.SVG
	OnRemove               func()
	Plain                  bool
}

// AttachmentChip is a removable thumbnail row. Plain removes the chip
// surface for use inside a form or already-framed list.
func AttachmentChip(o AttachmentChipOptions) ui.Element {
	name := o.DisplayName
	if name == "" {
		name = o.Name
	}
	errText := o.DisplayError
	if errText == "" {
		errText = o.Error
	}
	row := ui.Row().Key(o.Key).Style(s.Align(s.Center))
	if o.Label != "" {
		row.Label(o.Label)
	}
	if o.Plain {
		row.Style(s.Gap(GapInline))
	} else {
		row.Style(s.Padding(5, 8), s.Gap(7), s.NoShrink(true), s.MaxWidth(s.Percent(100)),
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(RadiusSmall))
	}
	return row.Children(func() {
		if o.Bitmap != nil {
			ui.Image(o.Bitmap).Fit(ui.Contain).Style(s.Width(36), s.Height(32), s.NoShrink(true))
		}
		if o.Plain {
			ui.Text(name).Style(s.FontSize(FontSmall))
		} else {
			ui.Column().Style(s.Gap(2), s.MinWidth(0), s.MaxWidth(224), s.Shrink(1)).Children(func() {
				OverflowTooltip(ui.Text(name).Style(s.FontSize(FontTiny), s.TextColor(s.Palette.Text), s.SingleLine(true)), name, o.Name)
				if errText != "" {
					tip := o.Error
					if tip == "" {
						tip = errText
					}
					OverflowTooltip(ui.Text(errText).Style(s.FontSize(FontMicro), s.TextColor(s.Palette.Danger), s.SingleLine(true)), errText, tip)
				}
			})
		}
		if o.OnRemove != nil {
			button := IconButtonSized(o.RemoveKey, o.RemoveLabel, o.RemoveIcon, IconButtonMinHit, 20*IconGlyphScale, IconDanger, o.OnRemove)
			if o.RemoveIcon == nil {
				button.Children(func() { ui.Text("×").Style(s.FontSize(FontBody)).Unselectable() })
			}
		}
	})
}
