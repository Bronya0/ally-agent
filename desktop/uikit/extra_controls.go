package uikit

import (
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// These adapters keep each native widget responsible for its own input,
// focus, accessibility and virtualized rows. Only common typography or chrome
// is added here; callers can still apply their own sizes and labels.
func Autocomplete(value *string, suggestions []string) ui.Element {
	return AutocompleteStatus(value, suggestions, FieldNormal)
}

// AutocompleteStatus applies the shared validation state to autocomplete.
func AutocompleteStatus(value *string, suggestions []string, status FieldStatus) ui.Element {
	v, commit := Bind(value)
	return singleLineFieldChrome(ui.Autocomplete(v, suggestions).OnChange(commit).Element, status)
}

func DecimalInput(value *string, lo, hi, step string) ui.Element {
	v, commit := Bind(value)
	return ui.DecimalInput(v, lo, hi, step).OnChange(commit).Style(s.FontSize(FontBody))
}

func DateInput(value *time.Time) ui.Element {
	v, commit := Bind(value)
	return ui.DateInput(v).OnChange(commit).Style(s.FontSize(FontBody))
}

func TimeInput(value *time.Time) *ui.TimeInputElement {
	v, commit := Bind(value)
	input := ui.TimeInput(v)
	input.OnChange(commit)
	return input.SegmentStyle(s.FontSize(FontBody), s.FontFeatures("tnum")).SeparatorStyle(s.FontSize(FontBody))
}

func TokenField(values *[]string, suggestions []string) ui.Element {
	return TokenFieldStatus(values, suggestions, FieldNormal)
}

// TokenFieldStatus applies the shared validation state without constraining
// the field's height as its tokens wrap.
func TokenFieldStatus(values *[]string, suggestions []string, status FieldStatus) ui.Element {
	v := ui.NewSignalFunc(*values, slices.Equal[[]string, string])
	field := ui.TokenField(v, suggestions)
	return InputChromeStatus(field.Element.OnChange(func() { *values = v.Peek() }), status)
}

func EditableText(value *string) ui.Element {
	v, commit := Bind(value)
	return ui.EditableText(v).OnChange(commit).Style(s.FontSize(FontBody))
}

func Calendar(value *time.Time) ui.Element {
	v, commit := Bind(value)
	return ui.Calendar(v).Element.OnChange(commit).Style(s.FontSize(FontBody))
}

func ColorPicker(value *s.Color) ui.Element {
	v, commit := Bind(value)
	return ui.ColorPicker(v).OnChange(commit).Style(s.FontSize(FontBody))
}

func ColorWell(value *s.Color) ui.Element {
	v, commit := Bind(value)
	return ui.ColorWell(v).OnChange(commit)
}

func Slider(value *float64, lo, hi float64) ui.Element {
	sig, commit := Bind(value)
	return ui.Slider(sig, lo, hi).OnChange(commit)
}

// SliderWithValue adds an optional, live formatted readout beside the native slider.
func SliderWithValue(value *float64, lo, hi float64, label string, format func(float64) string) ui.Element {
	return ui.Row().Style(s.MinWidth(0), s.Align(s.Center), s.Gap(GapInline)).Children(func() {
		sig, commit := Bind(value)
		ui.Slider(sig, lo, hi).Key("slider").Label(label).Style(s.Grow(1)).OnChange(commit)
		ui.Text(func() string { return format(sig.Get()) }).Style(s.MinWidth(40), s.NoShrink(true), s.TextAlign(s.End), s.FontSize(FontSmall), s.TextColor(s.Palette.TextMuted))
	})
}

func Progress(value float64) ui.Element { return ui.ProgressBar(value) }

func StepSlider(value *float64, lo, hi, step float64) ui.Element {
	v, commit := Bind(value)
	return ui.StepSlider(v, lo, hi, step).OnChange(commit)
}

func RangeSlider(low, high *float64, lo, hi, step float64) ui.Element {
	l, saveLow := Bind(low)
	h, saveHigh := Bind(high)
	return ui.RangeSlider(l, h, lo, hi, step).OnChange(saveLow).OnChange(saveHigh)
}

func Stepper(value *float64, lo, hi, step float64) ui.Element {
	v, commit := Bind(value)
	return ui.Stepper(v, lo, hi, step).OnChange(commit).Style(s.FontSize(FontBody))
}

func Rating(value *int, maximum int) ui.Element {
	v, commit := Bind(value)
	return ui.Rating(v, maximum).OnChange(commit)
}

func Toggle(value *bool, label string) ui.Element {
	v, commit := Bind(value)
	return ui.Toggle(v, label).OnChange(commit).Style(s.FontSize(FontBody))
}

func Checkbox(checked *bool, label string) ui.Element {
	value, commit := Bind(checked)
	return ui.Checkbox(value, label).OnChange(commit).Style(s.FontSize(FontBody))
}

func CheckboxState(state *ui.CheckState, label string) ui.Element {
	value, commit := Bind(state)
	return ui.CheckboxState(value, label).OnChange(commit).Style(s.FontSize(FontBody))
}

func ToggleGroup(build func()) ui.Element { return ui.ToggleGroup(build).Element }
func CheckboxGroup(label string, build func()) ui.Element {
	return ui.CheckboxGroup(label, build).Style(s.FontSize(FontBody))
}
func Radio[T comparable](selected *T, value T, label string) ui.Element {
	v, commit := Bind(selected)
	return ui.Radio(v, value, label).OnChange(commit).Style(s.FontSize(FontBody))
}
func RadioGroup(build func()) ui.Element { return ui.RadioGroup(build) }

func SplitButton(label string) ui.SplitButtonParts {
	return ui.SplitButton(label)
}
func PrimarySplitButton(label string) ui.SplitButtonParts {
	return ui.PrimarySplitButton(label)
}

func Breadcrumbs(items []string, chosen *int) ui.Element {
	return ui.Breadcrumbs(items, func(i int) { *chosen = i }).Style(s.FontSize(FontBody))
}

func BackButton(router *ui.Router) ui.Element    { return ui.BackButton(router) }
func ForwardButton(router *ui.Router) ui.Element { return ui.ForwardButton(router) }
func Toolbar(build func()) ui.Element            { return ui.Toolbar(build).Style(s.FontSize(FontBody)) }

func Sidebar(selected *string, build func()) ui.Element {
	v, commit := Bind(selected)
	return ui.Sidebar(v, build).OnChange(commit).Style(s.FontSize(FontBody))
}
func SidebarItem(id string, icon *ui.SVG, label string) ui.Element {
	return ui.SidebarItem(id, icon, label).Style(s.FontSize(FontBody))
}
func SidebarSection(title string, open *bool, build func()) ui.Element {
	return ui.SidebarSection(title, bindOpen(open), build).Style(s.FontSize(FontBody))
}

func Avatar(name string, image *ui.Bitmap) ui.Element {
	return ui.Avatar(name, image)
}
func Badge(text string) ui.Element { return ui.Badge(text).Style(s.FontSize(FontTiny)) }
func Meter(value, lo, hi float64, levels *ui.MeterLevels) ui.Element {
	return ui.Meter(value, lo, hi, levels)
}
func Spinner() ui.Element { return ui.Spinner() }
func PrimaryButton(label string) ui.Element {
	return Action(label, ActionOptions{Tone: Primary, Style: Secondary})
}
func Link(label, url string) ui.Element {
	return ui.Link(label, url).Style(s.FontSize(FontBody))
}
func Icon(icon *ui.SVG) ui.Element                    { return ui.Icon(icon) }
func Image[V ui.ImageValue](image V) *ui.ImageElement { return ui.Image(image) }
func RichText(spans ...ui.Span) ui.Element {
	return ui.Spans(spans).Style(s.FontSize(FontBody))
}
func Video(player *ui.VideoPlayer) ui.Element { return ui.Video(player).Element }

// WebView only hosts a view supplied by the caller; creation and lifecycle
// remain subject to the application's preview restrictions.
func WebView(view ui.NativeWebView) ui.Element   { return ui.WebView(view) }
func NativeView(view ui.PlatformView) ui.Element { return ui.NativeView(view) }
func TextInputBuffer(value *ui.TextBuffer) ui.Element {
	return TextInputBufferStatus(value, FieldNormal)
}
func TextInputBufferStatus(value *ui.TextBuffer, status FieldStatus) ui.Element {
	return singleLineFieldChrome(ui.TextInputBuffer(value).Element, status)
}
func TextAreaBuffer(value *ui.TextBuffer) ui.Element {
	return TextAreaBufferStatus(value, FieldNormal)
}
func TextAreaBufferStatus(value *ui.TextBuffer, status FieldStatus) ui.Element {
	return InputChromeStatus(ui.TextAreaBuffer(value).Element, status)
}
func Modal(open *ui.Signal[bool], build func(ui.Element)) {
	ui.Dialog(open, func(panel ui.Element) { build(panel.Style(FadeInOut())) })
}
func Popover(anchor ui.Element, open *ui.Signal[bool], build func(ui.Element)) {
	ui.Popover(anchor, open, build)
}
func AlertDialog(open *ui.Signal[bool], title, message string, buttons ...ui.AlertButton) {
	ui.AlertDialog(open, title, message, buttons...)
}

func Accordion(build func()) ui.Element { return ui.Accordion(build).Style(s.FontSize(FontBody)) }
func AccordionItem(label string, open *bool, build func()) ui.Element {
	return ui.AccordionItem(label, bindOpen(open), build).Style(s.FontSize(FontBody))
}
func Collapsible(label string, open *bool, build func()) ui.Element {
	return ui.Collapsible(label, bindOpen(open), build).Style(s.FontSize(FontBody))
}
func Field(label string, build func()) ui.Element {
	return ui.Field(label, build).Element.Style(s.FontSize(FontBody))
}

func List[T any, K comparable, V ui.ListValue[T]](items V, key func(T) K, row func(T, ui.ListRow)) *ui.ListElement[T, K] {
	return ui.List(items, key, row).Style(s.FontSize(FontBody))
}
func Table[T any, K comparable, V ui.ListValue[T]](items V, key func(T) K, columns []ui.TableColumn, cell func(T, int)) *ui.TableElement[T, K] {
	return ui.Table(items, key, columns, cell).Style(s.FontSize(FontBody))
}
func GridView[T any, K comparable, V ui.ListValue[T]](items V, key func(T) K, minWidth, height float32, row func(T, ui.ListRow)) *ui.GridElement[T, K] {
	return ui.GridView(items, key, row).CellSize(minWidth, height).Style(s.FontSize(FontBody))
}
func Tree[T any, K comparable, V ui.ListValue[T]](roots V, key func(T) K, children func(T) []T, row func(T, ui.TreeRow)) *ui.TreeElement[T, K] {
	return ui.Tree(roots, key, children, row).Style(s.FontSize(FontBody))
}
