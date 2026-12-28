package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TitleBar reserves the native controls' insets and paints the bottom edge
// only under the tab/action area. The leading brand/rail content and native
// tab implementation remain the caller's, including drag/reorder state.
func TitleBar(background, border s.Color, leadingWidth func() float32, build func()) ui.Element {
	bar := ui.Current().TitleBar()
	row := ui.Row().Style(s.NoShrink(true), s.Background(background), s.BorderWidth(0), s.BorderColor(s.Transparent), s.Dynamic(func() s.Attr {
		b := bar.Get()
		return s.Of(s.Height(max(CaptionHeight, b.Height)), s.Padding(0, b.Right, 0, b.Left))
	})).Draw(func(p *ui.Painter, r ui.Rect) {
		tabsStart := bar.Peek().Left + leadingWidth()
		p.Fill(ui.Rect{X: r.X + tabsStart, Y: r.Y + r.H - 1, W: max(float32(0), r.W-tabsStart), H: 1}, border, 0)
	})
	return row.Unselectable().DragWindow().Children(build)
}

// TitleBarLeading is the non-shrinking slot aligned to the adjacent side rail.
func TitleBarLeading(key, label string, width func() float32, inset float32, build func()) ui.Element {
	return ui.Row().Key(key).Label(label).Style(s.Width(width), s.NoShrink(true), s.Height(s.Fill), s.Padding(0, 0, 0, inset), s.Align(s.Center)).Children(build)
}

// CaptionBadge keeps a short version or environment label next to the wordmark.
func CaptionBadge(label string, ink ...s.Color) ui.Element {
	return ui.Text(label).Style(s.MinWidth(0), s.SingleLine(true), s.FontSize(FontCaption), s.FontWeight(500),
		s.TextColor(SecondaryInk(ink)), s.Background(s.Palette.Text.Alpha(0.065)), s.Padding(2, GapInline), s.Radius(RadiusSmall)).TooltipTruncated()
}

// TitleBarTabs reserves an empty draggable region after tabs and their actions.
func TitleBarTabs(build func()) ui.Element {
	return ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.Clip)).Children(func() {
		build()
		ui.Box().DragWindow().Style(s.Grow(1), s.MinWidth(24), s.Height(s.Fill), s.NoShrink(true))
	})
}

const NavModeGap float32 = 2

// NavigationRail keeps side-rail geometry and chrome consistent between
// expanded (split-owned border) and compact (self-owned border) layouts.
func NavigationRail(expanded bool, compactWidth float32, background, border s.Color, build func()) ui.Element {
	rail := ui.Column().Style(s.NoShrink(true), s.Background(background))
	if expanded {
		rail.Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(10, NavInset, GapInline), s.Gap(NavModeGap))
	} else {
		rail.Style(s.Width(compactWidth), s.BorderColor(border), s.Padding(10, 2, GapInline), s.Gap(NavModeGap), s.Align(s.Center), s.BorderWidth(0, 1, 0, 0))
	}
	return rail.Children(build)
}

// NavigationRailModes scrolls compact navigation while preserving the footer.
func NavigationRailModes(key string, build func()) ui.Element {
	return ui.ScrollView().Key(key).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(NavModeGap)).Children(build)
	})
}

// SidebarSectionHeader puts an independent toggle to the left of action
// siblings, so a search/add operation never toggles the section. The caret and
// actions share one hover/focus observer and retain their layout slots.
func SidebarSectionHeader(id, label string, inset float32, caret *ui.SVG, toggle func(), actions func(show func() bool), ink ...s.Color) ui.Element {
	row := ui.Row().Key(id+"-header").Style(s.Width(s.Fill), s.Height(NavRowHeight))
	show := HoverOrFocus(row)
	return row.Children(func() {
		color := SecondaryInk(ink)
		ui.ButtonBase().Key(id+"-toggle").Style(s.Grow(1), s.MinWidth(0), s.Height(ButtonHeightSmall+4), s.Padding(0, inset), s.Gap(6), s.Justify(s.Start), s.Radius(CompactControlRadius), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)), s.Background(s.Transparent)).Label(label).OnClick(toggle).Children(func() {
			ui.Text(label).Style(s.FontSize(FontTiny), s.FontWeight(600), s.TextColor(color), s.SingleLine(true))
			if caret != nil {
				HoverFade(ui.Icon(caret).Style(s.Width(10), s.Height(10), s.NoShrink(true), s.TextColor(color)), func() float32 {
					if show() {
						return 1
					}
					return 0
				})
			}
		})
		if actions != nil {
			actions(show)
		}
	})
}

// NavigationSection fills the remaining navigation space below primary entries.
func NavigationSection(key string, build func()) ui.Element {
	return ui.Column().Key(key).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(24), s.Margin(GapSection, 0, 0), s.Padding(GapField, 0, 0), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(build)
}

// SidebarSectionBody is the flexible body of an expanded side-rail section.
func SidebarSectionBody(build func()) ui.Element {
	return ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(3, 0, 0)).Children(build)
}

// PreviewHeader keeps the title flexible so details and actions stay visible.
func PreviewHeader(title string, height float32, build func()) ui.Element {
	return ui.Row().Style(s.NoShrink(true), s.Height(height), s.Gap(GapField), s.Align(s.Center)).Children(func() {
		ui.Text(title).Style(s.FontSize(FontBody), s.TextColor(s.Palette.Text), s.SingleLine(true), s.MinWidth(0), s.Grow(1))
		if build != nil {
			build()
		}
	})
}

// WindowSurface supplies the full-window background and text selection
// baseline; page routing and native split ownership stay in the caller.
func WindowSurface(build func()) ui.Element {
	return ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background)).Selectable().Children(build)
}

// DocumentTabsBar keeps the document strip's border independent of tab
// selection (a split editor may indicate which document pane has focus).
const DocumentTabsHeight = 36

func DocumentTabsBar(border s.Color, build func()) ui.Element {
	return ui.Row().Style(s.Height(DocumentTabsHeight), s.NoShrink(true), s.Padding(0, PadRow), s.Gap(GapInline), s.Align(s.Center), s.BorderWidth(0, 0, 1, 0), s.BorderColor(border)).Children(build)
}

// ToolPane is an unselectable side pane with independent toolbar/content
// sizing. Its width is assigned by the native split, not the toolbar.
func ToolPane(background s.Color, build func()) ui.Element {
	return ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.NoShrink(true), s.Background(background)).Unselectable().Children(build)
}
