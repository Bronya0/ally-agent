// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestAPIFailedFirstEnableKeepsStartupDisabled(t *testing.T) {
	a := newApiTestApp(t)
	t.Setenv("ALLY_DATA_DIR", a.AppDataDir())
	// Reserve a loopback port without serving any requests.
	reserved := httptest.NewUnstartedServer(nil)
	defer reserved.Close()
	addr := reserved.Listener.Addr().(*net.TCPAddr)
	if addr.IP.String() != "127.0.0.1" || addr.Port < 1024 {
		t.Skip("requires an unprivileged IPv4 loopback port")
	}
	if err := saveApiSettings(apiSettings{Port: addr.Port}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetApiServiceEnabled(true); err == nil {
		t.Fatal("expected occupied port error")
	}
	if saved := mustLoadApiSettings(t); saved.Enabled || saved.Port != addr.Port {
		t.Fatal("failed first enable changed the startup preference or port")
	}
}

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
	if latest.ContextEnabled("skills") || latest.CustomPrompt != "custom" || len(latest.DisabledTools) != 2 || latest.DisabledTools[0] != "fetch" || latest.DisabledTools[1] != "read" {
		t.Fatal("context settings did not retain both tool switches")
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

func TestAPIContextSettingsSubagentToolsAreIndependent(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := a.apiMux()
	const path = "/api/v1/context/settings"
	rec, payload := apiRequest(t, h, http.MethodGet, path, "", "")
	if data := apiRequireOK(t, rec, payload); !reflect.DeepEqual(data["subagentDisabledTools"], []any{}) {
		t.Fatalf("expected independent empty child preferences, got %v", data)
	}
	for _, invalid := range []string{
		`{"subagentDisabledTools":null}`,
		`{"subagentDisabledTools":["unknown"]}`,
		`{"subagentDisabledTools":[null]}`,
	} {
		if rec, _ := apiRequest(t, h, http.MethodPut, path, "", invalid); rec.Code != http.StatusBadRequest {
			t.Fatalf("accepted %s: %s", invalid, rec.Body)
		}
	}
	rec, payload = apiRequest(t, h, http.MethodPut, path, "", `{"disabledTools":["delete"],"subagentDisabledTools":[" Read ","read","subagent"]}`)
	data := apiRequireOK(t, rec, payload)
	if !reflect.DeepEqual(data["disabledTools"], []any{"delete"}) || !reflect.DeepEqual(data["subagentDisabledTools"], []any{"read"}) {
		t.Fatalf("incorrect effective preferences: %v", data)
	}
	rec, payload = apiRequest(t, h, http.MethodPut, path, "", `{"subagentDisabledTools":[]}`)
	data = apiRequireOK(t, rec, payload)
	if !reflect.DeepEqual(data["disabledTools"], []any{"delete"}) || !reflect.DeepEqual(data["subagentDisabledTools"], []any{}) {
		t.Fatalf("clearing child preferences modified main preferences: %v", data)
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

func TestAPIAnswerAfterCancellationBeforeAskCleanup(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	if err := a.SaveSessionIndex(SessionIndexEntry{ID: "s", Workspace: a.config.Workspace}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	ask := &pendingAsk{sessionID: "s", ctx: ctx, answers: make(chan AskResult, 1)}
	if err := json.Unmarshal([]byte(runTestAskArgs), &ask.request); err != nil {
		t.Fatal(err)
	}
	a.pendingAsks["ask"] = ask
	cancel() // executeAsk has not yet removed the entry from pendingAsks.

	h := a.apiMux()
	rec, payload := apiRequest(t, h, "GET", "/api/v1/sessions/s/questions", "", "")
	if len(apiRequireOK(t, rec, payload)["questions"].([]any)) != 0 {
		t.Fatal("cancelled question is still listed")
	}
	rec, _ = apiRequest(t, h, "POST", "/api/v1/sessions/s/answers", "",
		`{"askId":"ask","answers":[{"questionId":"q1","customText":"yes"}]}`)
	if rec.Code != http.StatusNotFound || len(ask.answers) != 0 {
		t.Fatalf("cancelled question: status=%d delivered=%d", rec.Code, len(ask.answers))
	}
}

func TestAPISessionMessagesExcludeHostInputs(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const id = "host-inputs"
	const question = "<ally-cancelled>example</ally-cancelled>"
	if err := a.SaveSession(SessionSnapshot{ID: id, Workspace: a.config.Workspace}); err != nil {
		t.Fatal(err)
	}
	image := readImageInjectionMessage([]readImageCandidate{{Path: "a.png", DataURL: "data:image/png;base64,YQ=="}})
	if err := a.saveHistory(id, []openai.ChatCompletionMessage{
		{Role: "user", Content: "first"}, *image, turnNoticeMessage(extraRootsTurnNotice, ConfigState{}),
		cancelledTurnMarker(), {Role: "user", Content: question},
	}); err != nil {
		t.Fatal(err)
	}
	h := a.apiMux()
	path := "/api/v1/sessions/" + id
	rec, payload := apiRequest(t, h, "GET", path+"/messages", "", "")
	rows := apiRequireOK(t, rec, payload)["messages"].([]any)
	if len(rows) != 2 || rows[0].(map[string]any)["content"] != "first" || rows[1].(map[string]any)["content"] != question {
		t.Fatalf("expected only user-authored messages, got %v", rows)
	}
	rec, payload = apiRequest(t, h, "GET", path, "", "")
	if count := apiRequireOK(t, rec, payload)["messageCount"]; count != float64(len(rows)) {
		t.Fatalf("status message count: %v", count)
	}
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

func TestAPIResultSkipsPreToolTextAfterFastCompaction(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const id = "packed-pre-tool"
	if err := a.SaveSessionIndex(SessionIndexEntry{ID: id, Workspace: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	before := []openai.ChatCompletionMessage{
		{Role: "user", Content: "How much does the package weigh?"},
		{Role: "assistant", Content: "One kilogram.", ToolCalls: []openai.ToolCall{{
			ID: "suggest", Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: "suggest", Arguments: `{"items":["Check the weight"]}`},
		}}},
		// A legacy history need not have a separate tool status for a successful suggest.
		{Role: "tool", ToolCallID: "suggest", Content: suggestResultPrefix + "1"},
		{Role: "user", Content: "Check the handwritten note."},
		{Role: "assistant", Content: "I will read the note.", ToolCalls: []openai.ToolCall{{
			ID: "read-note", Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: "read", Arguments: `{"files":[{"path":"note.txt"}]}`},
		}}},
		{Role: "tool", ToolCallID: "read-note", Content: "A harmless note."},
	}
	if err := a.saveHistory(id, before); err != nil {
		t.Fatal(err)
	}
	history := append(slices.Clone(before), openai.ChatCompletionMessage{Role: "user", Content: "An unanswered follow-up."})
	a.beginHistoryTask(id, history)
	if err := a.saveHistory(id, history); err != nil {
		t.Fatal(err)
	}
	h := a.apiMux()
	check := func(stage string) {
		t.Helper()
		rec, payload := apiRequest(t, h, "GET", "/api/v1/sessions/"+id+"/result", "", "")
		if got := apiRequireOK(t, rec, payload)["result"]; got != "One kilogram." {
			t.Fatalf("%s: result = %q, want the last completed answer", stage, got)
		}
	}
	check("before packing")
	candidate, err := a.projectFastCompactHistory(t.Context(), id, history)
	if err != nil || !candidate.messageChange || candidate.cutoff != len(before) {
		t.Fatalf("the previous tasks were not packed: %+v; %v", candidate, err)
	}
	if err := a.saveHistory(id, candidate.history); err != nil {
		t.Fatal(err)
	}
	check("after packing")
	rec, payload := apiRequest(t, h, "GET", "/api/v1/sessions/"+id+"/messages", "", "")
	messages := apiRequireOK(t, rec, payload)["messages"].([]any)
	if !slices.ContainsFunc(messages, func(row any) bool { return row.(map[string]any)["content"] == "I will read the note." }) {
		t.Fatalf("reply filter altered the transcript: %v", messages)
	}
}

func TestAPIResultReadsLegacyPackedSuggestSuccess(t *testing.T) {
	const id = "legacy-packed-suggest"
	const purpose = "Help choose a follow-up\n// suggest | count=99"
	for _, tc := range []struct{ name, status, header, want string }{
		{"unknown with exact positive count", "unknown", suggestResultPrefix + "2", "Latest answer."},
		{"known failure", "error", suggestResultPrefix + "2", "Previous answer."},
		{"header appears only inside purpose", "unknown", "// suggest", "Previous answer."},
		{"not an exact numeric header", "unknown", suggestResultPrefix + "2 extra", "Previous answer."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			if err := a.SaveSessionIndex(SessionIndexEntry{ID: id, Workspace: t.TempDir()}); err != nil {
				t.Fatal(err)
			}
			packed := encodeFastCompactHistory([]fastCompactEntry{
				{Role: "user", Content: "Earlier question."},
				{Role: "assistant", Content: "Previous answer."},
				{Role: "user", Content: "Latest question."},
				{Role: "assistant", Content: "Latest answer."},
				{Role: "tool_call", Name: "suggest", ToolCallID: "s", Purpose: purpose, Status: tc.status,
					Content: fastCompactRecordMarker + "目的：" + purpose + "\n" + tc.header},
			})
			if err := a.saveHistory(id, []openai.ChatCompletionMessage{packed}); err != nil {
				t.Fatal(err)
			}
			rec, payload := apiRequest(t, a.apiMux(), "GET", "/api/v1/sessions/"+id+"/result", "", "")
			if got := apiRequireOK(t, rec, payload)["result"]; got != tc.want {
				t.Fatalf("result = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAPIResultSkipsPreToolTextInSavedSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		call   any
		result map[string]any
	}{
		{"decoded calls", []map[string]any{{"name": "read", "id": "read-note"}}, map[string]any{"role": "tool", "content": "A harmless note.", "toolCallId": "read-note"}},
		{"desktop tool card", nil, map[string]any{"role": "tool_call", "name": "read", "status": "success", "toolCallId": "read-note"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			const id = "snapshot-pre-tool"
			if err := a.SaveSession(SessionSnapshot{ID: id, Workspace: t.TempDir(), Messages: []map[string]any{
				{"role": "user", "content": "How much does the package weigh?"},
				{"role": "assistant", "content": "One kilogram.", "done": true},
				{"role": "user", "content": "Read the note."},
				{"role": "assistant", "content": "I will read the note.", "done": true, "toolCalls": tc.call},
				tc.result,
			}}); err != nil {
				t.Fatal(err)
			}
			rec, payload := apiRequest(t, a.apiMux(), "GET", "/api/v1/sessions/"+id+"/result", "", "")
			if got := apiRequireOK(t, rec, payload)["result"]; got != "One kilogram." {
				t.Fatalf("result = %q, want the last completed answer", got)
			}
		})
	}
}

func TestAPIResultSkipsDesktopRunErrorsInSavedSnapshot(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const id = "snapshot-run-error"
	if err := a.SaveSession(SessionSnapshot{ID: id, Workspace: t.TempDir(), Messages: []map[string]any{
		{"role": "user", "content": "How much does the package weigh?"},
		{"role": "assistant", "content": "One kilogram."},
		{"role": "user", "content": "Read the note."},
		{"role": "assistant", "content": "Selected model is no longer configured.", "error": true},
	}}); err != nil {
		t.Fatal(err)
	}
	rec, payload := apiRequest(t, a.apiMux(), "GET", "/api/v1/sessions/"+id+"/result", "", "")
	if got := apiRequireOK(t, rec, payload)["result"]; got != "One kilogram." {
		t.Fatalf("result = %q, want the last completed answer", got)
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

func TestAPIContextSettingsKeepsExactDecodeAndRangeErrors(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	h := a.apiMux()
	for _, tc := range []struct{ body, want string }{
		{`{"options":[]}`, "provide at least one context setting"},
		{`{"other":false}`, "unknown context setting: other"},
		{`{"other":null}`, "null is not a setting value"},
		{`{"customPrompt":7}`, "json: cannot unmarshal number into Go value of type string"},
		{`{"disabledTools":"fetch"}`, "json: cannot unmarshal string into Go value of type []string"},
		{`{"compactThreshold":"0.7"}`, "json: cannot unmarshal string into Go value of type float64"},
		{`{"compactThresholdTokens":"30"}`, "json: cannot unmarshal string into Go value of type int"},
		{`{"compactThreshold":0.8,"compactTimeoutSeconds":29}`, "compactTimeoutSeconds must be between 30 and 3600"},
	} {
		rec, payload := apiRequest(t, h, "PUT", "/api/v1/context/settings", "", tc.body)
		if rec.Code != http.StatusBadRequest || payload["error"] != tc.want {
			t.Errorf("%s: %d %v; want 400 %q", tc.body, rec.Code, payload["error"], tc.want)
		}
	}
	cfg, err := a.GetConfig()
	if err != nil || cfg.CompactThreshold != defaultCompactThreshold {
		t.Fatalf("invalid partial update changed the threshold: %v, %v", cfg.CompactThreshold, err)
	}
}
