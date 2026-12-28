package uikit

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TabbedCardOptions describes a disclosure with one shared open state. The
// host owns the available tab identities, selection index and its contents.
type TabbedCardOptions[K comparable] struct {
	Key             any
	Open            *ui.Signal[bool]
	Selected        *ui.Signal[int]
	Tabs            func() []K
	Label           func(K) string
	Header          func(K, func() float32)
	OnSelect        func()
	DisclosureLabel string
	Chevron         *ui.SVG
	Ink             s.Color
}

// TabbedCard mounts only the selected pane while open. Selecting a tab opens
// the card. The rest of the header toggles it.
func TabbedCard[K comparable](o TabbedCardOptions[K], body func(K)) ui.Element {
	hidden := func() bool { return len(o.Tabs()) == 0 }
	card := ui.Column().Key(o.Key).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true),
		ui.Animate(&ui.Transition{Animation: ui.Smooth}), s.Collapse(hidden), s.Overflow(s.ClipY),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(RadiusCard), s.Background(s.Palette.Surface)).AccessHidden(hidden)
	size := card.Size()
	width := func() float32 { return size.Get().Width }
	return card.Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(30), s.NoShrink(true), s.Align(s.Center), s.Padding(0, 4), s.Gap(GapTight)).Children(func() {
			choose := func() {
				o.Open.Set(true)
				if o.OnSelect != nil {
					o.OnSelect()
				}
			}
			tabs := ui.TabsBase(o.Selected)
			tabs.List.Style(s.Gap(GapTight), s.Shrink(1), s.MinWidth(0), s.Overflow(s.ClipX)).OnChange(choose).Children(func() {
				ui.For(o.Tabs, func(tab K) K { return tab }, func(tab K) {
					// TabsBase handles arrow navigation. A click on the already
					// selected tab must open a closed card too.
					tabs.Tab().Label(o.Label(tab)).Style(s.MinWidth(0), s.Height(26), s.Padding(0, 8), s.Gap(GapField),
						s.Align(s.Center), s.Radius(RadiusSmall), s.Cursor(s.CursorPointer), s.TextColor(o.Ink),
						s.Hover(s.TextColor(s.Palette.Text)), s.Checked(s.TextColor(s.Palette.Accent)), ColorTransition()).
						OnClick(func() {
							if i := slices.Index(o.Tabs(), tab); i >= 0 {
								o.Selected.Set(i)
								choose()
							}
						}).Children(func() {
						o.Header(tab, width)
					})
				})
			})
			ui.CollapsibleBase(o.Open).Trigger.Label(o.DisclosureLabel).Style(s.MinWidth(26), s.Grow(1), s.Height(30), s.NoShrink(true),
				s.Align(s.Center), s.Justify(s.End), s.Padding(0, 6.5), s.Radius(RadiusSmall), s.Cursor(s.CursorPointer),
				s.Hover(s.Background(s.Palette.SurfaceHover))).Children(func() {
				if o.Chevron != nil {
					turn := ui.AnimateTo(func() float32 {
						if o.Open.Get() {
							return 0
						}
						return -90
					}, ui.Animation{Duration: DisclosureDuration, Ease: ui.EaseOut})
					ui.Icon(o.Chevron).Style(s.Width(13), s.Height(13), s.NoShrink(true), s.Rotate(turn.Get), s.TextColor(o.Ink))
				}
			})
		})
		ui.Show(func() bool { return o.Open.Get() && !hidden() }, func() {
			ui.Column().Role(ui.RoleTabPanel).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Enter(s.Collapse(true)), s.Exit(s.Collapse(true)), ui.Animate(&ui.Transition{Animation: ui.Smooth})).Children(func() {
				type choice struct {
					tab K
					ok  bool
				}
				ui.DynamicOn(func() choice {
					tabs, i := o.Tabs(), o.Selected.Get()
					if i >= 0 && i < len(tabs) {
						return choice{tabs[i], true}
					}
					return choice{}
				}, func(c choice) {
					if c.ok {
						body(c.tab)
					}
				})
			})
		})
	})
}
