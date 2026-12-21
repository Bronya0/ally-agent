package uikit

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestTrayMenuReusableLabelsAndDisabledItems(t *testing.T) {
	open, choice := ui.NewSignal(true), -1
	entries := []TrayMenuEntry{
		{Key: "disabled", Label: "Unavailable", Disabled: true},
		{Key: "action", Label: "Perform action", SeparatorBefore: true},
	}
	w, h := TrayMenuInitialSize(len(entries), 1)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(TrayMenuTheme("").WithPreferences(c.Preferences()))

		TrayMenu(open, "Another application", entries, func(got int) { choice = got })
	}, float32(w), float32(h))
	if _, found := tt.AccessByRole(ui.RoleMenu, "Another application"); !found {
		t.Fatal("menu did not expose the caller's accessible name")
	}
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyEnter)
	if open.Peek() || choice != 1 {
		t.Fatalf("keyboard should skip disabled entry: open=%v choice=%d", open.Peek(), choice)
	}
}

func TestTrayMenuUsesThePanelAnchorWhenOpenedBeforeTheFirstFrame(t *testing.T) {
	entries := []TrayMenuEntry{{Key: "group", Label: "Group", Children: []TrayMenuEntry{{Key: "child", Label: "Child"}}}}
	width, height := TrayMenuInitialSize(len(entries), 0)
	reserve := trayMenuSubmenuWidth(entries)
	open := ui.NewSignal(true)
	tt := ui.NewTester(func() { TrayMenu(open, "Tray", entries, nil) }, float32(width)+reserve, float32(height))
	t.Cleanup(tt.Close)
	panel, ok := tt.Find("Tray")
	if !ok || panel.X < reserve {
		t.Fatalf("the main panel covered the space reserved for the submenu: %v", panel)
	}
}

func TestTrayMenuKeepsDistinctActionsWithDuplicateLabels(t *testing.T) {
	open, choice := ui.NewSignal(true), -1
	entries := []TrayMenuEntry{
		{Key: "first", Label: "Same workspace"},
		{Key: "second", Label: "Same workspace"},
	}
	tt := ui.NewTester(func() { TrayMenu(open, "Tray", entries, func(i int) { choice = i }) }, 300, 180)
	t.Cleanup(tt.Close)
	tt.Key(0, ui.KeyEnd)
	tt.Key(0, ui.KeyEnter)
	if open.Peek() || choice != 1 {
		t.Fatalf("the second identical label lost its action: open=%v choice=%d", open.Peek(), choice)
	}
}

func TestTrayChildSeparatorDoesNotShiftActionIndex(t *testing.T) {
	open, choice := ui.NewSignal(true), -1
	entries := []TrayMenuEntry{{Key: "group", Label: "Group", Children: []TrayMenuEntry{
		{Key: "first", Label: "First child"}, {Key: "second", Label: "Second child", SeparatorBefore: true},
	}}}
	tt := ui.NewTester(func() { TrayMenu(open, "Tray", entries, func(i int) { choice = i }) }, 400, 200)
	t.Cleanup(tt.Close)
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyRight)
	first, ok := tt.Find("First child")
	if !ok {
		t.Fatal("submenu not opened")
	}
	second, ok := tt.Find("Second child")
	if !ok || second.Y-first.Y <= trayMenuRowHeight {
		t.Fatalf("missing child separator: %+v %+v", first, second)
	}
	tt.Key(0, ui.KeyEnd)
	tt.Key(0, ui.KeyEnter)
	if choice != 2 {
		t.Fatalf("wrong child action index: %d", choice)
	}
}
