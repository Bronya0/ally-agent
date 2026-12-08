package uikit

import "github.com/egoist/mygo/ui"

// Bind adapts a form field to a MyGo signal. Call commit from the widget's
// OnChange before any dependent action. Widgets using a model that is changed
// independently should bind the model's signal directly instead.
func Bind[T comparable](field *T) (value *ui.Signal[T], commit func()) {
	if field == nil {
		var zero T
		return ui.NewSignal(zero), func() {}
	}
	value = ui.NewSignal(*field)
	return value, func() { *field = value.Peek() }
}
