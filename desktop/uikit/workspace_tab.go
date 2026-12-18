package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// WorkspaceTabOn styles a MyGo tab; TabsBase owns keyboard navigation and dragging.
func WorkspaceTabOn(row ui.Element, label, tip string, active, busy, canClose func() bool, closeIcon *ui.SVG, close func(), secondary ...s.Color) ui.Element {
	if tip == "" {
		tip = label
	}
	return WorkspaceTabLabelOn(row, label, tip, active, busy, canClose, closeIcon, close, secondary...)
}

// WorkspaceTabLabelOn accepts a reactive label without remounting the tab.
func WorkspaceTabLabelOn[V ui.StringValue](row ui.Element, label V, tip string, active, busy, canClose func() bool, closeIcon *ui.SVG, close func(), secondary ...s.Color) ui.Element {
	return workspaceTabLabelOn(row, label, tip, active, busy, canClose, closeIcon, close, false, secondary...)
}

// FileTabLabelOn uses the workspace tab structure with a stronger selection for documents.
func FileTabLabelOn[V ui.StringValue](row ui.Element, label V, tip string, active func() bool, closeIcon *ui.SVG, close func(), secondary ...s.Color) ui.Element {
	return workspaceTabLabelOn(row, label, tip, active, func() bool { return false }, func() bool { return true }, closeIcon, close, true, secondary...).
		Role(ui.RoleTab).AccessSelected(active)
}

func workspaceTabLabelOn[V ui.StringValue](row ui.Element, label V, tip string, active, busy, canClose func() bool, closeIcon *ui.SVG, close func(), fileTab bool, secondary ...s.Color) ui.Element {
	c := ui.Current()
	hover := ui.NewSignal(false)
	row.Group().Label(label).Style(s.Height(44), s.NoShrink(true), s.MinWidth(64), s.MaxWidth(220),
		s.Padding(0, GapSection), s.Gap(5), s.Align(s.Center), s.Cursor(s.CursorPointer)).OnHover(hover.Set)
	Tooltip(row, func() string {
		if busy() {
			return kitText("运行中\n") + tip
		}
		return tip
	})
	row.Children(func() {
		ui.Show(active, func() {
			fill := ui.Box().PassThrough(true).Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(6), s.Bottom(0),
				s.Radius(10, 10, 0, 0), s.Background(s.Palette.Background))
			if fileTab {
				fill.Style(s.Dynamic(func() s.Attr {
					t := c.Theme()
					weight := float32(0.18)
					if t.Dark {
						weight = 0.32
					}
					return s.Background(t.Background.Mix(t.Accent, weight))
				}))
				// An accent stripe distinguishes selection from hovered inactive tabs.
				ui.Box().PassThrough(true).Style(s.Position(s.Absolute), s.Left(12), s.Right(12), s.Top(6),
					s.Height(2), s.Radius(1), s.Background(s.Palette.Accent))
			}
		})
		ui.Show(func() bool { return !active() }, func() {
			ui.Box().PassThrough(true).Style(s.Position(s.Absolute), s.Right(0), s.Top(14), s.Width(1), s.Height(16), s.Background(s.Palette.Border))
			ui.Box().PassThrough(true).Style(s.Position(s.Absolute), s.Left(4), s.Right(4), s.Top(6), s.Bottom(6),
				s.Radius(8), s.Background(s.Transparent), ColorTransition(), s.Dynamic(func() s.Attr {
					t := c.Theme()
					weight := float32(0.28)
					if t.Dark {
						weight = 0.22
					}
					return s.GroupHover(s.Background(t.Surface.Mix(t.Accent, weight)))
				}))
		})
		ui.Box().Key("status").PassThrough(true).Style(s.Width(6), s.Height(6), s.NoShrink(true), s.Radius(3), ColorTransition(), s.Dynamic(func() s.Attr {
			if busy() {
				return s.Background(s.Palette.Accent)
			}
			return s.Background(s.Transparent)
		}))
		ink := SecondaryInk(secondary)
		ui.Text(label).Key("title").PassThrough(true).Style(s.Grow(1), s.MinWidth(0), s.FontSize(FontSmall), s.FontWeight(500), s.SingleLine(true),
			s.Dynamic(func() s.Attr {
				if active() {
					return s.TextColor(s.Palette.Text)
				}
				return s.TextColor(ink)
			}), s.GroupHover(s.TextColor(s.Palette.Text)), ColorTransition()).Unselectable()
		end := IconButtonSized("close", kitText("关闭标签"), closeIcon, 22, 20*IconGlyphScale, IconQuiet, close, ink).
			Style(s.NoShrink(true)).Disabled(func() bool { return !canClose() || busy() })
		HoverFade(end, func() float32 {
			if canClose() && (active() || hover.Get() || row.FocusWithin()) {
				return 1
			}
			return 0
		})
	})
	return row
}
