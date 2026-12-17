package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"fmt"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"path/filepath"
	"testing"
)

func TestHistoryWorkspaceAlwaysCreatesNewTab(t *testing.T) {
	a := &desktop{tabs: []*conversation{{ID: "existing", Workspace: `C:\work\cam`}, {ID: "other", Workspace: `C:\other\cam`}}, active: 1}
	for _, root := range []string{`C:\work\cam`, `C:\work\cam`, `C:\other\cam`} {
		before := len(a.tabs)
		a.openWorkspaceEntry(root)
		if len(a.tabs) != before+1 || a.active != before {
			t.Fatal("history reused an existing tab")
		}
		added := a.tabs[a.active]
		if added.Workspace != root {
			t.Fatal("history opened wrong workspace")
		}
		for _, old := range a.tabs[:before] {
			if old.ID == added.ID {
				t.Fatal("history reused an existing session")
			}
		}
	}
	if a.tabs[0].ID != "existing" || a.tabs[1].ID != "other" {
		t.Fatal("existing tabs changed")
	}
}

func TestWorkspaceMenuOpensToLeftAndDistinguishesSameNames(t *testing.T) {
	a := &desktop{sessions: []backend.SessionIndexEntry{{Workspace: "C:/work/cam"}, {Workspace: "C:/other/cam"}, {Workspace: "C:/work/cam"}}}
	tt := ui.NewTester(func() {
		ui.Box().Style(s.Position(s.Absolute), s.Left(500), s.Top(10)).Children(func() {

			a.workspaceHistoryMenu(ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 6}, func(b ui.Element) {

				b.Style(s.Width(30), s.Height(30)).Label("add")
			})
		})
	}, 600, 500)
	if err := tt.Click("add"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	panel, ok := tt.Find("工作区历史菜单")
	if !ok {
		t.Fatal("missing menu")
	}
	if panel.X >= 500 || panel.X+panel.W > 531 {
		t.Fatalf("menu should open left of anchor: %v", panel)
	}
	for _, root := range []string{"C:/work/cam", "C:/other/cam"} {
		if _, ok := tt.Find("打开工作区 " + root); !ok {
			t.Fatal("same-name workspace missing: " + root)
		}
	}
	if err := tt.Click("打开工作区 C:/other/cam"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("临时工作区") || len(a.tabs) != 1 || a.tabs[0].Workspace != "C:/other/cam" {
		t.Fatal("history selected wrong path or did not close")
	}
}

// The history rows carry the rail's delete action. The row itself opens the
// workspace, so the press on its delete button must reach that button alone.
func TestWorkspaceMenuDeleteDoesNotOpenTheWorkspace(t *testing.T) {
	a := &desktop{sessions: []backend.SessionIndexEntry{{Workspace: "C:/work/cam"}}}
	tt := ui.NewTester(func() {
		ui.Box().Style(s.Position(s.Absolute), s.Left(500), s.Top(10)).Children(func() {

			a.workspaceHistoryMenu(ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 6}, func(b ui.Element) {

				b.Style(s.Width(30), s.Height(30)).Label("add")
			})
		})
	}, 600, 500)
	if err := tt.Click("add"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	row, ok := tt.Find("打开工作区 C:/work/cam")
	if !ok {
		t.Fatalf("missing row: %v", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	tt.Frame()
	del, ok := tt.Find(locales.Text(workspaceDeleteHint))
	if !ok {
		t.Fatalf("history row has no delete action: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: del.X + del.W/2, Y: del.Y + del.H/2})
	tt.Frame()
	if len(a.tabs) != 0 {
		t.Fatalf("the delete action opened the workspace: %v", a.tabs)
	}
}

// The add button in the header and the plus beside the last tab open the same
// menu. A press that switches entries has to leave one panel up: built from
// inside each entry, the panel of the first one came out closing while the
// second went up in the same frame, two panels and two nodes of one key.
func TestWorkspaceMenuSwitchesEntryWithoutTwoPanels(t *testing.T) {
	a := &desktop{
		ready:    true,
		page:     "chat",
		prefs:    defaultPrefs(),
		tabs:     []*conversation{{ID: "first", Workspace: "work"}},
		sessions: []backend.SessionIndexEntry{{Workspace: "work"}},
	}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.DisableAnimations()
		a.view()
	}, 900, 620) // Use the real window minimum so the home composer cannot overlap the header.
	t.Cleanup(tt.Close)

	if err := tt.Click("打开工作区历史"); err != nil {
		t.Fatalf("the plus beside the last tab: %v", err)
	}
	tt.Frame()
	if _, ok := tt.Find("工作区历史菜单"); !ok {
		t.Fatalf("no menu under the plus: %v", tt.Texts())
	}

	// Straight onto the other entry: the menu moves there, one panel and no
	// duplicate key (a strict Tester panics on one).
	if err := tt.Click("添加工作区"); err != nil {
		t.Fatalf("the header's add button: %v", err)
	}
	tt.Frame()
	count := 0
	for _, text := range tt.Texts() {
		if text == "工作区历史菜单" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("switching triggers left %d menus visible: %v", count, tt.Texts())
	}
	if _, ok := tt.Find("工作区历史菜单"); !ok {
		t.Fatalf("no menu under the add button: %v", tt.Texts())
	}
}

func TestLongWorkspaceHistoryScrollsToOlderEntries(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	root := t.TempDir()
	for i := range 18 {
		a.prefs.RecentWorkspaces = append(a.prefs.RecentWorkspaces, filepath.Join(root, fmt.Sprintf("workspace-%d", i)))
	}
	older := a.workspaceHistoryRoots()[17]
	label := locales.Text("打开工作区 ") + older
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		a.workspaceHistoryMenu(ui.Placement{Side: ui.SideBottom}, func(b ui.Element) {
			b.Style(s.Width(40), s.Height(30)).Label("history")
		})
	}, 700, 780)
	t.Cleanup(tt.Close)
	if err := tt.Click("history"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(label); err == nil {
		t.Fatal("old entries should scroll instead of extending the menu")
	}
	panel, ok := tt.Find(locales.Text("工作区历史菜单"))
	if !ok {
		t.Fatal("missing workspace history menu")
	}
	tt.Scroll(panel.Center(), 0, 600)
	tt.Advance(uikit.OverlayDuration)
	if err := tt.Click(label); err != nil {
		t.Fatalf("cannot reach older entry after scrolling: %v", err)
	}
	if a.current() == nil || a.current().Workspace != older {
		t.Fatal("scrolled history opened the wrong workspace")
	}
}
