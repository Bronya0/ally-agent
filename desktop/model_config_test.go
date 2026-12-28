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

func TestModelEditorPreservesOutputAndContextLimits(t *testing.T) {
	model := backend.ModelConfig{ProviderName: "custom", Model: "gpt-5", BaseURL: "https://example.invalid/v1", MaxTokens: 4194304, ContextWindow: 4194304}
	a := &desktop{config: backend.ConfigState{Models: []backend.ModelConfig{model}}}
	a.editModel(0)
	got, err := a.preparedModelDraft()
	if err != nil || got.MaxTokens != model.MaxTokens || got.ContextWindow != model.ContextWindow {
		t.Fatalf("editing changed request parameters: %+v %v", got, err)
	}
}

func TestNewModelDefaultsToAutoEffort(t *testing.T) {
	a := &desktop{}
	a.addModel()
	got, err := a.preparedModelDraft()
	if err != nil || got.ReasoningEffort != "auto" {
		t.Fatalf("new model effort = %q, err = %v", got.ReasoningEffort, err)
	}
	a.modelDraft.ReasoningEffort = "max"
	got, err = a.preparedModelDraft()
	if err != nil || got.ReasoningEffort != "max" {
		t.Fatalf("explicit model effort = %q, err = %v", got.ReasoningEffort, err)
	}
}

func TestModelEditorAdvancedOverrides(t *testing.T) {
	a := &desktop{}
	a.addModel()
	a.modelDraft.TokenField = "max_completion_tokens"
	a.modelBody = `{"reasoning_effort":"ultra","stream_options":null}`
	got, err := a.preparedModelDraft()
	if err != nil || got.TokenField != "max_completion_tokens" || string(got.CustomBody["stream_options"]) != "null" {
		t.Fatalf("advanced draft lost: %v %v", got.CustomBody, err)
	}
	a.modelBody = `{"messages":[]}`
	if _, err := a.preparedModelDraft(); err == nil {
		t.Fatal("protected field accepted")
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

func TestModelIdentityIncludesSourceBaseURL(t *testing.T) {
	a := modelIdentity(backend.ModelConfig{ProviderName: "Relay", Model: "same", BaseURL: " https://a.example/v1/ "})
	b := modelIdentity(backend.ModelConfig{ProviderName: "Relay", Model: "same", BaseURL: "https://b.example/v1"})
	same := modelIdentity(backend.ModelConfig{ProviderName: "Relay", Model: "same", BaseURL: "https://a.example/v1"})
	if a.BaseURL != "https://a.example/v1" || !sameModelIdentity(a, same) || sameModelIdentity(a, b) {
		t.Fatalf("identity = %#v vs %#v", a, b)
	}
	if !sameModelSource(a, b) {
		t.Fatal("same provider/model/account must share source fields")
	}
}

func TestChatConfigResolvesSelectedSource(t *testing.T) {
	first := backend.ModelConfig{ProviderName: "Relay", Model: "same", BaseURL: "https://a.example/v1", APIKey: "ka", ModelID: "m_a"}
	second := backend.ModelConfig{ProviderName: "Relay", Model: "same", BaseURL: "https://b.example/v1", APIKey: "kb", ModelID: "m_b"}
	a := &desktop{config: backend.ConfigState{Models: []backend.ModelConfig{first, second}}}
	label := modelOption(first)
	conv := &conversation{ID: "s", Model: label, ModelRef: modelIdentityPtr(second)}
	cfg, ok := a.chatConfig(conv)
	if !ok || cfg.BaseURL != second.BaseURL || cfg.APIKey != "kb" {
		t.Fatalf("chat config = (%q, %q, %v)", cfg.BaseURL, cfg.APIKey, ok)
	}
	legacy := &conversation{ID: "legacy", Model: label}
	if _, ok := a.chatConfig(legacy); ok {
		t.Fatal("ambiguous legacy label selected a source")
	}
	a.config.Models = []backend.ModelConfig{first}
	if cfg, ok := a.chatConfig(legacy); !ok || cfg.BaseURL != first.BaseURL || cfg.APIKey != "ka" {
		t.Fatalf("unique legacy label = (%q, %q, %v)", cfg.BaseURL, cfg.APIKey, ok)
	}
}

func TestModelReasoningResolvesBySourceIdentity(t *testing.T) {
	first := backend.ModelConfig{ProviderName: "Relay", Model: "same", BaseURL: "https://a.example/v1", ReasoningEffort: "low"}
	second := backend.ModelConfig{ProviderName: "Relay", Model: "same", BaseURL: "https://b.example/v1", ReasoningEffort: "high"}
	cfg := backend.ConfigState{Models: []backend.ModelConfig{first, second}}
	ref := modelIdentity(second)
	if level, ok := modelReasoning(cfg, &ref, modelOption(second)); !ok || level != "high" {
		t.Fatalf("source reasoning = (%q, %v)", level, ok)
	}
	if _, ok := modelReasoning(cfg, nil, modelOption(first)); ok {
		t.Fatal("ambiguous legacy label resolved to a source")
	}
	single := backend.ConfigState{Models: []backend.ModelConfig{first}}
	if level, ok := modelReasoning(single, nil, modelOption(first)); !ok || level != "low" {
		t.Fatalf("unique legacy reasoning = (%q, %v)", level, ok)
	}
}

func TestModelMenuKeysDistinguishIdenticalLabels(t *testing.T) {
	models := []backend.ModelConfig{
		{ProviderName: "Relay", Model: "same", BaseURL: "https://a.example/v1", ModelID: "m_a"},
		{ProviderName: "Relay", Model: "same", BaseURL: "https://b.example/v1", ModelID: "m_b"},
	}
	var catalog modelMenuCatalog
	catalog.refresh(models)
	if len(catalog.entries) != 2 || catalog.entries[0].key == catalog.entries[1].key || !catalog.entries[0].dup || catalog.entries[1].source != "b.example/v1" {
		t.Fatalf("entries = %+v", catalog.entries)
	}
	conv := &conversation{Model: modelOption(models[1]), ModelRef: modelIdentityPtr(models[1])}
	if key := modelSelectionKey(conv, false, catalog.entries); key != "m_b" {
		t.Fatalf("selected key = %q", key)
	}
	if !entryMatchesRecent(catalog.entries[0], modelOption(models[0])) || !entryMatchesRecent(catalog.entries[0], "m_a") || entryMatchesRecent(catalog.entries[0], "m_b") {
		t.Fatal("recent matching lost old labels or confused sources")
	}
	a := &desktop{config: backend.ConfigState{Models: models}}
	if got := a.modelLabelWithSource(conv.Model, conv.ModelRef); got != chatModelMenuLabel(conv.Model)+" · b.example/v1" {
		t.Fatalf("button label = %q", got)
	}
	if got := a.modelLabelWithSource(modelOption(models[0]), modelIdentityPtr(models[0])); got != chatModelMenuLabel(conv.Model)+" · a.example/v1" {
		t.Fatalf("first source label = %q", got)
	}
}

func TestUpdateModelLabelsFollowsSourceEditOnlyForTarget(t *testing.T) {
	first := backend.ModelConfig{ProviderName: "Relay", Model: "same", BaseURL: "https://a.example/v1"}
	second := backend.ModelConfig{ProviderName: "Relay", Model: "same", BaseURL: "https://b.example/v1"}
	edited := first
	edited.BaseURL = "https://c.example/v1"
	tabA := &conversation{Model: modelOption(first), ModelRef: modelIdentityPtr(first), SubagentModel: &backend.SubagentModelSelection{Model: modelIdentity(first), ReasoningEffort: "auto"}}
	tabB := &conversation{Model: modelOption(second), ModelRef: modelIdentityPtr(second)}
	a := &desktop{tabs: []*conversation{tabA, tabB}, openSessions: map[string]*conversation{"b": tabB}}
	before := modelIdentity(first)
	a.updateModelLabels(&before, edited)
	if tabA.ModelRef == nil || tabA.ModelRef.BaseURL != edited.BaseURL || tabA.SubagentModel.Model.BaseURL != edited.BaseURL {
		t.Fatalf("edited source did not follow: %+v %+v", tabA.ModelRef, tabA.SubagentModel)
	}
	if tabB.ModelRef == nil || tabB.ModelRef.BaseURL != second.BaseURL {
		t.Fatalf("other source was rewritten: %+v", tabB.ModelRef)
	}
}

func TestNormalizeRecentModelsAcrossUpgrade(t *testing.T) {
	a := backend.ModelConfig{ModelID: "a", Model: "alpha"}
	b := backend.ModelConfig{ModelID: "b", Model: "beta"}
	c := backend.ModelConfig{ModelID: "c", Model: "beta", BaseURL: "https://other.example"}
	models := []backend.ModelConfig{a, b, c}
	for _, old := range [][]string{{"a", modelOption(a), modelOption(b), "c"}, {modelOption(a), "a", "c", modelOption(b)}} {
		got := normalizeRecentModels(models, old)
		if len(got) != 2 || got[0] != "a" || got[1] != "c" {
			t.Fatalf("recent models = %v", got)
		}
	}
}

func TestChatModelEditorRetainsKeyAndHeaderDrafts(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	a.editModel(-1)
	a.modelForm.Open.Set(true)
	tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.chatModelDialog() }, 1000, 860)
	t.Cleanup(tt.Close)
	clickModelControl(t, tt, "API Key 1")
	tt.Type("first-fixture")
	clickModelControl(t, tt, "＋ 添加 Key")
	clickModelControl(t, tt, "API Key 2")
	tt.Type("second-fixture")
	if !slices.Equal(a.modelKeys, []string{"first-fixture", "second-fixture"}) {
		t.Fatal("adding a key changed the existing draft")
	}
	clickModelControl(t, tt, "移除密钥")
	if !slices.Equal(a.modelKeys, []string{"second-fixture"}) {
		t.Fatal("removing the first key did not preserve the other")
	}
	clickModelControl(t, tt, "API Key 1")
	tt.Type("-edited")
	if !slices.Equal(a.modelKeys, []string{"second-fixture-edited"}) {
		t.Fatal("the remaining key input did not rebind after removal")
	}
	key, ok := tt.Find("API Key 1")
	if !ok {
		t.Fatal("missing remaining key input")
	}
	tt.Scroll(key.Center(), 0, 500)
	clickModelControl(t, tt, "高级设置")
	tt.Key(0, ui.KeyTab)
	if !tt.Focused(locales.Text("自定义请求头")) {
		field, _ := tt.AccessByRole(ui.RoleTextField, locales.Text("自定义请求头"))
		t.Fatalf("the expanded header editor is not reachable from the disclosure: %+v", field)
	}
	const headers = `{"X-Test": "sample"}`
	tt.Type(headers)
	if a.modelHeaders != headers || !a.modelForm.AdvancedOpen {
		t.Fatal("advanced header editing did not update the chat model draft")
	}
	clickModelControl(t, tt, "取消")
	if a.modelForm.Open.Peek() || len(a.config.Models) != 0 {
		t.Fatal("cancelling the editor changed the configured models")
	}
}

func TestImageModelProtocolSelectionKeepsPresetEndpoints(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	a.ensureImageModels()
	state := a.imageModels
	state.openForm(-1)
	tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.imageModelDialog() }, 1000, 860)
	t.Cleanup(tt.Close)
	for _, choice := range []struct{ label, protocol, base string }{
		{"xAI Images", "xai-images", "https://api.x.ai/v1"},
		{"MiniMax Images", "minimax-images", "https://api.minimax.io/v1"},
		{"OpenAI Images", "openai-images", "https://api.openai.com/v1"},
	} {
		clickModelRole(t, tt, ui.RolePopUpButton, "生图协议")
		clickModelControl(t, tt, choice.label)
		if state.draft.Protocol != choice.protocol || state.draft.BaseURL != choice.base {
			t.Fatalf("%s selected %q with base %q", choice.label, state.draft.Protocol, state.draft.BaseURL)
		}
	}
}

func dragModelKey(t *testing.T, tt *ui.Tester, from, to int) {
	t.Helper()
	handle := func(index int) ui.Point {
		t.Helper()
		r, ok := tt.Find(fmt.Sprintf(locales.Text("拖动排序 Key %d"), index))
		if !ok {
			t.Fatalf("missing drag handle %d", index)
		}
		return r.Center()
	}
	tt.Drag(handle(from), handle(to))
	tt.Frame()
}

func TestModelEditorReordersCredentialPriority(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	a.prefs = defaultPrefs()
	a.editModel(-1)
	a.modelDraft.Model = "fixture-model"
	a.modelDraft.BaseURL = "https://example.invalid/v1"
	a.modelKeys = []string{"first-fixture", "second-fixture", "third-fixture"}
	a.modelForm.Open.Set(true)
	a.modelForm.fetch.set(modelListFetch{models: []string{"old-fixture"}})
	tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.chatModelDialog() }, 1100, 1000)
	t.Cleanup(tt.Close)

	clickModelControl(t, tt, "Show API Key 3")
	dragModelKey(t, tt, 3, 1)
	if _, ok := tt.Find("Show API Key 1"); !ok {
		t.Fatal("moved key was not masked again")
	}
	if !slices.Equal(a.modelKeys, []string{"third-fixture", "first-fixture", "second-fixture"}) {
		t.Fatal("upward drag did not move the key to the target priority")
	}
	if len(a.modelForm.fetch.peek().models) != 0 {
		t.Fatal("changing the first key retained the old model catalogue")
	}
	dragModelKey(t, tt, 1, 3)
	if !slices.Equal(a.modelKeys, []string{"first-fixture", "second-fixture", "third-fixture"}) {
		t.Fatal("downward drag did not move the key to the target priority")
	}
	clickModelControl(t, tt, fmt.Sprintf(locales.Text("拖动排序 Key %d"), 2))
	tt.Key(0, ui.KeyUp)
	if !slices.Equal(a.modelKeys, []string{"second-fixture", "first-fixture", "third-fixture"}) {
		t.Fatal("focused grip did not permit keyboard reorder")
	}
	dragModelKey(t, tt, 1, 2)
	// A cancelled drag must not reorder or remove a row.
	handle, ok := tt.Find(fmt.Sprintf(locales.Text("拖动排序 Key %d"), 1))
	if !ok {
		t.Fatal("missing drag handle")
	}
	tt.Press(handle.Center(), 0)
	tt.MoveTo(ui.Point{X: handle.Center().X, Y: handle.Center().Y + 10})
	tt.Key(0, ui.KeyEscape)
	tt.Release(handle.Center())
	if !slices.Equal(a.modelKeys, []string{"first-fixture", "second-fixture", "third-fixture"}) {
		t.Fatal("cancelled drag changed the draft")
	}
	clickModelControl(t, tt, "＋ 添加 Key")
	clickModelControl(t, tt, "API Key 1")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("edited-first")
	clickModelControl(t, tt, "API Key 4")
	tt.Type("new-fixture")
	if !slices.Equal(a.modelKeys, []string{"edited-first", "second-fixture", "third-fixture", "new-fixture"}) {
		t.Fatal("editing an old input after append wrote to a stale slice")
	}
	dragModelKey(t, tt, 4, 1)
	clickModelControl(t, tt, "移除密钥")
	if !slices.Equal(a.modelKeys, []string{"edited-first", "second-fixture", "third-fixture"}) {
		t.Fatal("removing the dragged row removed a different credential")
	}
	dragModelKey(t, tt, 3, 1)
	m, err := a.preparedModelDraft()
	if err != nil || !slices.Equal(m.APIKeys, []string{"third-fixture", "edited-first", "second-fixture"}) || m.APIKey != "third-fixture" {
		t.Fatal("prepared model did not preserve the new credential priority")
	}
	if err := a.core.SaveNativeModelIfUnchanged(m, nil); err != nil {
		t.Fatal(err)
	}
	cfg, err := backend.NewApp().GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	found := slices.IndexFunc(cfg.Models, func(saved backend.ModelConfig) bool { return saved.Model == m.Model })
	if found < 0 || !slices.Equal(cfg.Models[found].APIKeys, m.APIKeys) || cfg.Models[found].APIKey != m.APIKey {
		t.Fatal("saved model did not restore the reordered keys")
	}
}

func TestImageModelEditorReordersCredentialPriority(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	a.prefs = defaultPrefs()
	a.ensureImageModels()
	state := a.imageModels
	state.openForm(-1)
	state.draft.ProviderName = "fixture"
	state.draft.Model = "fixture"
	state.draftKeys = []string{"first-fixture", "second-fixture", "third-fixture"}
	tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.imageModelDialog() }, 1100, 1000)
	t.Cleanup(tt.Close)
	dragModelKey(t, tt, 2, 1)
	m, err := normalizeImageDraft(state.draft, state.draftKeys, state.headers)
	if err != nil || !slices.Equal(m.APIKeys, []string{"second-fixture", "first-fixture", "third-fixture"}) || m.APIKey != "second-fixture" {
		t.Fatal("prepared image model did not preserve the new credential priority")
	}
	if err := a.core.SaveNativeImageConfig(backend.ImageGenerationConfig{Models: []backend.ImageModelConfig{m}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := backend.NewApp().GetConfig()
	if err != nil || cfg.ImageGeneration == nil || len(cfg.ImageGeneration.Models) != 1 ||
		!slices.Equal(cfg.ImageGeneration.Models[0].APIKeys, m.APIKeys) || cfg.ImageGeneration.Models[0].APIKey != m.APIKey {
		t.Fatal("saved image model did not restore reordered keys")
	}
}

func TestRememberRecentModelCanonicalizesLegacyLabels(t *testing.T) {
	first := backend.ModelConfig{ModelID: "a", ProviderName: "provider", Model: "alpha"}
	second := backend.ModelConfig{ModelID: "b", ProviderName: "provider", Model: "beta"}
	models := []backend.ModelConfig{first, second}
	got := rememberRecentModel(models, []string{modelOption(first), "a", modelOption(second), "b"}, "a")
	if !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("recent models = %v; expected one entry per model identity", got)
	}
}
