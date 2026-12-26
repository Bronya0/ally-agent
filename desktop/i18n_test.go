// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"fmt"
	"os"
	"testing"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
)

// Existing behavioral fixtures describe the Chinese UI. Pin their language so
// tests are independent of the developer's system and saved app language.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "ally-desktop-test-home-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	for _, key := range []string{"HOME", "USERPROFILE"} {
		if err := os.Setenv(key, home); err != nil {
			fmt.Fprintln(os.Stderr, err)
			_ = os.RemoveAll(home)
			os.Exit(1)
		}
	}
	_ = os.Unsetenv("ALLY_DATA_DIR")
	i18n.SetLocaleFunc(func() string { return "zh-Hans" })
	code := m.Run()
	_ = os.RemoveAll(home)
	os.Exit(code)
}

func useTestLocale(t *testing.T, tag string) {
	t.Helper()
	i18n.SetLocaleFunc(func() string { return tag })
	t.Cleanup(func() { i18n.SetLocaleFunc(func() string { return "zh-Hans" }) })
}

func TestSSHAuthValuesAcrossLanguages(t *testing.T) {
	// 英文（最短）与日文（最长）足够暴露宽度问题，四种语言只是重复渲染。
	for _, tag := range []string{"en", "ja"} {
		t.Run(tag, func(t *testing.T) {
			useTestLocale(t, tag)
			a := &desktop{prefs: defaultPrefs()}
			a.sshF.EditorOpen.Set(true)
			a.sshF.Port = 22
			a.sshF.Draft = backend.SSHServerNode{AuthType: "agent", Alias: "用户自己的名称", Host: "localhost", Username: "tester"}
			tt := ui.NewTester(func() { c := ui.Current(); c.SetTheme(a.theme()); a.sshEditorDialog() }, 900, 1000)
			tt.SetLocale(tag)
			for _, option := range []struct{ label, value string }{{"私钥文件", "key"}, {"密码", "password"}, {"本机免密", "agent"}} {
				control, ok := tt.AccessByRole(ui.RolePopUpButton, locales.Text("认证方式"))
				if !ok {
					t.Fatal("missing SSH auth selector")
				}
				r := control.Bounds
				tt.ClickAt(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
				tt.Frame()
				if err := tt.Click(locales.Text(option.label)); err != nil {
					t.Fatal(err)
				}
				tt.Frame()
				if a.sshF.Draft.AuthType != option.value || a.sshF.Draft.Alias != "用户自己的名称" {
					t.Fatalf("selection changed configuration data: %+v", a.sshF.Draft)
				}
				if tt.HasText(locales.Text("私钥路径")) != (option.value == "key") {
					t.Fatalf("the key path field did not follow the selected auth type %q", option.value)
				}
			}
		})
	}
}

func TestSSHGroupEditorTypingAndSelection(t *testing.T) {
	a := &desktop{prefs: defaultPrefs(), sshServers: []backend.SSHServerNode{{ID: "one", Group: "33"}, {ID: "two", Group: "运维"}}}
	a.openSSHEditor("one", "33")
	tt := ui.NewTester(func() { c := ui.Current(); c.SetTheme(a.theme()); a.sshEditorDialog() }, 900, 1000)
	input, ok := tt.AccessByRole(ui.RoleComboBox, "分组")
	if !ok {
		t.Fatal("missing group input")
	}
	tt.ClickAt(ui.Point{X: input.Bounds.X + input.Bounds.W/2, Y: input.Bounds.Y + input.Bounds.H/2})
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("自定义")
	if a.sshF.GroupInput != "自定义" {
		t.Fatalf("typed group = %q", a.sshF.GroupInput)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	if a.sshF.GroupInput != "" {
		t.Fatalf("cleared group = %q", a.sshF.GroupInput)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if err := tt.Click("运维"); err != nil {
		t.Fatal(err)
	}
	if a.sshF.GroupInput != "运维" {
		t.Fatalf("selected group = %q", a.sshF.GroupInput)
	}
}

func TestLanguageChangePreservesModelDraft(t *testing.T) {
	a := &desktop{config: backend.ConfigState{Models: []backend.ModelConfig{{ProviderName: "自定义名字", Model: "my-model", BaseURL: "https://example.invalid/v1", TokenParam: "max_completion_tokens", MaxTokens: 8192, ContextWindow: 128000}}}}
	a.editModel(0)
	a.modelKeys = []string{"unsaved-key"}
	for _, tag := range []string{"en", "zh-Hans", "ja", "ko"} {
		t.Run(tag, func(t *testing.T) {
			useTestLocale(t, tag)
			tt := ui.NewTester(func() { c := ui.Current(); c.SetTheme(a.theme()); a.chatModelDialog() }, 1000, 1000)
			tt.SetLocale(tag)
			tt.Frame()
			got, err := a.preparedModelDraft()
			if err != nil {
				t.Fatal(err)
			}
			if got.ProviderName != "自定义名字" || got.APIKey != "unsaved-key" || got.TokenParam != "max_completion_tokens" || got.MaxTokens != 8192 || got.ContextWindow != 128000 {
				t.Fatalf("language change changed model draft: %+v", got)
			}
		})
	}
}

func TestLanguageSettingShowsSystemChoiceInsteadOfEffectiveLanguage(t *testing.T) {
	a := &desktop{}
	tt := ui.NewTester(a.languageSetting, 820, 240)
	t.Cleanup(tt.Close)
	t.Cleanup(func() { tt.SetLocale("") })
	tt.SetLocale("ja")
	if !tt.HasExactText(locales.Text("跟随系统")) {
		t.Fatal("system language mode appeared as an explicit choice of the window's effective language")
	}
}

// Verify the fixed navigation labels in the real mounted page; the earlier
// catalog-coverage test alone could not detect an uncatalogued Chinese label.
func TestEnglishSettingsNavigationLabels(t *testing.T) {
	useTestLocale(t, "en")
	prefs := defaultPrefs()
	prefs.RailExpanded = true
	a := &desktop{ready: true, page: "settings", prefs: prefs, tabs: []*conversation{{ID: "settings-i18n", Workspace: t.TempDir()}}}
	tt := ui.NewTester(a.view, 900, 620)
	t.Cleanup(tt.Close)
	tt.SetLocale("en")
	if !tt.HasExactText("Capabilities") || !tt.HasExactText("Models") || !tt.HasExactText("Navigation") {
		t.Fatal("English navigation retained untranslated labels")
	}
	if tt.HasExactText("能力") || tt.HasExactText("导航栏") {
		t.Fatal("Chinese navigation text leaked into the English page")
	}
}

func TestVoiceModelLabelsInEnglish(t *testing.T) {
	useTestLocale(t, "en")
	a := &desktop{config: backend.ConfigState{VoiceModels: []backend.VoiceModelConfig{
		{ID: "local", Name: "my ASR", Kind: "asr", Deployment: "local", Protocol: "openai_audio", Endpoint: "http://localhost:8000", Model: "custom-speech"},
		{ID: "cloud", Name: "my TTS", Kind: "tts", Deployment: "api", Protocol: "unknown-custom-protocol", Model: "custom-voice"},
	}}}
	tt := ui.NewTester(func() { a.voiceModelsSection() }, 1000, 500)
	t.Cleanup(tt.Close)
	tt.SetLocale("en")
	for _, label := range []string{"ASR · Speech recognition", "TTS · Speech synthesis", "Local inference", "Cloud API", "unknown-custom-protocol", "custom-speech"} {
		if !tt.HasText(label) {
			t.Fatalf("missing voice model text %q", label)
		}
	}
	if tt.HasText("语音识别") || tt.HasText("本地推理") {
		t.Fatal("untranslated labels")
	}
}
