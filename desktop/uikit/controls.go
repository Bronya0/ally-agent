// Package uikit provides theme-driven native MyGo components, independent of Ally.
package uikit

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const ControlHeight float32 = 34
const Radius float32 = 8

// SelectedTint is shared by option rows and choice controls. SelectedStroke
// remains available for surfaces that need an explicit accent boundary.
const (
	SelectedTint   float32 = 0.18
	SelectedStroke float32 = 0.72
)

// SelectedFill is the fill of a selected control, in its own accent.
func SelectedFill(accent s.Color) s.Color { return accent.Alpha(SelectedTint) }

// SelectedStrokeColor is the hairline of a selected control, in its own accent.
func SelectedStrokeColor(accent s.Color) s.Color { return accent.Alpha(SelectedStroke) }

// chromeFade is the shared hover and focus colour transition for form controls,
// matching the desktop's own widgets so nothing snaps when it lights up.
const chromeFade = HoverDuration

var chevronDown = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16"><path d="m4.5 6 3.5 3.5L11.5 6" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"/></svg>`))
var eyeIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16"><path d="M1.3 8s2.3-4 6.7-4 6.7 4 6.7 4-2.3 4-6.7 4S1.3 8 1.3 8Z" fill="none" stroke="currentColor" stroke-width="1.2"/><circle cx="8" cy="8" r="2" fill="none" stroke="currentColor" stroke-width="1.2"/></svg>`))
var eyeOffIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16"><path d="M1.3 8s2.3-4 6.7-4 6.7 4 6.7 4-2.3 4-6.7 4S1.3 8 1.3 8Z M2 2l12 12" fill="none" stroke="currentColor" stroke-width="1.2"/><circle cx="8" cy="8" r="2" fill="none" stroke="currentColor" stroke-width="1.2"/></svg>`))

// PopupTransition applies the same motion to menus, dialogs and popovers.
func PopupTransition() s.Attr {
	return s.Of(
		s.Enter(s.Opacity(0), s.Y(6)), s.Exit(s.Opacity(0), s.Y(4)),
		ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: OverlayDuration, Ease: ui.EaseOut}, Pose: true, Opacity: true}),
	)
}

func Popup(panel ui.Element) {
	panel.Style(s.Padding(6), s.Gap(2), s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
		s.Background(s.Palette.Surface), s.Shadow(s.BoxShadow{Y: 6, Blur: 20, Color: s.RGBA(0, 0, 0, 0.25)}),
		s.MaxHeight(320), PopupTransition())
}

func option(item ui.Element, text string, selected func() bool, ink ...s.Color) {
	label := text
	if label == "" {
		label = kitText("自动")
	}
	item.Label(label).Style(s.Height(34), s.Padding(5, 10), s.Radius(6), s.Gap(GapField), s.Align(s.Center),
		s.Cursor(s.CursorPointer), s.Background(s.Transparent), s.TextColor(s.Palette.Text),
		s.Hover(s.Background(s.Palette.SurfaceHover)), s.Focused(s.Background(s.Palette.SurfaceHover)),
		s.Checked(s.Background(s.Palette.SurfaceHover)), ColorTransition(),
		s.When(selected, s.Background(SelectedFill(s.Palette.Accent)), s.TextColor(s.Palette.Accent)))
	item.Children(func() {
		ui.Text(label).Style(s.FontSize(FontBody), s.SingleLine(true), s.Grow(1), s.MinWidth(0),
			s.When(selected, s.FontWeight(600))).Unselectable()
		ui.Text("✓").Style(s.FontSize(FontTiny), s.TextColor(s.Palette.Accent), s.Opacity(0), s.When(selected, s.Opacity(1))).AccessHidden(true).Unselectable()
	})
}

// Option keeps the persisted value separate from its visible label.
type Option struct {
	Value, Label string
	Disabled     bool
}

func Select(value *string, options []string, ink ...s.Color) ui.Element {
	list := make([]Option, 0, len(options))
	for _, text := range options {
		list = append(list, Option{Value: text, Label: text})
	}
	return SelectField(value, list, ink...)
}

func SelectField(value *string, options []Option, ink ...s.Color) ui.Element {
	return SelectFieldStatus(value, options, FieldNormal, ink...)
}

func SelectFieldStatus(value *string, options []Option, status FieldStatus, ink ...s.Color) ui.Element {
	selected, commit := Bind(value)
	sel := ui.SelectBase(selected)
	b := InputChromeStatus(sel.Trigger, status).OnChange(commit).Style(s.Height(ControlHeight), s.Padding(4, 10),
		s.Gap(GapField), s.Align(s.Center), s.Cursor(s.CursorPointer))
	b.Children(func() {
		ui.Text(func() string {
			v := selected.Get()
			for _, o := range options {
				if o.Value == v {
					v = o.Label
					break
				}
			}
			if v == "" {
				return kitText("自动")
			}
			return v
		}).Style(s.FontSize(FontBody), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
		ui.Icon(chevronDown).Style(s.Width(13), s.Height(13), s.NoShrink(true), s.TextColor(SecondaryInk(ink)))
	})
	sel.Popup(func(panel ui.Element) {
		Popup(panel)
		for _, o := range options {
			option(sel.Item(o.Value).Key(o.Value).Disabled(o.Disabled), o.Label, func() bool { return selected.Get() == o.Value }, ink...)
		}
	})
	return b
}

// CompactMenu uses the same menu's appearance and updates its label without
// remounting the trigger when the user chooses a value.
func CompactMenu(value *string, options []string, locked bool, onChosen func(string), ink ...s.Color) ui.Element {
	color := SecondaryInk(ink)
	selected, commit := Bind(value)
	var trigger ui.Element
	MenuButton(nil, MenuOptions{Width: 180, MaxHeight: 320}, func(b ui.Element) {
		cursor := s.CursorPointer
		if locked {
			cursor = s.CursorDefault
		}
		trigger = b.Disabled(locked).DimDisabled(false).Style(s.Height(ButtonHeightSmall), s.Padding(1, 6), s.MinWidth(0),
			s.Shrink(1), s.Gap(7), s.Radius(Radius), s.Background(s.Transparent), s.TextColor(color), s.Cursor(cursor))
		b.Children(func() {
			ui.Text(func() string {
				v := selected.Get()
				if v == "" && len(options) > 0 {
					return options[0]
				}
				return v
			}).Style(s.FontSize(FontBody), s.SingleLine(true)).Unselectable()
			ui.Icon(chevronDown).Style(s.Width(13), s.Height(13), s.NoShrink(true))
		})
	}, func(m *ui.MenuParts) {
		for _, v := range options {
			MenuItem(m, v, v, MenuItemOptions{Choice: true, Selected: selected.Peek() == v}, ink...).OnClick(func() {
				if selected.Peek() == v {
					return
				}
				selected.Set(v)
				commit()
				if onChosen != nil {
					onChosen(v)
				}
			})
		}
	}).Style(s.Shrink(1))
	return trigger
}

// ComboboxField gives the caller one callback for edits, clears and picks.
func ComboboxField(value string, options []string, label, placeholder string, changed func(string), ink ...s.Color) ui.Element {
	return ComboboxFieldStatus(value, options, label, placeholder, FieldNormal, changed, ink...)
}

func ComboboxFieldStatus(value string, options []string, label, placeholder string, status FieldStatus, changed func(string), ink ...s.Color) ui.Element {
	return comboboxField(value, func() []string { return options }, label, placeholder, status, changed, ink...)
}

// ComboboxFieldOptions can update the popup's choices without replacing the
// mounted input, so an arriving result does not interrupt typing.
func ComboboxFieldOptions(value string, options func() []string, label, placeholder string, changed func(string), ink ...s.Color) ui.Element {
	return comboboxField(value, options, label, placeholder, FieldNormal, changed, ink...)
}

func comboboxField(value string, choices func() []string, label, placeholder string, status FieldStatus, changed func(string), ink ...s.Color) ui.Element {
	text := ui.NewSignal(value)
	root := InputChromeStatus(ui.Row(), status).Style(s.Width(s.Fill), s.Height(ControlHeight), s.Align(s.Center), s.Gap(0))
	root.Children(func() {
		cb := ui.ComboboxBase(text)
		cb.Input.Placeholder(placeholder).OnChange(func() {
			if changed != nil {
				changed(text.Peek())
			}
		}).Label(label).Style(s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.Padding(5, 10), s.FontSize(FontBody),
			s.BorderWidth(0), s.Background(s.Transparent), s.Radius(0), s.TextColor(s.Palette.Text))
		toggle := Tooltip(ui.ButtonBase().Key("options").KeepFocus().Label(kitText("展开选项")).Style(
			s.Width(32), s.Height(ControlHeight), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)), kitText("选择或输入"))
		toggle.OnClick(func() {
			cb.Input.Focus()
			cb.SetOpen(!ui.Untrack(cb.Open))
		}).Children(func() {
			ui.Icon(chevronDown).Style(s.Width(13), s.Height(13), s.TextColor(SecondaryInk(ink)))
		})
		cb.Popup(func(panel ui.Element) {
			Popup(panel)
			ui.For(func() []string {
				query := strings.ToLower(cb.Filter())
				options := choices()
				if query == "" {
					return options
				}
				matches := make([]string, 0, len(options))
				for _, v := range options {
					if strings.Contains(strings.ToLower(v), query) {
						matches = append(matches, v)
					}
				}
				return matches
			}, func(v string) string { return v }, func(v string) {
				option(cb.Item(v), v, func() bool { return text.Get() == v }, ink...)
			})
			cb.Empty(func() {
				ui.Text(kitText("无匹配选项")).Style(s.Padding(8, 10), s.FontSize(FontSmall), s.TextColor(SecondaryInk(ink))).Unselectable()
			})
		})
	})
	return root
}

func OptionGroup() ui.Element {
	return ui.Row().Style(OptionGroupStyle())
}

// OptionGroupStyle also styles the track of a native radio group.
func OptionGroupStyle() s.Attr {
	return s.Of(s.Direction(s.Horizontal), s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), s.Wrap(true), s.Padding(3), s.Gap(3), s.Radius(Radius),
		s.Background(s.Palette.SurfaceHover.Alpha(0.45)), s.BorderWidth(1), s.BorderColor(s.Palette.Border))
}

// ChoiceColors follows the native checked state. Checked takes precedence over
// Hover, so leaving the pointer on a newly selected item cannot mask its tint.
func ChoiceColors(tone s.Color, secondary ...s.Color) s.Attr {
	c := ui.Current()
	return s.Of(s.TextColor(SecondaryInk(secondary)),
		s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)),
		s.Dynamic(func() s.Attr {
			t := c.Theme()
			return s.Checked(s.Background(SelectedFill(tone)), s.TextColor(accentText(t, t.Resolve(tone))))
		}), ColorTransition())
}

func OptionChrome(e ui.Element, selected bool, tone s.Color, secondary ...s.Color) s.Color {
	e.Checked(selected).Style(s.Height(28), s.Padding(0, 10), s.Radius(5), s.Cursor(s.CursorPointer), ChoiceColors(tone, secondary...))
	if selected {
		t := ui.Untrack(ui.Current().Theme) // compatibility return value; the applied style stays live
		return accentText(t, t.Resolve(tone))
	}
	return SecondaryInk(secondary)
}

func Segmented(selected *int, labels ...string) ui.Element {
	return SegmentedInk(selected, nil, labels...)
}

func SegmentedInk(selected *int, ink []s.Color, labels ...string) ui.Element {
	value, commit := Bind(selected)
	return SegmentedSignal(value, ink, labels...).OnChange(commit)
}

// SegmentedSignal binds the caller's selection directly.
func SegmentedSignal(value *ui.Signal[int], ink []s.Color, labels ...string) ui.Element {
	parts := ui.SegmentedBase(value)
	colors := ChoiceColors(s.Palette.Accent, ink...)
	parts.Group.Style(s.Padding(3), s.Gap(3), s.Radius(Radius), s.Background(s.Palette.Surface),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
		for _, label := range labels {
			item := parts.Segment().Label(label).Style(s.MinWidth(48), s.Height(28), s.Padding(0, 10), s.Radius(5),
				s.Cursor(s.CursorPointer), colors)
			item.Children(func() { ui.Text(label).Style(s.FontSize(FontBody), s.SingleLine(true)).Unselectable() })
		}
	})
	return parts.Group
}

func Tag(text string, fg, fill s.Color) ui.Element {
	return ui.Text(text).Style(s.FontSize(FontSmall), s.Padding(3, 7), s.Radius(4), s.TextColor(fg), s.Background(fill), s.SingleLine(true))
}

func FieldLabel(text string) {
	FieldLabelRequired(text)
}

func FieldLabelRequired(text string) ui.Element {
	return ui.Text(text).Style(s.FontSize(FontBody), s.FontWeight(500), s.AlignSelf(s.Start))
}

func FieldNote(text string, ink ...s.Color) {
	if text != "" {
		ui.Text(text).Style(s.FontSize(FontSmall), s.TextColor(SecondaryInk(ink)), s.LineHeight(1.45))
	}
}

func TextField(value *string, placeholder string) ui.Element {
	return Input(value).Placeholder(placeholder).Style(s.Width(s.Fill), s.FontSize(FontBody))
}

func TextArea(value *string, placeholder string, height float32) ui.Element {
	return Area(value).Placeholder(placeholder).Style(s.Width(s.Fill), s.NoShrink(true), s.FontSize(FontBody), s.Height(height))
}

// DialogPanel styles the surface; the caller chooses whether it animates.
func DialogPanel(panel ui.Element, width float32) {
	size := ui.Current().Size()
	panel.Style(s.Width(func() float32 { w := size.Get().Width; return min(max(width, w*0.55), w*0.92) }),
		s.MaxWidth(func() float32 { return max(200, size.Get().Width-24) }), s.MaxHeight(func() float32 { return max(180, size.Get().Height*0.9) }),
		s.Padding(14), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(8),
		s.Shadow(s.BoxShadow{Y: 10, Blur: 30, Color: s.RGBA(0, 0, 0, 0.25)}))
}

// FieldStatus is visual; the host owns validation and its explanation.
type FieldStatus uint8

const (
	FieldNormal FieldStatus = iota
	FieldWarning
	FieldError
)

func InputChrome(e ui.Element) ui.Element { return InputChromeStatus(e, FieldNormal) }

func InputChromeStatus(e ui.Element, status FieldStatus) ui.Element {
	c := ui.Current()
	return e.Style(s.MinWidth(0), s.BorderWidth(1), s.Background(s.Palette.SurfaceHover),
		s.Radius(Radius), s.FontSize(FontBody), s.TextColor(s.Palette.Text), ColorTransition(),
		s.Dynamic(func() s.Attr {
			t := c.Theme()
			border, hover, focus := t.Border, t.Border.Mix(t.Text, 0.18), t.Accent
			switch status {
			case FieldWarning:
				border = WarningInk(t)
				hover, focus = border, border
			case FieldError:
				border = t.Danger
				hover, focus = border, border
			}
			return s.Of(s.BorderColor(border), s.Hover(s.BorderColor(hover)), s.Focused(s.BorderColor(focus)), s.FocusWithin(s.BorderColor(focus)))
		}))
}

func Input(value *string) *ui.TextInputElement { return InputStatus(value, FieldNormal) }
func InputStatus(value *string, status FieldStatus) *ui.TextInputElement {
	v, commit := Bind(value)
	return inputSignal(v, status).OnChange(commit)
}

func InputSignal(value *ui.Signal[string]) *ui.TextInputElement {
	return inputSignal(value, FieldNormal)
}

func inputSignal(value *ui.Signal[string], status FieldStatus) *ui.TextInputElement {
	input := ui.TextInput(value)
	InputChromeStatus(input.Element, status).Style(s.Height(ControlHeight))
	return input
}

func Area(value *string) *ui.TextAreaElement { return AreaStatus(value, FieldNormal) }
func AreaStatus(value *string, status FieldStatus) *ui.TextAreaElement {
	v, commit := Bind(value)
	input := ui.TextArea(v).OnChange(commit)
	InputChromeStatus(input.Element, status)
	return input
}

func PasswordInput(key, label string, value *string, placeholder ...string) ui.Element {
	return passwordInputInk(key, label, value, FieldNormal, nil, placeholder...)
}
func PasswordInputStatus(key, label string, value *string, status FieldStatus, placeholder ...string) ui.Element {
	return passwordInputInk(key, label, value, status, nil, placeholder...)
}
func PasswordInputInk(key, label string, value *string, ink s.Color, placeholder ...string) ui.Element {
	return passwordInputInk(key, label, value, FieldNormal, []s.Color{ink}, placeholder...)
}
func passwordInputInk(key, label string, value *string, status FieldStatus, tone []s.Color, placeholder ...string) ui.Element {
	ink := SecondaryInk(tone)
	visible := ui.NewSignal(false)
	root := InputChromeStatus(ui.Row().Key(key), status).Style(s.Height(ControlHeight), s.Align(s.Center), s.Gap(0))
	root.Children(func() {
		text, commit := Bind(value)
		input := ui.TextInputBase(text).Password(func() bool { return !visible.Get() }).OnChange(commit)
		if len(placeholder) > 0 {
			input.Placeholder(placeholder[0])
		}
		input.Key("input").Label(label).Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Padding(5, 10),
			s.BorderWidth(0), s.Background(s.Transparent), s.FontSize(FontBody), s.TextColor(s.Palette.Text))
		action := func() string {
			if visible.Get() {
				return kitText("隐藏 ") + label
			}
			return kitText("显示 ") + label
		}
		ui.ButtonBase().Key("visibility").Label(action).Tooltip(action).Style(s.Width(32), s.Height(ControlHeight), s.NoShrink(true),
			s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer)).OnClick(func() { visible.Set(!visible.Peek()) }).Children(func() {
			ui.Icon(func() *ui.SVG {
				if visible.Get() {
					return eyeOffIcon
				}
				return eyeIcon
			}).Style(s.Width(15), s.Height(15), s.TextColor(ink))
		})
	})
	return root
}

func NumberInput(key, label string, value *float64, lo, hi, step float64, ink ...s.Color) ui.Element {
	v, commit := Bind(value)
	return ui.NumberInput(v, lo, hi, step).Key(key).Label(label).OnChange(commit)
}
