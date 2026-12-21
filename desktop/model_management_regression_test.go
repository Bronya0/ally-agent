package desktop

import (
	backend "ally-dev/internal/app"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestChatModelProviderPresetUpdatesMountedDraftFields(t *testing.T) {
	provider := availableModelCatalog().Providers[0]
	if len(provider.Models) == 0 {
		t.Fatal("fixture provider lacks models")
	}
	a := &desktop{prefs: defaultPrefs(), modelEdit: -1, modelDraft: backend.ModelConfig{
		AuthType: "api_key", APIFormat: backend.APIFormatOpenAIChat, ProviderName: "custom fixture", BaseURL: "https://before.invalid/v1", Model: "old-model",
	}}
	a.modelForm.Open.Set(true)
	tt := ui.NewTester(func() { a.chatModelDialog() }, 1100, 1000)
	t.Cleanup(tt.Close)
	clickModelRole(t, tt, ui.RoleComboBox, "供应商快速配置")
	tt.Type(catalogProviderLabel(provider))
	tt.Key(0, ui.KeyDown)
	if err := tt.Click(catalogProviderLabel(provider)); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.modelDraft.BaseURL != provider.BaseURL || a.modelDraft.Model != provider.Models[0].ID {
		t.Fatalf("provider did not configure draft: %s / %s", a.modelDraft.BaseURL, a.modelDraft.Model)
	}
	base, ok := tt.AccessByRole(ui.RoleTextField, "Base URL")
	if !ok || base.Value != provider.BaseURL {
		t.Fatalf("mounted URL is stale: %v", base)
	}
	model, ok := tt.AccessByRole(ui.RoleComboBox, "Model ID")
	if !ok || model.Value != provider.Models[0].ID {
		t.Fatalf("mounted model is stale: %v", model)
	}
	if _, ok := tt.AccessByRole(ui.RoleComboBox, "供应商模型"); !ok {
		t.Fatal("provider model picker not shown")
	}
	clickModelRole(t, tt, ui.RoleComboBox, "供应商模型")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("custom-next")
	tt.Type("-model")
	model, ok = tt.AccessByRole(ui.RoleComboBox, "Model ID")
	providerModel, providerOK := tt.AccessByRole(ui.RoleComboBox, "供应商模型")
	if !ok || model.Value != "custom-next-model" || !providerOK || !providerModel.Focused {
		t.Fatalf("custom model did not refresh dependent input or lost source focus: %v / %v", model, providerModel)
	}
}

func TestChatModelEndpointEditInvalidatesFetchedChoices(t *testing.T) {
	a := &desktop{prefs: defaultPrefs(), modelEdit: -1, modelDraft: backend.ModelConfig{
		AuthType: "api_key", APIFormat: backend.APIFormatOpenAIChat, BaseURL: "https://old.invalid/v1", Model: "old-model",
	}}
	a.modelForm.Open.Set(true)
	a.modelForm.fetch.set(modelListFetch{models: []string{"old-endpoint-model"}, note: "fetched fixture"})
	tt := ui.NewTester(func() { a.chatModelDialog() }, 1100, 1000)
	t.Cleanup(tt.Close)
	clickModelRole(t, tt, ui.RoleTextField, "Base URL")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("https://new.invalid/v1")
	tt.Frame()
	if a.modelDraft.BaseURL != "https://new.invalid/v1" {
		t.Fatalf("url not typed: %q", a.modelDraft.BaseURL)
	}
	if fetch := a.modelForm.fetch.peek(); len(fetch.models) > 0 || fetch.note != "" || fetch.busy {
		t.Fatalf("old endpoint fetch still visible: %+v", fetch)
	}
	field, ok := tt.AccessByRole(ui.RoleTextField, "Base URL")
	if !ok || !field.Focused {
		t.Fatalf("endpoint editing lost focus: %+v", field)
	}
	tt.Type("/extra")
	if a.modelDraft.BaseURL != "https://new.invalid/v1/extra" {
		t.Fatalf("continued endpoint typing failed: %q", a.modelDraft.BaseURL)
	}
}

func TestVoiceModelCredentialEditInvalidatesEndpointCheck(t *testing.T) {
	a := &desktop{ready: true, page: "models", prefs: defaultPrefs(), config: backend.ConfigState{
		VoiceModels: backend.NormalizeVoiceModels([]backend.VoiceModelConfig{{ID: "fixture", Endpoint: "https://example.invalid/v1/audio/transcriptions", APIKey: "original-secret"}}),
	}}
	tt := ui.NewTester(a.view, 1000, 1000)
	t.Cleanup(tt.Close)
	clickModelControl(t, tt, "语音模型")
	clickModelControl(t, tt, "编辑")
	s := a.voiceModels
	s.endpoint.Set(voiceEndpointView{passed: voiceEndpointShape(s.requestDraft()), checked: true})
	s.fetch.set(modelListFetch{models: []string{"old-service-model"}, note: "old result"})
	tt.Frame()
	assertActionDisabled(t, tt, "测试转写效果", false)
	clickModelRole(t, tt, ui.RoleTextField, "API Key")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("replacement-secret")
	tt.Frame()
	if s.draft.APIKey != "replacement-secret" {
		t.Fatal("credential edit did not reach draft")
	}
	assertActionDisabled(t, tt, "测试转写效果", true)
	if fetch := s.fetch.peek(); len(fetch.models) != 0 || fetch.note != "" {
		t.Fatalf("voice connection edit retained stale model list: %+v", fetch)
	}
}

func TestChatModelFirstCredentialEditInvalidatesFetchedChoices(t *testing.T) {
	a := &desktop{prefs: defaultPrefs(), modelEdit: -1, modelKeys: []string{"old-secret", "fallback"}, modelDraft: backend.ModelConfig{
		AuthType: "api_key", APIFormat: backend.APIFormatOpenAIChat,
	}}
	a.modelForm.Open.Set(true)
	a.modelForm.fetch.set(modelListFetch{models: []string{"old-model"}, note: "fetched fixture"})
	tt := ui.NewTester(func() { a.chatModelDialog() }, 1100, 1000)
	t.Cleanup(tt.Close)
	clickModelRole(t, tt, ui.RoleTextField, "API Key 1")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("new-secret")
	tt.Frame()
	if a.modelKeys[0] != "new-secret" || a.modelKeys[1] != "fallback" {
		t.Fatal("password binding did not preserve both credentials")
	}
	if f := a.modelForm.fetch.peek(); len(f.models) != 0 || f.note != "" {
		t.Fatalf("credential change retained previous catalog: %+v", f)
	}
	field, ok := tt.AccessByRole(ui.RoleTextField, "API Key 1")
	if !ok || !field.Focused {
		t.Fatal("credential edit lost focus")
	}
}

func TestChatModelCustomHeaderEditInvalidatesFetchedChoices(t *testing.T) {
	a := &desktop{modelHeaders: `{"X-Header":"old"}`}
	a.modelForm.AdvancedOpen = true
	a.modelForm.fetch.set(modelListFetch{models: []string{"old-model"}, note: "fetched"})
	tt := ui.NewTester(func() {
		a.modelHeaderFields("model", "custom-headers", &a.modelForm.AdvancedOpen, &a.modelHeaders, 90, "", a.invalidateModelFetch)
	}, 600, 260)
	t.Cleanup(tt.Close)
	// A labelled native multiline field keeps its user edits and triggers the
	// same invalidation as endpoint and credential changes.
	if err := tt.Click("自定义请求头"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type(`{"X-Header":"new"}`)
	tt.Frame()
	if a.modelHeaders != `{"X-Header":"new"}` {
		t.Fatalf("headers not updated: %q", a.modelHeaders)
	}
	if f := a.modelForm.fetch.peek(); len(f.models) != 0 || f.note != "" {
		t.Fatalf("header edit retained previous catalog: %+v", f)
	}
}
