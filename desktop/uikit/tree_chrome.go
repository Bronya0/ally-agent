package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// QuietTree preserves MyGo's expansion, selection, virtualization and keyboard
// handling; it changes only the quiet selection tint and row density.
func QuietTree[T any, K comparable, V ui.ListValue[T]](roots V, key func(T) K, children func(T) []T, row func(T, ui.TreeRow), height float32, accent s.Color) *ui.TreeElement[T, K] {
	tree := ui.Tree(roots, key, children, row)
	tree.RowHeight(height).SelectionColor(SelectedFill(accent)).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
	return tree
}

// QuietTreeRow paints hover on the native row only when not selected, keeping
// the selection and hover fill aligned over the whole row.
func QuietTreeRow(item ui.TreeRow) ui.Element {
	return item.Element().Style(s.When(func() bool { return !item.Selected() }, s.Hover(s.Background(s.Palette.SurfaceHover))), ColorTransition())
}

type IndentedTreeRowOptions struct {
	Depth    int
	Icon     *ui.SVG
	Branch   bool
	Expanded func() bool
	Height   float32
	DimLabel bool
	DimRow   func() bool
	Ink      func() s.Color
}

// IndentedTreeRow is the content slot for a QuietTree with a custom prefix.
// The owner controls the native expansion and selection state and decides what
// an activation means; the row only draws and lays out the branch glyph.
func IndentedTreeRow(item ui.TreeRow, label string, o IndentedTreeRowOptions) ui.Element {
	t := ui.Untrack(ui.Current().Theme)
	height := o.Height
	if height <= 0 {
		height = 23
	}
	native := QuietTreeRow(item)
	if o.Branch {
		// The custom prefix replaces MyGo's default arrow, including its
		// accessibility expansion binding. Rebind it on the native row.
		native.Expanded(item.Expanded)
	}
	row := ui.Row().Style(s.Width(s.Fill), s.Height(height), s.Gap(t.Space(0.5)), s.Align(s.Center),
		s.PaddingStart(t.Space(1+4*float32(o.Depth))), s.PaddingEnd(t.Space(2)))
	if o.DimRow != nil {
		row.Style(s.When(o.DimRow, s.Opacity(0.5)))
	}
	return row.Children(func() {
		arrow := func(open bool) func() {
			return func() {
				box := ui.Box().Style(s.Width(t.Space(4)), s.Height(t.Space(4)), s.NoShrink(true))
				box.Draw(func(painter *ui.Painter, r ui.Rect) {
					var chevron ui.Path
					if open {
						chevron.MoveTo(r.X+r.W/4, r.Y+r.H*3/8).LineTo(r.X+r.W/2, r.Y+r.H*5/8).LineTo(r.X+r.W*3/4, r.Y+r.H*3/8)
					} else {
						chevron.MoveTo(r.X+r.W*3/8, r.Y+r.H/4).LineTo(r.X+r.W*5/8, r.Y+r.H/2).LineTo(r.X+r.W*3/8, r.Y+r.H*3/4)
					}
					painter.StrokePath(&chevron, 1.5, s.Palette.TextMuted)
				})
			}
		}
		if o.Branch && o.Expanded != nil {
			ui.Show(o.Expanded, arrow(true), arrow(false))
		} else {
			ui.Box().Style(s.Width(t.Space(4)), s.Height(t.Space(4)), s.NoShrink(true))
		}
		if o.Icon != nil {
			ink := s.Palette.TextMuted
			if o.Branch {
				ink = s.Palette.Accent.Alpha(0.85)
			}
			icon := ui.Icon(o.Icon).Style(s.Width(15), s.Height(15), s.NoShrink(true), s.Margin(0, GapTight, 0, 0), s.TextColor(ink))
			if o.DimLabel {
				icon.Style(s.Opacity(0.7))
			}
		}
		text := CompactTreeLabel(label)
		if o.Ink != nil {
			text.Style(s.TextColor(o.Ink))
		}
		if o.DimLabel {
			text.Style(s.Opacity(0.70))
		}
	})
}

// TreeLabelInk supplies the quiet dark theme treatment with a stronger
// selected label, preserving a readable dim-label ink in either theme.
func TreeLabelInk(dark, dim bool, selected func() bool, muted, text s.Color) func() s.Color {
	return func() s.Color {
		if !dark {
			return s.Palette.Text
		}
		if selected != nil && selected() {
			if dim {
				return s.Palette.Text
			}
			return muted.Mix(text, 0.40)
		}
		if dim {
			return text
		}
		return muted.Mix(text, 0.25)
	}
}

func CompactTreeLabel(label string) ui.Element {
	return ui.Text(label).Style(s.FontSize(FontSmall), s.SingleLine(true), s.Grow(1), s.MinWidth(0)).TooltipTruncated()
}

func TreeMetadata(label string, ink s.Color) ui.Element {
	return ui.Text(label).Style(s.FontSize(FontTiny), s.TextColor(ink))
}
