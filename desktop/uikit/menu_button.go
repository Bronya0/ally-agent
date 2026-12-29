package uikit

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// ContextMenu uses MyGo's measured, themed menu layout for application menus.
// Keep native keyboard navigation and dismissal without Windows owner-draw
// menu metrics, which can leave too little room for the last label glyph.
func ContextMenu(anchor ui.Element, build func(*ui.Menu)) ui.Element {
	return anchor.PopoverMenu(build)
}

// MenuOptions controls the surface without replacing menu input handling.
type MenuOptions struct {
	Width, MinWidth, MaxHeight, MaxHeightPercent float32
	Placement                                    ui.Placement
	Label                                        string
	Instant                                      bool // show an opaque surface without a fade
	// NoScroll keeps the panel still and lets a menu place its own scrolling
	// list, so the scrollbar belongs to the rows rather than the whole surface.
	NoScroll bool
	OnPanel  func(ui.Element)
}

func (o MenuOptions) placement() ui.Placement {
	p := o.Placement
	if p.Offset == 0 {
		p.Offset = 4
	}
	return p
}

// MenuButton mirrors native menu changes into a legacy form field. Use
// MenuButtonSignal when the host can also change the open state.
func MenuButton(open *bool, o MenuOptions, trigger func(ui.Element), build func(*ui.MenuParts)) ui.Element {
	return MenuButtonSignal(bindOpen(open), o, trigger, build)
}

// MenuButtonSignal leaves keyboard, pointer, dismissal and focus with MyGo.
func MenuButtonSignal(open *ui.Signal[bool], o MenuOptions, trigger func(ui.Element), build func(*ui.MenuParts)) ui.Element {
	if open == nil {
		open = ui.NewSignal(false)
	}
	return ui.Row().Style(s.MinWidth(0), s.NoShrink(true)).Children(func() {
		m := ui.MenuBase(open)
		trigger(m.Trigger.Key("trigger"))
		m.Popup(func(panel ui.Element) {
			MenuPanel(panel, o)
			if !o.Instant {
				panel.Style(PopupTransition())
			}
			build(m)
			if o.OnPanel != nil {
				o.OnPanel(panel)
			}
		}, o.placement())
	})
}

// MenuSearch keeps typed text out of the menu's letter-key navigation.
// Keep it outside dynamic rows so filtering preserves focus and composition.
func MenuSearch(key, prompt string, query *ui.Signal[string]) {
	slot := ui.Box().Style(s.Width(s.Fill), s.Height(ControlHeight), s.NoShrink(true))
	ui.AttachTo(slot, ui.Placement{Side: ui.SideBottom, Offset: -ControlHeight, MatchWidth: true}, func(panel ui.Element) {
		field := ui.TextInput(query).Placeholder(prompt)
		InputChrome(field.Element).Key(key).Label(prompt).Style(s.Height(ControlHeight), s.Width(s.Fill))
	})
}

const MenuPanelPadding float32 = 5

func MenuPanel(panel ui.Element, o MenuOptions) {
	height := o.MaxHeight
	if height == 0 {
		height = 420
	}
	overflow := s.Scroll
	if o.NoScroll {
		overflow = s.ClipY
	}
	panel.Style(s.MaxWidth(s.Percent(90)), s.MaxHeight(height), s.Padding(MenuPanelPadding), s.Overflow(overflow),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(RadiusCard),
		s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Color: s.RGBA(0, 0, 0, 0.22)}))
	if o.Width > 0 {
		panel.Style(s.Width(o.Width))
	}
	if o.MinWidth > 0 {
		panel.Style(s.MinWidth(o.MinWidth))
	}
	if o.MaxHeightPercent > 0 {
		// Overlays are measured with no finite parent height. Cap them in
		// window DIPs, without overriding the menu's own height limit.
		size := ui.Current().Size()
		panel.Style(s.MaxHeight(func() float32 { return min(height, size.Get().Height*o.MaxHeightPercent/100) }))
	}
	if o.Label != "" {
		panel.Label(o.Label)
	}
}

func menuHighlight() s.Attr {
	return s.Of(s.Background(s.Palette.MenuHighlight), s.TextColor(s.Palette.MenuHighlightText))
}

func MenuRow(item ui.Element, label string, selected bool) ui.Element {
	return menuRow(item, label, selected, false)
}

func menuRow(item ui.Element, label string, selected, danger bool) ui.Element {
	fill, hover := s.Transparent, menuHighlight()
	if selected {
		fill = SelectedFill(s.Palette.Accent)
		hover = s.Background(fill)
	} else if danger {
		hover = s.Background(s.Palette.MenuHighlight)
	}
	return item.Label(label).Style(s.Width(s.Fill), s.NoShrink(true), s.MinHeight(31), s.MinWidth(0),
		s.Padding(5, 9), s.Gap(GapField), s.Align(s.Center), s.Radius(RadiusSmall), s.Background(fill),
		s.Hover(hover), s.Focused(hover))
}

type MenuItemOptions struct {
	Selected, Choice, Disabled, Danger bool
	Subtitle, Trailing                 string
	Icon                               *ui.SVG
}

func MenuItem(m *ui.MenuParts, key any, label string, o MenuItemOptions, ink ...s.Color) ui.Element {
	return MenuItemOn(m.Item().Key(key), label, o, ink...)
}

func MenuItemOn(item ui.Element, label string, o MenuItemOptions, ink ...s.Color) ui.Element {
	if o.Choice {
		item.Role(ui.RoleMenuItemRadio).Checked(o.Selected)
	}
	c := ui.Current()
	color := s.Palette.Text
	if o.Danger {
		color = s.Palette.Danger
	}
	inkAttr := s.TextColor(color)
	if o.Selected {
		inkAttr = s.TextColor(func() s.Color { t := c.Theme(); return accentText(t, t.Accent) })
	}
	weight := s.Regular
	if o.Selected {
		weight = s.Semibold
	}
	return menuRow(item, label, o.Selected, o.Danger).Disabled(o.Disabled).Description(joinMenuDescription(o.Subtitle, o.Trailing)).
		Style(s.Cursor(s.CursorPointer), inkAttr).Children(func() {
		if o.Icon != nil {
			ui.Icon(o.Icon).Style(s.Width(15), s.Height(15), s.NoShrink(true))
		}
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(label).Style(s.FontSize(FontSmall), s.FontWeight(weight), s.SingleLine(true), s.MinWidth(0)).Unselectable().TooltipTruncated()
			if o.Subtitle != "" {
				ui.Text(o.Subtitle).Style(s.FontSize(FontTiny), s.TextColor(SecondaryInk(ink)), s.SingleLine(true), s.MinWidth(0)).Unselectable().TooltipTruncated()
			}
		})
		if o.Trailing != "" {
			ui.Text(o.Trailing).Style(s.FontSize(FontTiny), s.TextColor(SecondaryInk(ink)), s.SingleLine(true), s.MinWidth(0)).Unselectable().TooltipTruncated()
		}
	})
}

func joinMenuDescription(subtitle, trailing string) string {
	return strings.Trim(strings.Join([]string{subtitle, trailing}, " "), " ")
}
