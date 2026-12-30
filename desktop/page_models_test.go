// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"
	"testing"
	"time"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func clickModelControl(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(locales.Text(label)); err != nil {
		t.Fatal(err)
	}
}

func clickModelRole(t *testing.T, tt *ui.Tester, role ui.AccessRole, label string) {
	t.Helper()
	control, ok := tt.AccessByRole(role, locales.Text(label))
	if !ok || control.Offscreen {
		t.Fatalf("%s is not reachable (role %v)", label, role)
	}
	tt.ClickAt(control.Bounds.Center())
}

func TestModelProviderFilterRestoresSelectionAndClonesVisibleRow(t *testing.T) {
	a := &desktop{ready: true, page: "models", prefs: defaultPrefs(), config: backend.ConfigState{Models: []backend.ModelConfig{
		{ProviderName: "Atlas", Model: "a-chat"},
		{ProviderName: "Beacon", Model: "b-chat", APIKey: "fixture", ContextWindow: 1000000, MaxTokens: 384000},
	}}}
	tt := ui.NewTester(a.view, 960, 680)
	t.Cleanup(tt.Close)
	clickModelRole(t, tt, ui.RoleTab, "Beacon")
	if !tt.HasExactText("b-chat") || tt.HasExactText("a-chat") {
		t.Fatal("selecting a provider did not switch the list")
	}
	clickModelControl(t, tt, "搜索模型")
	tt.Type("a-chat")
	if !tt.HasExactText("a-chat") || tt.HasExactText("b-chat") {
		t.Fatal("search did not reveal a result from another provider")
	}
	tt.Key(0, ui.KeyEscape)
	if a.modelSearch.Peek() != "" || !tt.Focused(locales.Text("搜索模型")) || !tt.HasExactText("b-chat") || tt.HasExactText("a-chat") {
		t.Fatal("clearing the query lost focus or the previously selected provider")
	}
	out, hasOut := tt.Find("384k")
	ctx, hasCtx := tt.Find("1m")
	if !hasOut || !hasCtx || out.X >= ctx.X || !tt.HasExactText("384k") || !tt.HasExactText("1m") {
		t.Fatal("model token tags are missing")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, locales.Text("删除")); !ok {
		t.Fatal("delete is not directly available on the model row")
	}
	clickModelControl(t, tt, "复制")
	if !a.modelForm.Open.Peek() || !a.modelForm.CloneMode || a.modelDraft.ProviderName != "Beacon" || a.modelDraft.Model != "b-chat" || a.modelDraft.APIKey != "" {
		t.Fatal("copy did not start a credential-free draft of the visible model")
	}
}

func TestModelManagementRefreshKeepsImageDraftAndFocus(t *testing.T) {
	saved := backend.ImageModelConfig{ProviderName: "Fixture", Model: "image-fixture", Protocol: "openai-images", BaseURL: "https://example.invalid/v1"}
	a := &desktop{ready: true, page: "models", prefs: defaultPrefs(), config: backend.ConfigState{
		ImageGeneration: &backend.ImageGenerationConfig{Models: []backend.ImageModelConfig{saved}},
	}}
	tt := ui.NewTester(a.view, 1000, 780)
	t.Cleanup(tt.Close)
	clickModelControl(t, tt, "图片模型")
	clickModelControl(t, tt, "添加")
	clickModelRole(t, tt, ui.RoleTextField, "Model")
	tt.Type("temporary")
	a.touchUI("models")
	tt.Frame()
	a.prefs.Palette = paletteForest
	a.publishViewPrefs()
	tt.Frame()
	tt.Type("-draft")
	s := a.imageModels
	field, _ := tt.AccessByRole(ui.RoleTextField, "Model")
	if !s.formOpen.Peek() || !field.Focused || s.draft.Model != "temporary-draft" {
		t.Fatal("refreshing the list or changing the theme interrupted the active edit")
	}
	tt.Key(0, ui.KeyEscape)
	if s.formOpen.Peek() || !tt.Focused(locales.Text("添加")) {
		t.Fatal("Escape did not close the editor and restore the Add button's focus")
	}
	clickModelControl(t, tt, "编辑")
	if !s.formOpen.Peek() || s.draft.Model != saved.Model {
		t.Fatal("Edit did not open the saved model's draft")
	}
	clickModelControl(t, tt, "取消")
	if s.formOpen.Peek() || len(s.config.Models) != 1 || s.config.Models[0].Model != saved.Model {
		t.Fatal("cancelling the editor changed the saved models")
	}
}

func TestModelManagementVoiceEditorAppliesAndDiscardsEdits(t *testing.T) {
	const endpoint = "https://example.invalid/v1/audio/transcriptions"
	a := &desktop{ready: true, page: "models", prefs: defaultPrefs(), config: backend.ConfigState{
		VoiceModels: backend.NormalizeVoiceModels([]backend.VoiceModelConfig{{ID: "fixture", Endpoint: endpoint}}),
	}}
	tt := ui.NewTester(a.view, 1000, 780)
	t.Cleanup(tt.Close)
	clickModelControl(t, tt, "语音模型")
	clickModelControl(t, tt, "添加")
	s := a.voiceModels
	if !s.formOpen.Peek() || s.editing != -1 {
		t.Fatal("Add did not open a new voice draft")
	}
	tt.Key(0, ui.KeyEscape)
	clickModelControl(t, tt, "编辑")
	if !s.formOpen.Peek() || s.draft.ID != "fixture" {
		t.Fatal("Edit did not load the selected voice model")
	}
	// Install the result of an endpoint check without making a network call.
	s.endpoint.Set(voiceEndpointView{passed: voiceEndpointShape(s.requestDraft()), checked: true})
	tt.Frame()
	recorder, ok := tt.AccessByRole(ui.RoleButton, locales.Text("测试转写效果"))
	if !ok || recorder.Disabled {
		t.Fatal("a verified endpoint should allow the recorder to open")
	}
	clickModelControl(t, tt, "修改")
	clickModelRole(t, tt, ui.RoleTextField, "Endpoint")
	tt.Type("-draft")
	if !strings.Contains(s.draft.Endpoint, "-draft") {
		t.Fatal("the edited endpoint was not written back to the draft")
	}
	recorder, ok = tt.AccessByRole(ui.RoleButton, locales.Text("测试转写效果"))
	if !ok || !recorder.Disabled {
		t.Fatal("the recorder still trusts the previous endpoint after editing it")
	}
	clickModelControl(t, tt, "取消")
	if s.formOpen.Peek() || s.models[0].Endpoint != endpoint {
		t.Fatal("cancelling changed the saved voice endpoint")
	}
}

func TestWrappedImageDefaultsKeepBothSelectsReachable(t *testing.T) {
	const editModel = "Fixture / edit-image"
	const generateOnly = "Fixture / image-01"
	a := &desktop{ready: true, page: "models", prefs: defaultPrefs(), config: backend.ConfigState{
		ImageGeneration: &backend.ImageGenerationConfig{Models: []backend.ImageModelConfig{
			{ProviderName: "Fixture", Model: "edit-image", Protocol: "openai-images"},
			{ProviderName: "Fixture", Model: "image-01", Protocol: "minimax-images"},
		}},
	}}
	// No rendering coordinates: these controls must remain keyboard- and
	// pointer-reachable when the two caption/trigger pairs wrap.
	tt := ui.NewTester(a.view, 740, 620)
	t.Cleanup(tt.Close)
	clickModelControl(t, tt, "图片模型")
	for _, tc := range []struct {
		label        string
		generateOnly bool
	}{{"默认生图模型", true}, {"默认编辑模型", false}} {
		clickModelRole(t, tt, ui.RolePopUpButton, tc.label)
		if !tt.HasExactText(editModel) || tt.HasExactText(generateOnly) != tc.generateOnly {
			t.Fatalf("%s opened the wrong list of models, or did not open", tc.label)
		}
		tt.Key(0, ui.KeyEscape)
	}
}

func TestModelManagementPublishesChatModelDeletionInPlace(t *testing.T) {
	removed := backend.ModelConfig{ProviderName: "Fixture", Model: "deleted-chat-model"}
	cfg := backend.ConfigState{
		Models:        []backend.ModelConfig{removed},
		LastUsedModel: modelIdentityPtr(removed),
		ImageGeneration: &backend.ImageGenerationConfig{Models: []backend.ImageModelConfig{
			{ProviderName: "Fixture", Model: "retained-image-model"},
		}},
	}
	conv := &conversation{Model: modelOption(removed), Reasoning: "high"}
	a := &desktop{ready: true, page: "models", prefs: defaultPrefs(), config: cfg, tabs: []*conversation{conv}}
	tt := ui.NewTester(a.view, 1000, 700)
	t.Cleanup(tt.Close)
	if !tt.HasExactText(removed.Model) {
		t.Fatal("expected the model in the mounted list before deletion")
	}

	cfg.Models, cfg.LastUsedModel = nil, nil
	a.applyChatModelDeletion(cfg, modelIdentity(removed), modelOption(removed))
	tt.Frame()
	if tt.HasExactText(removed.Model) || tt.HasExactText(locales.Text("删除")) {
		t.Fatal("a deleted model is still present in the mounted list")
	}
	export, ok := tt.AccessByRole(ui.RoleButton, locales.Text("导出"))
	if !ok || !export.Disabled || conv.Model != "" || conv.Reasoning != "auto" {
		t.Fatal("deleting the last chat model left export or the conversation selection stale")
	}
	clickModelControl(t, tt, "图片模型")
	if !tt.HasExactText("retained-image-model") {
		t.Fatal("deleting a chat model affected the image registry")
	}
}

func TestImageModelSearchByProtocol(t *testing.T) {
	a := &desktop{}
	s := &imageModelsState{}
	s.config.Models = []backend.ImageModelConfig{
		{Model: "first", Protocol: "xai-images"},
		{Model: "second", Protocol: "openai-images"},
	}
	a.modelSearch.Set(" xAI ")
	if got := a.filteredImageModels(s); len(got) != 1 || got[0].Model != "first" {
		t.Fatalf("unexpected protocol matches: %v", got)
	}
}

func TestHeartbeatDialogChoices(t *testing.T) {
	a := &desktop{core: &backend.App{}, ready: true, page: "models", prefs: defaultPrefs(), config: backend.ConfigState{Models: []backend.ModelConfig{
		{ProviderName: "Atlas", Model: "shared"}, {ProviderName: "Beacon", Model: "shared", DisplayName: "Other", BaseURL: "https://b.example"},
	}}}
	tt := ui.NewTester(a.view, 960, 680)
	t.Cleanup(tt.Close)
	clickModelControl(t, tt, "心跳探测")
	if !tt.HasExactText("10 min") || tt.HasExactText("Other (shared)") || len(a.heartbeat.choices) != 0 {
		t.Fatalf("unexpected initial list: %v", tt.Texts())
	}
	clickModelControl(t, tt, "添加模型")
	clickModelControl(t, tt, "shared")
	clickModelRole(t, tt, ui.RoleTab, "Beacon")
	clickModelControl(t, tt, "搜索模型或供应商")
	tt.Type("ATLAS")
	if box, ok := tt.AccessByRole(ui.RoleCheckBox, "shared"); !ok || !box.Checked || tt.HasExactText("Other (shared)") {
		t.Fatalf("matching group not restored: %v", tt.Texts())
	}
	if _, visible := tt.AccessByRole(ui.RoleTab, "Beacon"); visible {
		t.Fatalf("group search: %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	if !tt.HasExactText("Other (shared)") {
		t.Fatal("clearing search did not restore Beacon")
	}
	tt.Type("BEACON shared B.EXAMPLE")
	if !tt.HasExactText("Other (shared)") {
		t.Fatalf("search: %v", tt.Texts())
	}
	clickModelControl(t, tt, "Other (shared)")
	clickModelControl(t, tt, "添加")
	if len(a.heartbeat.choices) != 2 || !tt.HasExactText("Atlas · shared") || !tt.HasExactText("Beacon · Other (shared)") {
		t.Fatalf("selection: %v", tt.Texts())
	}
	clickModelControl(t, tt, locales.Text("移除 ")+"Beacon · Other (shared)")
	if len(a.heartbeat.choices) != 1 || tt.HasExactText("Beacon · Other (shared)") {
		t.Fatal("remove failed")
	}
	clickModelControl(t, tt, "添加模型")
	if _, duplicate := tt.AccessByRole(ui.RoleCheckBox, "shared"); duplicate || !tt.HasExactText("Other (shared)") {
		t.Fatal("missing removed candidate")
	}
	clickModelControl(t, tt, "Other (shared)")
	clickModelControl(t, tt, "取消")
	if len(a.heartbeat.choices) != 1 {
		t.Fatal("canceled draft applied")
	}
	clickModelControl(t, tt, "10 min")
	clickModelControl(t, tt, "30 min")
	if a.heartbeat.interval != "30" {
		t.Fatal("interval not committed")
	}
	clickModelControl(t, tt, "30 min")
	clickModelControl(t, tt, "2 h")
	if a.heartbeat.interval != "120" {
		t.Fatal("hour interval not converted to minutes")
	}
	a.heartbeat.health.set(map[string]backend.HeartbeatHealth{a.heartbeat.choices[0].key: {Good: 3, Total: 4, OK: true, Millis: 250}})
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), " "), "75.0%") || len(a.heartbeat.choices) != 1 {
		t.Fatalf("refresh lost health or draft: %v", tt.Texts())
	}
	clickModelControl(t, tt, "取消")
	if a.heartbeat.choices != nil || a.heartbeat.health.peek() != nil {
		t.Fatal("dialog retained data")
	}
}

func TestHeartbeatAvailabilityOrder(t *testing.T) {
	h := heartbeatDialogState{choices: []heartbeatChoice{
		{provider: "A", key: "down"}, {provider: "Z", key: "pending"}, {provider: "Z", key: "failed"}, {provider: "Z", key: "ok"},
	}}
	h.health.set(map[string]backend.HeartbeatHealth{
		"ok": {Total: 2, Good: 1, OK: true}, "failed": {Total: 5, Good: 4}, "pending": {}, "down": {Total: 1},
	})
	h.sortChoices()
	for i, key := range []string{"ok", "down", "failed", "pending"} {
		if got := h.choices[i].key; got != key {
			t.Fatalf("position %d: got %s, want %s", i, got, key)
		}
	}
}

func TestHeartbeatRefreshKeepsTargets(t *testing.T) {
	a := &desktop{}
	choice := heartbeatChoice{key: "one", provider: "P", label: "M"}
	tt := ui.NewTester(func() { a.heartbeatRow(choice, func() {}) }, 760, 160)
	defer tt.Close()
	remove := locales.Text("移除 ") + "P · M"
	before, ok := tt.Find(remove)
	if !ok {
		t.Fatal("missing remove button")
	}
	h := backend.HeartbeatHealth{Total: 1, Good: 1, OK: true, AsOf: time.Date(2026, 12, 28, 0, 15, 0, 0, time.Local).Unix()}
	refresh := func() {
		a.heartbeat.health.set(map[string]backend.HeartbeatHealth{choice.key: h})
		tt.Frame()
	}
	refresh()
	if after, ok := tt.Find(remove); !ok || before.Center() != after.Center() {
		t.Error("first result moved the remove button")
	}
	chart, ok := tt.Find(locales.Text("近 72 小时 · 每格 1 小时 · 右侧最新"))
	if !ok {
		t.Fatal("missing chart")
	}
	tt.MoveTo(ui.Point{X: chart.X + chart.W - 1, Y: chart.Center().Y})
	tt.Advance(time.Second)
	if !tt.HasText("12-27 23:15") {
		t.Fatal("no initial hover detail")
	}
	h.AsOf += 3600
	h.Hours[71] = backend.HeartbeatAvailable
	refresh()
	if !tt.HasText("12-28 01:15 · " + locales.Text("可用")) {
		t.Fatalf("refresh lost the hovered hour: %v", tt.Texts())
	}
}

func TestHeartbeatHover(t *testing.T) {
	h := backend.HeartbeatHealth{AsOf: time.Date(2026, 12, 28, 0, 15, 0, 0, time.Local).Unix()}
	h.Hours[71] = backend.HeartbeatAvailable
	tt := ui.NewTester(func() { heartbeatChart(func() backend.HeartbeatHealth { return h }) }, 640, 140)
	t.Cleanup(tt.Close)
	r, ok := tt.Find(locales.Text("近 72 小时 · 每格 1 小时 · 右侧最新"))
	if !ok {
		t.Fatal("missing chart")
	}
	for _, tc := range []struct {
		x    float32
		want string
	}{{r.X + r.W - 1, "12-27 23:15 – 12-28 00:15 · " + locales.Text("可用")}, {r.X + 1, "12-25 00:15 – 12-25 01:15 · " + locales.Text("无数据")}} {
		tt.MoveTo(ui.Point{X: tc.x, Y: r.Center().Y})
		tt.Advance(700 * time.Millisecond)
		if _, found := tt.Find(tc.want); !found {
			t.Fatalf("want %s got %v", tc.want, tt.Texts())
		}
	}
}
