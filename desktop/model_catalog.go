// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/locales"
	_ "embed"
	"encoding/json"
	"strings"
	"sync"
)

//go:embed model_catalog.json
var modelCatalogData []byte

type modelCatalog struct {
	FormatVersion int                    `json:"formatVersion"`
	Source        string                 `json:"source,omitempty"`
	RetrievedAt   string                 `json:"retrievedAt,omitempty"`
	Providers     []modelCatalogProvider `json:"providers"`
}

type modelCatalogProvider struct {
	ID        string              `json:"id"`
	Name      string              `json:"name"`
	APIFormat string              `json:"apiFormat"`
	BaseURL   string              `json:"baseUrl"`
	Doc       string              `json:"doc"`
	Models    []modelCatalogModel `json:"models"`
}

type modelCatalogModel struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	ContextWindow int    `json:"contextWindow"`
	MaxTokens     int    `json:"maxTokens"`
	ReasoningTag  string `json:"reasoningTag"`
	VisionCapable *bool  `json:"visionCapable"`
}

var (
	modelCatalogOnce      sync.Once
	modelCatalogDataValue modelCatalog
	modelCatalogNameCount map[string]int
)

func availableModelCatalog() modelCatalog {
	modelCatalogOnce.Do(func() {
		_ = json.Unmarshal(modelCatalogData, &modelCatalogDataValue)
		modelCatalogNameCount = make(map[string]int, len(modelCatalogDataValue.Providers))
		for _, p := range modelCatalogDataValue.Providers {
			modelCatalogNameCount[p.Name]++
		}
	})
	return modelCatalogDataValue
}

func catalogProviderOptions() []string {
	providers := availableModelCatalog().Providers
	options := make([]string, 0, len(providers)+1)
	for _, p := range providers {
		options = append(options, catalogProviderLabel(p))
	}
	return append(options, locales.Text("自定义配置"))
}

func catalogProviderLabel(p modelCatalogProvider) string {
	availableModelCatalog()
	if modelCatalogNameCount[p.Name] > 1 {
		return p.Name + " · " + p.ID
	}
	return p.Name
}

func catalogModelLabel(m modelCatalogModel) string {
	if m.Name != "" && !strings.EqualFold(m.Name, m.ID) {
		return m.Name + " · " + m.ID
	}
	return m.ID
}

func findCatalogProviderByName(name string) *modelCatalogProvider {
	catalog := availableModelCatalog()
	for i := range catalog.Providers {
		provider := &catalog.Providers[i]
		if catalogProviderLabel(*provider) == name {
			return provider
		}
	}
	return nil
}

func findCatalogModel(provider *modelCatalogProvider, id string) *modelCatalogModel {
	if provider == nil {
		return nil
	}
	for i := range provider.Models {
		if provider.Models[i].ID == id || catalogModelLabel(provider.Models[i]) == id {
			return &provider.Models[i]
		}
	}
	return nil
}
