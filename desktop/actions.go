// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"reflect"
	"slices"
)

func (a *desktop) confirmAction(title, detail string, run func() error, after func()) {
	a.confirmation.Ask(a.win, "", title, detail, locales.Text("取消"), locales.Text("删除"), func(ok bool, err error) {
		if err != nil {
			a.notifyError(err.Error())
			return
		}
		if !ok {
			return
		}
		if run == nil {
			if after != nil {
				after()
			}
			return
		}
		go func() {
			if err := run(); err != nil {
				a.fail(err)
				return
			}
			if after != nil {
				a.win.Update(after)
			}
		}()
	})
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
	previous, done := a.reserveSessionWrites(ids...)
	go func() {
		defer close(done)
		waitSessionWrites(previous)
		deleted, failures := a.deleteWorkspaceSessions(ids, a.core.DeleteSession)
		list, revision, indexErr := a.core.SessionIndexSnapshot()
		a.win.Update(func() {
			if indexErr == nil {
				a.applySessionIndex(list, revision)
			}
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

// A slower worker may deliver an older index after a newer save.
func (a *desktop) applySessionIndex(list []backend.SessionIndexEntry, revision uint64) {
	if revision < a.sessionIndexRevision {
		return
	}
	a.sessionIndexRevision = revision
	a.setSessionIndex(list)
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
