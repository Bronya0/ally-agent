// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"strings"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	mygostyle "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type sessionRenameState struct {
	Open  bool
	ID    string
	Title string
	Error string
	Busy  bool
}

func (a *desktop) openSessionRename(id, title string) {
	defer a.touchUI("session-rename")
	a.sessionRename = sessionRenameState{Open: true, ID: id, Title: title}
}

func (a *desktop) sessionRenameDialog() {
	s := &a.sessionRename
	if !s.Open {
		return
	}

	a.modalCard(&s.Open, widthModalSmall, func() {
		modalTitle(locales.Text("重命名会话"), locales.Text("为这个会话设置一个容易识别的名称。"))

		valid := ui.NewSignal(strings.TrimSpace(s.Title) != "")
		uikit.Input(&s.Title).OnSubmit(a.submitSessionRename).OnChange(func() { valid.Set(strings.TrimSpace(s.Title) != "") }).Key("session-rename-title").Label(locales.Text("会话名称")).Style(mygostyle.Width(mygostyle.Fill)).AutoFocus().Disabled(s.Busy)
		inlineError("session-rename-error", s.Error)
		modalActions(func() {
			flat(locales.Text("取消")).Disabled(s.Busy).OnClick(func() { a.setSurface(&s.Open, false) })
			primary(locales.Text("保存")).Disabled(func() bool { return s.Busy || !valid.Get() }).OnClick(a.submitSessionRename)
		})
	})
}

func (a *desktop) submitSessionRename() {
	s := &a.sessionRename
	if s.Busy || a.sessionDeleting[s.ID] || strings.TrimSpace(s.Title) == "" {
		return
	}
	id, title := s.ID, strings.TrimSpace(s.Title)
	s.Busy, s.Error = true, ""
	a.touchUI("session-rename")
	previous, done := a.persistTail, make(chan struct{})
	a.persistTail = done
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		err := a.core.RenameSession(id, title)
		if err == nil {
			if list, loadErr := a.core.ListSessionIndex(); loadErr == nil {
				for _, entry := range list {
					if entry.ID == id {
						title = entry.Title
						break
					}
				}
			}
		}
		a.updateRegions([]string{"session-rename", "rail", "header"}, func() {
			if a.sessionRename.ID == id {
				a.sessionRename.Busy = false
				if err != nil {
					a.sessionRename.Error = err.Error()
					return
				}
				a.setSurface(&a.sessionRename.Open, false)
			} else if err != nil {
				a.notifyError(err.Error())
				return
			}
			known := a.openSessions[id]
			if known != nil {
				known.Title = title
			}
			for _, tab := range a.tabs {
				if tab.ID == id {
					tab.Title = title
					known = tab
				}
			}
			if known != nil && a.persistTail != done {
				// A snapshot queued while the rename was in flight still has
				// the previous title. Follow it with the current title.
				a.persist(known)
			}
			for i, entry := range a.sessions {
				if entry.ID == id {
					entries := slices.Clone(a.sessions)
					entries[i].Title = title
					a.setSessionIndex(entries)
					break
				}
			}
		})
	}()
}
