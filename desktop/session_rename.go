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
	Open         surfaceState
	ID           string
	Title, Error viewValue[string]
	Busy         viewValue[bool]
	generation   uint64
}

func (a *desktop) openSessionRename(id, title string) {
	s := &a.sessionRename
	s.generation++
	s.ID = id
	s.Title.Set(title)
	s.Error.Set("")
	s.Busy.Set(false)
	s.Open.Set(true)
}

func (a *desktop) sessionRenameDialog() {
	s := &a.sessionRename
	a.modalCard(&s.Open, widthModalSmall, func() {
		modalTitle(locales.Text("重命名会话"), locales.Text("为这个会话设置一个容易识别的名称。"))
		uikit.InputSignal(s.Title.signal()).OnSubmit(a.submitSessionRename).Key("session-rename-title").Label(locales.Text("会话名称")).Style(mygostyle.Width(mygostyle.Fill)).AutoFocus().Disabled(s.Busy.Get)
		ui.DynamicOn(s.Error.Get, func(err string) { inlineError("session-rename-error", err) })
		modalActions(func() {
			flat(locales.Text("取消")).Disabled(s.Busy.Get).OnClick(func() { s.Open.Set(false) })
			primary(locales.Text("保存")).Disabled(func() bool { return s.Busy.Get() || strings.TrimSpace(s.Title.Get()) == "" }).OnClick(a.submitSessionRename)
		})
	})
}

func (a *desktop) submitSessionRename() {
	s := &a.sessionRename
	if a.core == nil || a.win == nil || !s.Open.Peek() || s.Busy.Peek() || a.sessionDeleting[s.ID] || strings.TrimSpace(s.Title.Peek()) == "" {
		return
	}
	id, title, generation := s.ID, strings.TrimSpace(s.Title.Peek()), s.generation
	s.Busy.Set(true)
	s.Error.Set("")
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
		a.updateRegions([]string{"rail", "header"}, func() {
			if s.generation == generation {
				s.Busy.Set(false)
				if err != nil {
					s.Error.Set(err.Error())
					return
				}
				s.Open.Set(false)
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
