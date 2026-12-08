package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TreeSelection(row ui.Element, selected bool) ui.Element {
	row.Selected(selected)
	if selected {
		row.Style(s.Background(SelectedFill(ui.Current().Theme().Accent)), s.TextColor(s.Palette.Text))
	}
	return row
}

// GitTreeLabel styles a data-driven tree row, leaving navigation, expansion
// and selection to MyGo. Counts retain their width next to long filenames.
func GitTreeLabel(name, status string, added, deleted int, directory bool) {
	ink := s.Palette.Warning
	switch status {
	case "A", "?":
		ink = s.Palette.Success
	case "D":
		ink = s.Palette.Danger
	case "R":
		ink = s.Palette.Accent
	}
	ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(GapInline), s.PaddingStart(2)).Children(func() {
		ui.Text(name).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.TextColor(ink))
		if directory {
			return
		}
		ui.Text(status).Style(s.NoShrink(true), s.TextColor(ink))
		if added > 0 {
			ui.Textf("+%d", added).Style(s.NoShrink(true), s.TextColor(s.Palette.Success))
		}
		if deleted > 0 {
			ui.Textf("−%d", deleted).Style(s.NoShrink(true), s.TextColor(s.Palette.Danger))
		}
	})
}
