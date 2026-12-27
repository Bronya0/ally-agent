// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

func configTransactionApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("ALLY_DATA_DIR", dir)
	a := NewApp()
	a.initialized = true
	a.configPath = filepath.Join(dir, "config.json")
	a.config = defaultConfigState()
	return a
}

func TestConfigConcurrentMutationsKeepEveryChange(t *testing.T) {
	a := configTransactionApp(t)
	var wg sync.WaitGroup
	errs := make(chan error, 24)
	for i := 0; i < cap(errs); i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- a.updateConfigAndPersist(func(cfg *ConfigState) {
				cfg.SkippedUpdates = append(cfg.SkippedUpdates, fmt.Sprintf("v%d", i))
			})
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	current, err := a.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(current.SkippedUpdates) != cap(errs) {
		t.Fatalf("lost concurrent updates: %d", len(current.SkippedUpdates))
	}
	loaded, err := readConfigFile(a.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loadedConfig(loaded), current) {
		t.Fatal("disk and published config diverged")
	}
}

func TestNativeModelUpdatesUseLatestConfig(t *testing.T) {
	a := configTransactionApp(t)
	id := ModelIdentity{ProviderName: "provider", Model: "one"}
	if err := a.SaveNativeModel(ModelConfig{ProviderName: id.ProviderName, Model: id.Model}, nil); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- a.commitConfig(func(cfg *ConfigState) error {
			cfg.Models = append(cfg.Models, ModelConfig{ProviderName: "provider", Model: "two"})
			cfg.UserAgent = "concurrent"
			close(started)
			<-release
			return nil
		})
	}()
	<-started
	reasoningDone := make(chan error, 1)
	go func() {
		found, changed, err := a.SetNativeModelReasoning(id, "high")
		if err == nil && (!found || !changed) {
			err = fmt.Errorf("reasoning was not updated")
		}
		reasoningDone <- err
	}()
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-reasoningDone; err != nil {
		t.Fatal(err)
	}
	added, updated, err := a.ImportNativeModels([]ModelConfig{{ProviderName: "provider", Model: "three"}})
	if err != nil || added != 1 || updated != 0 {
		t.Fatalf("import: %d/%d, %v", added, updated, err)
	}
	cfg, err := a.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Models) != 3 || cfg.Models[0].ReasoningEffort != "high" || cfg.UserAgent != "concurrent" {
		t.Fatalf("lost a config update: %+v", cfg)
	}
	found, changed, err := a.SetNativeModelReasoning(id, "high")
	if err != nil || !found || changed {
		t.Fatalf("unchanged: %v %v %v", found, changed, err)
	}
	found, changed, err = a.SetNativeModelReasoning(ModelIdentity{Model: "missing"}, "high")
	if err != nil || found || changed {
		t.Fatalf("missing: %v %v %v", found, changed, err)
	}
}

func TestConfigFailedWriteDoesNotPublish(t *testing.T) {
	a := configTransactionApp(t)
	if err := a.setDisabledSkills([]string{"original"}); err != nil {
		t.Fatal(err)
	}
	before, _ := a.GetConfig()
	blocker := filepath.Join(filepath.Dir(a.configPath), "blocker")
	if err := os.WriteFile(blocker, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	a.configPath = filepath.Join(blocker, "config.json")
	if err := a.updateConfigAndPersist(func(cfg *ConfigState) {
		cfg.DisabledSkills[0] = "changed"
		cfg.ProxyMode = proxyModeManual
		cfg.ProxyURL = "http://127.0.0.1:7890"
	}); err == nil {
		t.Fatal("expected disk error")
	}
	after, _ := a.GetConfig()
	if !reflect.DeepEqual(before, after) {
		t.Fatal("failed save changed active config")
	}
}

func TestConfigPendingTransactionKeepsReadersAvailable(t *testing.T) {
	a := configTransactionApp(t)
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- a.commitConfig(func(cfg *ConfigState) error {
			cfg.CustomPrompt = "committed"
			close(started)
			<-release
			return nil
		})
	}()
	<-started
	before, err := a.GetConfig()
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if before.CustomPrompt != "" {
		t.Fatal("uncommitted state was published")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	after, _ := a.GetConfig()
	if after.CustomPrompt != "committed" {
		t.Fatal("committed state missing")
	}
}

// Seed every exported field, including newly added reference fields, so a new
// slice/map/pointer omitted from cloneConfig cannot silently introduce aliasing.
func seedConfigValue(v reflect.Value) {
	if v.Type() == reflect.TypeFor[json.RawMessage]() {
		v.Set(reflect.ValueOf(json.RawMessage(`"original"`)))
		return
	}
	switch v.Kind() {
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Field(i).CanSet() {
				seedConfigValue(v.Field(i))
			}
		}
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		seedConfigValue(v.Elem())
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		seedConfigValue(v.Index(0))
	case reflect.Map:
		v.Set(reflect.MakeMap(v.Type()))
		key, value := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		seedConfigValue(key)
		seedConfigValue(value)
		v.SetMapIndex(key, value)
	case reflect.String:
		v.SetString("original")
	case reflect.Bool:
		v.SetBool(true)
	}
}

func mutateConfigReferences(v reflect.Value) {
	if v.Type() == reflect.TypeFor[json.RawMessage]() {
		v.Index(1).SetUint('x')
		return
	}
	switch v.Kind() {
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Field(i).CanSet() {
				mutateConfigReferences(v.Field(i))
			}
		}
	case reflect.Pointer:
		if !v.IsNil() {
			mutateConfigReferences(v.Elem())
		}
	case reflect.Slice:
		for i := 0; i < v.Len(); i++ {
			mutateConfigReferences(v.Index(i))
		}
	case reflect.Map:
		for _, key := range v.MapKeys() {
			value := reflect.New(v.Type().Elem()).Elem()
			value.Set(v.MapIndex(key))
			mutateConfigReferences(value)
			v.SetMapIndex(key, value)
		}
	case reflect.String:
		v.SetString("changed")
	case reflect.Bool:
		v.SetBool(false)
	}
}

func TestConfigSnapshotsOwnAllMutableFields(t *testing.T) {
	a := configTransactionApp(t)
	seedConfigValue(reflect.ValueOf(&a.config).Elem())
	before, err := json.Marshal(a.config)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := a.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	mutateConfigReferences(reflect.ValueOf(&snapshot).Elem())
	after, err := json.Marshal(a.config)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("GetConfig returned aliased state")
	}
	_ = a.effectiveConfig(ConfigState{})
	after, err = json.Marshal(a.config)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("request normalization changed stored state")
	}
}

func TestConfigCommitOwnsInputAndMutatorValues(t *testing.T) {
	a := configTransactionApp(t)
	req, err := a.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	req.Models = []ModelConfig{{
		ProviderName: "test", Model: "model",
		CustomHeaders: map[string]string{"X-Test": "original"},
		CustomBody:    map[string]json.RawMessage{"temperature": json.RawMessage("0.5")},
	}}
	req.DisabledSkills = []string{"original"}
	if err := a.SaveConfig(req); err != nil {
		t.Fatal(err)
	}
	req.Models[0].CustomHeaders["X-Test"] = "changed"
	req.Models[0].CustomBody["temperature"][2] = '9'
	req.DisabledSkills[0] = "changed"
	body := map[string]json.RawMessage{"temperature": json.RawMessage("0.7")}
	if err := a.commitConfig(func(cfg *ConfigState) error {
		cfg.Models[0].CustomBody = body
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	body["temperature"][2] = '9'
	got, err := a.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got.Models[0].CustomHeaders["X-Test"] != "original" ||
		string(got.Models[0].CustomBody["temperature"]) != "0.7" ||
		!reflect.DeepEqual(got.DisabledSkills, []string{"original"}) {
		t.Fatal("committed config aliases a caller or mutator")
	}
}

func TestConfigDiskRoundTripPreservesExplicitValues(t *testing.T) {
	a := configTransactionApp(t)
	cfg, _ := a.GetConfig()
	cfg.BackgroundOpacity = 0
	cfg.CustomPrompt = ""
	cfg.AutoUpdate, cfg.AllowPrivateNetwork = boolPtr(false), boolPtr(false)
	cfg.SendSessionIDHeader, cfg.SendXSessionIDHeader = boolPtr(false), boolPtr(false)
	cfg.Models = []ModelConfig{}
	cfg.HiddenModes = []string{}
	if err := a.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := readConfigFile(a.configPath)
	if err != nil {
		t.Fatal(err)
	}
	got := loadedConfig(loaded)
	if got.BackgroundOpacity != 0 || *got.AutoUpdate || *got.AllowPrivateNetwork || len(got.Models) != 0 || got.CustomPrompt != "" {
		t.Fatal("explicit zero/false/empty lost on reload")
	}
	if got.SendSessionIDHeader == nil || got.SendXSessionIDHeader == nil || *got.SendSessionIDHeader || *got.SendXSessionIDHeader {
		t.Fatal("disabled session headers lost on reload")
	}
	if err := a.SaveConfig(ConfigState{}); err != nil {
		t.Fatal(err)
	}
	preserved, err := a.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	if *preserved.SendSessionIDHeader || *preserved.SendXSessionIDHeader {
		t.Fatal("omitted settings reset disabled session headers")
	}
	if err := os.WriteFile(a.configPath, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err = readConfigFile(a.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := loadedConfig(loaded); got.BackgroundOpacity != defaultBackgroundOpacity {
		t.Fatal("missing legacy field lost its default")
	}
	legacy := loadedConfig(loaded)
	legacy.responsesPromptCacheKey = openAIResponsesPromptCacheKey("legacy-session")
	if len(sessionAffinityHeaders(legacy)) != 2 {
		t.Fatal("legacy config must enable both session headers")
	}
}

// Fixture-only whole replacement. Production writers always mutate current state.
func (a *App) saveConfig(cfg ConfigState) error {
	return a.commitConfig(func(next *ConfigState) error { *next = cloneConfig(cfg); return nil })
}

func TestConfigRejectedSettingsKeepCommittedState(t *testing.T) {
	a := configTransactionApp(t)
	if err := a.SaveConfig(defaultConfigState()); err != nil {
		t.Fatal(err)
	}
	before, _ := a.GetConfig()
	diskBefore, err := os.ReadFile(a.configPath)
	if err != nil {
		t.Fatal(err)
	}
	invalid := cloneConfig(before)
	invalid.ProxyMode, invalid.ProxyURL = proxyModeManual, "invalid://proxy"
	invalid.CustomPrompt = "must not become active"
	if err := a.SaveConfig(invalid); err == nil {
		t.Fatal("invalid proxy accepted")
	}
	after, _ := a.GetConfig()
	diskAfter, err := os.ReadFile(a.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) || string(diskBefore) != string(diskAfter) {
		t.Fatal("rejected settings changed committed state")
	}
}

func TestConfigSettingsExcludeRequestState(t *testing.T) {
	a := configTransactionApp(t)
	if err := a.updateConfigAndPersist(func(cfg *ConfigState) { cfg.BackgroundImage = "owned.png" }); err != nil {
		t.Fatal(err)
	}
	req, _ := a.GetConfig()
	req.BackgroundImage = "stale.png"
	req.ExtraRoots = []string{"request-only"}
	req.Model, req.APIKey = "request-only", "request-only"
	if err := a.SaveConfig(req); err != nil {
		t.Fatal(err)
	}
	got, _ := a.GetConfig()
	if got.BackgroundImage != "owned.png" || got.ExtraRoots != nil || got.Model != "" || got.APIKey != "" {
		t.Fatal("settings persisted request or picker-owned fields")
	}
}

func TestConfigFontPreferencesKeepStoredAndOverlayRules(t *testing.T) {
	fonts := func(cfg ConfigState) [5]float64 {
		return [5]float64{cfg.MessageFontSize, cfg.CodeFontSize, cfg.ToolFontSize, cfg.SubFontSize, cfg.AuxFontSize}
	}
	base := ConfigState{MessageFontSize: 17, CodeFontSize: 22, ToolFontSize: 28, SubFontSize: 14, AuxFontSize: 10}
	overlay := ConfigState{MessageFontSize: -1, CodeFontSize: 40, SubFontSize: 10, AuxFontSize: 33}
	for _, test := range []struct {
		name string
		cfg  ConfigState
		want [5]float64
	}{
		{"defaults", defaultConfigState(), [5]float64{15.5, 14, 15, 13, 12}},
		{"stored normalization", normalizeStoredConfig(base), [5]float64{17, 22, 24, 14, 10}},
		{"omit all overrides", mergeConfig(base, ConfigState{}), fonts(base)},
		{"request overrides", mergeConfig(base, overlay), [5]float64{15.5, 24, 28, 11, 20}},
		{"settings save", settingsConfig(base, overlay), [5]float64{15.5, 24, 24, 11, 20}},
	} {
		if got := fonts(test.cfg); got != test.want {
			t.Errorf("%s: font sizes %v, want %v", test.name, got, test.want)
		}
	}
}
