// SPDX-License-Identifier: GPL-3.0-only
package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	sectionStep      = 14
	sectionWidth     = 36
	sectionRight     = 8
	SectionRailInset = sectionRight + sectionWidth + 8
)

type SectionRailOptions[T comparable] struct {
	Key, Label     string
	Items          func() []T
	Height, Center func() float32
	MaxHeight      func() float32 // Optional clearance for other controls in the gutter.
	Current        func() int
	Text           func(T) string
	Jump           func(T)
}

// SectionRail lives in the gutter, outside the document's scrolling content.
// Only the visible marks and one plain-text preview are mounted.
func SectionRail[T comparable](o SectionRailOptions[T]) {
	height := ui.NewMemo(func() float32 {
		limit := o.Height() * 0.6
		if o.MaxHeight != nil {
			limit = min(limit, max(0, o.MaxHeight()))
		}
		count := min(len(o.Items()), 28, int(limit/sectionStep))
		return float32(count * sectionStep)
	})
	top := func() float32 { return o.Center() - height.Get()/2 }
	current := ui.NewMemo(o.Current)
	active := ui.NewSelector(current)
	hover := ui.NewSignal(-1)
	hot := ui.NewSelector(hover)
	scroll := ui.NewScrollState()
	glide := ShortGlide()
	markers := ui.List(o.Items, func(item T) T { return item }, func(item T, row ui.ListRow) {
		button := ui.ButtonBase().Label(o.Text(item)).KeepFocus().OnClick(func() { o.Jump(item) }).Style(
			s.Width(sectionWidth), s.Height(sectionStep), s.Justify(s.Center), s.Align(s.Start), s.Cursor(s.CursorPointer))
		button.OnHover(func(in bool) {
			if in {
				hover.Set(row.Index())
			} else if hover.Peek() == row.Index() {
				hover.Set(-1)
			}
		})
		button.Children(func() {
			brightness := func() float32 {
				switch {
				case hot.Is(row.Index()):
					return 1
				case active.Is(row.Index()):
					return 0.8
				default:
					return 0.3
				}
			}
			ui.Box().PassThrough(true).Style(s.Width(8), s.Height(2), s.Opacity(brightness)).Draw(func(p *ui.Painter, r ui.Rect) {
				h := StrokeSize(p, r.H)
				r.Y += (r.H - h) / 2
				r.W, r.H = StrokeSize(p, r.W), h
				p.Fill(r, s.Palette.Text, h/2)
			})
		})
	}).Label(o.Label).RowHeight(sectionStep).RowStyle(s.Of(s.Padding(0), s.Background(s.Transparent))).Style(
		s.Position(s.Absolute), s.Right(sectionRight), s.Top(top), s.Width(sectionWidth), s.Height(height.Get),
		ui.Animate(&ui.Transition{Animation: glide, Position: true}))
	markers.Key(o.Key).Scrollbars(false).TrackScroll(scroll).KeepFocus()
	// Follow only document changes, not the user's independent rail scrolling.
	type target struct {
		index  int
		height float32
	}
	ui.Watch(func() target { return target{current.Get(), height.Get()} }, func(to, prev target) {
		at, y := float32(to.index*sectionStep), scroll.Y()
		if to.index < 0 || (at >= y && at+sectionStep <= y+to.height) {
			return
		}
		// Open history at its current section. Once mounted, move only
		// enough to reveal the new mark instead of jumping half a page.
		if prev.height == 0 || at < y-to.height || at+sectionStep > y+2*to.height {
			markers.ScrollTo(to.index, s.Center)
		} else {
			markers.ScrollTo(to.index, 0, glide)
		}
	})
	// Highlight immediately, but only preview a mark the pointer rests on.
	preview := ui.NewSignal(-1)
	ui.Watch(hover.Get, func(index, _ int) {
		preview.Set(-1)
		if index >= 0 {
			ui.OnCleanup(ui.Current().After(railPreviewDelay, func() { preview.Set(index) }))
		}
	})
	ui.Show(func() bool { return preview.Get() >= 0 && preview.Get() < len(o.Items()) }, func() {
		panel := ui.Column().Role(ui.RoleTooltip).IgnoreInput(true)
		size := panel.Size()
		panel.Style(s.Position(s.Absolute), s.Right(sectionRight+sectionWidth+4), s.Top(func() float32 {
			y := top() + float32(preview.Get()*sectionStep) + sectionStep/2 - scroll.Y()
			return y - size.Get().Height/2
		}), s.MaxWidth(320), s.Padding(GapField, PadCard), s.Radius(RadiusCard), s.Background(s.Palette.Surface),
			s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Shadow(s.BoxShadow{Y: 3, Blur: 12, Color: s.RGBA(0, 0, 0, 0.15)}))
		panel.Children(func() {
			ui.Text(func() string {
				i, items := preview.Get(), o.Items()
				if i < 0 || i >= len(items) {
					return ""
				}
				return o.Text(items[i])
			}).Style(s.FontSize(FontSmall), s.TextColor(s.Palette.Text), s.MaxLines(4)).Unselectable()
		})
	})
}
