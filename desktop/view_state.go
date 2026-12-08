// SPDX-License-Identifier: GPL-3.0-only
package desktop

import "github.com/egoist/mygo/ui"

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
		if a.route.Peek() != next {
			a.route.Set(next)
			a.touchUI("header")
			a.touchUI("rail")
		}
	}
	a.syncVoiceRecordable()
	if a.win != nil {
		a.syncPluginHost()
	}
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
	if previous != next {
		if previous.palette != next.palette {
			a.touchUI("theme")
		}
		a.touchUI("header")
		a.touchUI("shell")
	}
}
