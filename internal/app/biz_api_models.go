// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Only omission selects the default. An explicit null or blank ID must not
// silently select a different model or turn an update into a create.
type apiModelID string

func (id *apiModelID) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil || strings.TrimSpace(value) == "" {
		return errors.New("model ID must be a non-empty string from GET /models")
	}
	*id = apiModelID(value)
	return nil
}

type apiReasoningEffort string

func (e *apiReasoningEffort) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil || value == "" || normalizeReasoningEffort(value) != value {
		return errors.New("invalid reasoningEffort")
	}
	*e = apiReasoningEffort(value)
	return nil
}

var errModelNotFound = errors.New("modelId not found; see GET /models")

func apiModelErrorStatus(err error) int {
	if errors.Is(err, errModelNotFound) {
		return http.StatusNotFound
	}
	return http.StatusBadRequest
}

func (a *App) apiModelConfig(id apiModelID) (ConfigState, error) {
	cfg, err := a.getConfig()
	if err != nil {
		return ConfigState{}, err
	}
	if id == "" {
		return expandLastUsedModel(cfg), nil
	}
	i := presetIndex(cfg.Models, string(id))
	if i < 0 {
		return ConfigState{}, errModelNotFound
	}
	stripModelFields(&cfg)
	applyModelEntry(&cfg, cfg.Models[i])
	return cfg, nil
}

// apiModelSummary 是模型条目的脱敏视图：绝不回传 apiKey / apiKeys 明文。
func apiModelSummary(model ModelConfig, web bool) map[string]any {
	model = normalizeModelEntry(model)
	// A gateway URL can contain credentials. The LAN picker only needs display and run fields.
	if web {
		return map[string]any{
			"modelId": presetID(model), "model": model.Model, "displayName": model.DisplayName,
			"providerName": model.ProviderName, "contextWindow": model.ContextWindow, "reasoningEffort": model.ReasoningEffort,
		}
	}
	return map[string]any{
		"modelId":         presetID(model),
		"authType":        model.AuthType,
		"oauthAccountId":  model.OAuthAccountID,
		"displayName":     model.DisplayName,
		"providerName":    model.ProviderName,
		"apiFormat":       model.APIFormat,
		"baseUrl":         model.BaseURL,
		"model":           model.Model,
		"maxTokens":       model.MaxTokens,
		"contextWindow":   model.ContextWindow,
		"reasoningEffort": model.ReasoningEffort,
		// 自定义头可能携带网关凭据：只回传键名，永不回传值。
		"customHeaderNames": customHeaderNames(model.CustomHeaders),
		"tokenField":        model.TokenField,
		"customBodyNames":   customBodyNames(model.CustomBody),
		"hasApiKey":         model.APIKey != "" || len(model.APIKeys) > 0,
		"apiKeyCount":       len(resolveKeyPool(ConfigState{APIKey: model.APIKey, APIKeys: model.APIKeys})),
	}
}

func (a *App) apiHandleListModels(w http.ResponseWriter, r *http.Request) {
	cfg, err := a.getConfig()
	if err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	web, _ := r.Context().Value(apiWebKey{}).(bool)
	models := make([]map[string]any, 0, len(cfg.Models))
	for _, model := range cfg.Models {
		models = append(models, apiModelSummary(model, web))
	}
	// active 是"下一回合将使用的模型"：API 会话没有 Tab 模型 overlay，就用配置里
	// 的最近使用模型展开出来的结果（界面上的每个 Tab 各自有自己的模型，与它无关）。
	activeIndex := -1
	if cfg.LastUsedModel != nil {
		activeIndex = modelIndexByIdentity(cfg.Models, *cfg.LastUsedModel)
	}
	var activeModel ModelConfig
	if activeIndex >= 0 {
		activeModel = cfg.Models[activeIndex]
	}
	apiWriteOK(w, map[string]any{
		"active": apiModelSummary(activeModel, web),
		"models": models,
		"count":  len(models),
	})
}

// Updates are field patches: omitted fields, including redacted credentials, survive.
func (a *App) apiHandleSaveModel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ModelID apiModelID                 `json:"modelId"`
		Model   map[string]json.RawMessage `json:"model"`
	}
	if err := apiDecodeBody(r, &body); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Model == nil {
		apiWriteError(w, http.StatusBadRequest, "model object is required")
		return
	}
	modelID := string(body.ModelID)
	status := http.StatusInternalServerError
	err := a.commitConfig(func(cfg *ConfigState) error {
		var base ModelConfig
		index := -1
		inUse := false
		if modelID != "" {
			index = presetIndex(cfg.Models, modelID)
			if index < 0 {
				status = http.StatusNotFound
				return errModelNotFound
			}
			base = cfg.Models[index]
			inUse = cfg.LastUsedModel != nil && modelIndexByIdentity(cfg.Models, *cfg.LastUsedModel) == index
		}
		model, err := apiMergeModel(base, body.Model)
		if err != nil {
			status = http.StatusBadRequest
			return err
		}
		id := identityOfModel(model)
		for i, existing := range cfg.Models {
			if i != index && sameModelIdentity(identityOfModel(existing), id) {
				status = http.StatusConflict
				return fmt.Errorf("model identity already exists")
			}
		}
		if index >= 0 {
			replaceModelEntry(cfg, index, model)
		} else {
			modelID = appendModelEntry(cfg, model)
		}
		if inUse {
			cfg.LastUsedModel = &id
		}
		return nil
	})
	if err != nil {
		apiWriteError(w, status, err.Error())
		return
	}
	apiWriteOK(w, map[string]any{"modelId": modelID})
}

// GET /models adds these read-only keys, so a client editing a listed entry
// sends them back. They stay readable and are ignored by the decoder.
// Retired model fields remain accepted for older clients.
var apiModelReadOnlyFields = []string{"modelId", "customHeaderNames", "customBodyNames", "hasApiKey", "apiKeyCount", "reasoningTag", "tokenParam", "visionCapable"}

// Merge JSON fields instead of maintaining a second ModelConfig field table.
// Decode into a fresh value so explicit null/empty collections can clear fields.
func apiMergeModel(base ModelConfig, patch map[string]json.RawMessage) (ModelConfig, error) {
	if err := apiValidateFieldNames(patch, ModelConfig{}, apiModelReadOnlyFields...); err != nil {
		return ModelConfig{}, err
	}
	data, err := json.Marshal(base)
	if err != nil {
		return ModelConfig{}, fmt.Errorf("invalid model")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return ModelConfig{}, err
	}
	for name, value := range patch {
		if name == "modelId" {
			continue
		}
		fields[name] = value
	}
	// Either credential representation replaces the old one. A supplied pool wins
	// when both are present, matching the shared key normalization rule.
	if _, ok := patch["apiKeys"]; ok {
		delete(fields, "apiKey")
	} else if _, ok := patch["apiKey"]; ok {
		delete(fields, "apiKeys")
	}
	data, err = json.Marshal(fields)
	if err != nil {
		return ModelConfig{}, fmt.Errorf("invalid model")
	}
	var model ModelConfig
	if err := json.Unmarshal(data, &model); err != nil {
		// Do not echo submitted values: they can contain credentials.
		return ModelConfig{}, fmt.Errorf("invalid model fields")
	}
	model.Model = strings.TrimSpace(model.Model)
	model.ProviderName = strings.TrimSpace(model.ProviderName)
	model.BaseURL = strings.TrimSpace(model.BaseURL)
	if model.Model == "" {
		return ModelConfig{}, fmt.Errorf("model is required")
	}
	// Avoid passing an all-blank, nonempty pool to the legacy synchronizer.
	model.APIKeys = normalizeAPIKeys(model.APIKeys)
	model = normalizeModelEntry(model)
	if err := ValidateModelOverrides(model); err != nil {
		return ModelConfig{}, err
	}
	return model, nil
}

func (a *App) apiHandleDeleteModel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("modelId")
	if err := a.commitConfig(func(cfg *ConfigState) error {
		index := presetIndex(cfg.Models, id)
		if index < 0 {
			return errModelNotFound
		}
		removeModelEntry(cfg, index)
		return nil
	}); err != nil {
		apiWriteModelMutationError(w, err)
		return
	}
	apiWriteOK(w, map[string]any{"deleted": id})
}

func (a *App) apiHandleActivateModel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ModelID apiModelID `json:"modelId"`
	}
	if err := apiDecodeBody(r, &body); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.ModelID == "" {
		apiWriteError(w, http.StatusBadRequest, "modelId is required")
		return
	}
	if err := a.commitConfig(func(cfg *ConfigState) error {
		index := presetIndex(cfg.Models, string(body.ModelID))
		if index < 0 {
			return errModelNotFound
		}
		id := identityOfModel(cfg.Models[index])
		cfg.LastUsedModel = &id
		return nil
	}); err != nil {
		apiWriteModelMutationError(w, err)
		return
	}
	apiWriteOK(w, map[string]any{"activated": body.ModelID})
}

func apiWriteModelMutationError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	if errors.Is(err, errModelNotFound) {
		status = http.StatusNotFound
	}
	apiWriteError(w, status, err.Error())
}
