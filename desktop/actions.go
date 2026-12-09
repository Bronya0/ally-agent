// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"

	"github.com/egoist/mygo"
)

// confirmAction runs a destructive operation after a native confirmation
// dialog. Everything that deletes user data goes through here so the wording
// and the button order stay consistent. The title is the dialog's main
// instruction; the caption keeps the system's own name, because passing the same
// text there showed one sentence twice on Windows.
func (a *desktop) confirmAction(title, detail string, run func() error, after func()) {
	go func() {
		result, err := mygo.Dialog.Message(mygo.MessageOptions{Parent: a.win, Type: mygo.MessageWarning, Message: title, Detail: detail, Buttons: []string{locales.Text("取消"), locales.Text("删除")}, CancelButton: 0, DestructiveButtons: []int{1}})
		if err != nil {
			a.fail(err)
			return
		}
		if result.Button != 1 {
			return
		}
		if err = run(); err != nil {
			a.fail(err)
			return
		}
		a.win.Update(func() {
			if after != nil {
				after()
			}
		})
	}()
}

func (a *desktop) deleteSession(id, label string) {
	a.confirmAction(locales.Text("删除会话"), label, func() error { return a.core.DeleteSession(id) }, func() {
		a.forgetSessions([]string{id})
		a.reloadSessions()
	})
}

// forgetSessions drops every in-memory trace of deleted sessions and replaces
// their tabs with a fresh conversation that keeps the chosen model.
func (a *desktop) forgetSessions(ids []string) {
	defer a.publishRoute()
	for _, id := range ids {
		if t := a.openSessions[id]; t != nil {
			a.releaseAttachmentImages(t)
		}
		delete(a.openSessions, id)
		a.forgetAttachmentImageCache(id)
		a.releaseSessionHTMLPreviews(id)
		for i, t := range a.tabs {
			if t.ID != id {
				continue
			}
			a.releaseAttachmentImages(t)
			next := a.freshConversation(t.Workspace)
			next.Model, next.Reasoning = t.Model, t.Reasoning
			a.tabs[i] = next
		}
	}
}

// setSessionIndex publishes the same index to history lookups and the mounted tree.
func (a *desktop) setSessionIndex(list []backend.SessionIndexEntry) {
	a.sessions, a.sessRev = list, a.sessRev+1
	a.touchUI("rail-workspace-tree")
}

// reloadSessions refreshes the index the rail and the workspace menu read.
func (a *desktop) reloadSessions() {
	if a.core == nil || a.win == nil {
		// No backend and no window to report through: headless fixtures and the
		// window's first frames.
		return
	}
	go func() {
		list, err := a.core.ListSessionIndex()
		if err != nil {
			a.fail(err)
			return
		}
		a.win.Update(func() { a.setSessionIndex(list) })
	}()
}

func (a *desktop) deleteModel(model backend.ModelConfig) {
	id := modelIdentity(model)
	label := modelOption(model)
	var saved backend.ConfigState
	a.confirmAction(locales.Text("删除模型"), label, func() error {
		if err := a.core.DeleteNativeModel(id); err != nil {
			return err
		}
		var err error
		saved, err = a.core.GetConfig()
		return err
	}, func() {
		a.config = saved
		a.modelEdit = -1
		a.modelPrevious = nil
		a.modelDraft = backend.ModelConfig{}
		a.invalidateModelBalance(id)
		for _, t := range a.tabs {
			if t.Model == label {
				t.Model = ""
				t.Reasoning = "auto"
			}
		}
		for _, t := range a.openSessions {
			if t.Model == label {
				t.Model = ""
				t.Reasoning = "auto"
			}
		}
	})
}
