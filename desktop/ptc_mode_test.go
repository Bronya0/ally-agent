// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"errors"
	"github.com/egoist/mygo/ui"
	"testing"
)

func TestPTCModeSelectorAndSnapshot(t *testing.T) {
	t1 := &conversation{ID: "ptc-test", Workspace: t.TempDir()}
	a := &desktop{}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.DynamicOn(t1.footerValue().Get, func(uint64) { a.toolModeSelector(t1) })
	}, 300, 200)
	t.Cleanup(tt.Close)
	if !tt.HasExactText("标准模式") {
		t.Fatal("Standard should be default")
	}
	if err := tt.Click("对话模式"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("PTC 模式"); err != nil {
		t.Fatal(err)
	}
	if t1.ToolMode != backend.PTCMode {
		t.Fatalf("mode: %q", t1.ToolMode)
	}
	snap, err := snapshotForPersistence(t1)
	if err != nil || snap.ToolMode != backend.PTCMode {
		t.Fatalf("snapshot: %v %v", snap.ToolMode, err)
	}
	t2 := a.conversationFromSnapshot(snap)
	if t2.ToolMode != backend.PTCMode {
		t.Fatal("mode not restored")
	}
}

func TestToolModeLocalizedAndSessionOverride(t *testing.T) {
	useTestLocale(t, "en")
	first := &conversation{ID: "mode-first", Workspace: t.TempDir()}
	second := &conversation{ID: "mode-second", Workspace: first.Workspace}
	a := &desktop{config: backend.ConfigState{DisabledTools: []string{"edit"}}}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Column().Children(func() {
			ui.DynamicOn(first.footerValue().Get, func(uint64) { a.toolModeSelector(first) })
			a.sessionToolDialog(first)
		})
	}, 700, 780)
	t.Cleanup(tt.Close)
	tt.SetLocale("en")
	if !tt.HasExactText("Standard mode") {
		t.Fatal("missing localized Standard mode")
	}
	if err := tt.Click("Conversation mode"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Chat mode"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if first.ToolMode != backend.ChatMode || backend.NormalizeToolMode(second.ToolMode) != backend.StandardMode {
		t.Fatal("mode selection leaked across tabs")
	}
	if !tt.HasExactText("Chat mode") {
		t.Fatal("updated localized label missing")
	}
	if err := tt.Click("Conversation mode"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Session tool settings"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	// The edit field is near the top of the actual settings dialog.
	control, ok := tt.AccessByRole(ui.RolePopUpButton, builtinToolLabel("edit"))
	if !ok {
		t.Fatal("missing session tool selector")
	}
	tt.ClickAt(control.Bounds.Center())
	tt.Frame()
	if err := tt.Click("Enable"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Save"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if value, ok := first.ToolOverrides["edit"]; !ok || !value {
		t.Fatalf("explicit session enable not recorded: %v", first.ToolOverrides)
	}
	if len(second.ToolOverrides) != 0 || len(a.config.DisabledTools) != 1 || a.config.DisabledTools[0] != "edit" {
		t.Fatal("session override modified global or another tab")
	}
	snap, err := snapshotForPersistence(first)
	if err != nil {
		t.Fatal(err)
	}
	restored := a.conversationFromSnapshot(snap)
	if restored.ToolMode != backend.ChatMode || !restored.ToolOverrides["edit"] {
		t.Fatalf("mode/override failed to restore: %+v", snap)
	}
}

func TestPTCSelectionChecksBeforeChangingMode(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	t.Setenv("PATH", t.TempDir())
	first := &conversation{ID: "first-probe", ToolMode: backend.ChatMode}
	second := &conversation{ID: "other-probe", ToolMode: backend.StandardMode}
	a.tabs = []*conversation{first, second}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.DynamicOn(first.footerValue().Get, func(uint64) { a.toolModeSelector(first) })
	}, 400, 220)
	defer tt.Close()
	if err := tt.Click("对话模式"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("PTC 模式"); err != nil {
		t.Fatal(err)
	}
	if first.ptcProbe == nil || first.ToolMode != backend.ChatMode || first.SnapshotQueued {
		t.Fatal("selection committed before Python check")
	}
	req := first.ptcProbe
	// Headless fixtures have no native Window.Update dispatcher. Deliver
	// the real backend probe result through the same completion path.
	err := a.core.PTCAvailable()
	if !errors.Is(err, backend.ErrPTCUnavailable) {
		t.Fatalf("test Python path unexpectedly available: %v", err)
	}
	a.active = 1
	a.focusValue().Set(second.ID)
	a.finishPTCProbe(first, req, err)
	if first.ToolMode != backend.ChatMode || first.ptcProbe != nil || first.SnapshotQueued || second.ToolMode != backend.StandardMode ||
		a.focusValue().Peek() != second.ID || len(a.notifications) == 0 {
		t.Fatalf("failed probe changed tab/focus or lacked error: %+v", first)
	}
	a.selectToolMode(first, backend.PTCMode)
	closed := first.ptcProbe
	a.tabs = []*conversation{second}
	a.active = 0
	a.finishPTCProbe(first, closed, nil)
	if first.ToolMode != backend.ChatMode || first.ptcProbe != nil || first.SnapshotQueued {
		t.Fatal("late result switched a closed tab")
	}
}

func TestRestoredPTCSendProbePreservesInput(t *testing.T) {
	a, model := desktopExtraRootsTestApp(t)
	t.Setenv("PATH", t.TempDir())
	tab := a.conversationFromSnapshot(backend.SessionSnapshot{
		ID: "restored-ptc", Workspace: t.TempDir(), Title: "saved", ToolMode: backend.PTCMode, Draft: "keep my draft",
	})
	tab.Model = modelOption(model)
	tab.PendingAttachments = []backend.AttachmentInput{{ID: "file", Name: "note.txt", Text: "keep file"}}
	a.tabs = []*conversation{tab}
	a.ready = true
	if a.send(tab, tab.Draft) || tab.ptcProbe == nil || tab.Busy || len(tab.Messages) != 0 || tab.Draft != "keep my draft" {
		t.Fatal("restored PTC prompt consumed before checking Python")
	}
	req := tab.ptcProbe
	err := a.core.PTCAvailable()
	if !errors.Is(err, backend.ErrPTCUnavailable) {
		t.Fatalf("missing Python fixture returned: %v", err)
	}
	a.finishPTCProbe(tab, req, err)
	if tab.ptcProbe != nil || tab.Busy || tab.Draft != "keep my draft" || len(tab.PendingAttachments) != 1 || len(tab.Messages) != 0 || tab.ToolMode != backend.PTCMode {
		t.Fatal("failed check changed saved mode or lost input")
	}
	a.send(tab, tab.Draft)
	req = tab.ptcProbe
	tab.setDraft("new draft")
	tab.PendingAttachments = append(tab.PendingAttachments, backend.AttachmentInput{ID: "later", Name: "later.txt"})
	a.finishPTCProbe(tab, req, nil)
	if tab.Busy || tab.Draft != "new draft" || len(tab.PendingAttachments) != 2 || len(tab.Messages) != 0 {
		t.Fatal("probe success sent stale captured input")
	}
}

func TestPTCBackendAdmissionRaceRestoresOwnedInput(t *testing.T) {
	for _, newer := range []bool{false, true} {
		tab := &conversation{ID: "race", Title: "changed", ToolMode: backend.PTCMode, Busy: true, startSequence: 1,
			Messages:           []map[string]any{{"role": "user", "content": "submitted"}},
			PendingAttachments: []backend.AttachmentInput{{ID: "new-file", Name: "new file"}},
		}
		if newer {
			tab.setDraft("newer draft")
		}
		a := &desktop{tabs: []*conversation{tab}, sessionDeleting: map[string]bool{tab.ID: true}}
		restore := &ptcSendRestore{index: 0, title: "original", draft: "submitted", text: "submitted", attachments: []backend.AttachmentInput{{ID: "old-file", Name: "old file"}}}
		a.finishChatStart(tab, 1, "", backend.ErrPTCUnavailable, restore)
		if tab.Busy || len(tab.PendingAttachments) != 2 || tab.PendingAttachments[0].ID != "old-file" || tab.PendingAttachments[1].ID != "new-file" {
			t.Fatal("backend rejected Python admission and lost or replaced attachments")
		}
		if !newer {
			if tab.Draft != "submitted" || tab.Title != "original" || len(tab.Messages) != 0 {
				t.Fatal("optimistic send not rolled back")
			}
		} else if tab.Draft != "newer draft" || len(tab.Messages) != 2 || tab.Messages[1]["error"] != true {
			t.Fatal("rollback overwrote newer draft or failed to mark prior prompt")
		}
	}
}

func TestEscapeCancelsPendingPTCSendWithoutLosingDraft(t *testing.T) {
	tab := &conversation{ID: "escape-ptc", ToolMode: backend.PTCMode, Draft: "do not send"}
	req := &ptcProbeRequest{send: true, text: tab.Draft, draft: tab.Draft, mode: backend.PTCMode}
	tab.ptcProbe = req
	a := &desktop{tabs: []*conversation{tab}, page: "chat", ready: true}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Current().DisableAnimations()
		a.composer(tab)
	}, 800, 400)
	defer tt.Close()
	if err := tt.Click("消息输入框"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEscape)
	if tab.ptcProbe != nil || tab.Draft != "do not send" {
		t.Fatal("Escape failed to cancel the pending probe or lost draft")
	}
	a.finishPTCProbe(tab, req, nil)
	if tab.Busy || len(tab.Messages) != 0 || tab.Draft != "do not send" {
		t.Fatal("cancelled probe sent a stale draft")
	}
}

// All genuinely new sessions use the remembered explicit choice; opening
// an older snapshot does not change its mode or the default for new ones.
func TestNewConversationRemembersExplicitMode(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	a.prefs = defaultPrefs()
	a.page = "chat"
	root := t.TempDir()
	first := a.freshConversation(root)
	if first.ToolMode != backend.StandardMode {
		t.Fatalf("first installation should use Standard, got %s", first.ToolMode)
	}
	a.tabs = []*conversation{first}
	a.selectToolMode(first, backend.ChatMode)
	<-a.prefsSaveTail
	waitExtraRootsWrites(t, a)
	prefs, err := readPrefsFile(a.prefsPath())
	if err != nil || prefs.LastToolMode != backend.ChatMode {
		t.Fatalf("mode did not survive restart: %s (%v)", prefs.LastToolMode, err)
	}
	reloaded := &desktop{prefs: prefs, page: "chat"}
	if next := reloaded.freshConversation(t.TempDir()); next.ToolMode != backend.ChatMode {
		t.Fatalf("new workspace lost the default: %s", next.ToolMode)
	}
	old := reloaded.conversationFromSnapshot(backend.SessionSnapshot{ID: "old-standard", Workspace: root})
	if old.ToolMode != backend.StandardMode || reloaded.prefs.LastToolMode != backend.ChatMode {
		t.Fatal("opening legacy history changed history or the remembered mode")
	}
	old.setDraft("keep the old tab")
	reloaded.appendWorkspaceTab(old)
	reloaded.newSession()
	if reloaded.current() == old || reloaded.current().ToolMode != backend.ChatMode || old.ToolMode != backend.StandardMode {
		t.Fatal("same-workspace new session did not follow the latest explicit mode")
	}
	// An explicit click on an older tab's already-selected Standard option
	// should also update the default for future sessions.
	reloaded.selectToolMode(old, backend.StandardMode)
	if next := reloaded.freshConversation(root); next.ToolMode != backend.StandardMode {
		t.Fatal("reselecting the current mode did not remember it")
	}
}

func TestPTCProbeRemembersOnlyLatestSuccessfulChoice(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	a.prefs = defaultPrefs()
	a.page = "chat"
	first := a.freshConversation(t.TempDir())
	second := a.freshConversation(t.TempDir())
	a.tabs = []*conversation{first, second}
	t.Cleanup(func() {
		if a.prefsSaveTail != nil {
			<-a.prefsSaveTail
		}
		if len(a.persistTails) != 0 {
			waitExtraRootsWrites(t, a)
		}
	})
	a.selectToolMode(first, backend.PTCMode)
	probe := first.ptcProbe
	if probe == nil || a.prefs.LastToolMode != backend.StandardMode {
		t.Fatal("unverified PTC selection changed the default")
	}
	a.selectToolMode(second, backend.ChatMode)
	a.finishPTCProbe(first, probe, nil)
	if first.ToolMode != backend.PTCMode || a.prefs.LastToolMode != backend.ChatMode {
		t.Fatal("late successful probe overwrote a newer choice, or did not update its own tab")
	}
	a.selectToolMode(second, backend.PTCMode)
	a.finishPTCProbe(second, second.ptcProbe, backend.ErrPTCUnavailable)
	if second.ToolMode != backend.ChatMode || a.prefs.LastToolMode != backend.ChatMode {
		t.Fatal("failed Python probe changed the remembered mode")
	}
	a.selectToolMode(first, backend.PTCMode)
	<-a.prefsSaveTail
	reloaded := &desktop{prefs: readPrefs(a.prefsPath())}
	if reloaded.freshConversation(first.Workspace).ToolMode != backend.PTCMode {
		t.Fatal("valid PTC choice did not survive restart")
	}
}
