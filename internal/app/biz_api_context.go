// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	toolshared "ally-dev/internal/tools/shared"
)

// A short optimistic read keeps history and run state from different turns
// out of one response without holding the Agent mutex over disk IO.
type apiSessionRead struct {
	runID                    string
	outcome                  sessionRunOutcome
	compacting               bool
	changing                 bool
	history                  *historyCacheState
	revision                 uint64
	queued                   int
	model, provider, modelID string
}

func (a *App) apiSessionReadState(id string) apiSessionRead {
	a.mu.Lock()
	defer a.mu.Unlock()
	history := a.historyCacheStates[id]
	var revision uint64
	if history != nil {
		revision = history.revision
	}
	_, compacting := a.compactingCancels[id]
	_, changing := a.sessionMutations[id]
	runID := a.activeRunForSession(id)
	queued := len(a.runInputs[runID])
	model := a.sessionModelConfigs[id]
	return apiSessionRead{changing: changing, runID: runID, outcome: a.sessionRunOutcomes[id], compacting: compacting, history: history, revision: revision, queued: queued, model: model.model, provider: model.providerName, modelID: model.modelID}
}

func (a *App) apiStableSessionSnapshot(w http.ResponseWriter, id string) (apiSessionSnapshot, apiSessionRead, bool) {
	for attempt := 0; attempt < 3; attempt++ {
		before := a.apiSessionReadState(id)
		snapshot, ok := a.apiLoadSession(w, id)
		if !ok {
			return apiSessionSnapshot{}, apiSessionRead{}, false
		}
		if before == a.apiSessionReadState(id) {
			return snapshot, before, true
		}
	}
	apiWriteError(w, http.StatusConflict, "session changed while reading; retry the request")
	return apiSessionSnapshot{}, apiSessionRead{}, false
}

func (a *App) apiHandleSessionContext(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if ws, ok := a.lookupSessionWorkspaceOverride(id); ok {
		apiWriteOK(w, a.GetContextBreakdown(id, ws.workspace))
		return
	}
	snapshot, ok := a.apiLoadSession(w, id)
	if !ok {
		return
	}
	apiWriteOK(w, a.GetContextBreakdown(snapshot.ID, snapshot.Workspace))
}

func (a *App) apiHandleTokenStats(w http.ResponseWriter, r *http.Request) {
	result := a.GetTokenStats()
	if !result.OK {
		apiWriteError(w, http.StatusServiceUnavailable, result.Error)
		return
	}
	apiWriteOK(w, result)
}

// Usage shares the bounded dashboard recorder. Aggregation only happens on
// request; model turns keep using its existing non-blocking queue.
func (a *App) apiHandleSessionUsage(w http.ResponseWriter, r *http.Request) {
	snapshot, err := a.LoadSession(r.PathValue("id"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			apiWriteError(w, http.StatusNotFound, "session not found")
		} else {
			apiWriteError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	if a.stats == nil {
		apiWriteError(w, http.StatusServiceUnavailable, "stats not initialized")
		return
	}
	runID := strings.TrimSpace(r.URL.Query().Get("runId"))
	a.stats.drainQueue()
	var sessionRecords, runRecords []statsRecord
	cutoff := time.Now().AddDate(0, 0, -(statsRetentionDays - 1)).Format("2006-01-02")
	a.stats.mu.Lock()
	for date, records := range a.stats.days {
		if date < cutoff {
			continue
		}
		for _, record := range records {
			if record.SessionID != snapshot.ID {
				continue
			}
			sessionRecords = append(sessionRecords, record)
			if runID != "" && record.RunID == runID {
				runRecords = append(runRecords, record)
			}
		}
	}
	a.stats.mu.Unlock()
	out := map[string]any{"sessionId": snapshot.ID, "sessionUsage": summarizeStatsRecords(sessionRecords), "context": a.GetContextBreakdown(snapshot.ID, snapshot.Workspace)}
	if runID != "" {
		out["runId"] = runID
		out["runUsage"] = summarizeStatsRecords(runRecords)
	}
	apiWriteOK(w, out)
}

func (a *App) apiHandleRefreshSkills(w http.ResponseWriter, r *http.Request) {
	state, err := a.RefreshSkillState()
	if err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.apiWriteSkills(w, state)
}

func (a *App) apiHandleReconnectMcp(w http.ResponseWriter, r *http.Request) {
	if err := a.RestartMcpServers(); err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	apiWriteOK(w, map[string]any{"reconnected": true})
}

func (a *App) apiHandleContextSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := a.getConfig()
	if err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	options := make([]map[string]any, 0, len(ContextLoadingOptions()))
	for _, option := range ContextLoadingOptions() {
		options = append(options, map[string]any{"id": option.ID, "label": option.Label, "description": option.Description, "enabled": cfg.ContextEnabled(option.ID)})
	}
	apiWriteOK(w, map[string]any{
		"options":                options,
		"disabledContext":        append([]string{}, cfg.DisabledContext...),
		"disabledTools":          append([]string{}, cfg.DisabledTools...),
		"subagentDisabledTools":  append([]string{}, cfg.SubagentDisabledTools...),
		"customPrompt":           cfg.CustomPrompt,
		"autoCompactMethod":      normalizeAutoCompactMethod(cfg.AutoCompactMethod),
		"compactThresholdMode":   normalizeCompactThresholdMode(cfg.CompactThresholdMode),
		"compactThreshold":       clampCompactThreshold(cfg.CompactThreshold),
		"compactThresholdTokens": clampCompactThresholdTokens(cfg.CompactThresholdTokens),
		"compactTimeoutSeconds":  clampCompactTimeoutSeconds(cfg.CompactTimeoutSeconds),
	})
}

// Each context field binds JSON input to one config member. Decode into a
// patch first; op-specific validation must finish before committing anything.
type apiContextSetting struct {
	target func(*ConfigState) any
	apply  func(*ConfigState, *ConfigState)
}

func contextSettingField[T any](field func(*ConfigState) *T, normalize func(T) T) apiContextSetting {
	return apiContextSetting{
		target: func(patch *ConfigState) any { return field(patch) },
		apply: func(cfg, patch *ConfigState) {
			value := *field(patch)
			if normalize != nil {
				value = normalize(value)
			}
			*field(cfg) = value
		},
	}
}

var apiContextSettings = map[string]apiContextSetting{
	"disabledContext": contextSettingField(func(cfg *ConfigState) *[]string { return &cfg.DisabledContext },
		func(values []string) []string { return append([]string{}, values...) }),
	"disabledTools":          contextSettingField(func(cfg *ConfigState) *[]string { return &cfg.DisabledTools }, toolshared.SanitizeDisabledTools),
	"subagentDisabledTools":  contextSettingField(func(cfg *ConfigState) *[]string { return &cfg.SubagentDisabledTools }, sanitizeSubagentDisabledTools),
	"customPrompt":           contextSettingField(func(cfg *ConfigState) *string { return &cfg.CustomPrompt }, nil),
	"autoCompactMethod":      contextSettingField(func(cfg *ConfigState) *string { return &cfg.AutoCompactMethod }, nil),
	"compactThresholdMode":   contextSettingField(func(cfg *ConfigState) *string { return &cfg.CompactThresholdMode }, nil),
	"compactThreshold":       contextSettingField(func(cfg *ConfigState) *float64 { return &cfg.CompactThreshold }, nil),
	"compactThresholdTokens": contextSettingField(func(cfg *ConfigState) *int { return &cfg.CompactThresholdTokens }, nil),
	"compactTimeoutSeconds":  contextSettingField(func(cfg *ConfigState) *int { return &cfg.CompactTimeoutSeconds }, nil),
}

func (a *App) apiHandlePutContextSettings(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	if err := apiDecodeBody(r, &body); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	delete(body, "options") // Read-only metadata from GET is safe to round-trip.
	if len(body) == 0 {
		apiWriteError(w, http.StatusBadRequest, "provide at least one context setting")
		return
	}
	var patch ConfigState
	for key, raw := range body {
		if string(raw) == "null" {
			apiWriteError(w, http.StatusBadRequest, "null is not a setting value")
			return
		}
		field, known := apiContextSettings[key]
		if !known {
			apiWriteError(w, http.StatusBadRequest, "unknown context setting: "+key)
			return
		}
		if err := json.Unmarshal(raw, field.target(&patch)); err != nil {
			apiWriteError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if _, ok := body["autoCompactMethod"]; ok && patch.AutoCompactMethod != autoCompactMethodRecent && patch.AutoCompactMethod != autoCompactMethodSummary {
		apiWriteError(w, http.StatusBadRequest, "autoCompactMethod must be recent or summary")
		return
	}
	if _, ok := body["compactThresholdMode"]; ok && patch.CompactThresholdMode != CompactThresholdModeRatio && patch.CompactThresholdMode != CompactThresholdModeTokens {
		apiWriteError(w, http.StatusBadRequest, "compactThresholdMode must be ratio or tokens")
		return
	}
	if _, ok := body["compactThreshold"]; ok && (patch.CompactThreshold < 0.2 || patch.CompactThreshold > 0.95) {
		apiWriteError(w, http.StatusBadRequest, "compactThreshold must be between 0.2 and 0.95")
		return
	}
	if _, ok := body["compactThresholdTokens"]; ok && (patch.CompactThresholdTokens < 1 || patch.CompactThresholdTokens > MaxCompactThresholdTokens) {
		apiWriteError(w, http.StatusBadRequest, "compactThresholdTokens must be between 1 and 10000000")
		return
	}
	if _, ok := body["compactTimeoutSeconds"]; ok && (patch.CompactTimeoutSeconds < 30 || patch.CompactTimeoutSeconds > maxCompactTimeoutSeconds) {
		apiWriteError(w, http.StatusBadRequest, "compactTimeoutSeconds must be between 30 and 3600")
		return
	}
	known := map[string]bool{workspaceHandoffContext: true} // accepted legacy no-op
	for _, option := range ContextLoadingOptions() {
		known[option.ID] = true
	}
	for _, id := range patch.DisabledContext {
		if !known[id] {
			apiWriteError(w, http.StatusBadRequest, "unknown context source: "+id)
			return
		}
	}
	for _, list := range [][]string{patch.DisabledTools, patch.SubagentDisabledTools} {
		for _, name := range list {
			if !toolshared.IsBuiltinTool(toolshared.NormalizeName(name)) {
				apiWriteError(w, http.StatusBadRequest, "unknown built-in tool: "+name)
				return
			}
		}
	}
	err := a.commitConfig(func(cfg *ConfigState) error {
		for key := range body {
			apiContextSettings[key].apply(cfg, &patch)
		}
		return nil
	})
	if err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.apiHandleContextSettings(w, r)
}

func (a *App) apiHandleFastCompactSession(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if !a.apiRequireSession(w, id) {
		return
	}
	result, err := a.compactSessionWithMode(r.Context(), id, "", ConfigState{}, true)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errSessionRunning) || errors.Is(err, errSessionCompacting) {
			status = http.StatusConflict
		}
		if errors.Is(err, errAppStopping) {
			status = http.StatusServiceUnavailable
		}
		apiWriteError(w, status, err.Error())
		return
	}
	apiWriteOK(w, result)
}
