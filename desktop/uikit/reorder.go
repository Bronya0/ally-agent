// SPDX-License-Identifier: GPL-3.0-only

package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var dragGripIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16" fill="currentColor"><circle cx="6" cy="3.5" r="1.2"/><circle cx="10" cy="3.5" r="1.2"/><circle cx="6" cy="8" r="1.2"/><circle cx="10" cy="8" r="1.2"/><circle cx="6" cy="12.5" r="1.2"/><circle cx="10" cy="12.5" r="1.2"/></svg>`))

// DragHandle is a compact native in-window drag source, separate from the
// row's interactive children. The payload should be an opaque row identity,
// not the row contents; only the grip is drawn in the drag preview.
func DragHandle(key, label string, payload any, ink ...s.Color) ui.Element {
	return IconButtonOn(ui.Box().Key(key).Drag(payload).Focusable(), label, dragGripIcon,
		IconButtonMinHit, 16, IconQuiet, ink...).Style(s.Cursor(s.CursorGrab), s.Pressed(s.Cursor(s.CursorGrabbing)), s.NoShrink(true))
}
