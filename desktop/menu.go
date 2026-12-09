// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"runtime"

	"github.com/egoist/mygo"
)

// appMenu replaces MyGo's default menu on macOS. Its File menu puts Close
// Window on Cmd+W, and a menu accelerator is handled before the window sees the
// press: Cmd+W closed the window instead of the tab. The item stays, one
// modifier up, and Cmd+W reaches the app's own shortcut.
func appMenu() *mygo.Menu {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{Role: mygo.RoleFileMenu, Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleClose, Accelerator: "Shift+Cmd+W"},
		}},
		{Role: mygo.RoleEditMenu},
		{Role: mygo.RoleViewMenu},
		{Role: mygo.RoleWindowMenu},
	})
}
