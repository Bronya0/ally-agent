// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSessionRenameDialogEditsTitleAndCancels(t *testing.T) {
	a := &desktop{sessionRename: sessionRenameState{Open: openedSurface(), ID: "session-1", Title: newViewValue("Old title")}}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.sessionRenameDialog()
	}, 600, 300)
	if err := tester.Click("会话名称"); err != nil {
		t.Fatal(err)
	}
	tester.Key(ui.Cmd, ui.KeyA)
	tester.Type("New title")
	if a.sessionRename.Title.Peek() != "New title" {
		t.Fatalf("title input = %q", a.sessionRename.Title.Peek())
	}
	if err := tester.Click("取消"); err != nil {
		t.Fatal(err)
	}
	if a.sessionRename.Open.Peek() {
		t.Fatal("cancel did not close rename dialog")
	}
}
