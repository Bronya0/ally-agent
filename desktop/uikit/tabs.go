package uikit

import (
	"math"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TabStyle selects a navigation treatment.
type TabStyle uint8

const (
	TabLine      TabStyle = iota // A: straight underline; secondary level is text only.
	TabSegmented                 // C: compact track; secondary level uses soft independent fills.
	TabNative                    // MyGo's theme-driven native tabs.
)
const DefaultTabStyle = TabSegmented

type TabOptions struct {
	Style TabStyle
	// Secondary affects the kit-drawn styles; TabNative uses the native appearance.
	Secondary bool
	// Gesture, if set, collects the press on a tab, so the strip around the
	// tabs can pan with it: MyGo's wheel and press only know the axes an
	// element scrolls, and a strip overflowing sideways has to be dragged
	// by its owner. TabNative does not expose individual tabs and does not
	// support this gesture; use a kit-drawn style for drag-to-pan strips.
	Gesture *TabGesture
}

// tabPanSlop is how far a press moves before it pans the strip instead of
// choosing a tab, as MyGo's dragStart: a click that shakes still clicks.
const tabPanSlop = 10

// TabGesture is the press on a tab strip: how far it moved since the last
// frame, and whether it moved far enough to pan the strip rather than
// choose the tab it pressed. Its owner keeps one per strip, so a press
// reads across the frames it lasts.
type TabGesture struct {
	// DX and DY are how far the pointer moved, in DIPs, since the last
	// frame while a tab is pressed.
	DX, DY float32
	OnMove func()
	// Panning reports a press that moved far enough to pan the strip: the
	// tab it ends on is not chosen.
	Panning bool
	// Released reports, in the frame the panning press lets go, that the
	// tab under it reports a click the strip drops.
	Released bool
	moved    float32
	pressed  bool
}

// Watch takes a tab's press, if it has one, and keeps the gesture. A strip
// whose tabs are not uikit's own calls it for each.
func (g *TabGesture) Watch(tab ui.Element) {
	var last ui.Point
	tab.OnPointer(func(ev ui.PointerEvent) {
		if ev.Button != 0 {
			return
		}
		switch ev.Kind {
		case ui.PointerPress:
			*g = TabGesture{pressed: true, OnMove: g.OnMove}
			last = ev.Window
		case ui.PointerMove:
			if !g.pressed {
				return
			}
			g.DX, g.DY = ev.Window.X-last.X, ev.Window.Y-last.Y
			last = ev.Window
			g.moved += float32(math.Hypot(float64(g.DX), float64(g.DY)))
			g.Panning = g.moved >= tabPanSlop
			if g.OnMove != nil && g.Panning {
				g.OnMove()
			}
		case ui.PointerRelease, ui.PointerCancel:
			g.pressed, g.Released = false, g.Panning
			g.DX, g.DY = 0, 0
		}
	})
}

func Tabs(selected *int, labels ...string) ui.Element {
	return TabsWithOptions(selected, TabOptions{Style: DefaultTabStyle}, labels...)
}

func TabsSecondary(secondary s.Color, selected *int, o TabOptions, labels ...string) ui.Element {
	return tabsWithInk(selected, o, secondary, labels...)
}

func TabsWithOptions(selected *int, o TabOptions, labels ...string) ui.Element {
	return tabsWithInk(selected, o, SecondaryInk(nil), labels...)
}

func tabsWithInk(selected *int, o TabOptions, secondary s.Color, labels ...string) ui.Element {
	v, commit := Bind(selected)
	if o.Style == TabNative {
		return ui.Tabs(v, labels...).Element.OnChange(commit)
	}
	parts := ui.TabsBase(v)
	t := ui.Current().Theme()
	track := parts.List.OnChange(commit).Style(s.AlignSelf(s.Start), s.NoShrink(true))
	if o.Style == TabSegmented && !o.Secondary {
		track.Style(s.Padding(3), s.Gap(2), s.Radius(7), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(s.Palette.SurfaceHover))
	} else if o.Style == TabLine && !o.Secondary {
		track.Style(s.Gap(14), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border))
	} else {
		track.Style(s.Gap(GapTight))
	}
	return track.Children(func() {
		for i, label := range labels {
			tab := parts.Tab().Label(label).Style(s.NoShrink(true), s.Height(28), s.Padding(0, GapSection), s.Cursor(s.CursorPointer),
				s.TextColor(secondary), s.Hover(s.TextColor(s.Palette.Text)), colorTransition(),
				s.When(func() bool { return v.Get() == i }, s.TextColor(accentText(t, t.Accent))))
			if o.Gesture != nil {
				o.Gesture.Watch(tab)
			}
			if o.Style == TabSegmented {
				tab.Style(s.Radius(4), s.Hover(s.Background(s.Palette.SurfaceHover)), s.When(func() bool { return v.Get() == i }, s.Background(SelectedFill(t.Accent))))
			} else if o.Secondary {
				tab.Style(s.Radius(0), s.Padding(0, 3))
			} else {
				tab.Style(s.Radius(0), s.Height(36), s.Padding(0, 4), s.BorderWidth(0, 0, 2, 0), s.BorderColor(s.Transparent),
					s.When(func() bool { return v.Get() == i }, s.BorderColor(s.Palette.Accent)))
			}
			tab.Children(func() {
				ui.Text(label).Style(s.FontSize(FontSmall), s.FontWeight(500), s.SingleLine(true)).Unselectable()
			})
		}
	})
}
