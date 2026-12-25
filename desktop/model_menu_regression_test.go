package desktop

import (
	"fmt"
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestComposerModelSearchKeepsTypingThroughFooterRefreshAndEmptyResults(t *testing.T) {
	for _, tab := range []string{"主代理", "子代理"} {
		t.Run(tab, func(t *testing.T) {
			models := []backend.ModelConfig{
				{ProviderName: "Anthropic", Model: "sonnet"},
				{ProviderName: "DeepSeek", Model: "deepseek-chat"},
				{ProviderName: "OpenAI", Model: "gpt-5"},
			}
			conv := &conversation{ID: "model-query", Workspace: t.TempDir(), Model: modelOption(models[0]), ModelRef: modelIdentityPtr(models[0])}
			a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}, config: backend.ConfigState{Models: models}}
			tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.view() }, 1100, 670)
			t.Cleanup(tt.Close)
			click := func(label string) {
				t.Helper()
				if err := tt.Click(locales.Text(label)); err != nil {
					t.Fatal(err)
				}
			}
			click(a.modelLabelWithSource(conv.Model, conv.ModelRef))
			if tab == "子代理" {
				click(tab)
			}
			const search = "搜索模型或供应商"
			click(search)
			check := func(want string) {
				t.Helper()
				field, ok := tt.AccessByRole(ui.RoleTextField, locales.Text(search))
				if !ok || !tt.Focused(locales.Text(search)) || field.Value != want {
					t.Fatalf("search lost focus or text: found=%t focused=%t value=%q, want %q", ok, field.Focused, field.Value, want)
				}
			}
			typeKey := func(key ui.Key, letter, text string) {
				t.Helper()
				tt.Key(0, key)
				tt.Type(letter)
				tt.Frame()
				check(text)
			}
			typeKey(ui.KeyD, "d", "d")
			if !tt.HasText("DeepSeek") || tt.HasText("OpenAI") {
				t.Fatal("model results did not respond to the first keystroke")
			}
			// The draft context estimate and Git status publish footer data
			// asynchronously while the model menu can already be open.
			conv.publishFooter()
			tt.Frame()
			check("d")
			typeKey(ui.KeyE, "e", "de")
			typeKey(ui.KeyZ, "z", "dez")
			if tt.HasText("DeepSeek") {
				t.Fatal("zero matches still showed the previous provider")
			}
			tt.Key(0, ui.KeyBackspace)
			check("de")
			if !tt.HasText("DeepSeek") {
				t.Fatal("backspace did not restore the matching provider")
			}
			a.setConversationBusy(conv, true)
			tt.Frame()
			if _, ok := tt.Find(locales.Text(search)); ok {
				t.Fatal("a running conversation kept its model picker open")
			}
			trigger, ok := tt.AccessByRole(ui.RoleMenuButton, a.modelLabelWithSource(conv.Model, conv.ModelRef))
			if !ok || !trigger.Disabled {
				t.Fatal("a running conversation did not lock model selection")
			}
		})
	}
}

func TestModelMenuSearchRefreshesChangedMetadata(t *testing.T) {
	a := &desktop{config: backend.ConfigState{Models: []backend.ModelConfig{
		{ProviderName: "alpha", Model: "a1", DisplayName: "中文模型"},
		{ProviderName: "beta", Model: "b1", DisplayName: "English model"},
	}}}
	conv := &conversation{Model: "outside / model"}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.modelSelector(conv)
	}, 640, 480)
	if err := tt.Click("outside · model"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("搜索模型或供应商"); err != nil {
		t.Fatal(err)
	}
	// A physical key precedes the text event. A matching provider must not
	// take focus through the menu's type-ahead navigation.
	tt.Key(0, ui.KeyB)
	tt.Type("b")
	if _, ok := tt.Find("alpha"); ok {
		t.Fatal("typing b did not filter out alpha")
	}
	if _, ok := tt.Find("beta"); !ok {
		t.Fatal("typing b hid the matching provider")
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("中文")
	if _, ok := tt.Find("alpha"); !ok {
		t.Fatal("search missed the model's display name")
	}
	if _, ok := tt.Find("beta"); ok {
		t.Fatal("search left an unrelated provider visible")
	}
	// A fresh native popup reads the updated model metadata.
	tt.Key(0, ui.KeyEscape)
	a.config.Models[0].DisplayName = "renamed"
	if err := tt.Click("outside · model"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("搜索模型或供应商"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("中文")
	if _, ok := tt.Find("alpha"); ok {
		t.Fatal("search used the old display name after a configuration edit")
	}
	tt.Key(0, ui.KeyEscape)
	if _, open := tt.Find("搜索模型或供应商"); open || conv.uiState().ModelOpen {
		t.Fatal("Escape failed with the search field focused")
	}
	if err := tt.Click("outside · model"); err != nil {
		t.Fatal(err)
	}
	if conv.uiState().ModelSearch != "" {
		t.Fatal("reopening kept a previous search")
	}
	if _, ok := tt.Find("beta"); !ok {
		t.Fatal("reopening did not restore all providers")
	}
}

func TestModelMenuReopensWithoutPreviousChild(t *testing.T) {
	a := &desktop{config: backend.ConfigState{Models: []backend.ModelConfig{{ProviderName: "alpha", Model: "a1"}}}}
	conv := &conversation{Model: "outside / model"}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.modelSelector(conv)
	}, 640, 480)
	if err := tt.Click("outside · model"); err != nil {
		t.Fatal(err)
	}
	row, ok := tt.Find("alpha")
	if !ok {
		t.Fatal("provider missing")
	}
	tt.MoveTo(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	if !tt.HasText("a1") {
		t.Fatal("hover did not open the provider")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Key(0, ui.KeyEscape)
	if conv.uiState().ModelOpen {
		t.Fatal("second Escape did not close the parent")
	}
	if err := tt.Click("outside · model"); err != nil {
		t.Fatal(err)
	}
	if tt.HasText("a1") {
		t.Fatal("reopening revived the previous hover submenu")
	}
}

func TestModelMenuKeyboardSelectsProviderModel(t *testing.T) {
	a := &desktop{config: backend.ConfigState{Models: []backend.ModelConfig{
		{ProviderName: "alpha", Model: "a1"}, {ProviderName: "alpha", Model: "a2", ReasoningEffort: "high"},
	}}}
	conv := &conversation{Model: "outside / model"}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Row().Children(func() {
			ui.DynamicOn(conv.footerValue().Get, func(uint64) {
				a.modelSelector(conv)
				a.reasoningSelector(conv)
			})
		})
	}, 640, 480)
	if err := tt.Click("outside · model"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyDown) // Skip the main/subagent section controls.
	tt.Key(0, ui.KeyEnter)
	if !tt.HasText("a2") {
		t.Fatal("keyboard did not enter the provider")
	}
	tt.Key(0, ui.KeyHome)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if !tt.HasText("high") || tt.HasText("auto") {
		t.Fatalf("thinking selector did not follow the selected model: %v", tt.Texts())
	}
	if conv.Model != "alpha / a2" || conv.Reasoning != "high" || conv.uiState().ModelOpen {
		t.Fatalf("keyboard chose the wrong model or left the parent open: model=%q reasoning=%q open=%v", conv.Model, conv.Reasoning, conv.uiState().ModelOpen)
	}
}

func TestModelMenuCatalogKeepsOAuthIdentitiesDistinct(t *testing.T) {
	models := []backend.ModelConfig{
		{ProviderName: "provider", Model: "same", DisplayName: "label", OAuthAccountID: "one"},
		{ProviderName: "provider", Model: "same", DisplayName: "label", OAuthAccountID: "two"},
	}
	var catalog modelMenuCatalog
	catalog.refresh(models)
	if catalog.entries[0].option == catalog.entries[1].option {
		t.Fatal("two OAuth accounts became one menu identity")
	}
	models[0].OAuthAccountID = "three"
	models[0].DisplayName = "changed"
	catalog.refresh(models)
	if catalog.entries[0].identity.OAuthAccountID != "three" || catalog.entries[0].name != "changed" || catalog.entries[0].option != modelOption(models[0]) {
		t.Fatal("menu metadata did not follow a same-size configuration edit")
	}
}

func TestSelectChatModelKeepsFiveRecentModels(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	conv := &conversation{}
	models := make([]backend.ModelConfig, maxRecentModels+2)
	for i := range models {
		models[i] = backend.ModelConfig{ProviderName: "provider", Model: fmt.Sprintf("model-%d", i)}
		a.config.Models = models[:i+1]
		a.selectChatModel(conv, models[i])
	}

	if len(a.prefs.RecentModels) != maxRecentModels {
		t.Fatalf("recent model count = %d, want %d: %v", len(a.prefs.RecentModels), maxRecentModels, a.prefs.RecentModels)
	}
	for i := range a.prefs.RecentModels {
		want := modelKey(models[len(models)-1-i])
		if got := a.prefs.RecentModels[i]; got != want {
			t.Fatalf("recent model %d = %q, want %q", i, got, want)
		}
	}
}
