package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestOnlyPackagedReleasesCheckAutomatically(t *testing.T) {
	for _, tc := range []struct {
		current, bundled string
		want             bool
	}{
		{"0.1.0", "", false}, {"dev", "v1.28.0", false}, {"1.28.0", "v1.28.0", true},
		{"1.28.0", "v1.27.0", false}, {"1.28.0-beta.1", "v1.28.0-beta.1", false},
	} {
		if got := packagedReleaseVersion(tc.current, tc.bundled); got != tc.want {
			t.Fatalf("%q/%q: %v", tc.current, tc.bundled, got)
		}
	}
}

func snapshot(t *conversation) backend.SessionSnapshot {
	s, _ := snapshotForPersistence(t)
	return s
}

func TestSnapshotStoresDraftOutsideModelMessages(t *testing.T) {
	tab := &conversation{ID: "draft", Draft: "未发送的草稿"}
	stored := snapshot(tab)
	if stored.Draft != tab.Draft || len(stored.Messages) != 0 {
		t.Fatal("draft lost or injected into messages")
	}
	tab.Draft = ""
	if stored = snapshot(tab); stored.Draft != "" {
		t.Fatal("cleared draft survived")
	}
}

func TestSnapshotRejectsInvalidTranscriptWithoutReturningAnEmptySave(t *testing.T) {
	row := map[string]any{"role": "assistant", "content": "keep the previous snapshot"}
	row["cycle"] = row
	if s, err := snapshotForPersistence(&conversation{ID: "invalid", Messages: []map[string]any{row}}); err == nil || s.HasSnapshot {
		t.Fatalf("invalid history was treated as a writable snapshot: %+v, %v", s, err)
	}
	if s, err := snapshotForPersistence(&conversation{ID: "valid-empty"}); err != nil || !s.HasSnapshot {
		t.Fatalf("an intentionally empty conversation is valid: %+v, %v", s, err)
	}
}

func TestSnapshotClonesBothTranscriptArrayShapes(t *testing.T) {
	original := map[string]any{"text": "before"}
	row := map[string]any{
		"role": "assistant",
		"meta": []any{[]map[string]any(nil), []map[string]any{}, []any(nil), []any{},
			[]map[string]any{original}, []any{original}},
	}
	stored, err := snapshotForPersistence(&conversation{ID: "arrays", Messages: []map[string]any{row}})
	if err != nil {
		t.Fatal(err)
	}
	original["text"] = "after"
	meta, err := json.Marshal(stored.Messages[0]["meta"])
	if err != nil {
		t.Fatal(err)
	}
	want := "[null,[],null,[],[{\"text\":\"before\"}],[{\"text\":\"before\"}]]"
	if string(meta) != want {
		t.Fatalf("saved arrays lost ownership or JSON shape: %s, want %s", meta, want)
	}
}

func TestSnapshotRejectsSliceCyclesAndNestingLimit(t *testing.T) {
	untyped := make([]any, 1)
	untyped[0] = untyped
	typed := []map[string]any{{}}
	typed[0]["next"] = typed
	for _, value := range []any{untyped, typed} {
		row := map[string]any{"role": "assistant", "meta": value}
		stored, err := snapshotForPersistence(&conversation{ID: "cycle", Messages: []map[string]any{row}})
		if err == nil || !strings.Contains(err.Error(), "session snapshot contains a cycle") || stored.HasSnapshot {
			t.Fatalf("array cycle must not yield a writable snapshot: %+v, %v", stored, err)
		}
	}
	got, err := cloneSnapshotJSONValue([]any{"too deep"}, maxSnapshotCloneDepth, make(map[snapshotCloneVisit]struct{}))
	if got != nil || err == nil || !strings.Contains(err.Error(), "session snapshot nesting exceeds") {
		t.Fatalf("nested array did not keep the depth limit and nil result: %v, %v", got, err)
	}
}

func TestQuitPreflightWaitsForHistoryDeletion(t *testing.T) {
	a := &desktop{tabs: []*conversation{{ID: "deleting", deletingHistory: true}}}
	proceeded, cancelled := false, false
	a.prepareWindowClose(func() { proceeded = true }, func() { cancelled = true })
	if proceeded || !cancelled {
		t.Fatal("quit captured a stale transcript during history deletion")
	}
}

func TestUpdatePreflightDoesNotProceedWhileFileIsSaving(t *testing.T) {
	for _, inactive := range []bool{false, true} {
		t.Run(fmt.Sprintf("inactive=%t", inactive), func(t *testing.T) {
			file := &workspaceFile{Path: "saving.txt", Saving: newViewValue(true)}
			a := &desktop{workspaceFiles: map[string]*workspaceFile{"root": file}}
			if inactive {
				a.workspaceFiles["root"] = &workspaceFile{Path: "active.txt"}
				a.editorDocumentsByTab = map[string]map[string]*workspaceFile{"root": {file.Path: file}}
			}
			proceeded, cancelled := false, false
			a.prepareWindowClose(func() { proceeded = true }, func() { cancelled = true })
			if proceeded || !cancelled {
				t.Fatal("updating proceeded before file save finished")
			}
		})
	}
}

func TestUpdateCheckDecisions(t *testing.T) {
	for _, tc := range []struct {
		name                                          string
		can, auto, skipped, dismissed, staged, silent bool
		wantDownload                                  bool
		wantState                                     string
		wantOpen                                      bool
	}{
		{"automatic", true, true, false, false, false, true, true, "available", false},
		{"disabled", true, false, false, false, false, true, false, "available", false},
		{"unsupported-linux", false, true, false, false, false, true, false, "available", false},
		{"skipped", true, true, true, false, false, true, false, "available", false},
		{"legacy-dismissed", true, true, false, true, false, true, false, "available", false},
		{"already-staged", true, true, false, false, true, true, false, "ready", true},
		{"skipped-staged", true, true, true, false, true, true, false, "available", false},
		{"manual-available", true, true, false, false, false, false, true, "available", true},
		{"manual-disabled", true, false, false, false, false, false, false, "available", true},
		{"manual-staged", true, true, false, false, true, false, false, "ready", true},
		{"manual-skipped", true, true, true, false, false, false, false, "available", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &desktop{}
			result := backend.CheckForUpdatesResult{OK: true, Tag: "v1.29.0", CanAutoUpdate: tc.can, AutoUpdateEnabled: tc.auto, Skipped: tc.skipped}
			if tc.dismissed {
				a.prefs.DismissedUpdateTag = result.Tag
			}
			if tc.staged {
				result.StagedVersion = result.Tag
			}
			got := a.acceptUpdateCheck(result, "1.28.0", tc.silent)
			if got != tc.wantDownload || a.upd.status.peek().State != tc.wantState || a.upd.Open.Peek() != tc.wantOpen {
				t.Fatalf("download=%v state=%+v", got, a.upd.status.peek())
			}
		})
	}
	a := &desktop{}
	if a.acceptUpdateCheck(backend.CheckForUpdatesResult{OK: true, Tag: "v1.27.0"}, "1.28.0", true) || a.upd.status.peek().Tag != "" || a.upd.status.peek().State != "latest" {
		t.Fatal("offered a downgrade")
	}
}

func TestUpdateReopenPreservesPendingWork(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status updateStatus
		action string
	}{
		{"check", updateStatus{State: "checking", CheckBusy: true}, "正在检查更新…"},
		{"download", updateStatus{State: "downloading", Busy: true, Progress: 42}, "取消下载"},
		{"later", updateStatus{State: "ready", Progress: 100}, "跳过此版本"},
		{"save failed", updateStatus{State: "error", RetryApply: true, Error: "save"}, "重试"},
		{"quit failed", updateStatus{State: "error", Applied: true, RetryApply: true, Error: "quit"}, "重试"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// No backend is needed to reopen a dialog; a second job must not start.
			a := &desktop{prefs: defaultPrefs()}
			tt := ui.NewTester(a.updateDialog, 720, 500)
			t.Cleanup(tt.Close)
			s := tc.status
			s.Tag, s.CanAuto = "v1.29.0", true
			a.upd.status.set(s)
			a.startUpdate() // Header badge after closing the dialog.
			tt.Frame()
			if !tt.HasExactText(tc.action) || a.upd.status.peek() != s {
				t.Fatalf("reopen lost %q or changed the operation: %v, %+v", tc.action, tt.Texts(), a.upd.status.peek())
			}
			if s.Applied || s.Busy || s.CheckBusy {
				a.upd.Open.Set(false)
				a.checkUpdates(true)
				if a.upd.Open.Peek() {
					t.Fatal("automatic check opened a hidden update")
				}
				a.checkUpdates(false) // Settings and tray.
				if !a.upd.Open.Peek() || a.upd.status.peek() != s {
					t.Fatal("manual check did not restore the existing operation")
				}
			}
		})
	}
}

func TestUpdateEventsKeepOwnershipAndProgress(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	tt := ui.NewTester(a.updateDialog, 720, 500)
	t.Cleanup(tt.Close)
	a.upd.Open.Set(true)
	a.upd.status.set(updateStatus{Tag: "v1.29.0", State: "downloading", Busy: true})
	a.applyEvent("update:progress", map[string]any{"version": "v1.29.0", "stage": "download", "percent": 42, "bytesDownloaded": 420, "bytesTotal": 1000})
	tt.Frame()
	if !tt.HasExactText("42%") {
		t.Fatalf("the mounted update dialog did not show download progress: %v", tt.Texts())
	}
	if a.upd.status.peek().Progress != 42 || a.upd.status.peek().BytesNow != 420 || a.upd.status.peek().BytesTotal != 1000 {
		t.Fatalf("lost progress: %+v", a.upd.status.peek())
	}
	a.applyEvent("update:progress", map[string]any{"version": "v1.28.0", "percent": 99})
	if a.upd.status.peek().Progress != 42 {
		t.Fatal("stale version overwrote progress")
	}
	a.upd.status.change(func(u *updateStatus) { u.Cancelling = true })
	a.applyEvent("update:ready", map[string]any{"version": "v1.29.0"})
	if a.upd.status.peek().State == "ready" {
		t.Fatal("cancelled operation became ready")
	}
	a.applyEvent("update:cancelled", map[string]any{"version": "v1.29.0"})
	if !a.upd.status.peek().Busy {
		t.Fatal("event released ownership before worker completed")
	}
	a.finishUpdateDownload(backend.UpdateDownloadResult{Error: "cancelled"})
	if s := a.upd.status.peek(); s.Busy || s.Cancelling || s.State != "idle" || a.upd.Open.Peek() {
		t.Fatalf("cancelled worker left a blank dialog or busy state: %+v", s)
	}
}

func TestUpdatePreservesSilentErrorsAndWindowsExitMeaning(t *testing.T) {
	a := &desktop{}
	a.upd.status.set(updateStatus{Silent: true})
	a.updateFailed("network failed")
	if a.upd.Open.Peek() || !strings.Contains(a.upd.status.peek().SettingsNote, "network failed") {
		t.Fatal("background error opened a modal or was lost")
	}
	if strings.Contains(updateApplyLabel("windows"), "重启") || !strings.Contains(updateReadyNote("windows"), "重新打开") {
		t.Fatal("Windows promised an automatic relaunch")
	}
	if !strings.Contains(updateReadyNote("darwin"), "自动") {
		t.Fatal("macOS relaunch instructions missing")
	}
}

func TestWindowWriteBarrierWaitsForEveryQueueAndConsumesErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var failures windowWriteFailures
		failures.record("config", errors.New("disk full"))
		slow := make(chan struct{})
		done := make(chan error, 1)
		go func() { done <- waitWindowWrites(context.Background(), []<-chan struct{}{nil, slow}, &failures) }()
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("did not wait for session queue")
		default:
		}
		close(slow)
		synctest.Wait()
		if err := <-done; err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatal("save failure lost")
		}
		if err := waitWindowWrites(context.Background(), nil, &failures); err != nil {
			t.Fatal("consumed error poisoned retry")
		}
		failures.record("config", errors.New("old failure"))
		failures.record("config", nil)
		if err := failures.take(); err != nil {
			t.Fatal("successful retry did not clear failure")
		}
	})
}

func TestWindowWriteBarrierTimesOut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		var failures windowWriteFailures
		if err := waitWindowWrites(ctx, []<-chan struct{}{make(chan struct{})}, &failures); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("missing timeout: %v", err)
		}
	})
}

func TestUpdateRetryChecksEditorsBeforeRestart(t *testing.T) {
	for _, applied := range []bool{false, true} {
		file := &workspaceFile{Path: "notes.txt", Editor: emptyFileEditor(), Saving: newViewValue(true)}
		file.Editor.Buffer.Set("edited after restart failed")
		a := &desktop{workspaceFiles: map[string]*workspaceFile{"root": file}}
		a.upd.status.set(updateStatus{State: "preparing", Busy: true, RetryApply: true, Applied: applied, Error: "restart failed"})
		proceeded := false
		a.prepareUpdateClose(func() { proceeded = true })
		s := a.upd.status.peek()
		if proceeded || s.Busy || s.Applied != applied || !s.RetryApply || !file.Editor.Buffer.Modified() {
			t.Fatalf("update failed to protect dirty buffer: proceeded=%t status=%+v", proceeded, s)
		}
		if (applied && (s.State != "error" || s.Error != "restart failed")) || (!applied && s.State != "ready") {
			t.Fatalf("saving file did not leave update retryable: proceeded=%t status=%+v", proceeded, s)
		}
		file.Editor.Buffer.MarkSaved()
		file.Saving.Set(false)
		a.prepareUpdateClose(func() { proceeded = true })
		if !proceeded || a.upd.status.peek().Applied != applied {
			t.Fatal("retry after save must resume without forgetting an applied update")
		}
	}
}

func TestUpdateModalDismissalFollowsInstallationState(t *testing.T) {
	for _, dismiss := range []string{"Escape", "outside"} {
		t.Run(dismiss, func(t *testing.T) {
			a := &desktop{prefs: defaultPrefs()}
			tt := ui.NewTester(a.updateDialog, 720, 500)
			t.Cleanup(tt.Close)
			for _, stage := range []string{"downloading", "preparing", "applying", "restarting", "error"} {
				a.upd.Open.Set(true)
				a.upd.status.set(updateStatus{State: stage, Busy: stage != "error"})
				tt.Frame()
				if dismiss == "Escape" {
					tt.Key(0, ui.KeyEscape)
				} else {
					tt.ClickAt(ui.Point{X: 5, Y: 5})
				}
				tt.Frame()
				if a.upd.Open.Peek() != (stage != "error" && stage != "downloading") {
					t.Fatalf("%s: unexpected update visibility after %s", stage, dismiss)
				}
			}
		})
	}
}

func TestSettingsUpdateActionsFromBothSections(t *testing.T) {
	for _, section := range []string{"通用", "关于"} {
		t.Run(section, func(t *testing.T) {
			a := settingsLayoutFixture()
			a.settings.Tab = section
			a.settings.Modules["settingsGeneral"] = settingsGeneralSection("应用")
			a.upd.ReleaseBody = "Bundled release test notes"
			pending := updateStatus{State: "checking", CheckBusy: true}
			a.upd.status.set(pending)

			tt := ui.NewTester(func() {
				ui.Current().SetTheme(a.theme())
				a.viewRegion("settings", a.settingsPageBody)
			}, 1060, 820)
			t.Cleanup(tt.Close)
			if err := tt.Click(locales.Text("检查更新")); err != nil {
				t.Fatal(err)
			}
			if !a.upd.Open.Peek() || a.upd.status.peek() != pending {
				t.Fatal("settings did not reopen the in-progress check")
			}
			a.upd.Open.Set(false)
			if err := tt.Click(locales.Text("查看更新日志")); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if a.settings.Tab != "版本亮点" || !tt.HasText(a.upd.ReleaseBody) {
				t.Fatal("settings did not open the bundled release notes")
			}
		})
	}
}
