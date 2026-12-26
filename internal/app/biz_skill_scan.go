// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
)

const SkillScanChangedEvent = "skills:scan-changed"

// SkillScanConfig controls discovery globally, not skill activation. A rule
// covers the same path under both the current workspace and the home directory.
// The zero value preserves all legacy scan rules. Extra directories are read
// only, in listed order; they are not workspace roots or write grants.
type SkillScanConfig struct {
	DisabledRules []string `json:"disabledRules"`
	ExtraDirs     []string `json:"extraDirs"`
}

func skillScanRuleID(sub string) string { return strings.TrimPrefix(filepath.Dir(sub), ".") }

func (c SkillScanConfig) Enabled(rule string) bool { return !slices.Contains(c.DisabledRules, rule) }

func normalizeSkillScan(c SkillScanConfig) SkillScanConfig {
	var out SkillScanConfig
	for _, sub := range skillScanDirs {
		id := skillScanRuleID(sub)
		if slices.Contains(c.DisabledRules, id) {
			out.DisabledRules = append(out.DisabledRules, id)
		}
	}
	seen := map[string]bool{}
	for _, raw := range c.ExtraDirs {
		dir := strings.TrimSpace(raw)
		if !filepath.IsAbs(dir) || strings.ContainsRune(dir, 0) {
			continue
		}
		dir = filepath.Clean(dir)
		key := workspaceMapCacheKey(dir)
		if seen[key] {
			continue
		}
		seen[key] = true
		out.ExtraDirs = append(out.ExtraDirs, dir)
	}
	return out
}

func skillScanConfigFrom(cfg ConfigState) SkillScanConfig {
	return normalizeSkillScan(SkillScanConfig{cfg.SkillScanDisabledRules, cfg.SkillScanExtraDirs})
}

func validateSkillScan(c SkillScanConfig) error {
	for _, rule := range c.DisabledRules {
		if !slices.ContainsFunc(skillScanDirs, func(sub string) bool { return skillScanRuleID(sub) == rule }) {
			return fmt.Errorf("unknown skill scan rule %q", rule)
		}
	}
	for _, raw := range c.ExtraDirs {
		if !filepath.IsAbs(strings.TrimSpace(raw)) || strings.ContainsRune(raw, 0) {
			return fmt.Errorf("skill scan directory must be an absolute path: %q", raw)
		}
	}
	return nil
}

func (a *App) GetSkillScanConfig() (SkillScanConfig, error) {
	cfg, err := a.getConfig()
	if err != nil {
		return SkillScanConfig{}, err
	}
	scan := skillScanConfigFrom(cfg)
	if scan.DisabledRules == nil {
		scan.DisabledRules = []string{}
	}
	if scan.ExtraDirs == nil {
		scan.ExtraDirs = []string{}
	}
	return scan, nil
}

// SaveSkillScanConfig changes only discovery policy. A native editor may
// supply its opening snapshot to avoid silently overwriting a concurrent edit.
func (a *App) SaveSkillScanConfig(next SkillScanConfig, expected ...SkillScanConfig) error {
	if err := validateSkillScan(next); err != nil {
		return err
	}
	if err := a.ensureInitialized(); err != nil {
		return err
	}
	next = normalizeSkillScan(next)
	return a.commitConfig(func(cfg *ConfigState) error {
		if len(expected) > 0 {
			current := skillScanConfigFrom(*cfg)
			if !slices.Equal(current.DisabledRules, expected[0].DisabledRules) || !slices.Equal(current.ExtraDirs, expected[0].ExtraDirs) {
				return errors.New("skill scan settings changed; reopen the editor and try again")
			}
		}
		cfg.SkillScanDisabledRules = next.DisabledRules
		cfg.SkillScanExtraDirs = next.ExtraDirs
		return nil
	})
}

func (a *App) apiHandleGetSkillScanConfig(w http.ResponseWriter, r *http.Request) {
	scan, err := a.GetSkillScanConfig()
	if err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	apiWriteOK(w, scan)
}

func (a *App) apiHandlePutSkillScanConfig(w http.ResponseWriter, r *http.Request) {
	var scan SkillScanConfig
	if err := apiDecodeBody(r, &scan); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	// A replacement must explicitly carry both arrays; omitted or null
	// must not reset the user's configuration.
	if scan.DisabledRules == nil || scan.ExtraDirs == nil {
		apiWriteError(w, http.StatusBadRequest, "disabledRules and extraDirs must both be arrays")
		return
	}
	if err := validateSkillScan(scan); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := a.SaveSkillScanConfig(scan); err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.apiHandleGetSkillScanConfig(w, r)
}
