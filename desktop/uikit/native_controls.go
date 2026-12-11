package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func Checkbox(checked *bool, label string) ui.Element {
	value, commit := Bind(checked)
	return ui.Checkbox(value, label).OnChange(commit).Style(s.FontSize(FontBody))
}

func CheckboxState(state *ui.CheckState, label string) ui.Element {
	value, commit := Bind(state)
	return ui.CheckboxState(value, label).OnChange(commit).Style(s.FontSize(FontBody))
}

func SearchField(value *string) *ui.TextInputElement {
	return SearchFieldStatus(value, FieldNormal)
}

func SearchFieldStatus(value *string, status FieldStatus) *ui.TextInputElement {
	sig, commit := Bind(value)
	return searchFieldSignal(sig, status).OnChange(commit)
}

func SearchFieldSignal(value *ui.Signal[string]) *ui.TextInputElement {
	return searchFieldSignal(value, FieldNormal)
}

func searchFieldSignal(value *ui.Signal[string], status FieldStatus) *ui.TextInputElement {
	field := ui.SearchField(value)
	InputChromeStatus(field.Element, status).Style(s.Height(ControlHeight))
	return field
}

func Slider(value *float64, lo, hi float64) ui.Element {
	sig, commit := Bind(value)
	return ui.Slider(sig, lo, hi).OnChange(commit)
}

func Progress(value float64) ui.Element { return ui.ProgressBar(value) }
