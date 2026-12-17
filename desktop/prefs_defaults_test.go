package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ally-dev/desktop/uikit"
	s "github.com/egoist/mygo/style"
)

func readPrefs(path string) uiPrefs {
	p, _ := readPrefsFile(path)
	return p
}

func TestKhakiPalettePersistsAndFollowsAppearance(t *testing.T) {
	a := settingsSaveFixture(t)
	a.page = "chat"
	a.prefs.Palette = paletteKhaki
	a.prefs.Appearance = "light"
	if err := <-a.savePrefs(); err != nil {
		t.Fatal(err)
	}
	reloaded := &desktop{prefs: readPrefs(a.prefsPath())}
	light := reloaded.currentPalette()
	if reloaded.prefs.Palette != paletteKhaki || light.dark || light.bg != s.Hex("#f5f2ec") || light.accent != s.Hex("#80643e") {
		t.Fatalf("light palette did not survive reload: %+v", light)
	}
	if reloaded.readingColors().link != s.Hex("#80643e") {
		t.Fatal("reading links did not use the khaki palette")
	}
	reloaded.prefs.Appearance = "dark"
	dark := reloaded.currentPalette()
	if !dark.dark || dark.bg != s.Hex("#1c1a17") || dark.accent != s.Hex("#c2a276") {
		t.Fatalf("dark palette was not selected: %+v", dark)
	}
	reloaded.prefs.Palette = paletteBlue
	if reloaded.currentPalette().accent != palettes[paletteBlue].accent {
		t.Fatal("existing blue palette changed identity")
	}
}

func TestAppPalettesUseBuiltinColors(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	for _, idx := range paletteChoices {
		a.prefs.Palette = idx
		for _, mode := range []string{"light", "dark"} {
			a.prefs.Appearance = mode
			p := a.currentPalette()
			c := uikit.BuiltinThemeColors(paletteThemeIDs[idx], mode == "dark")
			if p.bg != c.Background || p.panel != c.Surface || p.accent != c.Accent || p.text != c.Text {
				t.Fatalf("palette %d %s differs from uikit", idx, mode)
			}
		}
	}
}

func TestInitialAppearanceAndAvatar(t *testing.T) {
	path := filepath.Join(t.TempDir(), "native-ui.json")
	for _, prefs := range []uiPrefs{defaultPrefs(), readPrefs(path)} {
		if prefs.Appearance != "dark" || prefs.Palette != defaultPalette || prefs.Avatar != "whale" {
			t.Fatalf("wrong initial preferences: %+v", prefs)
		}
	}
	if err := os.WriteFile(path, []byte(`{"appearance":"light","palette":5,"avatar":"bot"}`), 0600); err != nil {
		t.Fatal(err)
	}
	saved := readPrefs(path)
	if saved.Appearance != "light" || saved.Palette != 5 || saved.Avatar != "bot" {
		t.Fatalf("saved choice overwritten: %+v", saved)
	}
	if err := os.WriteFile(path, []byte(`{"avatar":"image"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := readPrefs(path).Avatar; got != "glm" {
		t.Fatalf("old avatar was not converted at load: %q", got)
	}
	if err := os.WriteFile(path, []byte(`{"avatar":""}`), 0600); err != nil {
		t.Fatal(err)
	}
	if readPrefs(path).Avatar != "whale" {
		t.Fatal("empty avatar must use whale")
	}
	if err := os.WriteFile(path, []byte(`{"palette":1,"avatar":"eye"}`), 0600); err != nil {
		t.Fatal(err)
	}
	legacy := &desktop{prefs: readPrefs(path)}
	if legacy.currentPalette().dark {
		t.Fatal("legacy light selection was overwritten")
	}
}

func TestUTF8BOMPreferencesSurviveWindowFlush(t *testing.T) {
	a := settingsSaveFixture(t)
	a.page = "chat"
	path := a.prefsPath()
	if err := os.WriteFile(path, []byte("\ufeff"+`{"appearance":"light","avatar":"bot","closeToTray":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	a.loadPrefs()
	if err := a.flushWindowWritesNow(time.Second); err != nil {
		t.Fatal(err)
	}
	p := readPrefs(path)
	if p.Appearance != "light" || p.Avatar != "bot" || p.CloseToTray {
		t.Fatalf("the exit save discarded BOM preferences: %+v", p)
	}
}

func TestUnreadablePreferencesDoNotOverwriteRestoredFileOrBlockExit(t *testing.T) {
	a := settingsSaveFixture(t)
	a.page = "chat"
	path := a.prefsPath()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	a.loadPrefs()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	const original = `{"appearance":"light","avatar":"bot","closeToTray":false}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := <-a.savePrefs(); err == nil {
		t.Error("save claimed to persist preferences that had not been loaded")
	}
	if err := a.flushWindowWritesNow(time.Second); err != nil {
		t.Fatalf("protecting unread preferences must not block exit: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != original {
		t.Fatalf("exit overwrote the unread preferences: %q (%v)", got, err)
	}
	reopened := &desktop{core: a.core}
	reopened.loadPrefs()
	reopened.prefs.Appearance = "dark"
	if err := <-reopened.savePrefs(); err != nil {
		t.Fatal(err)
	}
	p := readPrefs(path)
	if p.Appearance != "dark" || p.Avatar != "bot" || p.CloseToTray {
		t.Fatalf("save after restart did not preserve restored preferences: %+v", p)
	}
}

func TestVoiceInputPreferencesDefaultAndRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "native-ui.json")
	prefs := readPrefs(path)
	if prefs.VoiceInputEnabled || prefs.VoiceHotkey != "Alt" || prefs.VoiceInputDeviceID != "" {
		t.Fatalf("unexpected voice defaults: %+v", prefs)
	}
	if !prefs.VoiceModifierLeft || !prefs.VoiceModifierRight {
		t.Fatalf("modifier sides should default to both: %+v", prefs)
	}
	if err := os.WriteFile(path, []byte(`{"voiceInputEnabled":true,"voiceModelId":"qwen","voiceHotkey":"Ctrl+Alt+R","voiceInputDeviceId":"endpoint-1"}`), 0600); err != nil {
		t.Fatal(err)
	}
	prefs = readPrefs(path)
	if !prefs.VoiceInputEnabled || prefs.VoiceModelID != "qwen" || prefs.VoiceHotkey != "Ctrl+Alt+R" || prefs.VoiceInputDeviceID != "endpoint-1" {
		t.Fatalf("voice preferences did not load: %+v", prefs)
	}
	if err := os.WriteFile(path, []byte(`{"voiceHotkey":"RightAlt","voiceModifierLeft":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	legacy := readPrefs(path)
	if legacy.VoiceHotkey != "Alt" {
		t.Fatalf("legacy Alt shortcut migrated to %q, want Alt", legacy.VoiceHotkey)
	}
	if legacy.VoiceModifierLeft || !legacy.VoiceModifierRight {
		t.Fatalf("explicit modifier side preference was not preserved: %+v", legacy)
	}
	if err := os.WriteFile(path, []byte(`{"voiceModifierLeft":false,"voiceModifierRight":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := readPrefs(path); !got.VoiceModifierLeft || !got.VoiceModifierRight {
		t.Fatalf("both sides off must fall back to both on: %+v", got)
	}
}

func TestCloseToTrayPreferenceDefaultsOnAndPersistsTheOptOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "native-ui.json")
	// A record written before the preference existed must keep the documented
	// close-to-tray behavior, not flip it off through the zero value.
	if err := os.WriteFile(path, []byte(`{"avatar":"bot"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := readPrefs(path); !got.CloseToTray {
		t.Fatalf("missing closeToTray must default on: %+v", got)
	}
	if err := os.WriteFile(path, []byte(`{"closeToTray":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	off := readPrefs(path)
	if off.CloseToTray {
		t.Fatalf("an explicit opt-out was overwritten: %+v", off)
	}
	// Writing it back must keep the opt-out: with omitempty the false would
	// vanish and the next read would restore the default.
	data, err := json.MarshalIndent(off, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"closeToTray": false`) {
		t.Fatalf("the opt-out must be written out, not omitted: %s", data)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if got := readPrefs(path); got.CloseToTray {
		t.Fatalf("the opt-out did not survive a save: %+v", got)
	}
}

func TestCloseButtonQuitsWithoutATrayOrAnOptOut(t *testing.T) {
	// No tray means no way back into a hidden window, so the close button quits
	// even with the preference on.
	if (&desktop{prefs: defaultPrefs()}).closeHidesToTray() {
		t.Fatal("no tray must quit")
	}
	saved := defaultPrefs()
	saved.CloseToTray = false
	if (&desktop{prefs: saved, tray: &uikit.TrayHost{}}).closeHidesToTray() {
		t.Fatal("the opt-out must quit even with a tray")
	}
	if !(&desktop{prefs: defaultPrefs(), tray: &uikit.TrayHost{}}).closeHidesToTray() {
		t.Fatal("tray plus the default preference must hide")
	}
}

func TestWorkspacePromptsPreferenceDefaultsOnAndPersists(t *testing.T) {
	a := settingsSaveFixture(t)
	a.page = "chat"
	if got := readPrefs(a.prefsPath()); got.DisableWorkspacePrompts {
		t.Fatal("workspace prompts should be enabled by default")
	}
	a.prefs.DisableWorkspacePrompts = true
	if err := <-a.savePrefs(); err != nil {
		t.Fatal(err)
	}
	if got := readPrefs(a.prefsPath()); !got.DisableWorkspacePrompts {
		t.Fatal("opt-out was lost on reload")
	}
	a.prefs.DisableWorkspacePrompts = false
	if err := <-a.savePrefs(); err != nil {
		t.Fatal(err)
	}
	if got := readPrefs(a.prefsPath()); got.DisableWorkspacePrompts {
		t.Fatal("opt-in was lost on reload")
	}
}
