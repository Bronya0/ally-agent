package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestWorkspaceHistoryMergesVisitsAndLegacySessions(t *testing.T) {
	root := t.TempDir()
	visited := filepath.Join(root, "visited")
	if err := os.Mkdir(visited, 0700); err != nil {
		t.Fatal(err)
	}
	newerSession := filepath.Join(root, "newer-session")
	legacy := filepath.Join(root, "legacy")
	temporary := filepath.Join(root, "ally-temp-test")
	sessions := []backend.SessionIndexEntry{
		{Workspace: newerSession, UpdatedAt: 200},
		{Workspace: strings.ToUpper(visited), UpdatedAt: 100},
		{Workspace: legacy, UpdatedAt: 50},
		{Workspace: temporary, UpdatedAt: 20},
		{Workspace: filepath.Join(legacy, "."), UpdatedAt: 10},
	}
	recent := []string{visited, temporary, "", strings.ToUpper(visited)}
	want := []string{visited, newerSession, legacy}
	if got := workspaceHistoryRoots(recent, sessions); !reflect.DeepEqual(got, want) {
		t.Fatalf("history=%v, want %v", got, want)
	}
	if got := startupWorkspace(recent, sessions, "fallback"); got != visited {
		t.Fatalf("startup ignored recent visit: %q", got)
	}
}

func TestHiddenWorkspaceStaysHiddenAfterSessionIndexChanges(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()
	a := &desktop{prefs: defaultPrefs()}
	a.sessions = []backend.SessionIndexEntry{{ID: "first", Workspace: root}, {ID: "other", Workspace: other}}
	a.sessRev++
	if got := a.workspaceHistoryRoots(); len(got) != 2 {
		t.Fatalf("initial roots = %v", got)
	}
	a.hideWorkspaceVisit(root)
	if got := a.workspaceHistoryRoots(); !reflect.DeepEqual(got, []string{other}) {
		t.Fatalf("hidden roots = %v", got)
	}
	a.sessions = append(a.sessions, backend.SessionIndexEntry{ID: "new", Workspace: root})
	a.sessRev++
	if got := a.workspaceHistoryRoots(); !reflect.DeepEqual(got, []string{other}) {
		t.Fatalf("index update revealed hidden workspace: %v", got)
	}
	a.showWorkspaceVisit(root)
	if got := a.workspaceHistoryRoots(); !reflect.DeepEqual(got, []string{root, other}) {
		t.Fatalf("reopened roots = %v", got)
	}
}

// A workspace's row folds its sessions open and shut; the plus beside it is
// what opens a session there, so clicking the row never spawns tabs.
func TestRailWorkspaceGroupFoldsAndOpensSession(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project")
	a := &desktop{prefs: defaultPrefs(), page: "models"}
	a.prefs.RailExpanded = true
	a.prefs.RecentWorkspaces = []string{root}
	a.sessions = []backend.SessionIndexEntry{{ID: "s1", Workspace: root, Title: "first"}}
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(240)).Children(func() { a.viewRegion("rail", a.railBody) })
	}, 300, 600)
	t.Cleanup(tt.Close)
	label := workspaceLabel(root)
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	if len(a.tabs) != 0 {
		t.Fatalf("clicking a workspace row opened a tab: %d", len(a.tabs))
	}
	if !a.railGroupOpen(root) {
		t.Fatal("clicking the row did not fold the workspace open")
	}
	if _, ok := tt.Find("first"); !ok {
		t.Fatalf("an open workspace shows no sessions: %v", tt.Texts())
	}
	section := locales.Text("工作区")
	if err := tt.Click(section); err != nil {
		t.Fatal(err)
	}
	if tt.HasExactText(label) || tt.HasExactText("first") {
		t.Fatal("closing the workspace section did not hide the workspace tree")
	}
	if err := tt.Click(section); err != nil {
		t.Fatal(err)
	}
	if !tt.HasExactText("first") {
		t.Fatal("reopening the workspace section did not restore the open workspace")
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	if a.railGroupOpen(root) {
		t.Fatal("the second click did not fold the workspace shut")
	}
	if _, ok := tt.Find("first"); ok {
		t.Fatal("a folded workspace still lists its sessions")
	}
	if err := tt.Click(section); err != nil {
		t.Fatal(err)
	}
	search := locales.Text("搜索") + " · " + section
	if err := tt.Click(search); err != nil {
		t.Fatal(err)
	}
	// Search opens a collapsed section and temporarily reveals matching
	// sessions. Editing the filter must not unmount its focused input.
	tt.Type("fir")
	tt.Type("st")
	if a.railWSSearch.query.Peek() != "first" || !tt.HasExactText("first") {
		t.Fatal("typing into workspace search did not reveal the matching session")
	}
	if err := tt.Click(search); err != nil {
		t.Fatal(err)
	}
	if tt.HasExactText("first") {
		t.Fatal("closing search did not restore the folded workspace")
	}
	// The plus beside the name is what opens a session in that workspace.
	row, ok := tt.Find(label)
	if !ok {
		t.Fatalf("missing workspace row: %v", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	tt.Frame()
	if err := tt.Click("新建会话"); err != nil {
		t.Fatalf("the workspace's new-session action: %v", err)
	}
	if len(a.tabs) != 1 || !sameWorkspace(a.current().Workspace, root) {
		t.Fatalf("new session opened elsewhere: tabs=%d", len(a.tabs))
	}
	a.setSessionIndex([]backend.SessionIndexEntry{{ID: "s1", Workspace: root, Title: "new title"}})
	tt.Frame()
	if !tt.HasExactText("new title") || tt.HasExactText("first") {
		t.Fatal("the mounted history did not pick up a fresh session index")
	}
	a.hideWorkspaceVisit(root)
	tt.Frame()
	if tt.HasExactText(label) {
		t.Fatal("a removed workspace remained in the tree")
	}
}

// The tree lists workspaces in visit order, the workspace looked at last first,
// and a query narrows it by workspace name or session title.
func TestRailTreeKeepsVisitOrderAndFilters(t *testing.T) {
	root := t.TempDir()
	alpha, zeta := filepath.Join(root, "alpha"), filepath.Join(root, "zeta")
	a := &desktop{prefs: defaultPrefs(), tabs: []*conversation{{ID: "a", Workspace: alpha}, {ID: "z", Workspace: zeta}}}
	a.activateTab(0)
	a.activateTab(1)
	workspaceRows := func() []string {
		var roots []string
		for _, group := range a.railGroups(a.railTreeKey()).groups {
			roots = append(roots, group.root)
		}
		return roots
	}
	if got := workspaceRows(); !reflect.DeepEqual(got, []string{zeta, alpha}) {
		t.Fatalf("tree order=%v, want the last visit first", got)
	}
	a.prefs.RailGroupOpen = map[string]bool{workspaceKey(zeta): false}
	a.sessions = []backend.SessionIndexEntry{{ID: "z1", Workspace: zeta, Title: "result"}}
	a.sessRev++
	a.railWSSearch = railSearchState{open: true, query: newViewValue("ZET")}
	groups := a.railGroups(a.railTreeKey()).groups
	if len(groups) != 1 || !sameWorkspace(groups[0].root, zeta) {
		t.Fatalf("filtered groups=%v", groups)
	}
	tt := ui.NewTester(a.railWorkspaces, 250, 330)
	defer tt.Close()
	if !tt.HasExactText("result") || a.railGroupOpen(zeta) {
		t.Fatal("search must reveal matching sessions without changing the saved fold state")
	}
}

func TestWorkspaceMenuIncludesEmptyOpenedWorkspaceAndUpdatesOrder(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	a := &desktop{prefs: defaultPrefs()}
	a.newConversation(first)
	a.newConversation(second)
	if len(a.sessions) != 0 || !reflect.DeepEqual(a.workspaceHistoryRoots(), []string{second, first}) {
		t.Fatal("opening empty workspaces did not immediately update history")
	}
	a.activateTab(0)
	if !reflect.DeepEqual(a.workspaceHistoryRoots(), []string{first, second}) {
		t.Fatal("switching to an existing tab did not invalidate cached history order")
	}
	revision := a.workspaceVisitsRev
	a.activateTab(0)
	if a.workspaceVisitsRev != revision {
		t.Fatal("reselecting the latest workspace requested another history save")
	}
	tt := ui.NewTester(func() {
		ui.Box().Children(func() {

			a.workspaceHistoryMenu(ui.Placement{Side: ui.SideBottom, Align: s.End, Offset: 6}, func(b ui.Element) {

				b.Style(s.Width(30), s.Height(30)).Label("add")
			})
		})
	}, 700, 500)
	if err := tt.Click("add"); err != nil {
		t.Fatal(err)
	}
	top, ok := tt.Find("打开工作区 " + first)
	next, found := tt.Find("打开工作区 " + second)
	if !ok || !found || top.Y >= next.Y {
		t.Fatal("workspace menu did not display empty workspaces in visit order")
	}
	// A later session-index refresh must not override explicit visit order.
	a.setSessionIndex([]backend.SessionIndexEntry{{Workspace: second, UpdatedAt: time.Now().UnixMilli()}})
	if !reflect.DeepEqual(a.workspaceHistoryRoots(), []string{first, second}) {
		t.Fatal("session save overrode workspace visit order")
	}
	a.hideWorkspaceVisit(first)
	tt.Frame()
	_, removed := tt.Find("打开工作区 " + first)
	_, remaining := tt.Find("打开工作区 " + second)
	if removed || !remaining {
		t.Fatalf("open menu did not follow workspace removal: %v", tt.Texts())
	}
}

func TestWorkspaceVisitsPersistWithoutConversationAndCanBeForgotten(t *testing.T) {
	data := t.TempDir()
	t.Setenv("ALLY_DATA_DIR", data)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	first, second := t.TempDir(), t.TempDir()
	a := &desktop{core: backend.NewApp(), prefs: defaultPrefs()}
	a.newConversation(first)
	a.newConversation(second)
	a.activateTab(0)
	waitPrefs := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := waitWindowWrites(ctx, []<-chan struct{}{a.prefsSaveTail}, &a.writeFailures); err != nil {
			t.Fatal(err)
		}
	}
	waitPrefs()
	reloaded := readPrefs(a.prefsPath())
	if !reflect.DeepEqual(reloaded.RecentWorkspaces, []string{first, second}) {
		t.Fatalf("persisted visits=%v", reloaded.RecentWorkspaces)
	}
	if len(a.sessions) != 0 || startupWorkspace(reloaded.RecentWorkspaces, nil, "fallback") != first {
		t.Fatal("empty workspace could not be restored without conversation records")
	}
	// Removing a history-only workspace goes through the confirmation dialog, which
	// cannot run here, so the step it guards is exercised on its own: the visit is
	// forgotten, the cache is invalidated and the removal survives a restart.
	a.hideWorkspaceVisit(first)
	if !reflect.DeepEqual(a.workspaceHistoryRoots(), []string{second}) {
		t.Fatal("forgetting a workspace did not invalidate the history cache")
	}
	waitPrefs()
	if got := readPrefs(a.prefsPath()).RecentWorkspaces; !reflect.DeepEqual(got, []string{second}) {
		t.Fatalf("forgotten workspace returned after restart: %v", got)
	}
}

func TestWorkspaceVisitsAreBoundedAndExcludeTemporary(t *testing.T) {
	a := &desktop{}
	root := t.TempDir()
	for i := 0; i < maxRecentWorkspaces+5; i++ {
		a.rememberWorkspace(filepath.Join(root, fmt.Sprint(i)))
	}
	if len(a.prefs.RecentWorkspaces) != maxRecentWorkspaces {
		t.Fatal("workspace visits grew past their retained limit")
	}
	revision := a.workspaceVisitsRev
	a.rememberWorkspace(filepath.Join(root, "ally-temp-test"))
	a.rememberWorkspace("")
	if a.workspaceVisitsRev != revision {
		t.Fatal("temporary workspace was recorded in permanent history")
	}
}

// A session the backend refuses to delete is running or compacting. Forgetting it
// anyway blanked a tab whose transcript still exists on disk, and the run's later
// events had no tab left to report into.
func TestWorkspaceRemovalKeepsSessionsItCouldNotDelete(t *testing.T) {
	root := `C:\work\cam`
	running := &conversation{ID: "running", Workspace: root, Messages: []map[string]any{{"role": "user", "content": "还在跑"}}}
	saved := &conversation{ID: "saved", Workspace: root, Messages: []map[string]any{{"role": "user", "content": "旧的"}}}
	a := &desktop{
		tabs:         []*conversation{running, saved},
		openSessions: map[string]*conversation{"running": running, "saved": saved},
	}

	deleted, failures := a.deleteWorkspaceSessions([]string{"running", "saved"}, func(id string) error {
		if id == "running" {
			return errors.New("session is running")
		}
		return nil
	})
	if !reflect.DeepEqual(deleted, []string{"saved"}) || len(failures) != 1 {
		t.Fatalf("deleted=%v failures=%v", deleted, failures)
	}

	a.applyWorkspaceRemoval(root, deleted, failures)

	if a.tabs[0] != running || len(a.tabs[0].Messages) != 1 {
		t.Fatal("a session that could not be deleted lost its tab")
	}
	if a.openSessions["running"] == nil {
		t.Fatal("a session that could not be deleted left the open set")
	}
	if a.tabs[1].ID == "saved" || len(a.tabs[1].Messages) != 0 {
		t.Fatal("the deleted session kept its transcript")
	}
	// The workspace still holds a session, so its entry has to stay.
	if a.workspaceHidden(root) {
		t.Fatal("a partly deleted workspace was dropped from the history")
	}
}

// Deleting the history of the workspace in use has to stick: activating its tab
// records the visit again, which used to put the entry straight back.
func TestDeletedWorkspaceStaysOutWhileItsTabIsOpen(t *testing.T) {
	t.Setenv("ALLY_DATA_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	a := &desktop{core: backend.NewApp(), prefs: defaultPrefs()}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := waitWindowWrites(ctx, []<-chan struct{}{a.prefsSaveTail}, &a.writeFailures); err != nil {
			t.Error(err)
		}
	})
	root := t.TempDir()
	a.newConversation(root)
	if got := a.workspaceHistoryRoots(); len(got) != 1 {
		t.Fatalf("opening a workspace recorded %v, want one entry", got)
	}

	a.hideWorkspaceVisit(root)
	a.activateTab(a.active)
	if got := a.workspaceHistoryRoots(); len(got) != 0 {
		t.Fatalf("the deleted workspace came back as %v", got)
	}

	// Adding it again is what brings it back.
	a.showWorkspaceVisit(root)
	a.activateTab(a.active)
	if got := a.workspaceHistoryRoots(); len(got) != 1 {
		t.Fatalf("adding the workspace again left %v", got)
	}
}

// Opening a session shows the group it belongs to, even when that workspace was
// folded shut the last time the tree was used.
func TestRailOpensTheGroupOfTheOpenSession(t *testing.T) {
	root := t.TempDir()
	a := &desktop{prefs: defaultPrefs(), tabs: []*conversation{{ID: "s", Workspace: root}}}
	a.prefs.RailGroupOpen = map[string]bool{workspaceKey(root): false}
	a.activateTab(0)
	if !a.railGroupOpen(root) {
		t.Fatal("opening a session left its workspace folded")
	}
}

// A workspace row's delete action floats over the row that folds it on a press.
// The press has to reach the action alone: deleting history must not also fold
// the group it was listing.
func TestRailWorkspaceDeleteDoesNotFoldTheGroup(t *testing.T) {
	root := t.TempDir()
	a := &desktop{prefs: defaultPrefs()}
	a.prefs.RailWidth, a.prefs.RailExpanded, a.prefs.RailWorkspaceOpen = 230, true, true
	a.prefs.RecentWorkspaces = []string{root}
	a.prefs.RailGroupOpen = map[string]bool{workspaceKey(root): true}
	a.sessions = []backend.SessionIndexEntry{{ID: "one", Workspace: root, Title: "one"}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.viewRegion("rail", a.railBody) })
	}, 500, 700)
	tt.SetPreferences(ui.Preferences{TextScale: 1})
	tt.Frame()
	row, ok := tt.Find(workspaceLabel(root))
	if !ok {
		t.Fatalf("no workspace row: %v", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	tt.Frame()
	del, ok := tt.Find(locales.Text(workspaceDeleteHint))
	if !ok {
		t.Fatalf("the row has no delete action: %v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: del.X + del.W/2, Y: del.Y + del.H/2})
	tt.Frame()
	if open, ok := a.prefs.RailGroupOpen[workspaceKey(root)]; ok && !open {
		t.Fatal("the delete action folded the group")
	}
}

func TestWorkspaceHistoryListsSavedSessionWithEquivalentPathSpelling(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "Ally Project")
	neighbor := filepath.Join(root, "Ally Project Copy")
	for _, path := range []string{project, neighbor} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	a := &desktop{prefs: defaultPrefs(), page: "chat"}
	a.rememberWorkspace(project)
	a.setSessionIndex([]backend.SessionIndexEntry{
		{ID: "project-chat", Workspace: project + string(filepath.Separator), Title: "Project conversation"},
		{ID: "neighbor-chat", Workspace: neighbor, Title: "Other workspace conversation"},
	})
	if got := a.workspaceHistoryRoots(); !reflect.DeepEqual(got, []string{project, neighbor}) {
		t.Fatalf("workspace rows = %q", got)
	}
	if got := startupWorkspace(a.prefs.RecentWorkspaces, a.sessions, ""); got != project {
		t.Fatalf("restored workspace = %q, want %q", got, project)
	}
	sessions := a.workspaceSessionEntries(project)
	if len(sessions) != 1 || sessions[0].ID != "project-chat" {
		t.Fatalf("saved sessions for restored workspace = %#v", sessions)
	}
}

func TestRailFoldKeepsHoveredActions(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project")
	for _, section := range []bool{true, false} {
		label, action := workspaceLabel(root), locales.Text(workspaceDeleteHint)
		if section {
			label, action = locales.Text("工作区"), locales.Text("添加工作区")
		}
		t.Run(label, func(t *testing.T) {
			a := &desktop{prefs: defaultPrefs()}
			a.prefs.RecentWorkspaces = []string{root}
			a.prefs.RailGroupOpen = map[string]bool{workspaceKey(root): true}
			for i := range railSessionBlockRows + 1 {
				id := fmt.Sprintf("chat-%d", i)
				a.sessions = append(a.sessions, backend.SessionIndexEntry{ID: id, Workspace: root, Title: id})
			}
			tt := ui.NewTester(a.railBody, 250, 640)
			defer tt.Close()
			if err := tt.Hover(label); err != nil {
				t.Fatal(err)
			}
			tt.Advance(200 * time.Millisecond)
			target, ok := tt.Find(action)
			if !ok || tt.Animating() {
				t.Fatal("hover did not settle")
			}
			for range 2 {
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
				if button, ok := tt.AccessByRole(ui.RoleButton, action); !ok || button.Disabled || tt.Animating() {
					t.Error("fold hid the hovered action or replayed its transition")
				}
				if current, ok := tt.Find(action); !ok || !current.Contains(target.Center()) {
					t.Error("fold moved the action away from its previous click target")
				}
				tt.Advance(200 * time.Millisecond)
			}
		})
	}
}

func TestRailSessionCountKeepsWorkspaceActions(t *testing.T) {
	root := t.TempDir()
	a := &desktop{prefs: defaultPrefs()}
	a.prefs.RecentWorkspaces = []string{root}
	a.prefs.RailGroupOpen = map[string]bool{workspaceKey(root): true}
	var sessions []backend.SessionIndexEntry
	for i := range railSessionBlockRows + 1 {
		id := fmt.Sprintf("chat-%d", i)
		sessions = append(sessions, backend.SessionIndexEntry{ID: id, Workspace: root, Title: id})
	}
	a.setSessionIndex(sessions[:railSessionBlockRows])
	tt := ui.NewTester(a.railWorkspaces, 250, 330)
	defer tt.Close()
	if err := tt.Hover(workspaceLabel(root)); err != nil {
		t.Fatal(err)
	}
	label := locales.Text(workspaceDeleteHint)
	before, ok := tt.Find(label)
	if !ok {
		t.Fatal("missing delete action")
	}
	for _, count := range []int{len(sessions), railSessionBlockRows} {
		a.setSessionIndex(sessions[:count])
		tt.Frame()
		if after, ok := tt.Find(label); !ok || !after.Contains(before.Center()) {
			t.Fatalf("session count %d moved the delete click target", count)
		}
		if _, shown := tt.Find(locales.Text("更多会话")); shown != (count > railSessionBlockRows) {
			t.Fatalf("unexpected More visibility at %d sessions", count)
		}
	}
}

func TestRailMoreGlidesOneBlock(t *testing.T) {
	root := t.TempDir()
	a := &desktop{prefs: defaultPrefs()}
	a.prefs.RailWorkspaceOpen = true
	a.prefs.RecentWorkspaces = []string{root}
	a.prefs.RailGroupOpen = map[string]bool{workspaceKey(root): true}
	for n := range 2 * railSessionBlockRows {
		id := fmt.Sprintf("session-%d", n)
		a.sessions = append(a.sessions, backend.SessionIndexEntry{ID: id, Title: id, Workspace: root, UpdatedAt: int64(100 - n)})
	}
	tt := ui.NewTester(func() { a.railWorkspaces() }, 250, 330)
	defer tt.Close()
	tt.Frame()
	a.toggleRailSessionMore(root)
	tt.Frame()
	state := a.railSessionLists[workspaceKey(root)]
	tt.Advance(50 * time.Millisecond)
	mid := state.Y()
	tt.Advance(time.Second)
	if mid <= 0 || mid >= state.Y() || state.MaxY()-state.Y() >= railSessionRowHeight || !tt.HasExactText("session-7") {
		t.Fatalf("expected a glide to older sessions, got %v → %v (max %v)", mid, state.Y(), state.MaxY())
	}
}

// Wheel events over ordinary four-row histories must move the outer rail. An
// explicit overflow toggle grants just that workspace its own scroll viewport.
func TestRailSessionsScrollOnlyAfterMore(t *testing.T) {
	base := t.TempDir()
	first, second, third := filepath.Join(base, "first"), filepath.Join(base, "second"), filepath.Join(base, "third")
	a := &desktop{prefs: defaultPrefs(), page: "chat"}
	a.prefs.RailWorkspaceOpen = true
	a.prefs.RecentWorkspaces = []string{first, second, third}
	a.prefs.RailGroupOpen = map[string]bool{workspaceKey(first): true, workspaceKey(second): true, workspaceKey(third): true}
	for i, root := range []string{first, second, third} {
		count := 8
		if i == 2 {
			count = 4
		}
		for n := 1; n <= count; n++ {
			id := fmt.Sprintf("%s-%d", workspaceLabel(root), n)
			a.sessions = append(a.sessions, backend.SessionIndexEntry{ID: id, Title: id, Workspace: root, UpdatedAt: int64(count - n)})
		}
	}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.railWorkspaces() })
	}, 250, 330)
	t.Cleanup(tt.Close)
	find := func(label string) ui.Rect {
		t.Helper()
		rect, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %q: %v", label, tt.Texts())
		}
		return rect
	}
	tt.Frame()
	find("first-4")
	if tt.HasExactText("first-5") || len(a.railSessionLists) != 0 {
		t.Fatal("initial workspace is internally scrolling or exposes more than four sessions")
	}
	tt.Scroll(find("first-2").Center(), 0, 55)
	tt.Frame()
	if a.railTreeScroll.Y() <= 0 {
		t.Fatal("a wheel gesture over a recent session did not move the outer sidebar")
	}
	a.railTreeScroll.ScrollTo(0, 0)
	tt.Frame()
	moreLabel := locales.Text("更多会话")
	if more, ok := tt.AccessByRole(ui.RoleButton, moreLabel); !ok || !more.Disabled {
		t.Fatal("More must be inactive outside the workspace row")
	}
	tt.MoveTo(find(workspaceLabel(first)).Center())
	tt.Frame()
	if more, ok := tt.AccessByRole(ui.RoleButton, moreLabel); !ok || more.Disabled {
		t.Fatal("hovering the workspace did not reveal More")
	}
	if err := tt.Click(moreLabel); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Frame()
	state := a.railSessionLists[workspaceKey(first)]
	if state == nil || len(a.railSessionLists) != 1 || state.Y() <= 0 {
		t.Fatal("More did not reveal older history in one workspace")
	}
	oldInner, oldOuter := state.Y(), a.railTreeScroll.Y()
	tt.Scroll(find("first-6").Center(), 0, -30)
	tt.Frame()
	if state.Y() >= oldInner || a.railTreeScroll.Y() != oldOuter {
		t.Fatalf("explicitly expanded workspace failed to scroll independently: inner %.0f -> %.0f outer %.0f -> %.0f", oldInner, state.Y(), oldOuter, a.railTreeScroll.Y())
	}
	tt.MoveTo(find(workspaceLabel(first)).Center())
	tt.Frame()
	if err := tt.Click(locales.Text("收起更多会话")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	find("first-4")
	if tt.HasExactText("first-5") || len(a.railSessionLists) != 0 {
		t.Fatal("folding More did not restore the four non-scrollable rows")
	}
	tt.Scroll(find("first-2").Center(), 0, 55)
	tt.Frame()
	if a.railTreeScroll.Y() <= oldOuter {
		t.Fatal("collapsed history still swallowed scroll events")
	}
}
