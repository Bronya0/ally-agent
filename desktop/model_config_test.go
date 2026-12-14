package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestAddModelUsesVisibleProvider(t *testing.T) {
	a := &desktop{config: backend.ConfigState{Models: []backend.ModelConfig{
		{ProviderName: "alpha", Model: "a1"}, {ProviderName: "beta", Model: "b1"},
	}}}
	a.config.LastUsedModel = modelIdentityPtr(a.config.Models[1])
	check := func(want string) {
		t.Helper()
		a.addModel()
		if got := a.modelDraft.ProviderName; got != want {
			t.Fatalf("new model provider = %q, want %q", got, want)
		}
		a.closeChatModelEditor()
	}
	check("beta")
	a.modelProvider.Set("alpha")
	check("alpha")
	a.modelSearch.Set("b1")
	check("beta")
	a.modelSearch.Set("")
	check("alpha")
	a.config.Models = nil
	check(customProviderName)
}

func TestModelEditorDeepSeekDefaultOnlyForNewModels(t *testing.T) {
	a := &desktop{}
	a.addModel()
	if a.modelDraft.Model != "deepseek-flash" {
		t.Fatalf("new model = %q", a.modelDraft.Model)
	}
	a.closeChatModelEditor()
	a.config.Models = []backend.ModelConfig{{Model: "deepseek-v4-flash", BaseURL: "https://api.deepseek.com"}}
	a.editModel(0)
	got, err := a.preparedModelDraft()
	if err != nil || got.Model != "deepseek-v4-flash" {
		t.Fatalf("existing model = %q, err = %v", got.Model, err)
	}
}

func TestModelEditorPreservesExplicitTokenParameter(t *testing.T) {
	for _, param := range []string{"auto", "max_tokens", "max_completion_tokens", "omit"} {
		model := backend.ModelConfig{ProviderName: "custom", Model: "gpt-5", BaseURL: "https://example.invalid/v1", TokenParam: param, MaxTokens: 8192, ContextWindow: 128000}
		a := &desktop{config: backend.ConfigState{Models: []backend.ModelConfig{model}}}
		a.editModel(0)
		got, err := a.preparedModelDraft()
		if err != nil {
			t.Fatal(err)
		}
		if got.TokenParam != param || got.MaxTokens != model.MaxTokens || got.ContextWindow != model.ContextWindow {
			t.Fatalf("editing changed request parameters: %+v", got)
		}
	}
}

// The editor's options must cover every format the app stores and shows: a value
// outside that list leaves the field reading as a raw identifier and hides the
// settings that depend on the format.
func TestModelEditorListsEveryStoredAPIFormat(t *testing.T) {
	labels := make(map[string]string, len(apiFormats))
	for _, format := range apiFormats {
		label := apiFormatLabel(format)
		if label == format {
			t.Fatalf("%q has no display name", format)
		}
		if other, dup := labels[label]; dup {
			t.Fatalf("%q and %q share the label %q", other, format, label)
		}
		labels[label] = format
	}
	for _, provider := range availableModelCatalog().Providers {
		if !slices.Contains(apiFormats, provider.APIFormat) {
			t.Fatalf("catalog provider %q uses %q, which the editor cannot show", provider.Name, provider.APIFormat)
		}
	}
}

func TestImageModelEditorKeyRowsAndAdvancedDraft(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	a.ensureImageModels()
	state := a.imageModels
	state.openForm(-1)
	tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.imageModelDialog() }, 1000, 860)
	t.Cleanup(tt.Close)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(locales.Text(label)); err != nil {
			t.Fatal(err)
		}
	}
	click(fmt.Sprintf(locales.Text("图片 API Key %d"), 1))
	tt.Type("fixture-key")
	click("＋ 添加 Key")
	second := fmt.Sprintf(locales.Text("图片 API Key %d"), 2)
	click(second)
	tt.Type("another-fixture")
	if !slices.Equal(state.draftKeys, []string{"fixture-key", "another-fixture"}) {
		t.Fatal("adding a key lost or disconnected an editable key row")
	}
	// The advanced toggle is below the keys in the scrolling form.
	if field, ok := tt.Find(second); ok {
		tt.Scroll(field.Center(), 0, 400)
	}
	click("高级设置")
	if _, ok := tt.Find(locales.Text("自定义请求头")); !ok {
		t.Fatal("the model editor did not expand advanced fields")
	}
	click("取消")
	if state.formOpen.Peek() || tt.HasExactText(locales.Text("添加生图模型")) {
		t.Fatal("cancelling left the editor visible")
	}
}
