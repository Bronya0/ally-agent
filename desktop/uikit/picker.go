package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// PickerPopover presents a bounded picker anchored to an existing input or
// toolbar. The native popover owns dismissal and placement. Only its rows
// scroll, and choosing a row leaves the anchor's editor focus intact.
func PickerPopover(anchor ui.Element, open *ui.Signal[bool], label string, height float32, build func(ui.Element)) {
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		MenuPanel(panel, MenuOptions{MaxHeight: height, MaxHeightPercent: 85, NoScroll: true})
		panel.Label(label).KeepFocus().Style(s.Direction(s.Vertical), s.Padding(0), s.Gap(GapTight),
			s.Height(height), s.MaxWidth(s.Percent(100)), s.Overflow(s.Clip), PopupTransition())
		build(panel)
	}, ui.Placement{Side: ui.SideTop, Align: s.Center, Offset: 6, MatchWidth: true})
}

// PickerHeader supports a short hint or status at the opposite edge and an
// optional action slot. CompactHint uses the same font as the title.
func PickerHeader(title, hint string, compactHint bool, ink s.Color, trailing func()) ui.Element {
	return ui.Row().Style(s.Padding(GapInline, PadCard), s.Gap(GapField), s.Align(s.Center)).Children(func() {
		ui.Text(title).Style(s.FontSize(FontTiny), s.TextColor(ink))
		ui.Spacer()
		if hint != "" {
			if compactHint {
				ui.Text(hint).Style(s.FontSize(FontTiny), s.TextColor(ink))
			} else {
				FieldNote(hint, ink)
			}
		}
		if trailing != nil {
			trailing()
		}
	})
}

// PickerEmpty reserves the same inset for an empty or loading state, which
// remains owned by the host.
func PickerEmpty(body func()) ui.Element {
	return ui.Column().Style(s.Padding(0, 4, 4)).Children(body)
}

// PickerListOptions holds the shared chrome for native, virtualized picker
// lists. Selection and item activation remain with the caller.
type PickerListOptions[T any, K comparable] struct {
	Key, Label            string
	RowHeight, RowPadding float32
	Selected              *ui.Signal[K]
	RowLabel              func(T) string
}

func PickerList[T any, K comparable, V ui.ListValue[T]](items V, key func(T) K, row func(T, ui.ListRow), o PickerListOptions[T, K]) *ui.ListElement[T, K] {
	if o.RowHeight <= 0 {
		o.RowHeight = 26
	}
	if o.RowPadding <= 0 {
		o.RowPadding = 10
	}
	list := ui.List(items, key, row)
	if o.Selected != nil {
		list.Select(o.Selected)
	}
	list.KeepFocus().RowHeight(o.RowHeight).SelectionColor(SelectedFill(s.Palette.Accent)).
		RowStyle(s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(GapField),
			s.Padding(0, o.RowPadding), s.Radius(RadiusSmall), s.Hover(s.Background(s.Palette.SurfaceHover)))).
		Label(o.Label).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	if o.RowLabel != nil {
		list.RowLabel(o.RowLabel)
	}
	list.Key(o.Key)
	return list
}
