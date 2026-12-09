package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// WorkspaceTab keeps the status and close slots the same size in every state.
func WorkspaceTab(label, tip string, active, busy, canClose bool, closeIcon *ui.SVG, activate, close func(), gesture *TabGesture, secondary ...s.Color) ui.Element {
	c := ui.Current()
	hover := ui.NewSignal(false)
	row := ui.ButtonBase().Group().Label(label).Style(s.Height(44), s.NoShrink(true), s.MinWidth(64), s.MaxWidth(220),
		s.Padding(0, GapSection), s.Gap(5), s.Align(s.Center), s.Radius(0), s.Cursor(s.CursorPointer), s.Background(s.Transparent), s.BorderWidth(0)).
		OnClick(func() {
			if gesture == nil || !gesture.Released {
				activate()
			}
		}).OnHover(hover.Set)
	if gesture != nil {
		gesture.Watch(row)
	}
	if active {
		row.Draw(func(p *ui.Painter, r ui.Rect) { paintWorkspaceTab(p, r, s.Palette.Background) })
	} else {
		row.Draw(func(p *ui.Painter, r ui.Rect) {
			p.Fill(ui.Rect{X: r.X + r.W - 1, Y: r.Y + 14, W: 1, H: 16}, s.Palette.Border, 0)
		})
	}
	if tip == "" {
		tip = label
	}
	if busy {
		tip = kitText("运行中\n") + tip
	}
	Tooltip(row, tip)
	row.Children(func() {
		if !active {
			ui.Box().Key("hover").PassThrough(true).Style(s.Position(s.Absolute), s.Left(4), s.Right(4), s.Top(6), s.Bottom(6),
				s.Radius(8), s.Background(s.Transparent), ColorTransition(), s.Dynamic(func() s.Attr {
					t := c.Theme()
					weight := float32(0.28)
					if t.Dark {
						weight = 0.22
					}
					return s.GroupHover(s.Background(t.Surface.Mix(t.Accent, weight)))
				}))
		}
		dot := s.Transparent
		if busy {
			dot = s.Palette.Accent
		}
		ui.Box().Key("status").Style(s.Width(6), s.Height(6), s.NoShrink(true), s.Radius(3), s.Background(dot), ColorTransition())
		ink := SecondaryInk(secondary)
		if active {
			ink = s.Palette.Text
		}
		ui.Text(label).Key("title").Style(s.Grow(1), s.MinWidth(0), s.FontSize(FontSmall), s.FontWeight(500), s.SingleLine(true),
			s.TextColor(ink), s.GroupHover(s.TextColor(s.Palette.Text)), ColorTransition()).Unselectable()
		end := IconButtonSized("close", kitText("关闭标签"), closeIcon, 22, 20*IconGlyphScale, IconQuiet, close, ink).
			Style(s.NoShrink(true)).Disabled(!canClose || busy)
		HoverFade(end, func() float32 {
			if canClose && (active || hover.Get() || row.FocusWithin()) {
				return 1
			}
			return 0
		})
	})
	return row
}

// workspaceTabTop is the title bar gap an active tab leaves above its fill, so
// the label never touches the window's top edge.
const workspaceTabTop float32 = 6

// workspaceTabCorner is the radius an active tab rounds into the title bar.
const workspaceTabCorner float32 = 10

// paintWorkspaceTab fills an active tab: straight sides spanning the whole tab
// and joining the surface below, rounded only at the top corners. The curves
// stay inside the tab's own bounds so neighbouring tabs never paint over them
// or intercept their input.
func paintWorkspaceTab(p *ui.Painter, r ui.Rect, fill s.Color) {
	const k float32 = 0.55228475
	left, right := r.X, r.X+r.W
	top, bottom := r.Y+workspaceTabTop, r.Y+r.H
	corner := min(workspaceTabCorner, r.W/2, bottom-top)
	var path ui.Path
	path.MoveTo(left, bottom).
		LineTo(left, top+corner).
		CubeTo(left, top+corner-k*corner, left+corner-k*corner, top, left+corner, top).
		LineTo(right-corner, top).
		CubeTo(right-corner+k*corner, top, right, top+corner-k*corner, right, top+corner).
		LineTo(right, bottom).
		Close()
	p.FillPath(&path, fill)
}
