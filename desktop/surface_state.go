// SPDX-License-Identifier: GPL-3.0-only
package desktop

import "github.com/egoist/mygo/ui"

// surfaceState is the single source for a native overlay's visibility. Its zero
// value is closed. Keep it in the overlay owner, not in the mounted view.
// Like the underlying signal, it is only read and written on the UI thread.
type surfaceState struct {
	viewValue[bool]
	ownerClosed bool
}

func openedSurface() surfaceState { return surfaceState{viewValue: newViewValue(true)} }

func (s *surfaceState) Set(show bool) {
	if s.Peek() == show {
		return
	}
	s.ownerClosed = !show
	s.viewValue.Set(show)
}

func (s *surfaceState) signal(onDismiss ...func()) *ui.Signal[bool] {
	value := s.viewValue.signal()
	if len(onDismiss) > 0 && onDismiss[0] != nil {
		// Native Escape/outside dismissal writes the signal directly. An owner
		// that explicitly closes does its own cleanup; do not run it twice.
		ui.Watch(value.Get, func(show, wasOpen bool) {
			if wasOpen && !show && !s.ownerClosed {
				onDismiss[0]()
			}
		})
	}
	return value
}
