package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ChoiceCardOptions binds a selectable option to host-owned state. A native
// checkbox owns focus, toggling and accessibility; the entire card is also
// a pointer target. Badge is an optional header slot.
type ChoiceCardOptions struct {
	Key                any
	Label, Description string
	Checked            *ui.Signal[bool]
	Ink                s.Color
	Badge              func()
}

func ChoiceCard(o ChoiceCardOptions) ui.Element {
	card := ui.Column().Key(o.Key).Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(GapTight),
		s.Radius(RadiusSmall), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)), ColorTransition())
	return card.OnClick(func() { o.Checked.Update(func(on bool) bool { return !on }) }).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(GapInline)).Children(func() {
			ui.Checkbox(o.Checked, o.Label).Style(s.FontSize(FontBody))
			if o.Badge != nil {
				o.Badge()
			}
		})
		if o.Description != "" {
			ui.Text(o.Description).Style(s.PaddingStart(22), s.FontSize(FontTiny), s.TextColor(o.Ink))
		}
	})
}
