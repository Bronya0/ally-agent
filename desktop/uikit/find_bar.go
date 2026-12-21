package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// FindFlag is an optional native toggle in a find bar. The caller owns the
// signal and handles changes to the search.
type FindFlag struct {
	Label, Hint string
	Value       *ui.Signal[bool]
	OnChange    func()
}

// FindBarOptions configures search chrome without depending on any search
// engine. Compact uses a small inline layout; the normal layout wraps in a
// framed surface. Callers may associate the mounted input with their focus
// model and populate the optional suffix slot.
type FindBarOptions struct {
	Key, QueryKey, PrevKey, NextKey, CloseKey            string
	Label, Placeholder, PrevLabel, NextLabel, CloseLabel string
	Query                                                *ui.Signal[string]
	Status                                               func() string
	Flags                                                []FindFlag
	PrevIcon, NextIcon, CloseIcon                        *ui.SVG
	Compact                                              bool
	Ink                                                  s.Color
	ConfigureInput                                       func(*ui.TextInputElement)
	OnChange                                             func()
	OnStep                                               func(int)
	OnClose                                              func()
	Suffix                                               func()
}

func FindBar(o FindBarOptions) ui.Element {
	if o.QueryKey == "" {
		o.QueryKey = "query"
	}
	if o.PrevKey == "" {
		o.PrevKey = "prev"
	}
	if o.NextKey == "" {
		o.NextKey = "next"
	}
	if o.CloseKey == "" {
		o.CloseKey = "close"
	}
	th := ui.Untrack(ui.Current().Theme)
	bar := ui.Row().Key(o.Key).Style(s.Align(s.Center), s.NoShrink(true))
	if o.Label != "" {
		bar.Label(o.Label)
	}
	if o.Compact {
		bar.Style(s.Gap(4), s.Padding(3, 8), s.Width(s.Fill))
	} else {
		bar.Style(s.Gap(th.Space(1)), s.Wrap(true), s.Padding(th.Space(1.5)),
			s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(th.Radius),
			s.Shadow(s.BoxShadow{Y: 2, Blur: 8, Color: s.RGBA(0, 0, 0, 0.18)}))
	}
	return bar.Children(func() {
		var input *ui.TextInputElement
		if o.Compact {
			input = InputSignal(o.Query).Placeholder(o.Placeholder)
			input.Style(s.MinWidth(0), s.Grow(1), s.Height(26))
		} else {
			input = ui.TextInputBase(o.Query).Placeholder(o.Placeholder)
			input.Style(s.Width(th.Space(50)), s.MaxWidth(s.Percent(100)), s.MinWidth(80), s.Padding(th.Space(1), th.Space(2)),
				s.Background(s.Palette.Background), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(th.Radius-2), s.FontSize(th.FontSize-1))
		}
		input.Key(o.QueryKey).Label(o.Placeholder)
		if o.ConfigureInput != nil {
			o.ConfigureInput(input)
		}
		if o.OnChange != nil {
			input.OnChange(o.OnChange)
		}
		input.OnTextKey(func(k ui.TextKey) bool {
			switch k.Key {
			case ui.KeyEscape:
				if o.OnClose != nil {
					o.OnClose()
					return true
				}
			case ui.KeyEnter:
				if o.OnStep != nil {
					delta := 1
					if k.Mods&ui.Shift != 0 {
						delta = -1
					}
					o.OnStep(delta)
					return true
				}
			}
			return false
		})
		for _, flag := range o.Flags {
			b := ui.ToggleBase(flag.Value).Style(s.Cursor(s.CursorPointer), s.Padding(th.Space(0.5), th.Space(1.5)), s.Radius(th.Radius-2), s.MinWidth(0)).
				Label(flag.Hint).Tooltip(flag.Hint).KeepFocus()
			b.Style(s.TextColor(o.Ink), s.Hover(s.Background(s.Palette.SurfaceHover)), s.Dynamic(func() s.Attr {
				if flag.Value.Get() {
					return s.Of(s.Background(s.Palette.Accent.Alpha(0.2)), s.TextColor(s.Palette.Accent))
				}
				return s.Attr{}
			})).Children(func() { ui.Text(flag.Label).Style(s.FontSize(th.FontSize - 1)) })
			if flag.OnChange != nil {
				b.OnChange(flag.OnChange)
			}
		}
		if o.Status != nil {
			stat := ui.Text(o.Status)
			if o.Compact {
				stat.Style(s.FontSize(FontTiny), s.NoShrink(true))
			} else {
				stat.Style(s.FontSize(th.FontSize-2), s.TextColor(o.Ink), s.FontFeatures("tnum"), s.MinWidth(th.Space(16))).Role(ui.RoleStatus)
			}
		}
		if o.OnStep != nil {
			for _, step := range []struct {
				key, label, text string
				icon             *ui.SVG
				direction        int
			}{
				{o.PrevKey, o.PrevLabel, "↑", o.PrevIcon, -1},
				{o.NextKey, o.NextLabel, "↓", o.NextIcon, 1},
			} {
				act := func() { o.OnStep(step.direction) }
				if o.Compact && step.icon == nil {
					btn, _ := Button(step.key, step.text, ButtonSecondary, false, nil)
					label := step.label
					if label == "" {
						label = step.text
					}
					btn.Label(label).KeepFocus().OnClick(act)
				} else {
					findBarIconButton(step.key, step.label, step.text, step.icon, 24, IconQuiet, act).KeepFocus()
				}
			}
		}
		if o.OnClose != nil {
			size, tone := float32(24), IconQuiet
			if o.Compact {
				size, tone = 22, IconNormal
			}
			findBarIconButton(o.CloseKey, o.CloseLabel, "×", o.CloseIcon, size, tone, o.OnClose)
		}
		if o.Suffix != nil {
			o.Suffix()
		}
	})
}

// Preserve the normal button's size and focus behavior when a host does not
// provide an icon set. The accessible label belongs to the action, not to
// the fallback visual glyph.
func findBarIconButton(key, label, fallback string, icon *ui.SVG, size float32, tone IconTone, action func()) ui.Element {
	if label == "" {
		label = fallback
	}
	b := IconButton(key, label, icon, size, tone, action).Style(s.NoShrink(true))
	if icon == nil {
		b.Children(func() { ui.Text(fallback).Style(s.FontSize(FontBody)).Unselectable() })
	}
	return b
}

// FindExcerpt paints one highlighted substring, preserving the display mode
// of the corresponding normal or compact find bar.
func FindExcerpt(key any, before, match, after string, compact bool, ink s.Color) ui.Element {
	if compact {
		return ui.Spans([]ui.Span{{Text: before}, {Text: match, Style: s.Of(s.Background(s.Palette.Accent), s.TextColor(s.Palette.Background))}, {Text: after}}).
			Key(key).Style(s.Width(s.Fill), s.Padding(2, 8, 5, 8), s.FontSize(FontTiny), s.TextColor(ink))
	}
	th := ui.Untrack(ui.Current().Theme)
	return ui.RichText(func() {
		ui.Text(before)
		ui.Text(match).Style(s.Background(s.Palette.Accent), s.TextColor(s.Palette.Background), s.Radius(3))
		ui.Text(after)
	}).Key(key).Style(s.FontSize(th.FontSize-2), s.TextColor(ink), s.MaxWidth(s.Percent(100)))
}
