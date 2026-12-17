// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"errors"
	"testing"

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
	tt := ui.NewTester(func() { a.fileEditor(file, "", 0) }, 800, 400)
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
