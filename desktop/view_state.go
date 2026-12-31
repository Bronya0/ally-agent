// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"maps"
	"slices"

	"github.com/egoist/mygo/ui"
)

// viewValue is the zero-value-friendly owner of a scalar Signal. Bind the
// control and derived views to this same value, not a copied form field.
type viewValue[T comparable] struct{ value *ui.Signal[T] }

func newViewValue[T comparable](value T) viewValue[T] {
	return viewValue[T]{value: ui.NewSignal(value)}
}

func (v *viewValue[T]) signal() *ui.Signal[T] {
	if v.value == nil {
		var zero T
		v.value = ui.NewSignal(zero)
	}
	return v.value
}

func (v *viewValue[T]) Get() T { return v.signal().Get() }
func (v *viewValue[T]) Peek() T {
	if v.value == nil {
		var zero T
		return zero
	}
	return v.value.Peek()
}
func (v *viewValue[T]) Set(value T) { v.signal().Set(value) }

// viewData owns an event-driven UI snapshot. Changing it and notifying its
// observers is one operation. Never modify slices or maps from a snapshot in
// place: replace or copy them when composing the next value.
type viewData[T any] struct {
	value *ui.Signal[T]
}

func (v *viewData[T]) signal() *ui.Signal[T] {
	if v.value == nil {
		var zero T
		v.value = ui.NewSignalFunc(zero, nil)
	}
	return v.value
}

func (v *viewData[T]) get() T { return v.signal().Get() }

func (v *viewData[T]) peek() T {
	if v.value == nil {
		var zero T
		return zero
	}
	return v.value.Peek()
}

func (v *viewData[T]) set(next T) { v.signal().Set(next) }

func (v *viewData[T]) change(update func(*T)) {
	next := v.peek()
	update(&next)
	v.set(next)
}

func (v *viewData[T]) show(build func(T)) {
	ui.Dynamic(func() { build(v.get()) })
}

// viewMap publishes changes to row state without exposing a mutable map.
// Setting a key to its zero value removes it.
type viewMap[K comparable, V comparable] struct{ data viewData[map[K]V] }

func (v *viewMap[K, V]) snapshot() map[K]V { return v.data.get() }
func (v *viewMap[K, V]) Get(key K) V       { return v.snapshot()[key] }
func (v *viewMap[K, V]) Peek(key K) V      { return v.data.peek()[key] }
func (v *viewMap[K, V]) Set(key K, value V) {
	previous := v.data.peek()
	if previous[key] == value {
		return
	}
	next := maps.Clone(previous)
	var zero V
	if value == zero {
		delete(next, key)
	} else {
		if next == nil {
			next = make(map[K]V)
		}
		next[key] = value
	}
	v.data.set(next)
}

func (a *desktop) viewRevision(area string) *ui.Signal[uint64] {
	if a.viewRevisions == nil {
		a.viewRevisions = make(map[string]*ui.Signal[uint64])
	}
	sig := a.viewRevisions[area]
	if sig == nil {
		sig = ui.NewSignal(uint64(0))
		a.viewRevisions[area] = sig
	}
	return sig
}

func (a *desktop) touchUI(area string) {
	if signal := a.viewRevisions[area]; signal != nil {
		signal.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (a *desktop) viewRegion(area string, build func()) {
	ui.DynamicOn(a.viewRevision(area).Get, func(uint64) { build() })
}

// Route identity excludes streaming data and form edits. Those publishers
// update mounted leaves; they never remount the current conversation.
type desktopRoute struct {
	ready              bool
	startupError, page string
	conversation       *conversation
	explorer           bool
	fullscreen         *mermaidFullscreen
}

func (a *desktop) routeSnapshot() desktopRoute {
	return desktopRoute{a.ready, a.startupError, a.page, a.current(), a.explorer, a.mermaidFullscreen}
}

func (a *desktop) publishRoute() {
	if a.mermaidFullscreen != nil && (a.page != "chat" || a.current() != a.mermaidFullscreen.conversation) {
		a.mermaidFullscreen = nil
	}
	if a.route != nil {
		next := a.routeSnapshot()
		previous := a.route.Peek()
		routeChanged := previous != next
		if previous.page != next.page {
			a.pageScroll, a.pagePane = nil, pagePane{}
		}
		// Tab membership and order can change while the same chat stays mounted.
		if !slices.Equal(a.viewTabs.peek(), a.tabs) {
			a.viewTabs.set(slices.Clone(a.tabs))
		}
		if routeChanged {
			a.route.Set(next)
			a.touchUI("rail")
		}
		// Tab membership and selection are bound inside the mounted strip.
		previous.conversation, next.conversation = nil, nil
		if previous != next {
			a.touchUI("header")
		}
	}
	a.syncVoiceRecordable()
	if a.win != nil {
		a.syncPluginHost()
	}
}

// setConversationBusy keeps the tab controls and sidebar status in sync whether
// the change comes from sending, a backend event, or failure to start a run.
func (a *desktop) setConversationBusy(t *conversation, busy bool) {
	if !busy {
		// A rejected StartChat never emits a terminal event. Its pending Esc
		// must expire here too, not cancel the next accepted run.
		t.CancelRequested, t.hardCancelRequested = false, false
	}
	if t.Busy == busy {
		return
	}
	t.Busy = busy
	t.publishActivity()
	t.publishFooter()
}

func (a *desktop) updateRegions(areas []string, fn func()) {
	a.win.Update(func() {
		fn()
		for _, area := range areas {
			a.touchUI(area)
		}
	})
}

type viewPreferences struct {
	top, expanded bool
	palette       palette
}

func (a *desktop) viewPrefsSnapshot() viewPreferences {
	return viewPreferences{a.prefs.TopNavigation, a.prefs.RailExpanded, a.currentPalette()}
}

func (a *desktop) publishViewPrefs() {
	if a.route == nil {
		return
	}
	previous, next := a.viewPrefs, a.viewPrefsSnapshot()
	a.viewPrefs = next
	if previous.palette != next.palette {
		a.touchUI("theme")
		a.touchUI("rail")
		a.touchUI("page-appearance")
		a.touchUI("models")
	}
	if previous != next {
		a.touchUI("header")
	}
	if previous.top != next.top || previous.expanded != next.expanded {
		a.touchUI("shell")
	}
}
