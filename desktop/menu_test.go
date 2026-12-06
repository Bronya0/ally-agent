// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"runtime"
	"testing"

	"github.com/egoist/mygo"
)

// A menu accelerator is handled before the window sees a key press, so a menu
// item on Cmd+W closes the window instead of the tab. The app menu must leave
// the key alone and keep Close Window one modifier up.
func TestAppMenuLeavesCmdWToTheWindow(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the application menu bar is macOS only")
	}
	m := appMenu()
	if m == nil {
		t.Fatal("no application menu")
	}
	var walk func(items []*mygo.MenuItem)
	walk = func(items []*mygo.MenuItem) {
		for _, it := range items {
			if it.Accelerator == "Cmd+W" || it.Accelerator == "CmdOrCtrl+W" {
				t.Fatalf("menu item %q takes Cmd+W before the window sees it", it.Label)
			}
			walk(it.Submenu)
		}
	}
	walk(m.Items())
	closeable := false
	for _, it := range m.Items()[1].Submenu {
		if it.Role == mygo.RoleClose && it.Accelerator == "Shift+Cmd+W" {
			closeable = true
		}
	}
	if !closeable {
		t.Fatal("Close Window lost its own shortcut")
	}
}
