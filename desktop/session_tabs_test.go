package desktop

import (
	"errors"
	"os"
	"testing"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo"
)

func TestClosingMoreTabsKeepsHistoryDeletionVisibleToQuit(t *testing.T) {
	root := t.TempDir()
	deleting := &conversation{ID: "deleting", Workspace: root, deletingHistory: true,
		Messages: []map[string]any{{"role": "user", "content": "remove"}}}
	a := &desktop{page: "chat", tabs: []*conversation{
		{ID: "active", Workspace: root}, deleting, {ID: "other", Workspace: root}, {ID: "last", Workspace: root},
	}}
	a.detachWorkspaceTab(1)
	a.detachWorkspaceTab(1)
	proceeded, canceled := false, false
	a.prepareWindowClose(func() { proceeded = true }, func() { canceled = true })
	if proceeded || !canceled || a.openSessions[deleting.ID] != deleting {
		t.Fatal("closing another tab bypassed the in-flight history deletion guard")
	}

	if !a.finishChatHistoryDeletion(deleting, 0, nil) {
		t.Fatal("history deletion did not finish")
	}
	a.detachWorkspaceTab(1)
	if a.openSessions[deleting.ID] != nil || a.openSessions["other"] != nil || a.openSessions["last"] == nil {
		t.Fatal("completed deletion still pinned an older transcript")
	}
}

func TestShowSessionKeepsMultipleSessionsFromSameWorkspace(t *testing.T) {
	workspace := t.TempDir()
	first := &conversation{ID: "first", Workspace: workspace, Model: "model-a", Messages: []map[string]any{{"role": "user", "content": "hello"}}}
	second := &conversation{ID: "second", Workspace: workspace, Title: "second session", Messages: []map[string]any{{"role": "user", "content": "hi"}}}
	a := &desktop{page: "chat", tabs: []*conversation{first}}

	a.showSession(second)
	if len(a.tabs) != 2 || a.tabs[0] != first || a.tabs[1] != second {
		t.Fatalf("opening a same-workspace session replaced an existing tab: %#v", a.tabs)
	}
	if a.active != 1 || a.current() != second {
		t.Fatalf("newly opened session is not active: active=%d", a.active)
	}
	if second.Model != first.Model {
		t.Fatalf("newly opened session did not inherit workspace model: got %q want %q", second.Model, first.Model)
	}

	a.showSession(second)
	if len(a.tabs) != 2 || a.current() != second {
		t.Fatalf("reopening an already-open session duplicated or failed to activate it: tabs=%d active=%d", len(a.tabs), a.active)
	}
}

// Opening history used to add a tab beside the blank one the workspace had open,
// so one project showed a workspace tab and a session tab at once.
func TestOpeningASavedSessionTakesOverTheBlankTab(t *testing.T) {
	workspace := t.TempDir()
	blank := &conversation{ID: "blank", Workspace: workspace}
	a := &desktop{page: "chat", tabs: []*conversation{blank}, openSessions: map[string]*conversation{blank.ID: blank}}
	saved := &conversation{ID: "saved", Workspace: workspace, Title: "old chat", Messages: []map[string]any{{"role": "user", "content": "hi"}}}

	a.showSession(saved)
	if len(a.tabs) != 1 || a.tabs[0] != saved || a.current() != saved {
		t.Fatalf("opening a saved session did not reuse the blank tab: tabs=%d active=%d", len(a.tabs), a.active)
	}
	if _, ok := a.openSessions[blank.ID]; ok {
		t.Fatal("replaced blank tab retained its old session")
	}
}

// The blank tab is only spare while nothing depends on it: a draft, a pending
// attachment, a running turn or another project keeps its own tab.
func TestBlankTabKeepsItsPlaceWhenItHoldsWork(t *testing.T) {
	workspace := t.TempDir()
	for name, tab := range map[string]*conversation{
		"draft":           {ID: "draft", Workspace: workspace, Draft: "typing"},
		"messages":        {ID: "chatting", Workspace: workspace, Messages: []map[string]any{{"role": "user", "content": "hi"}}},
		"running":         {ID: "running", Workspace: workspace, Busy: true},
		"pending":         {ID: "pending", Workspace: workspace, PendingAttachments: []backend.AttachmentInput{{ID: "image", Name: "a.png", Kind: "image"}}},
		"other-workspace": {ID: "elsewhere", Workspace: t.TempDir()},
	} {
		t.Run(name, func(t *testing.T) {
			a := &desktop{page: "chat", tabs: []*conversation{tab}}
			saved := &conversation{ID: "saved-" + name, Workspace: workspace}
			a.showSession(saved)
			if len(a.tabs) != 2 || a.tabs[0] != tab || a.current() != saved {
				t.Fatalf("%s: the tab was taken over: tabs=%d active=%d", name, len(a.tabs), a.active)
			}
		})
	}
}

func TestNewSessionKeepsUnsentInputReachable(t *testing.T) {
	for _, tab := range []*conversation{
		{ID: "draft", Draft: "unfinished"},
		{ID: "attachment", PendingAttachments: []backend.AttachmentInput{{Name: "notes.txt"}}},
	} {
		tab.Workspace = t.TempDir()
		a := &desktop{page: "chat"}
		a.appendWorkspaceTab(tab)
		a.newSession()
		if len(a.tabs) != 2 || a.current() == tab || !blankTab(a.current()) {
			t.Fatal("new session replaced or inherited pending input")
		}
		a.activateTab(0)
		if a.current() != tab || !tab.hasPendingInput() {
			t.Fatal("the original draft is no longer accessible")
		}
	}
}

func TestClearingSavedDraftSurvivesSessionEviction(t *testing.T) {
	for _, name := range []string{"replace blank", "close two tabs"} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("ALLY_DATA_DIR", home)
			tab := &conversation{ID: "draft", Workspace: t.TempDir(), Draft: "discarded text"}
			a := &desktop{core: backend.NewApp(), win: &mygo.Window{}, page: "chat", tabs: []*conversation{tab}}
			if name == "close two tabs" {
				tab.Messages = []map[string]any{{"role": "user", "content": "kept"}}
			}
			a.persist(tab)
			<-a.persistTails[tab.ID]
			if saved, err := a.core.LoadSession(tab.ID); err != nil || saved.Draft != tab.Draft {
				t.Fatalf("failed to seed saved draft: %q, %v", saved.Draft, err)
			}
			tab.setDraft("")
			if name == "replace blank" {
				a.discardBlankTab(tab)
			} else {
				a.rememberSession(tab)
				a.rememberSession(&conversation{ID: "next", Workspace: tab.Workspace})
			}
			<-a.persistTails[tab.ID]
			saved, err := a.core.LoadSession(tab.ID)
			if err != nil || saved.Draft != "" || len(saved.Messages) != len(tab.Messages) {
				t.Fatalf("reopening after eviction: draft=%q messages=%d err=%v", saved.Draft, len(saved.Messages), err)
			}
		})
	}
}

func TestLateSessionOpenCannotOverrideNewerNavigation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		navigate func(*desktop)
		page     string
		index    int
	}{
		{"workspace tab", func(a *desktop) { a.activateWorkspaceTab(1) }, "chat", 1},
		{"existing session", func(a *desktop) { a.openSession("latest") }, "chat", 1},
		{"same tab", func(a *desktop) { a.activateWorkspaceTab(0) }, "chat", 0},
		{"other page", func(a *desktop) { a.changePage("plugins") }, "plugins", 0},
		{"window closing", func(a *desktop) { a.closing = true }, "chat", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			a := &desktop{ready: true, page: "chat", tabs: []*conversation{
				{ID: "first", Workspace: root, Draft: "keep this"},
				{ID: "latest", Workspace: root},
			}}
			pending := a.beginSessionNavigation()
			loaded := backend.SessionSnapshot{ID: "old-cold", Workspace: root}
			tc.navigate(a)
			// Deliver the previously queued success and failure after the
			// user's newer action. Neither result is still entitled to publish.
			a.finishSessionOpen(pending, loaded, nil)
			a.finishSessionOpen(pending, backend.SessionSnapshot{}, errors.New("obsolete failure"))
			if a.page != tc.page || a.active != tc.index || len(a.tabs) != 2 || len(a.notifications) != 0 {
				t.Fatalf("stale completion changed state: page=%q active=%d tabs=%d notifications=%d", a.page, a.active, len(a.tabs), len(a.notifications))
			}
			if a.tabs[0].Draft != "keep this" {
				t.Fatal("stale completion replaced the current draft")
			}
		})
	}
}

func TestCurrentSessionOpenStillPublishes(t *testing.T) {
	root := t.TempDir()
	a := &desktop{ready: true, page: "chat", tabs: []*conversation{{ID: "blank", Workspace: root}}}
	current := a.beginSessionNavigation()
	loaded := backend.SessionSnapshot{ID: "saved", Title: "Saved session", Workspace: root, Draft: "restored draft"}
	a.finishSessionOpen(current, loaded, nil)
	if tab := a.current(); tab.ID != loaded.ID || tab.Draft != loaded.Draft || tab.Title != loaded.Title {
		t.Fatalf("the current load did not restore its session: %q / %q / %q", tab.ID, tab.Title, tab.Draft)
	}
}

func TestLateTempConversationDoesNotOverrideCurrentTab(t *testing.T) {
	root := t.TempDir()
	a := &desktop{ready: true, page: "chat", tabs: []*conversation{{ID: "first", Workspace: root}, {ID: "latest", Workspace: root}}}
	pending := a.beginSessionNavigation()
	a.activateWorkspaceTab(1)
	a.finishTempConversation(pending, "", errors.New("obsolete creation failure"))
	if a.current().ID != "latest" || len(a.tabs) != 2 || len(a.notifications) != 0 {
		t.Fatal("obsolete temporary workspace intent affected the newer tab")
	}
}

func TestDeletingOnlyThePendingSessionRetiresItsOpen(t *testing.T) {
	root := t.TempDir()
	a := &desktop{page: "chat", tabs: []*conversation{{ID: "blank", Workspace: root}}}
	pending := a.beginSessionNavigation()
	a.pendingSessionOpenID = "cold"
	if !a.beginSessionDeletion([]string{"other"}) || !a.ownsSessionNavigation(pending) {
		t.Fatal("deleting another session retired the pending open")
	}
	if !a.beginSessionDeletion([]string{"cold"}) || a.ownsSessionNavigation(pending) || a.pendingSessionOpenID != "" {
		t.Fatal("deleting the target session did not retire its pending open")
	}
	a.finishSessionOpen(pending, backend.SessionSnapshot{ID: "cold", Workspace: root}, nil)
	a.openSession("cold") // clicking a stale history row during deletion must do nothing
	if a.current().ID != "blank" || len(a.tabs) != 1 || a.pendingSessionOpenID != "" {
		t.Fatal("a stale or newly clicked load reopened the deleting session")
	}
}

func TestClosingDraftOnlyTabPublishesRecoverableSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ALLY_DATA_DIR", home)
	workspace := t.TempDir()
	draft := &conversation{ID: "unsent", Title: "new chat", Workspace: workspace, Draft: "unfinished work"}
	next := &conversation{ID: "next", Workspace: workspace}
	a := &desktop{core: backend.NewApp(), page: "chat", tabs: []*conversation{draft, next}, active: 1}
	a.prefs.RecentWorkspaces = []string{workspace}
	defer func() {
		if a.prefsSaveTail != nil {
			<-a.prefsSaveTail
		}
	}()
	a.detachWorkspaceTab(0)
	if a.persistTails[draft.ID] != nil {
		<-a.persistTails[draft.ID]
	}
	if a.current() != next || len(a.tabs) != 1 || a.openSessions[draft.ID] != draft {
		t.Fatal("fixture did not close the draft tab")
	}
	index, err := a.core.ListSessionIndex()
	if err != nil {
		t.Fatal(err)
	}
	visible := false
	for _, entry := range index {
		if entry.ID == draft.ID && entry.HasSnapshot {
			visible = true
		}
	}
	if !visible {
		t.Fatal("closed unsent draft has no history entry; it is inaccessible until quitting")
	}
	saved, err := a.core.LoadSession(draft.ID)
	if err != nil || saved.Draft != draft.Draft || len(saved.Messages) != 0 {
		t.Fatalf("recoverable draft=%q messages=%d err=%v", saved.Draft, len(saved.Messages), err)
	}
	previous := a.persistTails[draft.ID]
	a.rememberSession(draft)
	a.rememberSession(&conversation{ID: "empty", Workspace: workspace})
	if a.persistTails[draft.ID] != previous {
		t.Fatal("remembering an existing draft or empty tab queued another snapshot")
	}
	a.setSessionIndex(index)
	a.openSession(draft.ID)
	if a.current() != draft || a.current().Draft != saved.Draft {
		t.Fatal("selecting the saved history did not restore the original draft")
	}
}

func TestClosedTemporaryDraftReopensWithFreshWorkspace(t *testing.T) {
	for _, removed := range []bool{true, false} {
		name := "deletion_pending"
		if removed {
			name = "deleted"
		}
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			for _, key := range []string{"HOME", "USERPROFILE", "ALLY_DATA_DIR", "TMPDIR", "TEMP", "TMP"} {
				t.Setenv(key, home)
			}
			core := backend.NewApp()
			root, err := core.CreateTempWorkspace()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = core.DeleteTempWorkspace(root) }()
			draft := &conversation{ID: "temp-draft", Workspace: root, Draft: "unfinished"}
			next := &conversation{ID: "next", Workspace: t.TempDir()}
			a := &desktop{core: core, page: "chat", tabs: []*conversation{draft, next}, active: 1}
			a.prefs.RecentWorkspaces = []string{next.Workspace}
			defer func() {
				if a.prefsSaveTail != nil {
					<-a.prefsSaveTail
				}
			}()
			if path := a.detachWorkspaceTab(0); path != root {
				t.Fatalf("expected last temp root %q, got %q", root, path)
			}
			<-a.persistTails[draft.ID]
			if removed {
				if err := core.DeleteTempWorkspace(root); err != nil {
					t.Fatal(err)
				}
			}
			draft.PendingAttachments = []backend.AttachmentInput{{Name: "keep.txt"}}
			a.openSession(draft.ID)
			if a.current() != next || a.pendingSessionOpenID != draft.ID {
				t.Fatal("cached draft opened in the retired temporary root instead of requesting a replacement")
			}
			// Complete the same background creation the native window would post.
			// Headless fixtures have no Window.Update dispatch.
			newRoot, err := core.CreateTempWorkspace()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = core.DeleteTempWorkspace(newRoot) }()
			a.finishRestoredSessionTempWorkspace(a.sessionNavigationSequence, backend.SessionSnapshot{}, draft, newRoot, nil)
			if a.current() != draft || draft.Workspace != newRoot || draft.Draft != "unfinished" || len(draft.PendingAttachments) != 1 {
				t.Fatal("restored draft was replaced or lost pending input")
			}
			if info, err := os.Stat(newRoot); err != nil || !info.IsDir() {
				t.Fatal("reopened root is missing")
			}
			<-a.persistTails[draft.ID]
			saved, err := core.LoadSession(draft.ID)
			if err != nil || saved.Workspace != newRoot || saved.Draft != draft.Draft {
				t.Fatalf("restored workspace not persisted: %q %v", saved.Workspace, err)
			}
		})
	}
}
