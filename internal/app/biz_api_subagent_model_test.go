// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestAPISendMessageRoutesSubagentModel(t *testing.T) {
	for _, mode := range []string{"follow", "explicit"} {
		t.Run(mode, func(t *testing.T) {
			handler, a, token := newApiTestHandler(t)
			delegate := subagentToolCallReply("subagent", `{"task":"Review the plan","role":"reviewer","maxSteps":1}`)
			main := newRoutedReportHarness(t, subagentTextReply("child follows main"), delegate, subagentTextReply("main finished"), subagentTextReply("main finished"))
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
			wantEffort := "low"
			body := `{"message":"Delegate a review"}`
			if mode == "explicit" {
				rec, payload := apiRequest(t, handler, "GET", "/api/v1/models", token, "")
				models := apiRequireOK(t, rec, payload)["models"].([]any)
				wantEffort = "medium"
				body = fmt.Sprintf(`{"message":"Delegate a review","reasoningEffort":"medium","modelId":%q,"subagentModelId":%q}`, models[0].(map[string]any)["modelId"], models[1].(map[string]any)["modelId"])
			}
			rec, payload = apiRequest(t, handler, "POST", path, token, body)
			apiRequireOK(t, rec, payload)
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
			// An immediate result can share the first post-spawn request.
			// Otherwise the parent gets one more turn to review it.
			if !requestContainsChildReport(t, mainRequests[len(mainRequests)-1]) {
				t.Fatal("parent did not receive child outcome")
			}
			if len(mainRequests) == wantMain+1 {
				wantMain++
			}
			if len(mainRequests) != wantMain || len(childRequests) != wantChild {
				t.Fatalf("requests (main, child) = (%d, %d), want (%d, %d)", len(mainRequests), len(childRequests), wantMain, wantChild)
			}
			for _, r := range mainRequests {
				if r.Model != mainModel.Model || r.Authorization != "Bearer main-key" || r.ReasoningEffort != wantEffort {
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
			if cfg.Models[0].ReasoningEffort != "low" || cfg.LastUsedModel == nil || *cfg.LastUsedModel != activeID || cfg.LastSubagentModel == nil || *cfg.LastSubagentModel != desktopDefault {
				t.Fatal("per-run model selection changed the defaults")
			}
		})
	}
}

func TestAPISendMessageValidatesSubagentModelID(t *testing.T) {
	handler, a, token := newApiTestHandler(t)
	a.config.Models = []ModelConfig{{Model: "current"}}
	rec, payload := apiRequest(t, handler, "POST", "/api/v1/sessions", token, `{"title":"s"}`)
	sessionID := apiRequireOK(t, rec, payload)["id"].(string)
	path := "/api/v1/sessions/" + sessionID + "/messages"
	for _, tc := range []struct {
		body   string
		status int
	}{
		{`{"message":"review","modelId":"unknown"}`, 404},
		{`{"message":"review","subagentModelId":"unknown"}`, 404},
		{`{"message":"review","reasoningEffort":"invalid"}`, 400},
		{`{"message":"review","reasoningEffort":null}`, 400},
		{`{"message":"review","reasoningEffort":""}`, 400},
		{`{"message":"review","modelId":null}`, 400},
		{`{"message":"review","subagentModelId":""}`, 400},
		{`{"message":"review","SubagentModelId":"x"}`, 400},
		{`{"message":"review","modelIndex":0}`, 400},
		{`{"message":"review","subagentModelIndex":0}`, 400},
	} {
		rec, _ := apiRequest(t, handler, "POST", path, token, tc.body)
		if rec.Code != tc.status {
			t.Fatalf("%s: expected %d, got %d: %s", tc.body, tc.status, rec.Code, rec.Body.String())
		}
	}
	ch := registerApiRun(t, a, "run-1", sessionID)
	rec, _ = apiRequest(t, handler, "POST", path, token, fmt.Sprintf(`{"message":"review","subagentModelId":%q}`, presetID(a.config.Models[0])))
	if rec.Code != http.StatusConflict || len(ch) != 0 {
		t.Fatalf("selection during active run: status %d, queued %d: %s", rec.Code, len(ch), rec.Body.String())
	}
}
