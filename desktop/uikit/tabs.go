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
	// by its owner. TabNative leaves the stock interaction unchanged; use a
	// kit-drawn style for drag-to-pan strips.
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
	// Released reports that the last press ended in a pan; it resets on
	// the next press. Panning itself is true only during an active press.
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
			g.Panning = false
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
	return tabsSignal(v, o, secondary, labels...).OnChange(commit)
}

// TabsSignal binds an existing selection directly; it also follows changes
// from outside the tab bar without replacing the focused tab.
func TabsSignal(selected *ui.Signal[int], o TabOptions, labels ...string) ui.Element {
	return tabsSignal(selected, o, SecondaryInk(nil), labels...)
}

// ScrollTabs keeps tab visuals and horizontal strip behavior in UIKit. The
// host owns the stable ScrollState and TabGesture used by this strip.
func ScrollTabs(key any, st *ui.ScrollState, gesture *TabGesture, selected *int, o TabOptions, changed func(), labels ...string) ui.Element {
	value, commit := Bind(selected)
	return ScrollTabsSignal(key, st, gesture, value, o, func() {
		commit()
		if changed != nil {
			changed()
		}
	}, labels...)
}

// ScrollTabsSignal is the signal-bound counterpart for selections that stay
// mounted while their surrounding data changes.
func ScrollTabsSignal(key any, st *ui.ScrollState, gesture *TabGesture, selected *ui.Signal[int], o TabOptions, changed func(), labels ...string) ui.Element {
	o.Gesture = gesture
	return ScrollableTabStrip(key, st, gesture, func(*TabGesture) {
		tabs := TabsSignal(selected, o, labels...)
		if changed != nil {
			tabs.OnChange(changed)
		}
		tabs.Key("tabs")
	})
}

func tabsSignal(v *ui.Signal[int], o TabOptions, secondary s.Color, labels ...string) ui.Element {
	if o.Style == TabNative {
		return ui.Tabs(v, labels...).Element
	}
	parts := ui.TabsBase(v)
	track := parts.List.Style(s.AlignSelf(s.Start), s.NoShrink(true))
	if o.Style == TabSegmented && !o.Secondary {
		track.Style(s.Padding(3), s.Gap(2), s.Radius(Radius), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(s.Palette.Surface))
	} else if o.Style == TabLine && !o.Secondary {
		track.Style(s.Gap(14), s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border))
	} else {
		track.Style(s.Gap(GapTight))
	}
	var chrome s.Attr
	switch {
	case o.Style == TabSegmented:
		chrome = s.Of(s.Radius(RadiusSmall), ChoiceColors(s.Palette.Accent, secondary))
	case o.Secondary:
		chrome = s.Of(s.Radius(0), s.Padding(0, 3), s.TextColor(secondary), s.Hover(s.TextColor(s.Palette.Text)),
			s.Checked(s.TextColor(s.Palette.Accent)), ColorTransition())
	default:
		chrome = s.Of(s.Radius(0), s.Height(36), s.Padding(0, 4), s.TextColor(secondary), s.Hover(s.TextColor(s.Palette.Text)),
			s.BorderWidth(0, 0, 2, 0), s.BorderColor(s.Transparent),
			s.Checked(s.BorderColor(s.Palette.Accent), s.TextColor(s.Palette.Accent)), ColorTransition())
	}
	return track.Children(func() {
		for _, label := range labels {
			tab := parts.Tab().Label(label).Style(s.NoShrink(true), s.Height(28), s.Padding(0, GapSection), s.Cursor(s.CursorPointer), chrome)
			if o.Gesture != nil {
				o.Gesture.Watch(tab)
			}
			tab.Children(func() {
				ui.Text(label).Style(s.FontSize(FontSmall), s.FontWeight(500), s.SingleLine(true)).Unselectable()
			})
		}
	})
}
