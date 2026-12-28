// SPDX-License-Identifier: GPL-3.0-only
package uikit

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"runtime"
)

// Confirmation belongs to a single window. Mount once and ask on the UI thread.
type Confirmation struct {
	pending *ui.Signal[*confirmationRequest]
}
type confirmationRequest struct {
	message, detail, cancel, action string
	done                            func(bool, error)
}

func (c *Confirmation) Mount() {
	if runtime.GOOS != "windows" {
		return
	}
	c.pending = ui.NewSignal[*confirmationRequest](nil)
	ui.DynamicOn(c.pending.Get, func(r *confirmationRequest) {
		if r == nil {
			return
		}
		open := ui.NewSignal(true)
		finish := func(yes bool) {
			if c.pending.Peek() != r {
				return
			}
			c.pending.Set(nil)
			r.done(yes, nil)
		}
		ui.Watch(open.Get, func(show, was bool) {
			if was && !show {
				finish(false)
			}
		})
		AlertDialog(open, r.message, r.detail, ui.AlertButton{Label: r.cancel}, ui.AlertButton{Label: r.action, Destructive: true, OnClick: func() { finish(true) }})
	})
}

func (c *Confirmation) Ask(parent *mygo.Window, title, message, detail, cancel, action string, done func(bool, error)) {
	if runtime.GOOS == "windows" {
		if c.pending == nil || c.pending.Peek() != nil {
			done(false, nil)
			return
		}
		c.pending.Set(&confirmationRequest{message, detail, cancel, action, done})
		return
	}
	go func() {
		result, err := mygo.Dialog.Message(mygo.MessageOptions{Parent: parent, Type: mygo.MessageWarning, Title: title, Message: message, Detail: detail, Buttons: []string{cancel, action}, CancelButton: 0, DestructiveButtons: []int{1}})
		parent.Update(func() { done(err == nil && result.Button == 1, err) })
	}()
}
