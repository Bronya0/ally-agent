// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestActiveFilePreviewTabFollowsSelection(t *testing.T) {
	root := t.TempDir()
	a := &desktop{ready: true, page: "chat", explorer: true, prefs: defaultPrefs(), tabs: []*conversation{{Workspace: root}}}
	first := &workspaceFile{Path: "one.md", Editor: emptyFileEditor()}
	second := &workspaceFile{Path: "two.md", Editor: emptyFileEditor()}
	a.installWorkspaceFile(editorScope{root: root}, first, nil, 0, nil)
	a.installWorkspaceFile(editorScope{root: root}, second, nil, 0, nil)

	tt := ui.NewTester(a.view, 1100, 650)
	t.Cleanup(tt.Close)
	label := func(file *workspaceFile) string { return locales.Text("文件标签 ") + file.Path }
	check := func(want *workspaceFile) {
		t.Helper()
		if got := a.activeFile(); got != want {
			t.Fatalf("active preview = %v, want %s", got, want.Path)
		}
		for _, file := range []*workspaceFile{first, second} {
			tab, found := tt.AccessByRole(ui.RoleTab, label(file))
			if !found || tab.Selected != (file == want) {
				t.Errorf("%s tab: found=%t selected=%t, want selected=%t", file.Path, found, tab.Selected, file == want)
			}
		}
	}
	check(second)
	if err := tt.Click(label(first)); err != nil {
		t.Fatal(err)
	}
	check(first)
}
