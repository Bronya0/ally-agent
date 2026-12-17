// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestAPISettingsUpdateAndCredentialsRoundTrip(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := a.apiMux()
	body := `{"proxyMode":"manual","proxyUrl":"http://alice:secret@127.0.0.1:8080","proxyNoProxy":"example.org","userAgent":"agent-test","sendSessionIdHeader":false,"sendXSessionIdHeader":false,"llmRetries":3,"toolConcurrency":2,"autoValidationGo":true,"autoValidationPython":false,"autoUpdate":false}`
	rec, payload := apiRequest(t, h, "PUT", "/api/v1/settings", "", body)
	got := apiRequireOK(t, rec, payload)
	if strings.Contains(rec.Body.String(), "secret") || got["proxyHasCredentials"] != true || got["proxyUrl"] != nil {
		t.Fatalf("proxy credentials exposed: %s", rec.Body)
	}
	if got["autoValidationGo"] != true || got["autoValidationPython"] != false || got["sendSessionIdHeader"] != false || got["autoUpdate"] != false || got["llmRetries"] != float64(3) {
		t.Fatalf("settings not applied: %v", got)
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	rec, payload = apiRequest(t, h, "PUT", "/api/v1/settings", "", string(encoded))
	apiRequireOK(t, rec, payload)
	cfg, err := readConfigFile(a.configPath)
	if err != nil || cfg.ProxyURL != "http://alice:secret@127.0.0.1:8080" || cfg.UserAgent != "agent-test" || boolDefault(cfg.SendSessionIDHeader, true) || !validationEnabled(cfg.AutoValidationGo) || cfg.autoUpdateEnabled() || cfg.ToolConcurrency != 2 {
		t.Fatalf("settings not preserved: %v", err)
	}
	rec, payload = apiRequest(t, h, "PUT", "/api/v1/settings", "", `{"userAgent":"","autoValidationGo":false}`)
	apiRequireOK(t, rec, payload)
	cfg, _ = a.getConfig()
	if cfg.ProxyURL == "" || cfg.UserAgent != "" || validationEnabled(cfg.AutoValidationGo) {
		t.Fatal("partial update changed or failed to clear fields")
	}
}

func TestAPISettingsRejectInvalidUpdatesAtomically(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := a.apiMux()
	for _, body := range []string{`{}`, `{"proxyHasCredentials":true}`, `{"proxyMode":"manual"}`, `{"proxyMode":"invalid"}`, `{"proxyUrl":"invalid://proxy"}`, `{"llmRetries":11}`, `{"toolConcurrency":0}`, `{"autoValidationGo":null}`, `{"autoValidationGO":true}`, `{"userAgent":"bad\nheader"}`, `{"userAgent":"changed","llmRetries":-1}`} {
		rec, _ := apiRequest(t, h, "PUT", "/api/v1/settings", "", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("accepted %s: %d %s", body, rec.Code, rec.Body)
		}
	}
	cfg, _ := a.getConfig()
	if cfg.UserAgent != "" || cfg.ProxyMode != proxyModeOff {
		t.Fatal("invalid update changed configuration")
	}
}

func TestAPISettingsEveryValidationPreferenceKeepsItsWireKey(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := a.apiMux()
	keys := []string{
		"autoValidationPython", "autoValidationGo", "autoValidationJavaScript",
		"autoValidationTypeScript", "autoValidationVue", "autoValidationJava",
		"autoValidationJson", "autoValidationYaml", "autoValidationXml",
	}
	rec, payload := apiRequest(t, h, "GET", "/api/v1/settings", "", "")
	got := apiRequireOK(t, rec, payload)
	for _, key := range keys {
		if got[key] != false {
			t.Fatalf("unset %s is not reported as false: %v", key, got[key])
		}
	}
	var touched = map[string]bool{}
	for _, key := range keys {
		for _, enabled := range []bool{true, false} {
			body, err := json.Marshal(map[string]bool{key: enabled})
			if err != nil {
				t.Fatal(err)
			}
			rec, payload := apiRequest(t, h, "PUT", "/api/v1/settings", "", string(body))
			got := apiRequireOK(t, rec, payload)
			touched[key] = enabled
			data, err := os.ReadFile(a.configPath)
			if err != nil {
				t.Fatal(err)
			}
			var stored map[string]any
			if err := json.Unmarshal(data, &stored); err != nil {
				t.Fatal(err)
			}
			for _, name := range keys {
				want, wasSet := touched[name]
				value, exists := stored[name]
				if got[name] != want || exists != wasSet || (wasSet && value != want) {
					t.Fatalf("setting %s=%t: %s got API=%v disk=%v; want %t (on disk: %t)",
						key, enabled, name, got[name], value, want, wasSet)
				}
			}
		}
	}
}
