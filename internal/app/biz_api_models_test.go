// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
)

// Use a local mux so deletion is exercised without changing the parent-owned routes.
func apiModelsTestHandler(a *App) http.Handler { return a.apiMux() }

func TestAPIModelsPatchPreservesRedactedAndOmittedFields(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	original := normalizeModelEntry(ModelConfig{
		ProviderName: "p", Model: "m", DisplayName: "Friendly", APIKey: "secret-first",
		APIKeys: []string{"secret-first", "secret-second"}, BaseURL: "https://example.test/v1",
		MaxTokens: 1234, ContextWindow: 98765,
		ReasoningEffort: "high", TokenField: "max_completion_tokens", CustomBody: map[string]json.RawMessage{"gateway_token": json.RawMessage(`"secret-body"`)}, CustomHeaders: map[string]string{"X-Gateway": "secret-header"},
	})
	a.config.Models = []ModelConfig{original}
	h := apiModelsTestHandler(a)
	rec, payload := apiRequest(t, h, "GET", "/api/v1/models", "", "")
	data := apiRequireOK(t, rec, payload)
	for _, secret := range []string{"secret-first", "secret-second", "secret-header", "secret-body"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatal("model summary leaked a secret")
		}
	}
	entry := data["models"].([]any)[0].(map[string]any)
	if _, exists := entry["reasoningTag"]; exists {
		t.Fatal("retired setting still returned")
	}
	entry["reasoningTag"] = "think" // old clients can send retired keys
	if _, exists := entry["tokenParam"]; exists {
		t.Fatal("retired tokenParam still returned")
	}
	entry["tokenParam"] = "omit"
	if _, exists := entry["visionCapable"]; exists {
		t.Fatal("retired visionCapable still returned")
	}
	entry["visionCapable"] = false
	if _, exists := entry["customBody"]; exists {
		t.Fatal("body value leaked")
	}
	if entry["tokenField"] != "max_completion_tokens" {
		t.Fatal("missing token override")
	}
	entry["displayName"] = "Renamed"
	body, err := json.Marshal(map[string]any{"modelId": entry["modelId"], "model": entry})
	if err != nil {
		t.Fatal(err)
	}
	rec, payload = apiRequest(t, h, "POST", "/api/v1/models", "", string(body))
	apiRequireOK(t, rec, payload)
	original.DisplayName = "Renamed"
	original.ModelID = entry["modelId"].(string)
	if !reflect.DeepEqual(a.config.Models[0], original) {
		t.Fatal("redacted round trip changed omitted fields or credentials")
	}
	{
		body, _ := json.Marshal(map[string]any{"modelId": entry["modelId"], "model": map[string]any{"tokenParam": "max_completion_tokens", "maxTokens": 0, "visionCapable": false}})
		rec, payload = apiRequest(t, h, "POST", "/api/v1/models", "", string(body))
		apiRequireOK(t, rec, payload)
		model := a.config.Models[0]
		if model.MaxTokens != 0 {
			t.Fatal("explicit model fields lost")
		}
	}
	// Verify the atomic persistence path, not just the in-memory model.
	bytes, err := os.ReadFile(a.configPath)
	if err != nil {
		t.Fatal(err)
	}
	var disk ConfigState
	if err := json.Unmarshal(bytes, &disk); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(disk.Models, a.config.Models) {
		t.Fatal("persisted models differ")
	}
}

func TestAPIModelsExplicitCredentialsAndCollections(t *testing.T) {
	for _, tc := range []struct {
		patch   string
		keys    []string
		headers map[string]string
	}{
		{`{"apiKey":"replacement"}`, []string{"replacement"}, map[string]string{"X-Old": "value"}},
		{`{"apiKeys":[" new ","backup"],"customHeaders":{"X-New":"value"}}`, []string{"new", "backup"}, map[string]string{"X-New": "value"}},
		{`{"apiKeys":[],"customHeaders":{}}`, nil, nil},
		{`{"apiKey":"","customHeaders":null}`, nil, nil},
		{`{"apiKeys":[" "]}`, nil, map[string]string{"X-Old": "value"}},
	} {
		t.Run(tc.patch, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			a.config.Models = []ModelConfig{{ProviderName: "p", Model: "m", APIKey: "old", APIKeys: []string{"old", "backup-old"}, CustomHeaders: map[string]string{"X-Old": "value"}}}
			rec, payload := apiRequest(t, apiModelsTestHandler(a), "POST", "/api/v1/models", "", `{"modelId":"`+presetID(a.config.Models[0])+`","model":`+tc.patch+`}`)
			apiRequireOK(t, rec, payload)
			m := a.config.Models[0]
			if !reflect.DeepEqual(m.APIKeys, tc.keys) || !reflect.DeepEqual(m.CustomHeaders, tc.headers) {
				t.Fatal("explicit credentials/collections not applied")
			}
			key := ""
			if len(tc.keys) > 0 {
				key = tc.keys[0]
			}
			if m.APIKey != key {
				t.Fatal("legacy key and key pool disagree")
			}
		})
	}
}

func TestAPIModelsDuplicateIdentityAndOAuthState(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := apiModelsTestHandler(a)
	for _, account := range []string{"one", "two"} {
		rec, payload := apiRequest(t, h, "POST", "/api/v1/models", "", `{"model":{"providerName":"arbitrary label","authType":"chatgpt_oauth","oauthAccountId":"`+account+`","model":"same","apiKey":"discard-secret"}}`)
		apiRequireOK(t, rec, payload)
	}
	before := cloneConfig(a.config)
	for _, body := range []string{
		`{"model":{"providerName":"another label","authType":"chatgpt_oauth","oauthAccountId":"one","model":" SAME "}}`,
		`{"modelId":"` + presetID(a.config.Models[1]) + `","model":{"oauthAccountId":"one"}}`,
	} {
		rec, _ := apiRequest(t, h, "POST", "/api/v1/models", "", body)
		if rec.Code != http.StatusConflict {
			t.Fatalf("duplicate status = %d", rec.Code)
		}
		if !reflect.DeepEqual(before, a.config) {
			t.Fatal("duplicate changed configuration")
		}
	}
	rec, payload := apiRequest(t, h, "POST", "/api/v1/models/activate", "", `{"modelId":"`+presetID(a.config.Models[1])+`"}`)
	apiRequireOK(t, rec, payload)
	rec, payload = apiRequest(t, h, "POST", "/api/v1/models", "", `{"modelId":"`+presetID(a.config.Models[1])+`","model":{"model":"renamed","displayName":"Second"}}`)
	apiRequireOK(t, rec, payload)
	if a.config.LastUsedModel.OAuthAccountID != "two" || a.config.LastUsedModel.Model != "renamed" {
		t.Fatal("active OAuth identity lost")
	}
	rec, payload = apiRequest(t, h, "GET", "/api/v1/models", "", "")
	data := apiRequireOK(t, rec, payload)
	active := data["active"].(map[string]any)
	listed := data["models"].([]any)[1].(map[string]any)
	if !reflect.DeepEqual(active, listed) {
		t.Fatal("active OAuth summary differs from listed model")
	}
	if active["authType"] != authChatGPTOAuth || active["oauthAccountId"] != "two" || active["hasApiKey"] != false || active["providerName"] != chatGPTProviderName {
		t.Fatal("incorrect OAuth summary")
	}
	if strings.Contains(rec.Body.String(), "discard-secret") {
		t.Fatal("OAuth secret leaked")
	}
	// Same model ID at a different provider remains a distinct API-key identity.
	for _, provider := range []string{"p", "q"} {
		rec, payload = apiRequest(t, h, "POST", "/api/v1/models", "", `{"model":{"providerName":"`+provider+`","model":"same"}}`)
		apiRequireOK(t, rec, payload)
	}
	rec, _ = apiRequest(t, h, "POST", "/api/v1/models", "", `{"model":{"providerName":" P ","model":"SAME"}}`)
	if rec.Code != http.StatusConflict {
		t.Fatal("case/whitespace duplicate accepted")
	}
}

func TestAPIModelsDeleteActiveAndInvalidIDs(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := apiModelsTestHandler(a)
	a.config.Models = []ModelConfig{{ProviderName: "p", Model: "same", AuthType: authChatGPTOAuth, OAuthAccountID: "one"}, {ProviderName: "p", Model: "same", AuthType: authChatGPTOAuth, OAuthAccountID: "two"}}
	rec, payload := apiRequest(t, h, "POST", "/api/v1/models/activate", "", `{"modelId":"`+presetID(a.config.Models[1])+`"}`)
	apiRequireOK(t, rec, payload)
	before := cloneConfig(a.config)
	for _, id := range []string{"0", "bad", "2"} {
		rec, _ := apiRequest(t, h, "DELETE", "/api/v1/models/"+id, "", "")
		if rec.Code != http.StatusNotFound || !reflect.DeepEqual(before, a.config) {
			t.Fatal("invalid deletion changed configuration or status")
		}
	}
	rec, payload = apiRequest(t, h, "DELETE", "/api/v1/models/"+presetID(a.config.Models[0]), "", "")
	apiRequireOK(t, rec, payload)
	if len(a.config.Models) != 1 || a.config.LastUsedModel == nil || a.config.LastUsedModel.OAuthAccountID != "two" {
		t.Fatal("deleting other OAuth account changed active identity")
	}
	rec, payload = apiRequest(t, h, "DELETE", "/api/v1/models/"+presetID(a.config.Models[0]), "", "")
	apiRequireOK(t, rec, payload)
	if len(a.config.Models) != 0 || a.config.LastUsedModel != nil || expandLastUsedModel(a.config).Model != "" {
		t.Fatal("active deletion left dangling model")
	}
	bytes, err := os.ReadFile(a.configPath)
	if err != nil {
		t.Fatal(err)
	}
	var disk ConfigState
	if err := json.Unmarshal(bytes, &disk); err != nil {
		t.Fatal(err)
	}
	if len(disk.Models) != 0 || disk.LastUsedModel != nil {
		t.Fatal("deletion was not persisted")
	}
}

func TestAPIModelsRejectAlternateCasingAndUnknownFields(t *testing.T) {
	for _, patch := range []string{
		`{"APIKey":"replacement-secret"}`,
		`{"APIKey":"replacement-secret","apiKeys":["replacement-pool-secret"]}`,
		`{"apiKey":"replacement-secret","APIKeys":["replacement-pool-secret"]}`,
		`{"apiKeys":["replacement-pool-secret"],"ApiKeys":[]}`,
		`{"Model":"renamed"}`,
		`{"model":"renamed","Model":"other"}`,
		`{"apiKye":"replacement-secret"}`,
		`{"note":"unknown"}`,
	} {
		t.Run(patch, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			if err := a.commitConfig(func(cfg *ConfigState) error {
				cfg.Models = []ModelConfig{{ProviderName: "p", Model: "original", APIKey: "previous-secret", APIKeys: []string{"previous-secret", "previous-pool-secret"}}}
				id := identityOfModel(cfg.Models[0])
				cfg.LastUsedModel = &id
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			before := cloneConfig(a.config)
			diskBefore, err := os.ReadFile(a.configPath)
			if err != nil {
				t.Fatal(err)
			}
			rec, _ := apiRequest(t, apiModelsTestHandler(a), "POST", "/api/v1/models", "", `{"modelId":"`+presetID(a.config.Models[0])+`","model":`+patch+`}`)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("rejected patch status = %d", rec.Code)
			}
			if !reflect.DeepEqual(a.config, before) {
				t.Fatal("rejected patch changed model or credentials")
			}
			diskAfter, err := os.ReadFile(a.configPath)
			if err != nil {
				t.Fatal(err)
			}
			if string(diskBefore) != string(diskAfter) {
				t.Fatal("rejected patch changed persisted configuration")
			}
			for _, secret := range []string{"replacement-secret", "replacement-pool-secret", "previous-secret", "previous-pool-secret"} {
				if strings.Contains(rec.Body.String(), secret) {
					t.Fatal("validation response leaked credentials")
				}
			}
		})
	}
}

func TestAPIStableModelID(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := a.apiMux()
	call := func(method, path, body string) map[string]any {
		t.Helper()
		rec, payload := apiRequest(t, h, method, "/api/v1/models"+path, "", body)
		return apiRequireOK(t, rec, payload)
	}
	// Legacy configurations have no local ID until their first write.
	a.config.Models = []ModelConfig{{ProviderName: "other", Model: "same"}, {ProviderName: "target", Model: "same"}}
	models := call("GET", "", "")["models"].([]any)
	old := models[0].(map[string]any)["modelId"].(string)
	entry := models[1].(map[string]any)
	id := entry["modelId"].(string)
	if id == "" || id == old || entry["index"] != nil || entry["identity"] != nil {
		t.Fatal(entry)
	}
	a.config.Models[0], a.config.Models[1] = a.config.Models[1], a.config.Models[0]
	if deleted := call("DELETE", "/"+old, "")["deleted"]; deleted != old {
		t.Fatal(deleted)
	}
	if got := call("POST", "", fmt.Sprintf(`{"modelId":%q,"model":{"model":"renamed","modelId":"ignore","maxTokens":23}}`, id)); got["modelId"] != id {
		t.Fatal(got)
	}
	data, err := os.ReadFile(a.configPath)
	if err != nil {
		t.Fatal(err)
	}
	var disk ConfigState
	if err := json.Unmarshal(data, &disk); err != nil {
		t.Fatal(err)
	}
	a.config = loadedConfig(disk)
	cfg, err := a.apiModelConfig(apiModelID(id))
	if err != nil || cfg.ProviderName != "target" || cfg.Model != "renamed" || cfg.MaxTokens != 23 {
		t.Fatalf("wrong preset after reload: %s %s %v", cfg.ProviderName, cfg.Model, err)
	}
	previous := identityOfModel(a.config.Models[0])
	if err := a.SaveNativeModel(ModelConfig{ProviderName: "target", Model: "desktop"}, &previous); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.ImportNativeModels([]ModelConfig{{ProviderName: "target", Model: "desktop", ModelID: "foreign"}}); err != nil {
		t.Fatal(err)
	}
	if got := call("GET", "", "")["models"].([]any)[0].(map[string]any); got["modelId"] != id || got["model"] != "desktop" {
		t.Fatal(got)
	}
	call("DELETE", "/"+id, "")
	created := call("POST", "", `{"model":{"providerName":"target","model":"desktop","modelId":"ignore"}}`)
	if created["modelId"] == id || created["modelId"] == "ignore" {
		t.Fatal(created)
	}
	before := cloneConfig(a.config)
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{
		{"DELETE", "/" + id, "", 404},
		{"POST", "", fmt.Sprintf(`{"modelId":%q,"model":{"displayName":"wrong"}}`, id), 404},
		{"POST", "/activate", fmt.Sprintf(`{"modelId":%q}`, id), 404},
		{"POST", "", `{"modelId":null,"model":{"model":"wrong"}}`, 400},
		{"POST", "", `{"modelId":"","model":{"model":"wrong"}}`, 400},
		{"POST", "/activate", `{"index":0}`, 400},
	} {
		rec, _ := apiRequest(t, h, tc.method, "/api/v1/models"+tc.path, "", tc.body)
		if rec.Code != tc.status || !reflect.DeepEqual(a.config, before) {
			t.Fatalf("%s %s: %d %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestAPIModelsAllowSameModelAtDifferentSources(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := apiModelsTestHandler(a)
	for _, body := range []string{
		`{"model":{"providerName":"relay","model":"same","baseUrl":"https://a.example/v1"}}`,
		`{"model":{"providerName":"relay","model":"same","baseUrl":"https://b.example/v1/"}}`,
	} {
		rec, payload := apiRequest(t, h, "POST", "/api/v1/models", "", body)
		apiRequireOK(t, rec, payload)
	}
	if len(a.config.Models) != 2 || a.config.Models[0].BaseURL != "https://a.example/v1" || a.config.Models[1].BaseURL != "https://b.example/v1/" {
		t.Fatalf("models = %+v", a.config.Models)
	}
	if presetID(a.config.Models[0]) == presetID(a.config.Models[1]) {
		t.Fatal("different sources got the same modelId")
	}
	before := cloneConfig(a.config)
	for _, body := range []string{
		`{"model":{"providerName":"relay","model":"same","baseUrl":" https://a.example/v1/ "}}`,
		`{"modelId":"` + presetID(a.config.Models[0]) + `","model":{"baseUrl":"https://b.example/v1"}}`,
	} {
		rec, _ := apiRequest(t, h, "POST", "/api/v1/models", "", body)
		if rec.Code != http.StatusConflict || !reflect.DeepEqual(before, a.config) {
			t.Fatalf("duplicate source status = %d", rec.Code)
		}
	}
	rec, payload := apiRequest(t, h, "GET", "/api/v1/models", "", "")
	data := apiRequireOK(t, rec, payload)
	models := data["models"].([]any)
	if len(models) != 2 || models[0].(map[string]any)["baseUrl"] != "https://a.example/v1" || models[1].(map[string]any)["baseUrl"] != "https://b.example/v1/" {
		t.Fatalf("listed models = %#v", models)
	}
}
