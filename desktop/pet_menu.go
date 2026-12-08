// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/locales"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

// Checked and radio menu items reserve a leading mark column. Keep pet menu
// labels flush-left by drawing the check in the label's trailing column.
func (a *desktop) petContextMenu(m *ui.Menu) {
	m.Item(locales.Text("摸摸头")).OnClick(func() {
		a.petMenuAction(a.patPet)
	})
	m.Item(locales.Text("和我说句话")).OnClick(func() {
		a.petMenuAction(func() { a.sayPetChatter(time.Now(), true) })
	})
	m.Item(locales.Text("查看好感度")).OnClick(func() {
		a.petMenuAction(func() {
			score := a.prefs.Pet.Affection[a.prefs.Avatar].Points
			a.showPetBubble(fmt.Sprintf(locales.Text("我们的好感度是 %.3f / 10 星。"), float64(score)/1000), true)
		})
	})
	m.Separator()
	m.Submenu(locales.Text("宠物大小"), func(m *ui.Menu) {
		for _, option := range []struct {
			label string
			size  int
		}{{locales.Text("小"), 140}, {locales.Text("中"), 180}, {locales.Text("大"), 230}} {
			option := option
			checked := a.prefs.Pet.Size == option.size
			m.Item(petMenuCheckLabel(option.label, checked)).OnClick(func() {
				a.petMenuAction(func() { a.setPetSize(option.size) })
			})
		}
	})
	m.Item(petMenuCheckLabel(locales.Text("闲时说话"), !a.prefs.Pet.MuteChatter)).OnClick(func() {
		a.petMenuAction(func() { a.setPetChatter(a.prefs.Pet.MuteChatter) })
	})
	m.Separator()
	m.Item(locales.Text("打开主界面")).OnClick(func() {
		a.petMenuAction(a.showMainWindow)
	})
	m.Item(locales.Text("宠物设置")).OnClick(func() {
		a.petMenuAction(a.openPetSettings)
	})
	m.Item(locales.Text("关闭桌宠")).OnClick(func() {
		a.petMenuAction(func() { a.setPetEnabled(false) })
	})
}

const petMenuCheckTextWidth = 6

func petMenuCheckLabel(label string, checked bool) string {
	if !checked {
		return label
	}
	// Full-width spaces put each check mark in the same trailing column.
	spaces := max(0, petMenuCheckTextWidth-utf8.RuneCountInString(label))
	return label + strings.Repeat("\u3000", spaces) + "✓"
}

// Menu callbacks are evaluated while the pet view is being built. Queue
// window resizing/destruction through the main window instead of destroying
// the surface that is currently building its menu.
func (a *desktop) petMenuAction(action func()) {
	if a.win == nil {
		if !a.closing {
			action()
		}
		return
	}
	generation := a.pet.generation
	a.win.Update(func() {
		if !a.closing && a.pet.win != nil && a.pet.generation == generation {
			action()
		}
	})
}

func (a *desktop) openPetSettings() {
	if a.win == nil || !a.ready {
		return
	}
	a.settingsTab, a.settings.Tab = "通用", "通用"
	if a.settings.Modules == nil {
		a.settings.Modules = make(map[string]int)
	}
	a.settings.Modules["settingsGeneral"] = 0
	a.changePage("settings")
	a.showMainWindow()
}
