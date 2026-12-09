package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Dialog adds Ally's chrome to the headless native dialog. Keep it mounted;
// callers can update its content without re-opening the layer or losing focus.
// Dialogs stay opaque; only short-lived menus and popups use PopupTransition.
func Dialog(open *ui.Signal[bool], width float32, build func(ui.Element)) {
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		DialogBackdrop(backdrop)
		DialogPanel(panel, width)
		build(panel)
	})
}

// DialogBackdrop is also used by the full-window image preview.
func DialogBackdrop(backdrop ui.Element) {
	backdrop.Style(s.Background(s.RGBA(0, 0, 0, 0.48)))
}
