// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSkillScanConfigDiscoveryAndFrozenSessions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a := newIsolatedToolTestApp(t)
	root := a.config.Workspace
	extra1, extra2 := t.TempDir(), t.TempDir()
	write := func(root, dir, name, body string) {
		writeSkillTestFile(t, root, filepath.Join(dir, name, "SKILL.md"), "---\nname: "+name+"\ndescription: fixture\n---\n"+body)
	}
	write(root, ".agents/skills", "configured-test", "original")
	write(root, ".claude/skills", "configured-test", "claude fallback")
	write(root, ".codex/skills", "codex-test", "codex")
	write(home, ".agents/skills", "home-test", "home")
	write(extra1, "", "configured-test", "extra fallback")
	write(extra1, "", "extra-one", "first extra")
	write(extra2, "", "extra-two", "second extra")
	write(extra2, "", "extra-one", "lower priority")
	list := func() []SkillDefinition {
		sk, err := a.ListSkills()
		if err != nil {
			t.Fatal(err)
		}
		return sk
	}
	before := list()
	if s := findSkill(t, before, "configured-test"); s.Dir != filepath.Join(root, ".agents", "skills", "configured-test") {
		t.Fatalf("legacy priority: %+v", s)
	}
	a.buildSessionPrefixMessages("existing", a.config, a.listCachedSkillsForConfig(a.config))
	input := SkillScanConfig{DisabledRules: []string{"agents", "claude"}, ExtraDirs: []string{extra1, extra2, extra1}}
	opening, _ := a.GetSkillScanConfig()
	if err := a.SaveSkillScanConfig(input, opening); err != nil {
		t.Fatal(err)
	}
	got := list()
	if s := findSkill(t, got, "configured-test"); s.Source != "extra" || s.Dir != filepath.Join(extra1, "configured-test") {
		t.Fatalf("extra priority: %+v", s)
	}
	if s := findSkill(t, got, "extra-one"); s.Dir != filepath.Join(extra1, "extra-one") {
		t.Fatalf("extra order: %+v", s)
	}
	findSkill(t, got, "extra-two")
	findSkill(t, got, "codex-test")
	for _, s := range got {
		if s.Name == "home-test" {
			t.Fatal("disabled rule still scans home")
		}
	}
	result, err := a.handleSkillToolCall(a.config, "existing", "configured-test", "")
	if err != nil || !strings.Contains(result["content"].(string), "original") {
		t.Fatalf("frozen session changed: %v %v", err, result)
	}
	fresh := a.listCachedSkillsForConfig(a.config)
	a.buildSessionPrefixMessages("fresh", a.config, fresh)
	result, err = a.handleSkillToolCall(a.config, "fresh", "configured-test", "")
	if err != nil || !strings.Contains(result["content"].(string), "extra fallback") {
		t.Fatalf("new session ignored discovery policy: %v %v", err, result)
	}
	if err := a.SaveSkillScanConfig(SkillScanConfig{}, opening); err == nil {
		t.Fatal("stale editor overwrote changed scan settings")
	}
	disk, err := readConfigFile(a.configPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := skillScanConfigFrom(disk)
	if !slices.Equal(cfg.DisabledRules, []string{"agents", "claude"}) || !slices.Equal(cfg.ExtraDirs, []string{extra1, extra2}) {
		t.Fatalf("disk config: %+v", cfg)
	}
	// Removing a directory changes discovery only, never the directory on disk.
	if err := a.SaveSkillScanConfig(SkillScanConfig{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(extra2, "extra-two", "SKILL.md")); err != nil {
		t.Fatal("removing directory deleted its files", err)
	}
	if s := findSkill(t, list(), "configured-test"); s.Source != "project" {
		t.Fatalf("default discovery not restored: %+v", s)
	}
}

func TestSkillScanConfigAPI(t *testing.T) {
	handler, a, token := newApiTestHandler(t)
	const route = "/api/v1/settings/skill-scan"
	rec, _ := apiRequest(t, handler, http.MethodGet, route, "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized get: %d", rec.Code)
	}
	rec, payload := apiRequest(t, handler, http.MethodGet, route, token, "")
	state := apiRequireOK(t, rec, payload)
	if len(state["disabledRules"].([]any)) != 0 || len(state["extraDirs"].([]any)) != 0 {
		t.Fatalf("legacy defaults %v", state)
	}
	for _, body := range []string{`{}`, `{"extraDirs":[]}`, `{"disabledRules":null,"extraDirs":[]}`, `{"disabledRules":["other"],"extraDirs":[]}`, `{"disabledRules":[],"extraDirs":["relative"]}`, `{"disabledRules":[],"extraDirs":[],"unknown":1}`} {
		rec, _ := apiRequest(t, handler, http.MethodPut, route, token, body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid input accepted: %s (%d)", body, rec.Code)
		}
	}
	extra := t.TempDir()
	writeSkillTestFile(t, extra, "api-extra/SKILL.md", "---\nname: api-extra\ndescription: extra\n---\ncontent")
	body, _ := json.Marshal(SkillScanConfig{DisabledRules: []string{"codex"}, ExtraDirs: []string{extra}})
	rec, payload = apiRequest(t, handler, http.MethodPut, route, token, string(body))
	state = apiRequireOK(t, rec, payload)
	if len(state["extraDirs"].([]any)) != 1 {
		t.Fatalf("save response: %v", state)
	}
	rec, payload = apiRequest(t, handler, http.MethodGet, "/api/v1/skills", token, "")
	state = apiRequireOK(t, rec, payload)
	found := false
	for _, raw := range state["skills"].([]any) {
		sk := raw.(map[string]any)
		if sk["name"] == "api-extra" {
			found = sk["source"] == "extra"
		}
	}
	if !found {
		t.Fatal("API listing ignored scan configuration")
	}
	cfg, err := a.GetSkillScanConfig()
	if err != nil || !slices.Equal(cfg.DisabledRules, []string{"codex"}) {
		t.Fatalf("saved settings: %+v %v", cfg, err)
	}
}
