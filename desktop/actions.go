// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"reflect"
	"slices"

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
		if run != nil {
			if err = run(); err != nil {
				a.fail(err)
				return
			}
		}
		if after != nil {
			a.win.Update(after)
		}
	}()
}

func (a *desktop) deleteSession(id, label string) {
	a.confirmAction(locales.Text("删除会话"), label, nil, func() {
		a.deleteConfirmedSessions([]string{id}, func(deleted, failures []string) {
			a.forgetSessions(deleted)
			if len(failures) != 0 {
				a.notifyError(failures[0])
			}
		})
	})
}

// Drain old snapshots and block new ones for the target IDs until the deletion
// completes, so a pending draft write cannot recreate a deleted session.
func (a *desktop) deleteConfirmedSessions(ids []string, apply func(deleted, failures []string)) {
	if !a.beginSessionDeletion(ids) {
		return
	}
	previous, done := a.persistTail, make(chan struct{})
	a.persistTail = done
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		deleted, failures := a.deleteWorkspaceSessions(ids, a.core.DeleteSession)
		a.win.Update(func() {
			for _, id := range ids {
				delete(a.sessionDeleting, id)
			}
			apply(deleted, failures)
		})
	}()
}

func (a *desktop) beginSessionDeletion(ids []string) bool {
	if a.closing {
		return false
	}
	for _, id := range ids {
		if a.sessionDeleting[id] {
			return false
		}
	}
	if a.sessionDeleting == nil {
		a.sessionDeleting = make(map[string]bool)
	}
	for _, id := range ids {
		a.sessionDeleting[id] = true
	}
	if a.pendingSessionOpenID != "" && slices.Contains(ids, a.pendingSessionOpenID) {
		a.beginSessionNavigation()
	}
	return true
}

// forgetSessions drops every in-memory trace of deleted sessions and replaces
// their tabs with a fresh conversation that keeps the chosen model.
func (a *desktop) forgetSessions(ids []string) {
	if len(ids) == 0 {
		return
	}
	defer a.publishRoute()
	removed := make(map[string]bool, len(ids))
	for _, id := range ids {
		removed[id] = true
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
			next.ModelRef = modelIdentityCopy(t.ModelRef)
			a.replaceWorkspaceTabSession(i, next)
		}
	}
	a.setSessionIndex(slices.DeleteFunc(slices.Clone(a.sessions), func(entry backend.SessionIndexEntry) bool { return removed[entry.ID] }))
}

// setSessionIndex publishes the same index to history lookups and the mounted tree.
func (a *desktop) setSessionIndex(list []backend.SessionIndexEntry) {
	if reflect.DeepEqual(a.sessions, list) {
		return
	}
	railChanged := !sameRailSessionRows(a.sessions, list)
	a.sessions, a.sessRev = list, a.sessRev+1
	// The tree draws only names and order. Keep its rows and scroll state
	// mounted when a save updates timestamps/counts without moving a row.
	if railChanged {
		// A workspace that no longer has hidden sessions loses its inner scroller.
		for root := range a.railSessionLists {
			if len(a.workspaceSessionEntries(root)) <= railSessionBlockRows {
				delete(a.railSessionLists, root)
			}
		}
		a.touchUI("rail-workspace-tree")
	}
	if t := a.current(); t != nil && t.UI != nil && t.UI.SessionsOpen.Peek() {
		a.publishComposerPickers(t)
	}
}
