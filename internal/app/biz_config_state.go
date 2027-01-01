// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"errors"
	"maps"
	"reflect"
	"runtime"
	"slices"
	"strings"
)

// Clone returns an owned configuration snapshot for a host's queued writes.
func (cfg ConfigState) Clone() ConfigState { return cloneConfig(cfg) }

// cloneConfig owns mutable values; runtime service dependencies remain shared.
func cloneConfig(cfg ConfigState) ConfigState {
	cfg.ImageGeneration = CloneImageConfig(cfg.ImageGeneration)
	cfg.VoiceModels = CloneVoiceModels(cfg.VoiceModels)
	cfg.APIKeys = slices.Clone(cfg.APIKeys)
	cfg.ExtraRoots = slices.Clone(cfg.ExtraRoots)
	cfg.CustomHeaders = maps.Clone(cfg.CustomHeaders)
	cfg.CustomBody = cloneCustomBody(cfg.CustomBody)
	cfg.Models = slices.Clone(cfg.Models)
	for i := range cfg.Models {
		cfg.Models[i].APIKeys = slices.Clone(cfg.Models[i].APIKeys)
		cfg.Models[i].CustomHeaders = maps.Clone(cfg.Models[i].CustomHeaders)
		cfg.Models[i].CustomBody = cloneCustomBody(cfg.Models[i].CustomBody)
	}
	cfg.DisabledSkills = slices.Clone(cfg.DisabledSkills)
	cfg.SkillScanDisabledRules = slices.Clone(cfg.SkillScanDisabledRules)
	cfg.SkillScanExtraDirs = slices.Clone(cfg.SkillScanExtraDirs)
	cfg.DisabledTools = slices.Clone(cfg.DisabledTools)
	cfg.SubagentDisabledTools = slices.Clone(cfg.SubagentDisabledTools)
	cfg.DisabledContext = slices.Clone(cfg.DisabledContext)
	cfg.DisabledPlugins = slices.Clone(cfg.DisabledPlugins)
	cfg.HiddenModes = slices.Clone(cfg.HiddenModes)
	cfg.SkippedUpdates = slices.Clone(cfg.SkippedUpdates)
	cfg.LastUsedModel = cloneConfigPointer(cfg.LastUsedModel)
	cfg.LastSubagentModel = cloneConfigPointer(cfg.LastSubagentModel)
	cfg.AllowPrivateNetwork = cloneConfigPointer(cfg.AllowPrivateNetwork)
	cfg.SendSessionIDHeader = cloneConfigPointer(cfg.SendSessionIDHeader)
	cfg.SendXSessionIDHeader = cloneConfigPointer(cfg.SendXSessionIDHeader)
	for _, binding := range validationPreferenceBindings {
		field := binding.configField(&cfg)
		*field = cloneConfigPointer(*field)
	}
	cfg.AutoUpdate = cloneConfigPointer(cfg.AutoUpdate)
	cfg.WorkspaceSessionLimit = cloneConfigPointer(cfg.WorkspaceSessionLimit)
	return cfg
}

// Share validation preferences between owned config copies, partial overlays
// and the runtime settings API. Wire decoding remains in apiRuntimeSettings.
var validationPreferenceBindings = [...]struct {
	key         string
	configField func(*ConfigState) **bool
	apiValue    func(*apiRuntimeSettings) *bool
}{
	{"autoValidationPython", func(c *ConfigState) **bool { return &c.AutoValidationPython }, func(r *apiRuntimeSettings) *bool { return r.AutoValidationPython }},
	{"autoValidationGo", func(c *ConfigState) **bool { return &c.AutoValidationGo }, func(r *apiRuntimeSettings) *bool { return r.AutoValidationGo }},
	{"autoValidationJavaScript", func(c *ConfigState) **bool { return &c.AutoValidationJavaScript }, func(r *apiRuntimeSettings) *bool { return r.AutoValidationJavaScript }},
	{"autoValidationTypeScript", func(c *ConfigState) **bool { return &c.AutoValidationTypeScript }, func(r *apiRuntimeSettings) *bool { return r.AutoValidationTypeScript }},
	{"autoValidationVue", func(c *ConfigState) **bool { return &c.AutoValidationVue }, func(r *apiRuntimeSettings) *bool { return r.AutoValidationVue }},
	{"autoValidationJava", func(c *ConfigState) **bool { return &c.AutoValidationJava }, func(r *apiRuntimeSettings) *bool { return r.AutoValidationJava }},
	{"autoValidationJson", func(c *ConfigState) **bool { return &c.AutoValidationJSON }, func(r *apiRuntimeSettings) *bool { return r.AutoValidationJSON }},
	{"autoValidationYaml", func(c *ConfigState) **bool { return &c.AutoValidationYAML }, func(r *apiRuntimeSettings) *bool { return r.AutoValidationYAML }},
	{"autoValidationXml", func(c *ConfigState) **bool { return &c.AutoValidationXML }, func(r *apiRuntimeSettings) *bool { return r.AutoValidationXML }},
}

func applyValidationPreferences(dst, src *ConfigState) {
	for _, binding := range validationPreferenceBindings {
		if value := *binding.configField(src); value != nil {
			*binding.configField(dst) = value
		}
	}
}

func cloneConfigPointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

// normalizeStoredConfig is shared by disk loading and committed writes.
// Zero values here are values, not omitted updates.
func normalizeStoredConfig(cfg ConfigState) ConfigState {
	normalizeImageConfig(cfg.ImageGeneration)
	if runtime.GOOS == "windows" {
		cfg.GitBashPath = resolveGitBashPath(cfg.GitBashPath)
	}
	cfg.ToolConcurrency = clampToolConcurrency(cfg.ToolConcurrency)
	cfg.SubagentConcurrency = clampSubagentConcurrency(cfg.SubagentConcurrency)
	cfg.ProxyMode = normalizeProxyMode(cfg.ProxyMode)
	cfg.ProxyURL = strings.TrimSpace(cfg.ProxyURL)
	cfg.ProxyNoProxy = strings.TrimSpace(cfg.ProxyNoProxy)
	cfg.UserAgent = strings.TrimSpace(cfg.UserAgent)
	cfg.BackgroundOpacity = clampBackgroundOpacity(cfg.BackgroundOpacity)
	cfg.AutoCompactMethod = normalizeAutoCompactMethod(cfg.AutoCompactMethod)
	cfg.CompactThreshold = clampCompactThreshold(cfg.CompactThreshold)
	cfg.CompactThresholdMode = normalizeCompactThresholdMode(cfg.CompactThresholdMode)
	cfg.CompactThresholdTokens = clampCompactThresholdTokens(cfg.CompactThresholdTokens)
	cfg.CompactTimeoutSeconds = clampCompactTimeoutSeconds(cfg.CompactTimeoutSeconds)
	applyConfigFontSizes(&cfg, nil)
	cfg.DisabledSkills = normalizeSkillNameList(cfg.DisabledSkills)
	scan := skillScanConfigFrom(cfg)
	cfg.SkillScanDisabledRules = scan.DisabledRules
	cfg.SkillScanExtraDirs = scan.ExtraDirs
	seen := make(map[string]bool, len(cfg.Models))
	reserved := make(map[string]bool, len(cfg.Models))
	for _, model := range cfg.Models {
		reserved[presetID(model)] = true
	}
	for i := range cfg.Models {
		m := normalizeModelEntry(cfg.Models[i])
		m.ModelID = presetID(m)
		if seen[m.ModelID] {
			base := m.ModelID
			for sequence := 1; ; sequence++ {
				id := duplicatePresetID(base, identityOfModel(m), sequence)
				if !reserved[id] && !seen[id] {
					m.ModelID = id
					break
				}
			}
		}
		seen[m.ModelID] = true
		cfg.Models[i] = m
	}
	cfg.VoiceModels = normalizeVoiceModels(cfg.VoiceModels)
	return cfg
}

var configFontSizes = [...]struct {
	field         func(*ConfigState) *float64
	def, min, max float64
}{
	{func(cfg *ConfigState) *float64 { return &cfg.MessageFontSize }, defaultMessageFontSize, 12, 24},
	{func(cfg *ConfigState) *float64 { return &cfg.CodeFontSize }, defaultCodeFontSize, 12, 24},
	{func(cfg *ConfigState) *float64 { return &cfg.ToolFontSize }, defaultToolFontSize, 12, 24},
	{func(cfg *ConfigState) *float64 { return &cfg.SubFontSize }, defaultSubFontSize, 11, 18},
	{func(cfg *ConfigState) *float64 { return &cfg.AuxFontSize }, defaultAuxFontSize, 10, 20},
}

// With no overlay, normalize every stored size, including legacy zeros.
// A non-nil overlay leaves a size alone when its field is zero or omitted.
func applyConfigFontSizes(cfg, overlay *ConfigState) {
	for _, rule := range configFontSizes {
		target := rule.field(cfg)
		value := *target
		if overlay != nil {
			value = *rule.field(overlay)
			if value == 0 {
				continue
			}
		}
		*target = clampFontSize(value, rule.def, rule.min, rule.max)
	}
}

// clampFontSize normalizes a UI font size (px): zero (field absent in legacy
// config) falls back to def, then clamps to [min, max].
func clampFontSize(v, def, min, max float64) float64 {
	if v <= 0 {
		return def
	}
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

// Called only on owned model entries by stored and request normalization.
func normalizeModelEntry(model ModelConfig) ModelConfig {
	model.APIFormat = normalizeAPIFormat(model.APIFormat)
	model.ReasoningEffort = normalizeReasoningEffort(model.ReasoningEffort)
	model.CustomHeaders = normalizeCustomHeaders(model.CustomHeaders)
	model.TokenField = normalizeTokenField(model.TokenField)
	syncModelAPIKeyFields(&model)
	return model
}

// NormalizeImportedModel applies the same normalization as saved models.
func NormalizeImportedModel(model ModelConfig) ModelConfig {
	return normalizeModelEntry(model)
}

func validateStoredConfig(cfg ConfigState) error {
	if cfg.WorkspaceSessionLimit != nil && *cfg.WorkspaceSessionLimit < 0 {
		return errors.New("workspaceSessionLimit must be a non-negative integer")
	}
	for _, model := range cfg.Models {
		if err := ValidateModelOverrides(model); err != nil {
			return err
		}
	}
	if cfg.ProxyMode == proxyModeManual && normalizeProxyURL(cfg.ProxyURL, "http") == "" {
		return errors.New("manual proxy URL must be a valid http://, https://, or socks5:// URL")
	}
	return nil
}

// readConfigFile decodes onto defaults, distinguishing absent legacy fields
// from explicit JSON zero, false, and empty values.
func loadedConfig(loaded ConfigState) ConfigState {
	loaded = cloneConfig(loaded)
	for i := range loaded.Models {
		loaded.Models[i] = NormalizeImportedModel(loaded.Models[i])
	}
	cfg := loaded
	if cfg.LastUsedModel != nil {
		cfg.LastUsedModel = normalizeModelIdentity(cfg.Models, *cfg.LastUsedModel)
	}
	if cfg.LastSubagentModel != nil {
		if index := storedModelIndex(cfg.Models, cfg.LastSubagentModel.Model); index >= 0 {
			cfg.LastSubagentModel.Model = identityOfModel(cfg.Models[index])
		}
	}
	if cfg.LastUsedModel == nil {
		migrateLegacyModelFields(&cfg, loaded)
	}
	return persistableConfig(cfg)
}

// applyOwnedSettingsConfig consumes two private snapshots, applying editable
// fields only. The transaction normalizes the final value before publication.
// Excludes request model fields and ExtraRoots; background filenames belong to
// the picker. Nil collections and
// pointers preserve compatibility with callers that omit newer fields.
func applyOwnedSettingsConfig(cfg, req ConfigState) ConfigState {
	if req.ImageGeneration != nil {
		cfg.ImageGeneration = req.ImageGeneration
	}
	if req.VoiceModels != nil {
		cfg.VoiceModels = req.VoiceModels
	}
	cfg.CustomPrompt = req.CustomPrompt
	cfg.GitBashPath = req.GitBashPath
	cfg.ProxyMode = req.ProxyMode
	cfg.ProxyURL = req.ProxyURL
	cfg.ProxyNoProxy = req.ProxyNoProxy
	cfg.UserAgent = req.UserAgent
	if req.SendSessionIDHeader != nil {
		cfg.SendSessionIDHeader = req.SendSessionIDHeader
	}
	if req.SendXSessionIDHeader != nil {
		cfg.SendXSessionIDHeader = req.SendXSessionIDHeader
	}
	cfg.BackgroundOpacity = req.BackgroundOpacity
	if req.Workspace != "" {
		cfg.Workspace = req.Workspace
	}
	if req.Models != nil {
		cfg.Models = req.Models
	}
	if req.DisabledSkills != nil {
		cfg.DisabledSkills = req.DisabledSkills
	}
	if req.DisabledTools != nil {
		cfg.DisabledTools = req.DisabledTools
	}
	if req.SubagentDisabledTools != nil {
		cfg.SubagentDisabledTools = req.SubagentDisabledTools
	}
	if req.DisabledContext != nil {
		cfg.DisabledContext = req.DisabledContext
	}
	if req.DisabledPlugins != nil {
		cfg.DisabledPlugins = req.DisabledPlugins
	}
	if req.HiddenModes != nil {
		cfg.HiddenModes = req.HiddenModes
	}
	if req.SkippedUpdates != nil {
		cfg.SkippedUpdates = req.SkippedUpdates
	}
	if req.AllowPrivateNetwork != nil {
		cfg.AllowPrivateNetwork = req.AllowPrivateNetwork
	}
	applyValidationPreferences(&cfg, &req)
	if req.AutoUpdate != nil {
		cfg.AutoUpdate = req.AutoUpdate
	}
	if req.ToolConcurrency != 0 {
		cfg.ToolConcurrency = req.ToolConcurrency
	}
	if req.SubagentConcurrency != 0 {
		cfg.SubagentConcurrency = req.SubagentConcurrency
	}
	if req.WorkspaceSessionLimit != nil {
		cfg.WorkspaceSessionLimit = req.WorkspaceSessionLimit
	}
	cfg.LLMRetries = req.LLMRetries
	if req.CompactThreshold != 0 {
		cfg.CompactThreshold = req.CompactThreshold
	}
	if strings.TrimSpace(req.CompactThresholdMode) != "" {
		cfg.CompactThresholdMode = req.CompactThresholdMode
	}
	if req.CompactThresholdTokens != 0 {
		cfg.CompactThresholdTokens = req.CompactThresholdTokens
	}
	if req.CompactTimeoutSeconds != 0 {
		cfg.CompactTimeoutSeconds = req.CompactTimeoutSeconds
	}
	applyConfigFontSizes(&cfg, &req)
	if req.AutoCompactMethod != "" {
		cfg.AutoCompactMethod = req.AutoCompactMethod
	}
	if req.WindowWidth > 0 && req.WindowHeight > 0 {
		cfg.WindowWidth, cfg.WindowHeight = req.WindowWidth, req.WindowHeight
	}
	if req.LastUsedModel != nil {
		if identity := normalizeModelIdentity(cfg.Models, *req.LastUsedModel); identity != nil {
			cfg.LastUsedModel = identity
		}
	}
	return cfg
}

// Apply only edits made since the page was opened. Unchanged fields retain
// the latest committed value, including registries modified by other pages.
func applyOwnedSettingsChanges(result, baseline, draft ConfigState) ConfigState {
	baseline = normalizeStoredConfig(baseline)
	edited := normalizeStoredConfig(applyOwnedSettingsConfig(cloneConfig(baseline), draft))
	before, after := reflect.ValueOf(baseline), reflect.ValueOf(edited)
	dest := reflect.ValueOf(&result).Elem()
	for i := 0; i < dest.NumField(); i++ {
		if dest.Field(i).CanSet() && !reflect.DeepEqual(before.Field(i).Interface(), after.Field(i).Interface()) {
			dest.Field(i).Set(after.Field(i))
		}
	}
	return result
}
