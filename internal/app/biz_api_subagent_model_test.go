// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAPISendMessageRoutesSubagentModel(t *testing.T) {
	for _, mode := range []string{"follow", "explicit"} {
		t.Run(mode, func(t *testing.T) {
			handler, a, token := newApiTestHandler(t)
			delegate := subagentToolCallReply("subagent", `{"task":"Review the plan","role":"reviewer","maxSteps":1}`)
			main := newSubagentReportHarness(t, delegate, subagentTextReply("child follows main"), subagentTextReply("main finished"))
			child := newSubagentReportHarness(t, subagentTextReply("child finished"))
			mainModel := ModelConfig{ProviderName: "main", Model: "gpt-5.1", BaseURL: main.server.URL, APIKey: "main-key", ReasoningEffort: "low"}
			childModel := ModelConfig{ProviderName: "child", Model: "gpt-5.2", BaseURL: child.server.URL, APIKey: "child-key", ReasoningEffort: "high"}
			a.config.Models = []ModelConfig{mainModel, childModel}
			activeID := identityOfModel(mainModel)
			if mode == "explicit" {
				// Make the two explicit selections observable independently of the defaults.
				activeID = identityOfModel(childModel)
			}
			a.config.LastUsedModel = &activeID
			desktopDefault := SubagentModelSelection{Model: identityOfModel(childModel), ReasoningEffort: "medium"}
			a.config.LastSubagentModel = &desktopDefault
			recorder := &compactRecorder{done: make(chan struct{})}
			a.events = recorder

			rec, payload := apiRequest(t, handler, "POST", "/api/v1/sessions", token, `{"title":"s"}`)
			sessionID := apiRequireOK(t, rec, payload)["id"].(string)
			path := "/api/v1/sessions/" + sessionID + "/messages"
			body := `{"message":"Delegate a review"}`
			if mode == "explicit" {
				body = `{"message":"Delegate a review","modelIndex":0,"subagentModelIndex":1}`
			}
			req := httptest.NewRequest("POST", path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+token)
			if mode == "explicit" {
				rec, payload := apiRequest(t, handler, "GET", "/api/v1/models", token, "")
				models := apiRequireOK(t, rec, payload)["models"].([]any)
				req.Header.Set("X-Model-Identity", models[0].(map[string]any)["identity"].(string))
				req.Header.Set("X-Subagent-Model-Identity", models[1].(map[string]any)["identity"].(string))
			}
			rec = httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("send failed: %d %s", rec.Code, rec.Body.String())
			}
			select {
			case <-recorder.done:
			case <-time.After(5 * time.Second):
				t.Fatal("chat did not finish")
			}
			if status := recorder.endStatus(); status != "run:done" {
				t.Fatalf("chat ended with %s: %v", status, recorder.errorEvents())
			}
			mainRequests, childRequests := main.recorded(), child.recorded()
			wantMain, wantChild := 3, 0
			if mode == "explicit" {
				wantMain, wantChild = 2, 1
			}
			if len(mainRequests) != wantMain || len(childRequests) != wantChild {
				t.Fatalf("requests (main, child) = (%d, %d), want (%d, %d)", len(mainRequests), len(childRequests), wantMain, wantChild)
			}
			for _, r := range mainRequests {
				if r.Model != mainModel.Model || r.Authorization != "Bearer main-key" || r.ReasoningEffort != "low" {
					t.Fatal("main request used different model settings")
				}
			}
			for _, r := range childRequests {
				if r.Model != childModel.Model || r.Authorization != "Bearer child-key" || r.ReasoningEffort != "high" {
					t.Fatal("child request did not use the selected entry's model settings")
				}
			}
			cfg, err := a.GetConfig()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.LastUsedModel == nil || *cfg.LastUsedModel != activeID || cfg.LastSubagentModel == nil || *cfg.LastSubagentModel != desktopDefault {
				t.Fatal("per-run model selection changed the defaults")
			}
		})
	}
}

func TestAPISendMessageValidatesSubagentModelIndex(t *testing.T) {
	handler, a, token := newApiTestHandler(t)
	a.config.Models = []ModelConfig{{Model: "current"}}
	rec, payload := apiRequest(t, handler, "POST", "/api/v1/sessions", token, `{"title":"s"}`)
	sessionID := apiRequireOK(t, rec, payload)["id"].(string)
	path := "/api/v1/sessions/" + sessionID + "/messages"
	correct := modelIdentityToken(a.config.Models[0])
	stale := modelIdentityToken(ModelConfig{Model: "previous"})
	send := func(body, mainToken, childToken string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Model-Identity", mainToken)
		req.Header.Set("X-Subagent-Model-Identity", childToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	const selection = `{"message":"review","subagentModelIndex":0}`
	for _, tc := range []struct {
		name, body, mainToken, childToken string
		status                            int
	}{
		{"out of bounds", `{"message":"review","subagentModelIndex":1}`, "", correct, http.StatusBadRequest},
		{"wrong field casing", `{"message":"review","SubagentModelIndex":0}`, "", correct, http.StatusBadRequest},
		{"missing child identity", selection, correct, "", http.StatusConflict},
		{"stale child identity", selection, "", stale, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rec := send(tc.body, tc.mainToken, tc.childToken); rec.Code != tc.status {
				t.Fatalf("expected %d, got %d: %s", tc.status, rec.Code, rec.Body.String())
			}
		})
	}
	ch := registerApiRun(t, a, "run-1", sessionID)
	if rec := send(selection, "", correct); rec.Code != http.StatusConflict || len(ch) != 0 {
		t.Fatalf("selection during active run: status %d, queued %d: %s", rec.Code, len(ch), rec.Body.String())
	}
}
