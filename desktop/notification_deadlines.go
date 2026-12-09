// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"github.com/egoist/mygo/ui"
	"time"
)

const allyNoticeDuration = 2 * time.Second

type queuedNotice struct {
	toast    ui.Toast
	deadline time.Time
}

func (a *desktop) mountNotices() {
	if a.noticeReady == nil {
		a.noticeReady = ui.NewSignal(a.noticeSequence)
	}
	ui.Watch(a.noticeReady.Get, func(_, _ uint64) { a.flushNotices(time.Now()) })
}

// Close against wall time even while native toast age is paused by hover.
func (a *desktop) flushNotices(now time.Time) {
	c := ui.Current()
	pending := a.notifications
	a.notifications = nil
	for _, item := range pending {
		if !now.Before(item.deadline) {
			continue
		}
		id := c.AddToast(item.toast)
		c.After(item.deadline.Sub(now), func() { c.CloseToast(id) })
	}
}
