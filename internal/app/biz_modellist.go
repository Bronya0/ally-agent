// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// FetchModelList queries the OpenAI-standard `GET {baseUrl}/models` endpoint
// and returns the model id list (`{"object":"list","data":[{"id":...}]}`).
// customHeaders carries the model entry's configured headers so relay/gateway
// endpoints that gate /models behind extra headers work here too. Any HTTP
// error status, request failure, or unexpected response shape is returned
// verbatim as an error; the UI surfaces it directly.
func (a *App) FetchModelList(baseUrl, apiKey string, customHeaders map[string]string) ([]string, error) {
	return a.fetchModelListQuery(baseUrl, apiKey, customHeaders, nil)
}

// fetchModelListQuery is FetchModelList with optional query parameters, which
// providers such as SiliconFlow use to filter by modality (`sub_type=speech-to-text`).
// modelListStatusError keeps the HTTP status of a model-list failure so callers can
// decide from the number instead of matching the message text.
type modelListStatusError struct {
	status  int
	message string
}

func (e *modelListStatusError) Error() string { return e.message }

func (a *App) fetchModelListQuery(baseUrl, apiKey string, customHeaders map[string]string, query url.Values) ([]string, error) {
	base := strings.TrimRight(strings.TrimSpace(baseUrl), "/")
	if base == "" {
		return nil, fmt.Errorf("base URL is required")
	}
	modelsURL := base + "/models"
	if len(query) > 0 {
		modelsURL += "?" + query.Encode()
	}

	// Model-list fetching rides the user's network settings (proxy) the same
	// way LLM requests do; allowPrivate keeps local endpoints such as Ollama
	// or LM Studio reachable.
	networkCfg := a.effectiveConfig(ConfigState{})
	cfg := ConfigState{
		ProxyMode:     networkCfg.ProxyMode,
		ProxyURL:      networkCfg.ProxyURL,
		ProxyNoProxy:  networkCfg.ProxyNoProxy,
		UserAgent:     networkCfg.UserAgent,
		CustomHeaders: normalizeCustomHeaders(customHeaders),
	}

	ctx := context.Background()
	if a.ctx != nil {
		ctx = a.ctx
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if key := strings.TrimSpace(apiKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	applyModelHeaders(req, cfg)

	resp, err := providerHTTPClient(cfg, true, 15*time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	const maxResponseBytes = 8 << 20 // models lists are small; refuse absurd bodies
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, err
	}
	snippet := truncateRunes(strings.TrimSpace(string(body)), 200)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &modelListStatusError{status: resp.StatusCode, message: fmt.Sprintf("GET %s returned HTTP %d: %s", modelsURL, resp.StatusCode, snippet)}
	}

	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.Data == nil {
		return nil, fmt.Errorf("unexpected response format from GET %s", modelsURL)
	}
	models := make([]string, 0, len(payload.Data))
	// Compatible gateways may repeat IDs across upstream catalogs. Present a
	// single choice per exact ID while keeping the provider's order and case;
	// the model combobox uses each ID as the native row key.
	seen := make(map[string]struct{}, len(payload.Data))
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		models = append(models, id)
	}
	return models, nil
}
