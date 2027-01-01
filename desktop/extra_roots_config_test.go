package desktop

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	backend "ally-dev/internal/app"
)

func desktopExtraRootsTestApp(t *testing.T) (*desktop, backend.ModelConfig) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ALLY_DATA_DIR", home)
	model := backend.ModelConfig{Model: "test-model"}
	return &desktop{core: backend.NewApp(), config: backend.ConfigState{Models: []backend.ModelConfig{model}}}, model
}

func waitExtraRootsWrites(t *testing.T, a *desktop) {
	t.Helper()
	if len(a.persistTails) == 0 {
		t.Fatal("no session write queued")
	}
	for _, tail := range a.persistTails {
		<-tail
	}
	if err := a.writeFailures.take(); err != nil {
		t.Fatal(err)
	}
}

func TestChatConfigCarriesSessionExtraRoots(t *testing.T) {
	a, model := desktopExtraRootsTestApp(t)
	t.Cleanup(func() {
		if len(a.persistTails) != 0 {
			waitExtraRootsWrites(t, a)
		}
	})
	conv := &conversation{ID: "session", Workspace: t.TempDir(), Model: modelOption(model)}
	extra := t.TempDir()
	footer := conv.footerValue()
	for _, roots := range [][]string{{extra}, {}, {extra}, {}} {
		before := footer.Peek()
		if err := a.setExtraRoots(conv, roots); err != nil {
			t.Fatal(err)
		}
		if footer.Peek() == before {
			t.Fatal("workspace root badge did not update after a successful change")
		}
		cfg, ok := a.chatConfig(conv)
		if !ok || cfg.ExtraRoots == nil || !slices.Equal(cfg.ExtraRoots, roots) {
			t.Fatalf("request roots = %#v, want %#v (model found %v)", cfg.ExtraRoots, roots, ok)
		}
		if len(cfg.ExtraRoots) > 0 {
			cfg.ExtraRoots[0] = "mutated"
			if conv.ExtraRoots[0] != extra {
				t.Fatal("request roots alias UI state")
			}
		}
	}
	other := &conversation{ID: "other", Workspace: t.TempDir(), Model: conv.Model}
	if err := a.setExtraRoots(conv, []string{extra}); err != nil {
		t.Fatal(err)
	}
	if cfg, _ := a.chatConfig(other); len(cfg.ExtraRoots) != 0 {
		t.Fatal("another session inherited the extra directory")
	}
}

func TestExtraRootsUICommitsOnlyAfterPublish(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	tab := &conversation{}
	if err := a.setExtraRoots(tab, []string{t.TempDir()}); err == nil {
		t.Fatal("empty session ID was accepted")
	}
	if len(tab.ExtraRoots) != 0 || len(a.persistTails) != 0 {
		t.Fatal("UI displayed or queued roots that were not published")
	}
}

// The API creates sessions by writing a snapshot with canonical extra roots.
// Opening that snapshot and saving a desktop draft must keep the same roots in
// both storage records, which the API also reads for later messages.
func TestExtraRootsRoundTripFromStoredSessionThroughDesktopDraft(t *testing.T) {
	a, model := desktopExtraRootsTestApp(t)
	want := []string{filepath.ToSlash(t.TempDir())}
	seed := backend.SessionSnapshot{ID: "api-session", Title: "API session", Workspace: t.TempDir(), ExtraRoots: want}
	if err := a.core.SaveSession(seed); err != nil {
		t.Fatal(err)
	}
	saved, err := a.core.LoadSession(seed.ID)
	if err != nil {
		t.Fatal(err)
	}
	tab := a.conversationFromSnapshot(saved)
	saved.ExtraRoots[0] = "source mutated"
	tab.Model = modelOption(model)
	cfg, ok := a.chatConfig(tab)
	if !ok || !slices.Equal(cfg.ExtraRoots, want) {
		t.Fatalf("restored request roots: %#v, want %#v", cfg.ExtraRoots, want)
	}
	out := snapshot(tab)
	out.ExtraRoots[0] = "captured snapshot mutated"
	if !slices.Equal(tab.ExtraRoots, want) {
		t.Fatalf("snapshot reused UI roots: %#v", tab.ExtraRoots)
	}

	tab.setDraft("desktop draft")
	a.persist(tab)
	waitExtraRootsWrites(t, a)
	restarted := backend.NewApp()
	saved, err = restarted.LoadSession(seed.ID)
	if err != nil || saved.Draft != tab.Draft || !slices.Equal(saved.ExtraRoots, want) {
		t.Fatalf("desktop draft save: draft=%q roots=%#v err=%v", saved.Draft, saved.ExtraRoots, err)
	}
	index, err := restarted.ListSessionIndex()
	if err != nil || len(index) != 1 || !slices.Equal(index[0].ExtraRoots, want) {
		t.Fatalf("desktop draft index: %#v, %v", index, err)
	}
	fresh := a.freshConversation(tab.Workspace)
	if cfg, _ := a.chatConfig(fresh); cfg.ExtraRoots == nil || len(cfg.ExtraRoots) != 0 {
		t.Fatalf("fresh session in same workspace inherited roots: %#v", cfg.ExtraRoots)
	}
}

func TestBusyExtraRootsEditsPersistWithoutSavingStreamingTranscript(t *testing.T) {
	a, model := desktopExtraRootsTestApp(t)
	tab := &conversation{ID: "busy", Workspace: t.TempDir(), Draft: "saved draft", Model: modelOption(model)}
	tab.Messages = []map[string]any{{"role": "user", "content": "stored message"}}
	extra := filepath.ToSlash(t.TempDir())
	supplied := []string{extra}
	if err := a.setExtraRoots(tab, supplied); err != nil {
		t.Fatal(err)
	}
	supplied[0] = "caller mutated"
	// Leave the initial full snapshot queued. A busy revoke must not be
	// overtaken by that older save.
	tab.Busy = true
	tab.Messages = append(tab.Messages, map[string]any{"role": "assistant", "content": "unsaved streaming reply"})
	tab.setDraft("in-memory-only draft")
	if err := a.setExtraRoots(tab, nil); err != nil {
		t.Fatal(err)
	}
	waitExtraRootsWrites(t, a)

	restarted := backend.NewApp()
	saved, err := restarted.LoadSession(tab.ID)
	if err != nil || len(saved.ExtraRoots) != 0 || saved.Draft != "saved draft" || len(saved.Messages) != 1 ||
		str(saved.Messages[0], "content") != "stored message" {
		t.Fatalf("busy revoke touched transcript or retained roots: snapshot=%#v err=%v", saved, err)
	}
	index, err := restarted.ListSessionIndex()
	if err != nil || len(index) != 1 || len(index[0].ExtraRoots) != 0 {
		t.Fatalf("busy revoke index: %#v, %v", index, err)
	}
	if cfg, _ := a.chatConfig(a.conversationFromSnapshot(saved)); cfg.ExtraRoots == nil || len(cfg.ExtraRoots) != 0 {
		t.Fatalf("revoked roots were not restored as an explicit empty request list: %#v", cfg.ExtraRoots)
	}

	// A fresh grant during the same run survives even before a final snapshot.
	if err := a.setExtraRoots(tab, []string{extra}); err != nil {
		t.Fatal(err)
	}
	waitExtraRootsWrites(t, a)
	saved, err = backend.NewApp().LoadSession(tab.ID)
	if err != nil || !slices.Equal(saved.ExtraRoots, []string{extra}) || len(saved.Messages) != 1 {
		t.Fatalf("busy add lost roots or touched transcript: snapshot=%#v err=%v", saved, err)
	}
	a.persist(tab)
	waitExtraRootsWrites(t, a)
	saved, err = backend.NewApp().LoadSession(tab.ID)
	if err != nil || !slices.Equal(saved.ExtraRoots, []string{extra}) || len(saved.Messages) != 2 {
		t.Fatalf("next full save dropped roots or new messages: snapshot=%#v err=%v", saved, err)
	}
}

func TestExistingSessionRevocationDoesNotDependOnSnapshotCapture(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	extra := t.TempDir()
	tab := &conversation{ID: "invalid-transcript", Workspace: t.TempDir(), Draft: "saved"}
	if err := a.setExtraRoots(tab, []string{extra}); err != nil {
		t.Fatal(err)
	}
	waitExtraRootsWrites(t, a)

	// The existing save queue must be able to persist the revocation even if
	// this now-invalid transcript could not be captured as JSON.
	cycle := map[string]any{"role": "assistant"}
	cycle["cycle"] = cycle
	tab.Messages = []map[string]any{cycle}
	if _, err := snapshotForPersistence(tab); err == nil {
		t.Fatal("fixture transcript must not be capturable")
	}
	if err := a.setExtraRoots(tab, nil); err != nil {
		t.Fatal(err)
	}
	waitExtraRootsWrites(t, a)
	saved, err := backend.NewApp().LoadSession(tab.ID)
	if err != nil || saved.Draft != "saved" || len(saved.ExtraRoots) != 0 {
		t.Fatalf("revocation was not persisted independently of the transcript: snapshot=%#v err=%v", saved, err)
	}
}

func TestSuccessfulRootsWriteDoesNotHideUnsavedSessionAtQuit(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	tab := &conversation{ID: "failed-transcript", Workspace: t.TempDir()}
	tab.Messages = []map[string]any{{"role": "user", "content": "saved message"}}
	a.persist(tab)
	waitExtraRootsWrites(t, a)

	cycle := map[string]any{"role": "assistant"}
	cycle["cycle"] = cycle
	tab.Messages = append(tab.Messages, cycle)
	_, captureErr := snapshotForPersistence(tab)
	if captureErr == nil {
		t.Fatal("fixture transcript must not be capturable")
	}
	a.persist(tab)
	root := filepath.ToSlash(t.TempDir())
	if err := a.setExtraRoots(tab, []string{root}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := waitWindowWrites(ctx, []<-chan struct{}{a.persistTails[tab.ID]}, &a.writeFailures); err == nil || !strings.Contains(err.Error(), captureErr.Error()) {
		t.Fatalf("successful roots write hid the full snapshot error: %v", err)
	}
	saved, err := a.core.LoadSession(tab.ID)
	if err != nil || len(saved.Messages) != 1 || !slices.Equal(saved.ExtraRoots, []string{root}) {
		t.Fatalf("roots write did not independently update the existing snapshot: %+v (%v)", saved, err)
	}

	a.rememberSession(tab)
	a.rememberSession(&conversation{ID: "another-closed-tab"})
	for attempt := 1; attempt <= 2; attempt++ {
		if err := a.flushWindowWritesNow(5 * time.Second); err == nil || !strings.Contains(err.Error(), captureErr.Error()) {
			t.Fatalf("quit attempt %d lost the unsaved closed transcript: %v", attempt, err)
		}
	}
	if a.openSessions[tab.ID] != tab {
		t.Fatal("closing a different tab evicted the unsaved session")
	}
	delete(cycle, "cycle")
	cycle["content"] = "recovered message"
	if err := a.flushWindowWritesNow(5 * time.Second); err != nil {
		t.Fatalf("successful full retry did not unblock quit: %v", err)
	}
	saved, err = a.core.LoadSession(tab.ID)
	if err != nil || len(saved.Messages) != 2 || str(saved.Messages[1], "content") != "recovered message" || !slices.Equal(saved.ExtraRoots, []string{root}) {
		t.Fatalf("full retry did not durably save transcript and roots: %+v (%v)", saved, err)
	}
	a.rememberSession(&conversation{ID: "last-closed-tab"})
	if a.openSessions[tab.ID] != nil {
		t.Fatal("closed session was retained after its transcript was saved")
	}
}

func TestOlderSnapshotCompletionDoesNotMakeNewerSessionDisposable(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	tab := &conversation{ID: "ordered-snapshots", Workspace: t.TempDir()}
	tab.Messages = []map[string]any{{"role": "user", "content": "first version"}}
	a.persist(tab)
	older := a.persistTails[tab.ID]
	gate := make(chan struct{})
	a.queueSessionWrite(tab.ID, "test gate", func() error {
		<-gate
		return nil
	})
	defer func() {
		close(gate)
		waitExtraRootsWrites(t, a)
	}()
	tab.Messages = append(tab.Messages, map[string]any{"role": "assistant", "content": "newer unsaved reply"})
	a.persist(tab)
	<-older
	a.rememberSession(tab)
	a.rememberSession(&conversation{ID: "another-closed-tab"})
	if a.openSessions[tab.ID] != tab {
		t.Fatal("older successful snapshot made the newer pending transcript disposable")
	}
}

func TestFailedRootsRevocationSurvivesTabEvictionAndQuitRetry(t *testing.T) {
	for _, replaceBlank := range []bool{false, true} {
		name := "close two tabs"
		if replaceBlank {
			name = "replace blank tab"
		}
		t.Run(name, func(t *testing.T) { testFailedRootsRevocationSurvivesTabEviction(t, replaceBlank) })
	}
}

func testFailedRootsRevocationSurvivesTabEviction(t *testing.T, replaceBlank bool) {
	t.Helper()
	a, _ := desktopExtraRootsTestApp(t)
	tab := &conversation{ID: "roots-revocation", Workspace: t.TempDir()}
	if !replaceBlank {
		tab.Messages = []map[string]any{{"role": "user", "content": "saved message"}}
	}
	root := filepath.ToSlash(t.TempDir())
	if err := a.setExtraRoots(tab, []string{root}); err != nil {
		t.Fatal(err)
	}
	waitExtraRootsWrites(t, a)

	// A blocking file at the session directory stops reads and temp-file
	// creation until storage is restored, without touching any real data.
	dir := filepath.Join(a.core.AppDataDir(), "sessions")
	backupPath := dir + ".saved"
	if err := os.Rename(dir, backupPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.setExtraRoots(tab, nil); err != nil {
		t.Fatal(err)
	}
	if replaceBlank {
		a.tabs = []*conversation{tab}
		next := &conversation{ID: "same-workspace-from-history", Workspace: tab.Workspace}
		a.showSession(next)
		if len(a.tabs) != 1 || a.current() != next {
			t.Fatal("opening a saved session did not reuse the blank workspace tab")
		}
	} else {
		a.rememberSession(tab)
		a.rememberSession(&conversation{ID: "another-closed-tab"})
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if err := a.flushWindowWritesNow(5 * time.Second); err == nil {
			t.Fatalf("quit attempt %d ignored an unsaved directory revocation", attempt)
		}
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backupPath, dir); err != nil {
		t.Fatal(err)
	}
	if err := a.flushWindowWritesNow(5 * time.Second); err != nil {
		t.Fatalf("successful retry did not unblock quit: %v", err)
	}
	saved, err := backend.NewApp().LoadSession(tab.ID)
	if err != nil || len(saved.Messages) != len(tab.Messages) || len(saved.ExtraRoots) != 0 {
		t.Fatalf("retry did not durably revoke the old root: %+v (%v)", saved, err)
	}
	a.rememberSession(&conversation{ID: "last-closed-tab"})
	if a.openSessions[tab.ID] != nil {
		t.Fatal("closed session was retained after its root revocation was saved")
	}
}
