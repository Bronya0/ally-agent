// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func scrollAnchor(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	bounds, ok := tt.Find(label)
	if !ok {
		t.Fatalf("missing scroll anchor %q", label)
	}
	return bounds
}

func TestSettingsPaletteChangeKeepsScroll(t *testing.T) {
	a := settingsLayoutFixture()
	a.ready = true
	a.settings.Modules["settingsGeneral"] = settingsGeneralSection("外观")
	tt := ui.NewTester(a.view, 1000, 620)
	t.Cleanup(tt.Close)
	palette := locales.Text(palettes[paletteForest].name)
	anchor := locales.Text("欢迎页形象")
	top := scrollAnchor(t, tt, anchor).Y
	// Scroll from a row inside the viewport: at this height the palette row sits
	// on the bottom edge, and a wheel there lands outside the scroll area.
	tt.Scroll(scrollAnchor(t, tt, locales.Text("外观模式")).Center(), 0, 140)
	if top-scrollAnchor(t, tt, anchor).Y < 60 {
		t.Fatal("could not scroll the appearance form")
	}
	if err := tt.Click(palette); err != nil {
		t.Fatal(err)
	}
	if a.prefs.Palette != paletteForest {
		t.Fatal("the palette did not change")
	}
	if top-scrollAnchor(t, tt, anchor).Y < 60 {
		t.Fatal("changing the palette scrolled the appearance form back to the top")
	}
}

func TestSettingsAvatarChoiceIsImmediate(t *testing.T) {
	a := settingsLayoutFixture()
	a.ready = true
	a.settings.Modules["settingsGeneral"] = settingsGeneralSection("外观")
	tt := ui.NewTester(a.view, 1000, 620)
	t.Cleanup(tt.Close)
	tt.Scroll(scrollAnchor(t, tt, locales.Text("外观模式")).Center(), 0, 320)
	eye, whale := locales.Text("大眼睛"), locales.Text("大肥鱼")
	if err := tt.Click(eye); err != nil {
		t.Fatal(err)
	}
	if a.prefs.Avatar != "eye" || !tt.Checked(eye) || tt.Checked(whale) {
		t.Fatal("clicking the avatar did not select it on the mounted form")
	}
	tt.Key(0, ui.KeyRight)
	if a.prefs.Avatar != "whale" || tt.Checked(eye) || !tt.Checked(whale) {
		t.Fatal("the choice group did not update the avatar from the keyboard")
	}
}

func TestTaskPageServiceUpdateKeepsScroll(t *testing.T) {
	workspace := t.TempDir()
	a := &desktop{ready: true, page: "tasks", prefs: defaultPrefs(), tabs: []*conversation{{Workspace: workspace}}}
	for i := range 12 {
		id := fmt.Sprintf("Worker %02d", i+1)
		a.tasksF.data.change(func(d *taskViewData) {
			d.services = append(d.services, backend.ServiceInfo{ID: id, Name: id, Status: "running", Workspace: workspace})
		})
	}
	tt := ui.NewTester(a.view, 1000, 620)
	t.Cleanup(tt.Close)
	first := a.tasksF.data.peek().services[0].Name
	firstTop := scrollAnchor(t, tt, first).Y
	anchor := a.tasksF.data.peek().services[4].Name
	top := scrollAnchor(t, tt, anchor)
	tt.Scroll(top.Center(), 0, 170)
	if top.Y-scrollAnchor(t, tt, anchor).Y < 60 {
		t.Fatal("could not scroll the task list")
	}
	a.applyEvent("service:update", map[string]any{"service": map[string]any{"id": anchor, "name": anchor, "status": "stopped", "workspace": workspace}})
	tt.Frame()
	if !tt.HasExactText(locales.Text("已停止")) {
		t.Fatal("the service status did not update")
	}
	if top.Y-scrollAnchor(t, tt, anchor).Y < 60 {
		t.Fatal("updating a service scrolled the task list back to the top")
	}
	if err := tt.Click(locales.Text("全部")); err != nil {
		t.Fatal(err)
	}
	if a.tasksF.scope.Peek() != 1 || firstTop-scrollAnchor(t, tt, first).Y > 60 {
		t.Fatal("the All list inherited the workspace list's scroll position")
	}
}
