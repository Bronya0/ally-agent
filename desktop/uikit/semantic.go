package uikit

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Tone is shared by actions, tags, selection and messages.
type Tone uint8

const (
	Default Tone = iota
	Primary
	Info
	Success
	Warning
	Error
)

var (
	infoTone      = s.LightDark(s.Hex("#3153aa"), s.Hex("#95b0f5"))
	successTone   = s.LightDark(s.Hex("#0e6345"), s.Hex("#72c9a5"))
	warningTone   = s.LightDark(s.Hex("#80500f"), s.Hex("#dfb36d"))
	errorTone     = s.LightDark(s.Hex("#9b2c47"), s.Hex("#ed96ab"))
	statusMarkInk = s.LightDark(s.Hex("#ffffff"), s.Hex("#171717"))
)

func ToneColor(tone Tone) s.Color {
	switch tone {
	case Primary:
		return s.Palette.Accent
	case Info:
		return infoTone
	case Success:
		return successTone
	case Warning:
		return warningTone
	case Error:
		return errorTone
	}
	return s.Palette.Text
}

func ToneColorForTheme(t *ui.Theme, tone Tone) s.Color { return t.Resolve(ToneColor(tone)) }

type ActionStyle uint8

const (
	Secondary ActionStyle = iota
	Tertiary
	Ghost
	Quaternary // Text at rest, soft fill on hover or selection.
	Solid      // Filled primary action with matching foreground.
)

type ActionOptions struct {
	Tone                                    Tone
	Style                                   ActionStyle
	Small, Round, Circle, Disabled, Loading bool
	// Optional bindings for a mounted action; loading also disables activation.
	LoadingWhen, DisabledWhen func() bool
	// Deprecated: loading always preserves the button's layout and centers
	// the spinner. This field is retained for source compatibility.
	LoadingOverlay bool
	Selected       bool
	Icon           *ui.SVG
}

// Action uses ButtonBase for activation, keyboard and accessibility.
func Action(label string, o ActionOptions) ui.Element {
	b, _ := actionParts(label, o)
	return b
}

// ActionOn applies the shared action style to a framework-owned trigger.
func ActionOn(b ui.Element, label string, o ActionOptions) ui.Element {
	b, _ = actionPartsOn(b, label, o)
	return b
}

func actionParts(label string, o ActionOptions) (ui.Element, ui.Element) {
	return actionPartsOn(ui.ButtonBase(), label, o)
}

type actionColors struct{ ink, fill, edge, hover, pressed s.Color }

func actionPalette(t *ui.Theme, o ActionOptions) actionColors {
	if o.Style == Solid {
		return actionColors{t.AccentText, t.Accent, s.Transparent, t.AccentHover, t.AccentPressed}
	}
	ink := ToneColorForTheme(t, o.Tone)
	fill, edge := ink.Alpha(0.10), s.Transparent
	if o.Tone == Default || o.Style == Tertiary {
		fill = neutralActionFill(t)
	}
	if o.Style == Tertiary && o.Tone == Default && t.Dark {
		ink = SecondaryInkOf(t).Mix(t.Text, 0.55)
	}
	if o.Style == Ghost {
		fill, edge = s.Transparent, ink.Alpha(0.65)
		if o.Tone == Default {
			edge = t.Border
		}
	}
	if o.Style == Quaternary {
		fill, edge = s.Transparent, s.Transparent
		if o.Tone == Default && !o.Selected {
			ink = SecondaryInkOf(t).Mix(t.Text, 0.42)
		}
	}
	if o.Selected {
		fill = ink.Alpha(0.14)
	}
	hover, pressed := ink.Alpha(0.18), ink.Alpha(0.24)
	if o.Tone != Default {
		// Tinted interaction states must not wash out their semantic text.
		hover, pressed = ink.Alpha(0.12), ink.Alpha(0.16)
	}
	if o.Tone == Primary {
		ink = accentText(t, ink)
	}
	return actionColors{ink, fill, edge, hover, pressed}
}

func actionPartsOn(b ui.Element, label string, o ActionOptions) (ui.Element, ui.Element) {
	c := ui.Current()
	h := ButtonHeight
	if o.Small {
		h = ButtonHeightSmall
	}
	r, padding, font := Radius, ButtonPadX, FontSmall
	if o.Small {
		r, padding = RadiusSmall, ButtonPadXSmall
	}
	if o.Round || o.Circle {
		r = h / 2
	}
	colors := ui.NewMemo(func() actionColors { return actionPalette(c.Theme(), o) })
	loading := func() bool { return o.Loading || o.LoadingWhen != nil && o.LoadingWhen() }
	disabled := func() bool { return o.Disabled || loading() || o.DisabledWhen != nil && o.DisabledWhen() }
	b.Label(label)
	if o.LoadingWhen != nil || o.DisabledWhen != nil {
		b.Disabled(disabled)
	} else {
		b.Disabled(o.Disabled || o.Loading)
	}
	b.Style(s.AlignSelf(s.Start), s.NoShrink(true),
		s.Cursor(s.CursorPointer), s.Height(h), s.Padding(0, padding), s.Gap(GapInline), s.Radius(r),
		s.BorderWidth(1), s.Dynamic(func() s.Attr {
			p := colors.Get()
			base := s.Of(s.BorderColor(p.edge), s.Background(p.fill), s.TextColor(p.ink))
			if disabled() {
				return base
			}
			hover := s.Background(p.hover)
			if o.Style == Quaternary && o.Tone == Default {
				hover = s.Of(hover, s.TextColor(s.Palette.Text))
			}
			return s.Of(base, s.Hover(hover), s.Pressed(s.Background(p.pressed)))
		}))
	if o.Circle {
		b.Style(s.Width(h), s.Padding(0))
	}
	var text ui.Element
	b.Children(func() {
		opacity := s.Opacity(1)
		if o.Loading {
			opacity = s.Opacity(0)
		} else if o.LoadingWhen != nil {
			opacity = s.Dynamic(func() s.Attr {
				if loading() {
					return s.Opacity(0)
				}
				return s.Opacity(1)
			})
		}
		if o.Icon != nil {
			ui.Icon(o.Icon).Style(s.Width(16), s.Height(16), opacity)
		}
		if label != "" && !o.Circle {
			text = ui.Text(label).Style(s.FontSize(font), s.SingleLine(true), opacity).Unselectable()
			if o.Style == Solid {
				text.Style(s.FontWeight(600))
			}
		}
		spinner := func() {
			ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(0), s.Bottom(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Spinner().Style(s.Width(14), s.Height(14), s.TextColor(func() s.Color { return colors.Get().ink }))
			})
		}
		if o.LoadingWhen != nil {
			ui.Show(loading, spinner)
		} else if o.Loading {
			spinner()
		}
	})
	return b, text
}

type TagOptions struct {
	Tone                        Tone
	Round, Borderless, Disabled bool
	Small                       bool
	Compact                     bool
	Icon                        *ui.SVG
	OnClose                     func()
}

func ColorTag(label string, o TagOptions) ui.Element {
	c := ui.Current()
	ink := ToneColor(o.Tone)
	h := float32(26)
	if o.Small {
		h = 22
	}
	if o.Compact {
		h = 18
	}
	r := RadiusSmall
	if o.Round {
		r = h / 2
	}
	fill, edge := ink.Alpha(0.10), ink.Alpha(0.25)
	if o.Tone == Default {
		fill = s.Palette.Text.Alpha(0.04)
		edge = s.Palette.Border
	}
	textInk := s.TextColor(ink)
	if o.Tone == Primary {
		textInk = s.TextColor(func() s.Color { t := c.Theme(); return accentText(t, t.Resolve(ink)) })
	}
	return colorTag(label, o, textInk, fill, edge, h, r)
}
func colorTag(label string, o TagOptions, textInk s.Attr, fill, edge s.Color, h, r float32) ui.Element {
	pad, font := GapField, FontSmall
	if o.Small {
		font = FontTiny
	}
	if o.Compact {
		pad, font = GapInline, FontTiny
	}
	e := ui.Row().Style(s.Height(h), s.MaxWidth(s.Percent(100)), s.MinWidth(0), s.Padding(0, pad), s.Gap(GapTight), s.Align(s.Center), s.Radius(r), s.Background(fill)).Disabled(o.Disabled)
	if !o.Borderless {

		e.Style(s.BorderWidth(1), s.BorderColor(edge))
	}
	return e.Children(func() {
		if o.Icon != nil {
			ui.Icon(o.Icon).Style(s.Width(14), s.Height(14), s.NoShrink(true), textInk)
		}
		ui.Text(label).Style(s.FontSize(font), textInk, s.SingleLine(true), s.MinWidth(0), s.Shrink(1)).TooltipTruncated()
		if o.OnClose != nil {
			ui.ButtonBase().Key("close").Style(s.Width(16), s.Height(16), s.NoShrink(true), s.Cursor(s.CursorPointer)).Label(kitText("移除 ") + label).OnClick(o.OnClose).Children(func() { ui.Text("×").Style(textInk) })
		}
	})
}

// RadioOptions supports native radios or a joined button group.
type RadioOption[T comparable] struct {
	Value    T
	Label    string
	Disabled bool
}

func Radios[T comparable](selected *T, options []RadioOption[T], buttons bool) ui.Element {
	value, commit := Bind(selected)
	var group ui.Element
	changed := func() { commit(); group.SetChanged() }
	group = ui.RadioGroup(func() {
		for _, o := range options {
			if !buttons {
				ui.Radio(value, o.Value, o.Label).Key(o.Value).Disabled(o.Disabled).OnChange(changed).Style(s.FontSize(FontBody))
				continue
			}
			ui.RadioBase(value, o.Value).Key(o.Value).Disabled(o.Disabled).OnChange(changed).Label(o.Label).Style(
				s.Cursor(s.CursorPointer), s.Align(s.Center), s.Height(ControlHeight), s.Padding(0, 14), s.BorderWidth(1),
				s.BorderColor(s.Palette.Border), s.Radius(0), s.Background(s.Transparent), s.TextColor(s.Palette.Text),
				s.Hover(s.TextColor(s.Palette.Accent)), s.Checked(s.BorderColor(s.Palette.Accent), s.TextColor(s.Palette.Accent)),
			).Children(func() { ui.Text(o.Label).Style(s.FontSize(FontBody), s.SingleLine(true)).Unselectable() })
		}
	}).Style(s.Direction(s.Horizontal), s.Wrap(true))
	gap := float32(16)
	if buttons {
		gap = -1
	}
	return group.Style(s.Gap(gap))
}

// SwitchOptions customizes the native switch without replacing its input or animation.
type SwitchOptions struct {
	Small, Square, Disabled, Loading bool
	Tone                             Tone
}

func SwitchWithOptions(on *bool, label string, o SwitchOptions) ui.Element {
	value, commit := Bind(on)
	return SwitchSignal(value, label, o).OnChange(commit)
}

// SwitchSignal lets an owner reset the switch without remounting it.
func SwitchSignal(value *ui.Signal[bool], label string, o SwitchOptions) ui.Element {
	w, h := float32(40), float32(22)
	if o.Small {
		w, h = 32, 18
	}
	r := h / 2
	if o.Square {
		r = 3
	}
	// The name is for assistive technology; a native caption would not fit the fixed slot.
	e := ui.Switch(value, "").Label(label).Disabled(o.Disabled || o.Loading).Style(s.Width(w), s.Height(h), s.Radius(r),
		s.NoShrink(true), s.Cursor(s.CursorPointer))
	if o.Tone != Default {
		e.Style(s.Checked(s.Background(ToneColor(o.Tone))))
	}
	if o.Loading {
		e.Style(s.Align(s.Center), s.Justify(s.Center)).Children(func() { ui.Spinner().Style(s.Width(12), s.Height(12)) })
	}
	return e
}
func Switch(on *bool, label string) ui.Element {
	return SwitchWithOptions(on, label, SwitchOptions{})
}
func Message(tone Tone, text string, timeout time.Duration) string {
	c := ui.Current()
	return c.AddToast(ui.Toast{Title: text, Type: toastTone(tone), Timeout: timeout})
}

func toastTone(tone Tone) string {
	kinds := []string{"info", "info", "info", "success", "warning", "error"}
	if int(tone) < len(kinds) {
		return kinds[tone]
	}
	return "info"
}

// NotificationOptions describes a window-local notification. A negative
// Timeout keeps it visible until dismissal; zero uses MyGo's default.
type NotificationOptions struct {
	ID, Title, Description string
	Tone                   Tone
	Timeout                time.Duration
	Action                 string
	OnAction, OnClose      func()
}

const notificationTonePrefix = "notification:"

// Notification and Message use the same native toast lifecycle.
func Notification(o NotificationOptions) string {
	return ui.Current().AddToast(ui.Toast{ID: o.ID, Title: o.Title, Description: o.Description,
		Type: notificationTonePrefix + toastTone(o.Tone), Timeout: o.Timeout, Action: o.Action, OnAction: o.OnAction, OnClose: o.OnClose})
}

// Messages mounts the shared toast viewport. The optional inset can read
// layout signals to keep toasts clear of visible toolbars.
func Messages(topInset ...func() float32) {
	const margin = 16
	top := s.Top(margin)
	if len(topInset) > 0 {
		top = s.Top(func() float32 { return margin + topInset[0]() })
	}
	size := ui.Current().Size()
	ui.ToastViewportBase(func(v ui.Element) {
		// The viewport receives hover even when empty. Put the margin outside
		// its hit box and leave window chrome available while toasts are shown.
		v.Style(s.Position(s.Absolute), top, s.Left(16), s.Right(16), s.Gap(10), s.Align(s.Center))
	}, func(t ui.ToastParts) {
		kind, card := strings.CutPrefix(t.Type, notificationTonePrefix)
		mark, tone := "i", Info
		switch kind {
		case "success":
			mark, tone = "✓", Success
		case "warning":
			mark, tone = "!", Warning
		case "error":
			mark, tone = "×", Error
		}
		t.Root.Style(s.AlignSelf(s.Center), s.MaxWidth(func() float32 { return max(100, size.Get().Width-32) }),
			s.Padding(12, 18), s.Gap(10), s.Radius(4), s.Background(s.Palette.Surface),
			s.Shadow(s.BoxShadow{Y: 4, Blur: 18, Color: s.RGBA(0, 0, 0, 0.18)}), messageTransition())
		if card {
			t.Root.Style(s.Direction(s.Vertical), s.AlignSelf(s.End), s.Width(340), s.Padding(14, 16),
				s.Gap(8), s.Radius(RadiusCard), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
		} else {
			t.Root.Style(s.Direction(s.Horizontal), s.Align(s.Center))
		}
		t.Root.Children(func() {
			markView := func() {
				if kind == "loading" {
					ui.Spinner().Style(s.Width(16), s.Height(16))
					return
				}
				ui.Box().Style(s.Width(18), s.Height(18), s.NoShrink(true), s.Radius(9), s.Align(s.Center), s.Justify(s.Center),
					s.Background(ToneColor(tone))).Children(func() { ui.Text(mark).Style(s.FontSize(FontTiny), s.TextColor(statusMarkInk)) })
			}
			if card {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
					markView()
					ui.Text(t.Title).Style(s.FontSize(FontBody), s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0))
					t.CloseButton().Label(kitText("关闭通知")).Style(s.Width(24), s.Height(24), s.Align(s.Center), s.Justify(s.Center),
						s.Radius(RadiusSmall), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover))).Children(func() { ui.Text("×").Style(s.FontSize(FontGlyph)) })
				})
				if t.Description != "" {
					ui.Text(t.Description).Style(s.FontSize(FontSmall), s.TextColor(SecondaryInk(nil)), s.LineHeight(1.5))
				}
			} else {
				markView()
				ui.Text(t.Title).Style(s.FontSize(FontBody), s.MinWidth(0), s.MaxWidth(func() float32 { return max(60, size.Get().Width-110) }))
			}
			if t.Action != "" {
				ActionOn(t.ActionButton(), t.Action, ActionOptions{Tone: Primary, Style: Quaternary, Small: true})
			}
		})
	})
}

func messageTransition() s.Attr {
	return s.Of(s.Enter(s.Opacity(0), s.Y(-4)), s.Exit(s.Opacity(0), s.Y(-4)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: OverlayDuration, Ease: ui.EaseOut}, Pose: true, Opacity: true, Position: true}))
}

func neutralActionFill(t *ui.Theme) s.Color {
	if t.Dark {
		return t.Text.Alpha(0.085)
	}
	return t.Text.Alpha(0.055)
}
