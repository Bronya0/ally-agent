// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
)

type apiRuntimeSettings struct {
	ProxyMode                *string `json:"proxyMode,omitempty"`
	ProxyURL                 *string `json:"proxyUrl,omitempty"`
	ProxyNoProxy             *string `json:"proxyNoProxy,omitempty"`
	UserAgent                *string `json:"userAgent,omitempty"`
	SendSessionIDHeader      *bool   `json:"sendSessionIdHeader,omitempty"`
	SendXSessionIDHeader     *bool   `json:"sendXSessionIdHeader,omitempty"`
	LLMRetries               *int    `json:"llmRetries,omitempty"`
	ToolConcurrency          *int    `json:"toolConcurrency,omitempty"`
	AutoValidationPython     *bool   `json:"autoValidationPython,omitempty"`
	AutoValidationGo         *bool   `json:"autoValidationGo,omitempty"`
	AutoValidationJavaScript *bool   `json:"autoValidationJavaScript,omitempty"`
	AutoValidationTypeScript *bool   `json:"autoValidationTypeScript,omitempty"`
	AutoValidationVue        *bool   `json:"autoValidationVue,omitempty"`
	AutoValidationJava       *bool   `json:"autoValidationJava,omitempty"`
	AutoValidationJSON       *bool   `json:"autoValidationJson,omitempty"`
	AutoValidationYAML       *bool   `json:"autoValidationYaml,omitempty"`
	AutoValidationXML        *bool   `json:"autoValidationXml,omitempty"`
	AutoUpdate               *bool   `json:"autoUpdate,omitempty"`
}

func (a *App) apiHandleGetSettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := a.getConfig()
	if err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := map[string]any{
		"proxyMode": normalizeProxyMode(cfg.ProxyMode), "proxyNoProxy": cfg.ProxyNoProxy, "userAgent": cfg.UserAgent,
		"sendSessionIdHeader": boolDefault(cfg.SendSessionIDHeader, true), "sendXSessionIdHeader": boolDefault(cfg.SendXSessionIDHeader, true),
		"llmRetries": cfg.LLMRetries, "toolConcurrency": clampToolConcurrency(cfg.ToolConcurrency), "autoUpdate": cfg.autoUpdateEnabled(),
		"autoValidationPython": validationEnabled(cfg.AutoValidationPython), "autoValidationGo": validationEnabled(cfg.AutoValidationGo),
		"autoValidationJavaScript": validationEnabled(cfg.AutoValidationJavaScript), "autoValidationTypeScript": validationEnabled(cfg.AutoValidationTypeScript),
		"autoValidationVue": validationEnabled(cfg.AutoValidationVue), "autoValidationJava": validationEnabled(cfg.AutoValidationJava),
		"autoValidationJson": validationEnabled(cfg.AutoValidationJSON), "autoValidationYaml": validationEnabled(cfg.AutoValidationYAML), "autoValidationXml": validationEnabled(cfg.AutoValidationXML),
	}
	// A proxy URL can contain credentials. Omitting it preserves secrets when
	// clients round-trip a GET response, while still allowing explicit updates.
	normalizedProxy := normalizeProxyURL(cfg.ProxyURL, "http")
	parsed, _ := url.Parse(normalizedProxy)
	hasCredentials := parsed != nil && parsed.User != nil || normalizedProxy == "" && strings.Contains(cfg.ProxyURL, "@")
	out["proxyHasCredentials"] = hasCredentials
	if !hasCredentials {
		out["proxyUrl"] = cfg.ProxyURL
	}
	apiWriteOK(w, out)
}

func (a *App) apiHandlePutSettings(w http.ResponseWriter, r *http.Request) {
	var raw map[string]json.RawMessage
	if err := apiDecodeBody(r, &raw); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	delete(raw, "proxyHasCredentials")
	if len(raw) == 0 {
		apiWriteError(w, http.StatusBadRequest, "provide at least one setting")
		return
	}
	for _, value := range raw {
		if string(value) == "null" {
			apiWriteError(w, http.StatusBadRequest, "null is not a setting value")
			return
		}
	}
	data, _ := json.Marshal(raw)
	if err := apiValidateBodyFields(data, reflect.TypeOf(&apiRuntimeSettings{})); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	var req apiRuntimeSettings
	if err := json.Unmarshal(data, &req); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.ProxyMode != nil && *req.ProxyMode != proxyModeOff && *req.ProxyMode != proxyModeSystem && *req.ProxyMode != proxyModeManual {
		apiWriteError(w, 400, "proxyMode must be off, system or manual")
		return
	}
	if req.ProxyURL != nil && strings.TrimSpace(*req.ProxyURL) != "" && normalizeProxyURL(*req.ProxyURL, "http") == "" {
		apiWriteError(w, http.StatusBadRequest, "invalid proxy URL")
		return
	}
	if req.LLMRetries != nil && (*req.LLMRetries < 0 || *req.LLMRetries > 10) {
		apiWriteError(w, 400, "llmRetries must be between 0 and 10")
		return
	}
	if req.ToolConcurrency != nil && (*req.ToolConcurrency < minToolConcurrency || *req.ToolConcurrency > maxToolConcurrency) {
		apiWriteError(w, 400, "toolConcurrency must be between 1 and 16")
		return
	}
	if req.UserAgent != nil && strings.ContainsAny(*req.UserAgent, "\r\n") {
		apiWriteError(w, 400, "userAgent must not contain line breaks")
		return
	}
	invalid := errors.New("invalid network settings")
	err := a.saveSettingsConfig(func(c *ConfigState) error {
		if req.ProxyMode != nil {
			c.ProxyMode = *req.ProxyMode
		}
		if req.ProxyURL != nil {
			c.ProxyURL = *req.ProxyURL
		}
		if req.ProxyNoProxy != nil {
			c.ProxyNoProxy = *req.ProxyNoProxy
		}
		if req.UserAgent != nil {
			c.UserAgent = *req.UserAgent
		}
		if req.SendSessionIDHeader != nil {
			c.SendSessionIDHeader = req.SendSessionIDHeader
		}
		if req.SendXSessionIDHeader != nil {
			c.SendXSessionIDHeader = req.SendXSessionIDHeader
		}
		if req.LLMRetries != nil {
			c.LLMRetries = *req.LLMRetries
		}
		if req.ToolConcurrency != nil {
			c.ToolConcurrency = *req.ToolConcurrency
		}
		if req.AutoUpdate != nil {
			c.AutoUpdate = req.AutoUpdate
		}
		if req.AutoValidationPython != nil {
			c.AutoValidationPython = req.AutoValidationPython
		}
		if req.AutoValidationGo != nil {
			c.AutoValidationGo = req.AutoValidationGo
		}
		if req.AutoValidationJavaScript != nil {
			c.AutoValidationJavaScript = req.AutoValidationJavaScript
		}
		if req.AutoValidationTypeScript != nil {
			c.AutoValidationTypeScript = req.AutoValidationTypeScript
		}
		if req.AutoValidationVue != nil {
			c.AutoValidationVue = req.AutoValidationVue
		}
		if req.AutoValidationJava != nil {
			c.AutoValidationJava = req.AutoValidationJava
		}
		if req.AutoValidationJSON != nil {
			c.AutoValidationJSON = req.AutoValidationJSON
		}
		if req.AutoValidationYAML != nil {
			c.AutoValidationYAML = req.AutoValidationYAML
		}
		if req.AutoValidationXML != nil {
			c.AutoValidationXML = req.AutoValidationXML
		}
		if err := validateStoredConfig(*c); err != nil {
			return fmt.Errorf("%w: %v", invalid, err)
		}
		return nil
	})
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, invalid) {
			status = http.StatusBadRequest
		}
		apiWriteError(w, status, err.Error())
		return
	}
	a.apiHandleGetSettings(w, r)
}
