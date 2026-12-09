package uikit

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	trayMenuMinWidth   float32 = 140
	trayMenuChildWidth float32 = 160
	trayMenuMaxWidth   float32 = 480
	trayMenuRowHeight  float32 = 28
	// TrayMenuShadowInset is the transparent margin around the panel, in DIPs.
	TrayMenuShadowInset float32 = 8
	trayMenuPadY        float32 = 3
	trayMenuRowInset    float32 = 4
	trayMenuRowPad      float32 = 8
	trayMenuTextPadY    float32 = 4
	trayMenuIconSize    float32 = 16
	trayMenuIconGap     float32 = 6
	trayMenuBorder      float32 = 1
	trayMenuRadius      float32 = 7
)

// TrayMenuEntry contains presentation data only. Key must be stable and unique
// among entries. The host dispatches the selected action after the window build.
type TrayMenuEntry struct {
	Key, Label         string
	AccessibilityLabel string
	Icon               *ui.SVG
	StatusColor        s.Color
	Checkable, Checked bool
	SeparatorBefore    bool
	Disabled           bool
	Children           []TrayMenuEntry
}

// TrayMenuOptions configures the menu surface. MaxWidth is in DIPs and excludes
// the shadow. Zero or a non-finite value uses the default; positive values below
// 140 are raised to the minimum width.
type TrayMenuOptions struct {
	MaxWidth float32
}

// TrayMenuTheme returns the compact neutral light palette. Apply the host's
// accessibility preferences with WithPreferences before setting the theme.
func TrayMenuTheme(font string) *ui.Theme {
	t := ui.LightTheme()
	t.Background = s.Transparent
	t.Surface = s.Hex("#fafafa")
	t.SurfaceHover = s.Hex("#ededed")
	t.SurfacePressed = s.Hex("#e4e4e4")
	t.Border = s.Hex("#e6e6e6")
	t.Text = s.Hex("#181d27")
	t.Font = font
	t.FontSize = FontTiny
	return t
}

// TrayMenuInitialSize includes space for the self-drawn shadow. FitContent
// later grows this footprint if translated labels or larger text need it.
func TrayMenuInitialSize(actions, separators int) (int, int) {
	return int(trayMenuMinWidth + 2*TrayMenuShadowInset),
		int(float32(actions)*trayMenuRowHeight + float32(separators) + 2*(trayMenuPadY+trayMenuBorder+TrayMenuShadowInset))
}

func trayMenuSubmenuWidth(entries []TrayMenuEntry) float32 {
	for _, entry := range entries {
		if len(entry.Children) > 0 {
			return trayMenuChildWidth
		}
	}
	return 0
}

type trayMenuMeasure struct {
	font, locale string
	fontSize     float32
	labels       []string
	width, row   float32
}

// TrayMenu measures one ordinary root for Flyout's FitContent and uses
// native menus for activation, submenus, focus, keyboard and dismissal.
func TrayMenu(open *ui.Signal[bool], label string, entries []TrayMenuEntry, onChoose func(int), options ...TrayMenuOptions) {
	maxWidth := trayMenuMaxWidth
	if len(options) > 0 {
		v := options[0].MaxWidth
		if v > 0 && !math.IsInf(float64(v), 0) && !math.IsNaN(float64(v)) {
			maxWidth = max(trayMenuMinWidth, v)
		}
	}
	var memo trayMenuMeasure
	memo.measure(entries)
	width := min(memo.width, maxWidth)
	height := 2 * (trayMenuPadY + trayMenuBorder)
	childHeight := float32(0)
	for i, e := range entries {
		height += memo.row
		if i > 0 && e.SeparatorBefore {
			height++
		}
		if len(e.Children) > 0 {
			childHeight = max(childHeight, 2*(trayMenuPadY+trayMenuBorder)+float32(min(len(e.Children), 8))*memo.row)
		}
	}
	childWidth := trayMenuSubmenuWidth(entries)
	size := ui.Current().Size()
	panelStyle := func(panel ui.Element, w float32) {
		panel.Style(s.Width(w), s.MaxHeight(func() float32 { return max(1, size.Get().Height-2*TrayMenuShadowInset) }),
			s.MaxWidth(func() float32 { return max(1, size.Get().Width-2*TrayMenuShadowInset) }), s.Padding(trayMenuPadY, trayMenuRowInset), s.Overflow(s.Scroll),
			s.Background(s.Palette.Surface), s.BorderWidth(trayMenuBorder), s.BorderColor(s.Palette.Border), s.Radius(trayMenuRadius),
			s.Shadow(s.BoxShadow{Y: 2, Blur: 6, Color: s.RGBA(0, 0, 0, 0.10)}))
	}
	ui.Box().Style(s.Background(s.Transparent), s.Width(width+childWidth+2*TrayMenuShadowInset),
		s.Height(max(height, childHeight)+2*TrayMenuShadowInset), s.NoShrink(true)).Children(func() {
		// A pre-opened context menu has no pointer event to set its origin.
		// Use a real anchor in the measured flyout so the reserved space is
		// left of the visible panel, matching the native click placement.
		m := ui.MenuBase(open)
		m.Trigger.Key("tray-menu-anchor").PassThrough(true).AccessHidden(true).
			Style(s.Position(s.Absolute), s.Left(TrayMenuShadowInset+childWidth),
				s.Top(TrayMenuShadowInset+max(0, childHeight-height)), s.Width(0), s.Height(0))
		m.Popup(func(panel ui.Element) {
			panelStyle(panel, width)
			panel.Label(label)
			childOffset := len(entries)
			for i, e := range entries {
				start := childOffset
				childOffset += len(e.Children)
				if i > 0 && e.SeparatorBefore {
					m.Separator().Style(s.Height(1), s.NoShrink(true))
				}
				if len(e.Children) == 0 {
					trayMenuRow(m.Item(), e, memo.row).OnClick(func() {
						if onChoose != nil {
							onChoose(i)
						}
					})
					continue
				}
				sub := m.Submenu()
				trayMenuRow(sub.Trigger, e, memo.row)
				sub.Popup(func(panel ui.Element) {
					panelStyle(panel, childWidth)
					for j, child := range e.Children {
						trayMenuRow(sub.Item(), child, memo.row).OnClick(func() {
							if onChoose != nil {
								onChoose(start + j)
							}
						})
					}
				})
			}
		}, ui.Placement{Side: ui.SideBottom, Align: s.Start, EdgeMargin: TrayMenuShadowInset})
	})
}

func trayMenuRow(row ui.Element, entry TrayMenuEntry, height float32) ui.Element {
	c := ui.Current()
	hasChildren := len(entry.Children) > 0
	row.Key(entry.Key)
	if entry.Checkable {
		row.Role(ui.RoleMenuItemRadio).Checked(entry.Checked)
	}

	label := entry.AccessibilityLabel
	if label == "" {
		label = entry.Label
	}

	row.Style(s.Width(s.Fill)).Style(s.Height(height)).Style(s.NoShrink(true)).Style(s.Padding(0, trayMenuRowPad)).
		Style(s.Gap(trayMenuIconGap)).Style(s.Radius(RadiusSmall)).Label(label).Disabled(entry.Disabled)
	row.Style(s.TextColor(s.Palette.Text), s.Background(s.Transparent), s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Focused(s.Background(s.Palette.SurfaceHover)), s.Pressed(s.Background(s.Palette.SurfacePressed)), ColorTransition()).Children(func() {
		switch {
		case entry.StatusColor.A > 0:
			ui.Box().Style(s.Width(trayMenuIconSize), s.Height(trayMenuIconSize), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {

				ui.Box().Style(s.Width(10), s.Height(10), s.NoShrink(true), s.Radius(5), s.Background(entry.StatusColor))
			})
		case entry.Checkable && !entry.Checked:
			ui.Box().Style(s.Width(trayMenuIconSize), s.Height(trayMenuIconSize), s.NoShrink(true))
		case entry.Icon != nil:
			ui.Icon(entry.Icon).Style(s.Width(trayMenuIconSize), s.Height(trayMenuIconSize), s.NoShrink(true))
		}
		text := ui.Text(entry.Label).Style(s.SingleLine(true), s.MinWidth(0))
		if hasChildren {

			text.Style(s.Grow(1))
			ui.Text("›").Style(s.FontSize(func() float32 { return c.Theme().FontSize + 3 }), s.NoShrink(true))
		}
	})
	return row
}

// Cache actual text measurements by the labels and font, not rune counts. This
// keeps English/CJK labels intact without shaping text again on every hover.
func (m *trayMenuMeasure) measure(entries []TrayMenuEntry) {
	c := ui.Current()
	// The flyout measures each menu when it opens, against that session’s font.
	t := ui.Untrack(c.Theme)
	changed := m.font != t.Font || m.fontSize != t.FontSize || m.locale != c.Locale() || len(m.labels) != len(entries)
	if !changed {
		for i, entry := range entries {
			if m.labels[i] != entry.Label {
				changed = true
				break
			}
		}
	}
	if !changed {
		return
	}
	m.font, m.fontSize, m.locale = t.Font, t.FontSize, c.Locale()
	m.labels = m.labels[:0]
	m.width, m.row = trayMenuMinWidth, trayMenuRowHeight
	for _, entry := range entries {

		layout := ui.ShapeText(entry.Label, s.Of(s.Font(t.Font), s.FontSize(t.FontSize)), 0)
		w, h := layout.Width, layout.Height
		width := float32(math.Ceil(float64(w))) + 2*(trayMenuBorder+trayMenuRowInset+trayMenuRowPad) + trayMenuIconSize + trayMenuIconGap
		if len(entry.Children) > 0 {
			width += trayMenuIconGap + t.FontSize
		}
		m.width = max(m.width, width)
		m.row = max(m.row, float32(math.Ceil(float64(h)))+2*trayMenuTextPadY)
		m.labels = append(m.labels, entry.Label)
	}
}
