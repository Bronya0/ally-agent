// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	backend "ally-dev/internal/app"
	"github.com/sashabaranov/go-openai"
)

func TestDesktopChatUsesSavedContextSettingsAndKeepsStartedChoices(t *testing.T) {
	a, model := desktopExtraRootsTestApp(t)
	const projectMarker = "PROJECT_INSTRUCTIONS_FOR_CHAT_CONFIG_TEST"
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "AGENTS.md"), []byte(projectMarker), 0o600); err != nil {
		t.Fatal(err)
	}
	type observedRequest struct {
		message, authorization string
		main, read, calculate  bool
		projectInstructions    bool
	}
	requests := make(chan observedRequest, 24)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode model request: %v", err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		hasTool := func(name string) bool {
			return slices.ContainsFunc(req.Tools, func(tool openai.Tool) bool {
				return tool.Function != nil && tool.Function.Name == name
			})
		}
		seen := observedRequest{
			authorization: r.Header.Get("Authorization"),
			main:          hasTool("subagent"),
			read:          hasTool("read"),
			calculate:     hasTool("calculate"),
		}
		sendSpawn := false
		for _, m := range req.Messages {
			switch {
			case strings.HasPrefix(m.Content, "verify chat config: "):
				seen.message = m.Content
				sendSpawn = seen.main
			case m.Role == openai.ChatMessageRoleTool:
				sendSpawn = false
			}
			seen.projectInstructions = seen.projectInstructions || strings.Contains(m.Content, projectMarker)
		}
		if !seen.main || sendSpawn {
			select {
			case requests <- seen:
			case <-r.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if sendSpawn {
			fmt.Fprintf(w, `data: {"id":"mock","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"spawn-%d","type":"function","function":{"name":"subagent","arguments":"{\"task\":\"check tools\",\"role\":\"reader\"}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n", len(req.Messages))
		} else {
			fmt.Fprint(w, `data: {"id":"mock","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"checked"},"finish_reason":"stop"}]}`+"\n\n")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)
	model.APIFormat, model.BaseURL, model.APIKey = "openai", server.URL, "mock-key"

	// This window stays open with its original copy while an HTTP client updates
	// the authoritative settings. The window still owns the selected model.
	initial, err := a.core.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	initial.Models = []backend.ModelConfig{model}
	initial.DisabledTools = []string{"wait"}
	initial.SubagentDisabledTools = []string{"read"}
	initial.DisabledContext = []string{"project_instructions"}
	if err := a.core.SaveConfig(initial); err != nil {
		t.Fatal(err)
	}
	a.config = initial
	terminal := make(chan string, 8)
	if err := a.core.StartNative(context.Background(), func(name string, payload any) {
		if name == "run:done" || name == "run:error" {
			terminal <- name
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.core.ShutdownNative(); err != nil {
			t.Error(err)
		}
	})

	configFor := func(sessionID string) backend.ConfigState {
		t.Helper()
		tab := &conversation{ID: sessionID, Workspace: workspace, Model: modelOption(model), ModelRef: modelIdentityPtr(model)}
		cfg, ok := a.chatConfig(tab)
		if !ok {
			t.Fatal("chat could not resolve the model selected by the tab")
		}
		return cfg
	}
	run := func(sessionID, phase string, wantMainRead, wantChildCalculate, wantProject bool) {
		t.Helper()
		msg := "verify chat config: " + phase
		id, err := a.core.StartChat(backend.ChatRequest{SessionID: sessionID, Config: configFor(sessionID), Message: msg})
		if err != nil {
			t.Fatal(err)
		}
		defer a.core.CancelRun(id)
		timeout := time.NewTimer(8 * time.Second)
		defer timeout.Stop()
		var main, child bool
		for !main || !child {
			select {
			case got := <-requests:
				if got.authorization != "Bearer mock-key" {
					t.Errorf("request did not use the tab's selected model credentials")
				}
				if got.main {
					main = true
					userMessage, _, _ := strings.Cut(got.message, "\n\n[Previous turn: ")
					if userMessage != msg || got.read != wantMainRead || got.projectInstructions != wantProject {
						t.Errorf("%s main model: user=%q read=%v project instructions=%v, want %q %v %v",
							phase, got.message, got.read, got.projectInstructions, msg, wantMainRead, wantProject)
					}
				} else {
					child = true
					if got.calculate != wantChildCalculate {
						t.Errorf("%s child model: calculate=%v, want %v", phase, got.calculate, wantChildCalculate)
					}
				}
			case <-timeout.C:
				t.Fatalf("%s model requests timed out: main=%v, child=%v", phase, main, child)
			}
		}
		select {
		case name := <-terminal:
			if name != "run:done" {
				t.Fatalf("%s ended with %s", phase, name)
			}
		case <-timeout.C:
			t.Fatalf("%s run did not finish", phase)
		}
	}

	run("started-chat", "initial turn", true, true, false)
	api := startDesktopChatConfigTestAPI(t, a.core)
	put := func(body string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPut, api.BaseURL+"/api/v1/context/settings", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+api.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("save context settings: %s: %s", resp.Status, body)
		}
	}
	put(`{"disabledTools":["read"],"subagentDisabledTools":["calculate"],"disabledContext":[]}`)
	for _, tc := range []struct {
		id                  string
		projectInstructions bool
	}{{"started-chat", false}, {"fresh-chat", true}} {
		export, err := a.core.ExportSessionContext(tc.id, configFor(tc.id))
		if err != nil || strings.Contains(export, projectMarker) != tc.projectInstructions {
			t.Fatalf("context export for %s: project instructions=%v, want %v (err=%v)",
				tc.id, strings.Contains(export, projectMarker), tc.projectInstructions, err)
		}
	}
	run("started-chat", "already started after PUT", true, true, false)
	run("fresh-chat", "fresh after PUT", false, false, true)

	// The native settings path writes to the same source, without requiring a
	// new config copy to be applied to the window before chats can observe it.
	current, err := a.core.GetConfig()
	if err != nil {
		t.Fatal(err)
	}
	next := current.Clone()
	next.SubagentDisabledTools = []string{}
	if err := a.core.SaveNativeSettings(backend.NativeSettingsRequest{Base: current, Draft: next}); err != nil {
		t.Fatal(err)
	}
	run("native-settings-chat", "fresh after native save", false, true, true)
}

func startDesktopChatConfigTestAPI(t *testing.T, core *backend.App) backend.ApiServiceState {
	t.Helper()
	for attempt := 0; attempt < 5; attempt++ {
		probe, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := probe.Addr().(*net.TCPAddr).Port
		probe.Close()
		if _, err := core.SaveApiSettings(backend.ApiSettingsRequest{Port: port, Token: "test-api-token"}); err != nil {
			t.Fatal(err)
		}
		state, err := core.SetApiServiceEnabled(true)
		if err == nil {
			t.Cleanup(func() {
				if _, err := core.SetApiServiceEnabled(false); err != nil {
					t.Error(err)
				}
			})
			return state
		}
		if attempt == 4 {
			t.Fatalf("start local API: %v", err)
		}
	}
	return backend.ApiServiceState{}
}
