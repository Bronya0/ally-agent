// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	mygostyle "github.com/egoist/mygo/style"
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

		uikit.Input(&s.Title).OnSubmit(a.submitSessionRename).Key("session-rename-title").Label(locales.Text("会话名称")).Style(mygostyle.Width(mygostyle.Fill)).AutoFocus().Disabled(s.Busy)
		inlineError("session-rename-error", s.Error)
		modalActions(func() {
			flat(locales.Text("取消")).Disabled(s.Busy).OnClick(func() { a.setSurface(&s.Open, false) })
			primary(locales.Text("保存")).Disabled(s.Busy || strings.TrimSpace(s.Title) == "").OnClick(a.submitSessionRename)
		})
	})
}

func (a *desktop) submitSessionRename() {
	s := &a.sessionRename
	if s.Busy || strings.TrimSpace(s.Title) == "" {
		return
	}
	id, title := s.ID, strings.TrimSpace(s.Title)
	s.Busy, s.Error = true, ""
	go func() {
		err := a.core.RenameSession(id, title)
		a.updateRegions([]string{"session-rename", "rail", "header"}, func() {
			if a.sessionRename.ID != id {
				return
			}
			a.sessionRename.Busy = false
			if err != nil {
				a.sessionRename.Error = err.Error()
				return
			}
			for _, tab := range a.tabs {
				if tab.ID == id {
					tab.Title = title
				}
			}
			if tab := a.openSessions[id]; tab != nil {
				tab.Title = title
			}
			a.setSurface(&a.sessionRename.Open, false)
			a.touchUI("session-rename")
			a.reloadSessions()
		})
	}()
}
