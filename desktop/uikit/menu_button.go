package uikit

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// MenuOptions controls the surface without replacing menu input handling.
type MenuOptions struct {
	Width, MinWidth, MaxHeight, MaxHeightPercent float32
	At, Self                                     s.Anchor
	Gap                                          float32
	Label                                        string
	OnPanel                                      func(ui.Element)
}

func (o MenuOptions) placement() ui.Placement {
	p := ui.Placement{Side: ui.SideBottom, Align: s.Start, Offset: 4}
	if o.Gap != 0 {
		p.Offset = o.Gap
	}
	switch o.At {
	case s.AnchorTopLeft, s.AnchorTopStart, s.AnchorTop, s.AnchorTopRight, s.AnchorTopEnd:
		if o.At != 0 || o.Self != 0 {
			p.Side = ui.SideTop
		}
	case s.AnchorRight, s.AnchorEnd:
		p.Side = ui.SideRight
	case s.AnchorLeft, s.AnchorStart:
		p.Side = ui.SideLeft
	}
	switch o.At {
	case s.AnchorTopEnd, s.AnchorBottomEnd, s.AnchorTopRight, s.AnchorBottomRight:
		p.Align = s.End
	case s.AnchorTop, s.AnchorBottom:
		p.Align = s.Center
	}
	return p
}

// MenuButton allows the host to supply the open signal for a controlled menu.
// The native trigger and Popup own keyboard, pointer, dismissal and focus.
func MenuButton(open *bool, o MenuOptions, trigger func(ui.Element), build func(*ui.MenuParts)) ui.Element {
	value, commit := Bind(open)
	if open != nil {
		ui.Watch(value.Get, func(bool, bool) { commit() })
	}
	return MenuButtonSignal(value, o, trigger, build)
}

func MenuButtonSignal(open *ui.Signal[bool], o MenuOptions, trigger func(ui.Element), build func(*ui.MenuParts)) ui.Element {
	if open == nil {
		open = ui.NewSignal(false)
	}
	return ui.Row().Style(s.MinWidth(0), s.NoShrink(true)).Children(func() {
		m := ui.MenuBase(open)
		trigger(m.Trigger.Key("trigger"))
		m.Popup(func(panel ui.Element) {
			MenuPanel(panel.Style(PopupTransition()), o)
			build(m)
			if o.OnPanel != nil {
				o.OnPanel(panel)
			}
		}, o.placement())
	})
}

const MenuPanelPadding float32 = 5

func MenuPanel(panel ui.Element, o MenuOptions) {
	height := o.MaxHeight
	if height == 0 {
		height = 420
	}
	panel.Style(s.MaxWidth(s.Percent(90)), s.MaxHeight(height), s.Padding(MenuPanelPadding),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(RadiusCard))
	if o.Width > 0 {
		panel.Style(s.Width(o.Width))
	}
	if o.MinWidth > 0 {
		panel.Style(s.MinWidth(o.MinWidth))
	}
	if o.MaxHeightPercent > 0 {
		panel.Style(s.MaxHeight(s.Percent(o.MaxHeightPercent)))
	}
	if o.Label != "" {
		panel.Label(o.Label)
	}
}

func MenuRow(item ui.Element, label string, selected bool) ui.Element {
	fill := s.Transparent
	if selected {
		fill = SelectedFill(ui.Current().Theme().Accent)
	}
	return item.Label(label).Style(s.Width(s.Fill), s.NoShrink(true), s.MinHeight(28), s.MinWidth(0),
		s.Padding(4, 8), s.Gap(GapField), s.Align(s.Center), s.Radius(RadiusSmall), s.Background(fill),
		s.Hover(s.Background(s.Palette.SurfaceHover)), s.Focused(s.Background(s.Palette.SurfaceHover)), colorTransition())
}

type MenuItemOptions struct {
	Selected, Choice, Disabled, Danger bool
	Subtitle, Trailing                 string
	Icon                               *ui.SVG
}

func MenuItem(m *ui.MenuParts, key any, label string, o MenuItemOptions, ink ...s.Color) ui.Element {
	var row ui.Element
	if o.Choice {
		row = m.Item().Role(ui.RoleMenuItemRadio).Checked(o.Selected)
	} else {
		row = m.Item()
	}
	return MenuItemOn(row.Key(key), label, o, ink...)
}

func MenuItemOn(item ui.Element, label string, o MenuItemOptions, ink ...s.Color) ui.Element {
	t := ui.Current().Theme()
	color := t.Text
	if o.Danger {
		color = t.Danger
	}
	if o.Selected {
		color = accentText(t, t.Accent)
	}
	weight := s.Regular
	if o.Selected {
		weight = s.Semibold
	}
	return MenuRow(item, label, o.Selected).Disabled(o.Disabled).Description(joinMenuDescription(o.Subtitle, o.Trailing)).
		Style(s.Cursor(s.CursorPointer), s.TextColor(color)).Children(func() {
		if o.Icon != nil {
			ui.Icon(o.Icon).Style(s.Width(15), s.Height(15), s.NoShrink(true))
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(label).Style(s.FontSize(FontBody), s.FontWeight(weight), s.SingleLine(true)).Unselectable()
			if o.Subtitle != "" {
				ui.Text(o.Subtitle).Style(s.FontSize(FontTiny), s.TextColor(SecondaryInk(ink)), s.SingleLine(true)).Unselectable()
			}
		})
		if o.Trailing != "" {
			ui.Text(o.Trailing).Style(s.FontSize(FontTiny), s.TextColor(SecondaryInk(ink)), s.SingleLine(true)).Unselectable()
		}
	})
}

func joinMenuDescription(subtitle, trailing string) string {
	return strings.Trim(strings.Join([]string{subtitle, trailing}, " "), " ")
}
