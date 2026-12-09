// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"strings"

	"github.com/egoist/mygo/ui"
)

func chatModelMenuLabel(option string) string {
	if option == "" {
		return locales.Text("选择模型")
	}
	return strings.ReplaceAll(option, " / ", " · ")
}

func (a *desktop) subagentModelMenuHeader(menu *ui.MenuParts, t *conversation, selected string, refresh func()) {
	uikit.MenuItem(menu, "follow-main-model", locales.Text("跟随主代理"), uikit.MenuItemOptions{
		Choice: true, Selected: t.SubagentModel == nil, Subtitle: chatModelMenuLabel(t.Model),
	}, a.secondaryInk()).KeepOpen().OnClick(func() { a.rememberSubagentModel(t, nil); refresh() })
	if t.SubagentModel == nil {
		return
	}
	if selected == "" {
		fieldNote(locales.Text("子代理模型已不存在，请重新选择或切回跟随主代理"), ui.Current().Theme().Warning)
		return
	}
	selection := *t.SubagentModel
	level := selection.ReasoningEffort
	if level == "" {
		level = "auto"
	}
	label := locales.Text("子代理思考强度")
	child := menu.Submenu()
	uikit.MenuItemOn(child.Trigger.Key("subagent-reasoning"), label, uikit.MenuItemOptions{Subtitle: chatModelMenuLabel(selected), Trailing: level}, a.secondaryInk())
	child.Popup(func(panel ui.Element) {
		uikit.MenuPanel(panel, uikit.MenuOptions{Width: 160, MaxHeight: 320})
		for _, option := range reasoningLevels {
			uikit.MenuItem(child, option, option, uikit.MenuItemOptions{Choice: true, Selected: level == option}, a.secondaryInk()).OnClick(func() {
				next := selection
				next.ReasoningEffort = option
				a.rememberSubagentModel(t, &next)
				refresh()
			})
		}
	})
}

func (a *desktop) selectSubagentModel(t *conversation, model backend.ModelConfig) {
	id := modelIdentity(model)
	if t.SubagentModel != nil && sameModelIdentity(t.SubagentModel.Model, id) {
		// Reselecting the same model can retry a failed default write without
		// losing this conversation's reasoning override.
		a.rememberSubagentModel(t, t.SubagentModel)
		return
	}
	level := model.ReasoningEffort
	if level == "" {
		level = "auto"
	}
	option := modelOption(model)
	a.prefs.RecentSubagentModels = rememberRecentModel(a.prefs.RecentSubagentModels, option)
	a.savePrefs()
	a.rememberSubagentModel(t, &backend.SubagentModelSelection{Model: id, ReasoningEffort: level})
}

// The pending write takes precedence for newly opened conversations, even if a
// different queued config operation publishes an older settings snapshot.
type subagentModelWrite struct {
	selection *backend.SubagentModelSelection
}

func (a *desktop) subagentModelDefault() *backend.SubagentModelSelection {
	if pending := a.pendingSubagentModel; pending != nil {
		return pending.selection
	}
	return a.config.LastSubagentModel
}

func (a *desktop) finishSubagentModelWrite(write *subagentModelWrite, err error) {
	if a.pendingSubagentModel == write {
		a.pendingSubagentModel = nil
	}
	if err != nil {
		a.notifyError(err.Error())
		return
	}
	a.config.LastSubagentModel = write.selection
}

func (a *desktop) rememberSubagentModel(t *conversation, selection *backend.SubagentModelSelection) {
	t.SubagentModel = selection
	if a.core == nil || a.win == nil {
		a.config.LastSubagentModel = selection
		return
	}
	write := &subagentModelWrite{selection: selection}
	a.pendingSubagentModel = write
	previous, done := a.configWriteSlot()
	go func() {
		defer close(done)
		waitConfigWrite(previous)
		err := a.core.SetNativeSubagentModel(selection)
		a.writeFailures.record("subagent model", err)
		a.win.Update(func() {
			a.finishSubagentModelWrite(write, err)
		})
	}()
}
