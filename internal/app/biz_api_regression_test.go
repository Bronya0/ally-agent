// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestAPIRegisteredRoutesRequireAuthentication(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := apiAuthWithToken(a.apiMux(), func() string { return "secret" })
	for _, route := range APIEndpoints() {
		path := strings.NewReplacer("{id}", "missing", "{name}", "missing", "{index}", "0").Replace(route[1])
		rec, _ := apiRequest(t, h, route[0], path, "", "{}")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s: %d", route[0], path, rec.Code)
		}
	}
	copy := APIEndpoints()
	copy[0][1] = "/changed"
	if APIEndpoints()[0][1] == "/changed" {
		t.Fatal("route metadata was shared")
	}
}

func TestAPIContextSettingsPreserveChoicesAndValidateInput(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := a.apiMux()
	cfg := a.config.Clone()
	a.contextSettingsForSession("old", cfg, true)
	for _, body := range []string{"null", "[]", "{}", `{"disabledContext":null}`, `{"disabledTools":null}`, `{"customPrompt":null}`, `{"disabledContext":["unknown"]}`, `{"disabledTools":["unknown"]}`, `{"disabledTools":["grep"]}`, `{"unrelated":true}`} {
		rec, _ := apiRequest(t, h, "PUT", "/api/v1/context/settings", "", body)
		if rec.Code != 400 {
			t.Fatalf("accepted %s: %d", body, rec.Code)
		}
	}
	rec, payload := apiRequest(t, h, "PUT", "/api/v1/context/settings", "", `{"disabledContext":["skills"],"disabledTools":["fetch","read"],"customPrompt":"custom"}`)
	apiRequireOK(t, rec, payload)
	latest, _ := a.getConfig()
	if latest.ContextEnabled("skills") || latest.CustomPrompt != "custom" || len(latest.DisabledTools) != 1 || latest.DisabledTools[0] != "fetch" {
		t.Fatal("context settings not applied or core tool disabled")
	}
	old := a.contextSettingsForSession("old", latest, false)
	if !old.ContextEnabled("skills") || len(old.DisabledTools) != 0 {
		t.Fatal("existing session choices changed")
	}
	rec, payload = apiRequest(t, h, "PUT", "/api/v1/context/settings", "", `{"disabledContext":[],"disabledTools":[]}`)
	apiRequireOK(t, rec, payload)
	latest, _ = a.getConfig()
	if !latest.ContextEnabled("skills") || len(latest.DisabledTools) != 0 || latest.CustomPrompt != "custom" {
		t.Fatal("clearing lists changed omitted prompt")
	}
	a.stopping = true
	rec, _ = apiRequest(t, h, "PUT", "/api/v1/context/settings", "", `{"customPrompt":"late"}`)
	if rec.Code != 503 {
		t.Fatal("shutdown accepted config mutation")
	}
}

func TestAPIContextSettingsRoundTripIgnoresOptions(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := a.apiMux()
	rec, payload := apiRequest(t, h, "GET", "/api/v1/context/settings", "", "")
	settings := apiRequireOK(t, rec, payload)
	settings["customPrompt"] = "round trip"
	encoded, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	rec, payload = apiRequest(t, h, "PUT", "/api/v1/context/settings", "", string(encoded))
	apiRequireOK(t, rec, payload)
	cfg, err := a.getConfig()
	if err != nil || !cfg.ContextEnabled("skills") || len(cfg.DisabledTools) != 0 || cfg.CustomPrompt != "round trip" {
		t.Fatalf("context round trip failed: %v", err)
	}
	rec, _ = apiRequest(t, h, "PUT", "/api/v1/context/settings", "", `{"options":[]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatal("read-only metadata counted as an editable setting")
	}
}

func TestAPIContextSettingsConfigureAutoCompaction(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := a.apiMux()
	body := `{"autoCompactMethod":"summary","compactThresholdMode":"tokens","compactThreshold":0.7,"compactThresholdTokens":82000,"compactTimeoutSeconds":240}`
	rec, payload := apiRequest(t, h, "PUT", "/api/v1/context/settings", "", body)
	apiRequireOK(t, rec, payload)
	rec, payload = apiRequest(t, h, "GET", "/api/v1/context/settings", "", "")
	got := apiRequireOK(t, rec, payload)
	if got["autoCompactMethod"] != "summary" || got["compactThresholdMode"] != "tokens" || got["compactThreshold"] != 0.7 || got["compactThresholdTokens"] != float64(82000) || got["compactTimeoutSeconds"] != float64(240) {
		t.Fatalf("unexpected settings: %v", got)
	}
	stored, err := readConfigFile(a.configPath)
	if err != nil || stored.AutoCompactMethod != "summary" || compactThresholdLimit(stored) != 82000 || compactionTimeout(stored).Seconds() != 240 {
		t.Fatalf("settings did not persist or reach compaction: %+v, %v", stored, err)
	}
	rec, payload = apiRequest(t, h, "PUT", "/api/v1/context/settings", "", `{"compactThresholdMode":"ratio"}`)
	apiRequireOK(t, rec, payload)
	cfg, _ := a.getConfig()
	if cfg.AutoCompactMethod != "summary" || cfg.CompactThresholdTokens != 82000 || cfg.CompactThreshold != 0.7 {
		t.Fatalf("partial update changed other settings: %+v", cfg)
	}
	for _, body := range []string{
		`{"autoCompactMethod":"other"}`, `{"autoCompactMethod":null}`, `{"compactThresholdMode":"other"}`,
		`{"compactThreshold":0.19}`, `{"compactThreshold":0.96}`, `{"compactThresholdTokens":0}`,
		`{"compactThresholdTokens":10000001}`, `{"compactTimeoutSeconds":29}`, `{"compactTimeoutSeconds":3601}`,
		`{"autoCompactMethod":"recent","compactTimeoutSeconds":null}`,
	} {
		rec, _ := apiRequest(t, h, "PUT", "/api/v1/context/settings", "", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("accepted %s: %d", body, rec.Code)
		}
	}
	cfg, _ = a.getConfig()
	if cfg.AutoCompactMethod != "summary" || cfg.CompactTimeoutSeconds != 240 {
		t.Fatal("invalid request changed configuration")
	}
}

func TestAPIHeadlessSkillsUseRuntimeWorkspaceAndRefresh(t *testing.T) {
	redirectAppStateDir(t)
	a := newIsolatedChatTestApp(t)
	stored, override := t.TempDir(), t.TempDir()
	a.config.Workspace, a.runtime.workspace = stored, override
	write := func(root, name, body string) {
		t.Helper()
		dir := filepath.Join(root, ".agents", "skills", name)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: test\n---\n"+body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(stored, "stored-only", "stored-body")
	write(override, "runtime-only", "runtime-body")
	h := a.apiMux()
	rec, payload := apiRequest(t, h, "GET", "/api/v1/skills/runtime-only", "", "")
	data := apiRequireOK(t, rec, payload)
	if !strings.Contains(data["content"].(string), "runtime-body") {
		t.Fatal("wrong skill source")
	}
	rec, _ = apiRequest(t, h, "GET", "/api/v1/skills/stored-only", "", "")
	if rec.Code != 404 {
		t.Fatal("stored workspace leaked into headless skill inventory")
	}
	write(override, "new-skill", "new-body")
	rec, payload = apiRequest(t, h, "POST", "/api/v1/skills/refresh", "", "")
	apiRequireOK(t, rec, payload)
	rec, payload = apiRequest(t, h, "GET", "/api/v1/skills/new-skill", "", "")
	apiRequireOK(t, rec, payload)
}

func TestAPIResultAndMessagesUnpackFastCompaction(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const id = "packed"
	if err := a.SaveSessionIndex(SessionIndexEntry{ID: id, Workspace: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	a.saveHistory(id, []openai.ChatCompletionMessage{
		encodeFastCompactHistory([]fastCompactEntry{{Role: "user", Content: "question"}, {Role: "assistant", Content: "retained answer"}}),
		{Role: "user", Content: "unanswered followup"},
	})
	h := a.apiMux()
	rec, payload := apiRequest(t, h, "GET", "/api/v1/sessions/packed/result", "", "")
	data := apiRequireOK(t, rec, payload)
	if data["result"] != "retained answer" {
		t.Fatalf("answer lost: %v", data)
	}
	rec, payload = apiRequest(t, h, "GET", "/api/v1/sessions/packed/messages", "", "")
	data = apiRequireOK(t, rec, payload)
	if len(data["messages"].([]any)) != 3 {
		t.Fatal("packed speakers were not restored")
	}
}

func TestAPIResultKeepsReplyWithSuccessfulSuggest(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const id = "suggest-result"
	if err := a.SaveSessionIndex(SessionIndexEntry{ID: id, Workspace: t.TempDir()}); err != nil {
		t.Fatal(err)
	}

	suggest := func(callID, reply, args string) []openai.ChatCompletionMessage {
		result := a.executeTool(t.Context(), a.config, id, "suggest", []byte(args))
		toolMessage := openai.ChatCompletionMessage{Role: "tool", ToolCallID: callID, Content: compactToolResultForModel("suggest", result, "")}
		a.reasoningStash.recordToolStatus(openAIResponsesPromptCacheKey(id), toolMessage, result)
		return []openai.ChatCompletionMessage{
			{Role: "assistant", Content: reply, ToolCalls: []openai.ToolCall{{
				ID: callID, Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: "suggest", Arguments: args},
			}}},
			toolMessage,
		}
	}
	history := []openai.ChatCompletionMessage{
		{Role: "user", Content: "first question"},
		{Role: "assistant", Content: "previous answer"},
		{Role: "user", Content: "second question"},
	}
	history = append(history, suggest("completed", "current answer", `{"items":["1. Check the result"]}`)...)
	if err := a.saveHistory(id, history); err != nil {
		t.Fatal(err)
	}
	handler := a.apiMux()
	checkReply := func() {
		t.Helper()
		rec, payload := apiRequest(t, handler, "GET", "/api/v1/sessions/"+id+"/result", "", "")
		if data := apiRequireOK(t, rec, payload); data["status"] != "done" || data["result"] != "current answer" {
			t.Fatalf("unexpected completed result: %v", data)
		}
	}
	checkReply()

	history = append(history,
		openai.ChatCompletionMessage{Role: "user", Content: "unanswered follow-up"},
		openai.ChatCompletionMessage{Role: "assistant", Content: "checking the file", ToolCalls: []openai.ToolCall{{
			ID: "inspect", Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: "read", Arguments: `{"files":[{"path":"app.go"}]}`},
		}}},
		openai.ChatCompletionMessage{Role: "tool", ToolCallID: "inspect", Content: "source text"},
	)
	history = append(history, suggest("failed", "incomplete reply", `{"items":[]}`)...)
	if err := a.saveHistory(id, history); err != nil {
		t.Fatal(err)
	}
	checkReply()
	a.reasoningStash.clearSession(id)
	checkReply()
}

func TestAPIResultKeepsConcurrentTurnAndHistoryTogether(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const id = "concurrent-result"
	if err := a.SaveSessionIndex(SessionIndexEntry{ID: id, Workspace: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	update := func(run string) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.histories[id] = []openai.ChatCompletionMessage{{Role: "assistant", Content: run}}
		a.historyCacheStateLocked(id).revision++
		a.sessionRunOutcomes[id] = sessionRunOutcome{RunID: run, Status: "done", Reply: run}
	}
	update("a")
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}
			update("a")
			runtime.Gosched()
			update("b")
			runtime.Gosched()
		}
	}()
	t.Cleanup(func() { cancel(); <-finished })
	h := a.apiMux()
	for i := 0; i < 100; i++ {
		rec, payload := apiRequest(t, h, "GET", "/api/v1/sessions/"+id+"/result", "", "")
		if rec.Code == 409 {
			continue
		}
		data := apiRequireOK(t, rec, payload)
		if data["runId"] != data["result"] {
			encoded, _ := json.Marshal(data)
			t.Fatalf("mixed turns: %s", encoded)
		}
	}
}

func TestAPINoArgumentActionsValidateBodies(t *testing.T) {
	h := newIsolatedChatTestApp(t).apiMux()
	for _, target := range []struct{ method, path string }{{"POST", "/api/v1/sessions/missing/cancel"}, {"DELETE", "/api/v1/tasks/missing"}} {
		for _, body := range []string{"null", "[]", "{} {}", `{"unknown":true}`} {
			rec, _ := apiRequest(t, h, target.method, target.path, "", body)
			if rec.Code != 400 {
				t.Fatalf("%s %s accepted %s: %d", target.method, target.path, body, rec.Code)
			}
		}
	}
}
