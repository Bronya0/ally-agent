package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// FieldGroup arranges a caption above a compound control or several pieces
// (for example a combobox with a fetch action and an inline validation note).
// Give the interactive controls their individual accessible labels. For a
// single ordinary control, prefer FormField, whose caption focuses that input.
func FieldGroup(label string, body func()) ui.Element {
	return fieldGroup(label, false, body)
}

// RequiredFieldGroup preserves the form's required caption treatment for a
// compound control. The host validates the actual value before saving.
func RequiredFieldGroup(label string, body func()) ui.Element {
	return fieldGroup(label, true, body)
}

func fieldGroup(label string, required bool, body func()) ui.Element {
	return ui.Column().Style(s.Gap(GapTight)).Children(func() {
		if required {
			FieldLabelRequired(label)
		} else {
			FieldLabel(label)
		}
		body()
	})
}
