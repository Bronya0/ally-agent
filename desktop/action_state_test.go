// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func assertActionDisabled(t *testing.T, tt *ui.Tester, label string, want bool) {
	t.Helper()
	button, ok := tt.AccessByRole(ui.RoleButton, locales.Text(label))
	if !ok || button.Disabled != want {
		t.Fatalf("action %q: present %t, disabled %t; want disabled %t", label, ok, button.Disabled, want)
	}
}

func TestChatModelFetchUpdatesChoicesWithoutInterruptingDraft(t *testing.T) {
	a := &desktop{prefs: defaultPrefs(), modelEdit: -1, modelDraft: backend.ModelConfig{
		AuthType: "api_key", APIFormat: backend.APIFormatOpenAIChat,
	}}
	a.modelForm.Open.Set(true)
	tt := ui.NewTester(func() { a.chatModelDialog() }, 1000, 1000)
	t.Cleanup(tt.Close)
	tt.Frame()
	clickModelRole(t, tt, ui.RoleComboBox, "Model ID")
	tt.Type("fixture")
	a.modelForm.fetch.set(modelListFetch{busy: true})
	tt.Frame()
	assertActionDisabled(t, tt, "拉取模型", true)
	a.modelForm.fetch.set(modelListFetch{models: []string{"fixture-end-listed"}})
	tt.Frame()
	assertActionDisabled(t, tt, "拉取模型", false)
	tt.Type("-end")
	if a.modelDraft.Model != "fixture-end" {
		t.Fatalf("typing did not continue in the same model draft: %q", a.modelDraft.Model)
	}
	tt.Key(0, ui.KeyDown)
	if err := tt.Click("fixture-end-listed"); err != nil {
		t.Fatal(err)
	}
	if a.modelDraft.Model != "fixture-end-listed" {
		t.Fatalf("selected model = %q", a.modelDraft.Model)
	}
}

// Reproduce the fetched model list in the actual editor rather than an isolated
// choice control: the popup must clip to its surface and expose every result.
func TestChatModelFetchLongDropdownScrollsToLastModel(t *testing.T) {
	models := make([]string, 26)
	for i := range models {
		models[i] = fmt.Sprintf("fetched-model-%02d", i)
	}
	a := &desktop{prefs: defaultPrefs(), modelEdit: -1, modelDraft: backend.ModelConfig{
		AuthType: "api_key", APIFormat: backend.APIFormatOpenAIChat, Model: models[0],
	}}
	a.modelForm.Open.Set(true)
	a.modelForm.fetch.set(modelListFetch{models: models})
	tt := ui.NewTester(func() { a.chatModelDialog() }, 900, 740)
	t.Cleanup(tt.Close)
	tt.Frame()
	clickModelRole(t, tt, ui.RoleComboBox, "Model ID")
	tt.Advance(time.Second)
	popup, ok := tt.AccessByRole(ui.RoleList, "")
	if !ok || popup.Bounds.W <= 0 || popup.Bounds.H <= 0 {
		t.Fatal("missing fetched model list")
	}
	for _, m := range models {
		if opt, ok := tt.AccessNamed(m); !ok {
			t.Fatalf("missing fetched model %q", m)
		} else if opt.Bounds.W > 0 && opt.Bounds.H > 0 &&
			(opt.Bounds.Y < popup.Bounds.Y-1 || opt.Bounds.Y+opt.Bounds.H > popup.Bounds.Y+popup.Bounds.H+1) {
			t.Errorf("fetched model %q escaped popup: option=%+v popup=%+v", m, opt.Bounds, popup.Bounds)
		}
	}
	last := models[len(models)-1]
	tt.Scroll(popup.Bounds.Center(), 0, 2000)
	tt.Advance(time.Second)
	if err := tt.Click(last); err != nil {
		t.Fatalf("cannot select the final fetched model after scrolling: %v", err)
	}
	if a.modelDraft.Model != last || !a.modelForm.Open.Peek() {
		t.Fatalf("selection must update the draft without closing the dialog: %q", a.modelDraft.Model)
	}
}

func TestImportedModesDropOnlyAffectedCachedBalances(t *testing.T) {
	a := &desktop{}
	updated := backend.ModelConfig{ProviderName: "fixture", Model: "changed"}
	other := backend.ModelConfig{ProviderName: "fixture", Model: "kept"}
	cached := modelBalanceView{amount: "42", request: 9}
	a.modelForm.entryBalance.Set(modelIdentity(updated), cached)
	a.modelForm.entryBalance.Set(modelIdentity(other), cached)
	a.invalidateImportedModelBalances([]backend.ModelConfig{updated})
	if a.modelForm.entryBalance.Peek(modelIdentity(updated)) != (modelBalanceView{}) ||
		a.modelForm.entryBalance.Peek(modelIdentity(other)) != cached {
		t.Fatal("import kept stale credentials' balance or cleared a different model")
	}
}

func TestQuitConfirmationKeepsLiveEventsUntilConfirmed(t *testing.T) {
	conv := &conversation{ID: "fixture-running"}
	a := &desktop{tabs: []*conversation{conv}, confirmingClose: true}
	a.applyEvent("run:inject", map[string]any{"sessionId": conv.ID, "runId": "run"})
	if conv.Status != locales.Text("已注入新消息，继续执行…") {
		t.Fatalf("run event was lost during cancellable quit: %q", conv.Status)
	}
	conv.Status = ""
	a.confirmingClose, a.closing = false, true
	a.applyEvent("run:inject", map[string]any{"sessionId": conv.ID, "runId": "run"})
	if conv.Status != "" {
		t.Fatal("completed quit should still suppress chat events")
	}
}

func TestStartFailureDropsPendingCancellation(t *testing.T) {
	conv := &conversation{ID: "session", startSequence: 1}
	a := &desktop{tabs: []*conversation{conv}, sessionDeleting: map[string]bool{conv.ID: true}} // No disk writes.
	a.setConversationBusy(conv, true)
	a.cancelConversation(conv) // Esc before the backend supplies a run ID.
	a.setConversationBusy(conv, true)
	if !conv.CancelRequested {
		t.Fatal("the starting run lost its pending cancellation")
	}
	a.finishChatStart(conv, 1, "", errors.New("rejected"))
	if conv.Busy || conv.trayOutcome != "error" || len(conv.Messages) != 1 || str(conv.Messages[0], "content") != "rejected" {
		t.Fatal("an ordinary rejection must end the turn and report the failed send")
	}
	conv.startSequence++
	a.setConversationBusy(conv, true)
	if conv.CancelRequested {
		t.Fatal("the retry inherited the rejected run's cancellation")
	}
	a.finishChatStart(conv, 2, "retry", nil)
	if conv.RunID != "retry" {
		t.Fatal("a current acknowledgment should enable follow-up input before run:start")
	}
	a.applyEvent("run:start", map[string]any{"sessionId": conv.ID, "runId": "retry"})
	if !conv.Busy || conv.RunID != "retry" {
		t.Fatal("the retry did not take ownership of the conversation")
	}
}

func TestLateChatStartCannotReplaceAnotherRun(t *testing.T) {
	for _, result := range []string{"rejected", "accepted"} {
		t.Run(result, func(t *testing.T) {
			conv := &conversation{ID: "session", Busy: true, startSequence: 1}
			a := &desktop{tabs: []*conversation{conv}, sessionDeleting: map[string]bool{conv.ID: true}}
			if result == "accepted" {
				a.applyEvent("run:start", map[string]any{"sessionId": conv.ID, "runId": "first"})
				a.applyEvent("run:done", map[string]any{"sessionId": conv.ID, "runId": "first"})
			}
			api := map[string]any{"sessionId": conv.ID, "runId": "api"}
			a.applyEvent("run:start", api)
			a.applyEvent("run:retry", api)
			status := conv.Status
			if result == "accepted" {
				a.finishChatStart(conv, 1, "first", nil)
			} else {
				a.finishChatStart(conv, 1, "", errors.New("session already has an active run"))
				if len(a.notifications) == 0 {
					t.Fatal("the local send failure was not reported")
				}
			}
			if !conv.Busy || conv.RunID != "api" || conv.Status != status || conv.trayOutcome != "" || len(conv.Messages) != 0 {
				t.Fatal("the late start callback changed the active API run")
			}
			a.applyEvent("run:done", api)
			if conv.Busy || conv.trayOutcome != "done" {
				t.Fatal("lost the API run's completion")
			}
		})
	}
}

func TestLateChatStartCannotClaimNextPendingSend(t *testing.T) {
	conv := &conversation{ID: "session", Busy: true, startSequence: 2}
	a := &desktop{tabs: []*conversation{conv}, sessionDeleting: map[string]bool{conv.ID: true}}
	a.finishChatStart(conv, 1, "old", nil)
	if conv.RunID != "" {
		t.Fatal("an old run took ownership of the next send")
	}
	a.cancelConversation(conv)
	a.finishChatStart(conv, 1, "", errors.New("old rejection"))
	if !conv.Busy || !conv.CancelRequested {
		t.Fatal("the next send lost its queued Esc")
	}
}

func TestLateTerminalCannotFinishSuccessorRun(t *testing.T) {
	for _, terminal := range []string{"run:done", "run:error"} {
		conv := &conversation{ID: "session"}
		// Suppress disk writes when the current run finishes in this fixture.
		a := &desktop{tabs: []*conversation{conv}, sessionDeleting: map[string]bool{conv.ID: true}}
		emit := func(event, runID string) {
			a.applyEvent(event, map[string]any{"sessionId": conv.ID, "runId": runID})
		}
		emit("run:start", "old")
		emit("run:start", "new")
		emit("run:retry", "new")
		emit(terminal, "old")
		if !conv.Busy || conv.RunID != "new" || conv.uiState().Retry == nil || len(conv.Messages) != 0 {
			t.Fatalf("late %s changed the new run", terminal)
		}
		if a.pet.working["run:old"] || !a.pet.working["run:new"] {
			t.Fatalf("global activity lost the actual completion: %v", a.pet.working)
		}
		emit(terminal, "new")
		if conv.Busy || conv.RunID != "" || conv.uiState().Retry != nil {
			t.Fatalf("current %s was ignored", terminal)
		}
		status, verdict, rows := conv.Status, conv.trayOutcome, len(conv.Messages)
		if terminal == "run:done" {
			emit("run:error", "old")
		} else {
			emit("run:done", "old")
		}
		if conv.Status != status || conv.trayOutcome != verdict || len(conv.Messages) != rows {
			t.Fatalf("late terminal changed the verdict after %s", terminal)
		}
		// An explicit terminal without a matching start may still be legitimate
		// (e.g. a tab mounted after the run began).
		a.applyEvent("run:error", map[string]any{"sessionId": conv.ID, "runId": "unobserved", "error": "unobserved failure"})
		if conv.trayOutcome != "error" || conv.Status != "unobserved failure" {
			t.Fatal("a terminal from an unseen run was ignored")
		}
		emit("run:start", "next")
		if !conv.Busy || conv.RunID != "next" {
			t.Fatal("a subsequent run did not start")
		}
		emit("run:done", "")
		if conv.Busy || conv.RunID != "" || conv.trayOutcome != "done" {
			t.Fatal("terminal without a run ID no longer works")
		}
	}
}

func TestContextCompactionMethodUpdatesSettingsDraft(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	a.configDraft.AutoCompactMethod = "recent"
	tt := ui.NewTester(a.settingsContextCompact, 900, 550)
	t.Cleanup(tt.Close)
	if err := tt.Click(locales.Text("压缩方式")); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(locales.Text("LLM 全文总结")); err != nil {
		t.Fatal(err)
	}
	if got := a.settingsConfigDraft().AutoCompactMethod; got != "summary" {
		t.Fatalf("compact method selection was not saved in the draft: %q", got)
	}
}

func TestMountedEditorSaveTracksEditsAndFailedSave(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	file := &workspaceFile{Path: "fixture.go", Editor: &editor.State{Buffer: editor.NewBuffer("initial"), Label: "fixture editor"}}
	tt := ui.NewTester(func() { a.fileEditor(file, editorScope{}, 0) }, 800, 400)
	t.Cleanup(tt.Close)
	tt.Frame()
	assertActionDisabled(t, tt, "保存", true)
	if err := tt.Click("fixture editor"); err != nil {
		t.Fatal(err)
	}
	tt.Type("x")
	tt.Frame()
	if !file.Editor.Buffer.Modified() {
		t.Fatalf("fixture did not edit the mounted buffer: %q", file.Editor.Buffer.String())
	}
	assertActionDisabled(t, tt, "保存", false)
	if !tt.HasExactText("fixture.go ●") {
		t.Fatal("mounted editor did not show its dirty marker")
	}
	a.setWorkspaceFileSaving(file, true)
	tt.Frame()
	assertActionDisabled(t, tt, "保存", true)
	a.setWorkspaceFileSaving(file, false) // Failed write: keep the edit and allow retry.
	tt.Frame()
	assertActionDisabled(t, tt, "保存", false)
	if file.Editor.ReadOnly {
		t.Fatal("editor remained read-only after the save failed")
	}
	a.setWorkspaceFileSaving(file, true)
	file.Editor.Buffer.MarkSaved()
	a.setWorkspaceFileSaving(file, false)
	tt.Frame()
	assertActionDisabled(t, tt, "保存", true)
	if tt.HasExactText("fixture.go ●") {
		t.Fatal("mounted editor still looks dirty after save")
	}
}

func TestSSHTestBusyUpdatesWithoutReplacingEditor(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	a.openSSHEditor("", "")
	tt := ui.NewTester(func() { a.sshEditorDialog() }, 900, 1000)
	t.Cleanup(tt.Close)
	tt.Frame()
	clickModelRole(t, tt, ui.RoleComboBox, "分组")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("fixture-group")
	a.sshF.EditorTestBusy.Set(true)
	tt.Frame()
	assertActionDisabled(t, tt, "测试", true)
	a.sshF.EditorTestBusy.Set(false)
	tt.Frame()
	assertActionDisabled(t, tt, "测试", false)
	tt.Type("-end")
	if a.sshF.GroupInput != "fixture-group-end" {
		t.Fatalf("typing did not continue in the same SSH draft: %q", a.sshF.GroupInput)
	}
}

func TestMCPImportCancelAndErrorUnlockMountedActions(t *testing.T) {
	a := &desktop{ready: true, page: "mcp", prefs: defaultPrefs()}
	tt := ui.NewTester(a.view, 1000, 750)
	t.Cleanup(tt.Close)
	for _, problem := range []string{"", "fixture import rejected"} {
		a.mcpF.ImportBusy.Set(true)
		tt.Frame()
		assertActionDisabled(t, tt, "导入", true)
		assertActionDisabled(t, tt, "添加", true)
		a.finishMCPImport(nil, "", problem)
		tt.Frame()
		assertActionDisabled(t, tt, "导入", false)
		assertActionDisabled(t, tt, "添加", false)
	}
}

func TestVoiceTranscriptPublishesFinalAndIgnoresClosedRecorder(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	a.ensureVoiceModels()
	s := a.voiceModels
	s.recorderOpen.Set(true)
	tt := ui.NewTester(func() { a.voiceRecorderContent(s) }, 650, 450)
	t.Cleanup(tt.Close)
	s.testBusy.Set(true)
	s.transcript.Set("fixture partial")
	tt.Frame()
	if !tt.HasExactText("fixture partial") {
		t.Fatal("partial transcript did not reach the mounted recorder")
	}
	epoch := s.recordEpoch
	s.finishTranscript(epoch, " fixture final ", nil)
	tt.Frame()
	if s.testBusy.Peek() || tt.HasExactText("fixture partial") || !tt.HasExactText("fixture final") {
		t.Fatal("final transcript did not replace the partial or unlock the recorder")
	}
	a.cancelVoiceRecording()
	s.recorderOpen.Set(true)
	s.transcript.Set("")
	s.finishTranscript(epoch, "late result", nil)
	tt.Frame()
	if s.transcript.Peek() != "" || tt.HasExactText("late result") {
		t.Fatal("a closed recorder updated the new recording panel")
	}
}

func TestImageTestResultUpdatesOnlyCurrentDialog(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	a.ensureImageModels()
	s := a.imageModels
	id := backend.ModelIdentity{ProviderName: "fixture", Model: "image"}
	s.openTest(id)
	old := s.test.Peek()
	s.openTest(id)
	current := s.test.Peek()
	tt := ui.NewTester(a.imageModelTestDialog, 900, 700)
	t.Cleanup(tt.Close)
	clickModelRole(t, tt, ui.RoleTextField, "提示词")
	tt.Type("fixture prompt")
	current.busy.Set(true)
	tt.Frame()
	assertActionDisabled(t, tt, "文生图", true)
	s.finishTest(old, backend.GeneratedImage{Prompt: "late image"}, nil, nil)
	if len(old.results.peek()) != 0 || !current.busy.Peek() {
		t.Fatal("a late image was installed after its dialog was replaced")
	}
	s.finishTest(current, backend.GeneratedImage{}, nil, errors.New("fixture failure"))
	tt.Frame()
	assertActionDisabled(t, tt, "文生图", false)
	if !tt.HasExactText("fixture failure") || !tt.Focused(locales.Text("提示词")) || current.prompt.Peek() != "fixture prompt" {
		t.Fatal("image test failure did not reach the dialog without disturbing the prompt")
	}
}

func TestNormalQuitWaitsForTranscriptTerminationBeforeSaving(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	tab := &conversation{ID: "quit-completion", Workspace: t.TempDir(), RunID: "existing-run", Busy: true,
		Messages: []map[string]any{{"role": "user", "content": "question"}, {"role": "assistant", "content": "first "}}}
	untouched := &conversation{ID: "not-active"}
	a.tabs = []*conversation{tab, untouched}
	a.closing = true
	a.quitDrain = a.collectQuitTranscripts()
	if err := a.core.SaveSession(snapshot(tab)); err != nil {
		t.Fatal(err)
	}
	if !a.quitDrain.pending() {
		t.Fatal("pre-run-end snapshot cannot be final")
	}
	a.applyEvent("run:start", map[string]any{"sessionId": untouched.ID, "runId": "unrelated-run"})
	if untouched.Busy {
		t.Fatal("quit must not start tracking unrelated runs")
	}
	a.applyEvent("run:delta", map[string]any{"sessionId": tab.ID, "runId": "unrelated-run", "content": "wrong"})
	a.applyEvent("run:delta", map[string]any{"sessionId": tab.ID, "runId": tab.RunID, "content": "last"})
	if !a.quitDrain.pending() {
		t.Fatal("a late delta does not finish the run")
	}
	a.applyEvent("sub:done", map[string]any{"sessionId": tab.ID, "id": "child", "summary": "kept child summary"})
	a.applyEvent("run:done", map[string]any{"sessionId": tab.ID, "runId": tab.RunID})
	if a.quitDrain.pending() || tab.Busy {
		t.Fatal("terminal event should allow the final snapshot")
	}
	var saveErr error
	saves := 0
	drain := a.quitDrain
	afterDrain := func() {
		saves++
		saveErr = a.flushWindowWritesNow(windowWriteTimeout)
	}
	a.checkQuitTranscripts(drain, afterDrain)
	a.checkQuitTranscripts(drain, afterDrain) // A stale poll cannot start another final save.
	if saves != 1 || saveErr != nil {
		t.Fatalf("normal quit did not finish with one successful save: calls=%d err=%v", saves, saveErr)
	}
	restored, err := a.core.LoadSession(tab.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.Messages) != 3 || str(restored.Messages[1], "content") != "first last" || restored.Messages[1]["roundStats"] == nil || str(restored.Messages[2], "summary") != "kept child summary" {
		t.Fatalf("normal quit lost late terminal data: %+v", restored.Messages)
	}
}

func TestNormalQuitWaitsForWindowCompactionResult(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	tab := &conversation{ID: "compaction-quit", Workspace: t.TempDir(), Draft: "next prompt",
		Messages: []map[string]any{{"role": "user", "content": "old request"}}}
	other := &conversation{ID: "second-tab", Workspace: t.TempDir()}
	st := tab.uiState()
	st.CompactBusy, st.compactResultWait = true, true
	a.ready, a.tabs = true, []*conversation{tab, other}
	a.applyEvent("compact:done", map[string]any{"sessionId": tab.ID, "ok": true})
	if !st.CompactBusy {
		t.Fatal("progress completion released the manual compaction before applying its result")
	}
	if a.send(tab, tab.Draft) || tab.Draft != "next prompt" || len(a.notifications) != 0 {
		t.Fatal("the pending result must block a new send without touching the draft")
	}
	a.detachWorkspaceTab(0)
	a.newSession()
	if len(a.tabs) != 3 || a.tabs[0] != tab {
		t.Fatal("detaching or creating a conversation hid the pending compaction tab")
	}

	a.closing, a.quitDrain = true, a.collectQuitTranscripts()
	if !a.quitDrain.pending() {
		t.Fatal("normal quit did not retain the pending manual result")
	}
	a.finishCompact(tab, map[string]any{"summary": "saved compaction result"}, false)
	if a.quitDrain.pending() {
		t.Fatal("an applied compaction must not block quit")
	}
	called := false
	a.checkQuitTranscripts(a.quitDrain, func() {
		called = true
		if err := a.flushWindowWritesNow(windowWriteTimeout); err != nil {
			t.Fatal(err)
		}
	})
	restored, err := a.core.LoadSession(tab.ID)
	if !called || err != nil || len(restored.Messages) != 1 ||
		str(restored.Messages[0], "content") != "saved compaction result" || restored.Draft != "next prompt" {
		t.Fatalf("quit lost the applied summary or draft: %+v, err=%v", restored, err)
	}
}

func TestNormalQuitStandaloneCompactionStopsWaitingOnTerminalEvent(t *testing.T) {
	tab := &conversation{ID: "api-compaction"}
	tab.uiState().CompactBusy = true
	a := &desktop{tabs: []*conversation{tab}}
	a.closing, a.quitDrain = true, a.collectQuitTranscripts()
	if !a.quitDrain.pending() {
		t.Fatal("quit did not track the already running API compaction")
	}
	a.applyEvent("compact:done", map[string]any{"sessionId": tab.ID, "ok": false})
	if a.quitDrain.pending() {
		t.Fatal("quit must not wait for a desktop-only result callback for API compaction")
	}
}

func TestNormalQuitTimeoutKeepsWindowOpenAndAllowsRetry(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	tab := &conversation{ID: "timeout-quit", Workspace: t.TempDir(), RunID: "slow", Busy: true}
	a.tabs = []*conversation{tab}
	a.closing, a.quitDrain = true, a.collectQuitTranscripts()
	drain := a.quitDrain
	drain.deadline = time.Now().Add(-time.Second)
	a.checkQuitTranscripts(drain, func() { t.Fatal("timed-out quit must not start the final save") })
	if a.closing || a.quitDrain != nil || a.quitReady || !tab.Busy || len(a.notifications) == 0 {
		t.Fatal("timeout should preserve the live tab and show why the window stayed open")
	}
	a.applyEvent("run:done", map[string]any{"sessionId": tab.ID, "runId": tab.RunID})
	if tab.Busy {
		t.Fatal("the original run should still be able to finish after a quit timeout")
	}
	done := false
	a.closing = true
	a.drainQuitTranscripts(func() { done = true })
	if !done {
		t.Fatal("retry after the run finished should proceed directly")
	}
	if err := a.flushWindowWritesNow(windowWriteTimeout); err != nil {
		t.Fatal(err)
	}
}
