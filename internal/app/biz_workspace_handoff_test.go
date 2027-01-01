// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

type handoffTestResult struct{ text, stop string }

// Use the real main run and Chat request assembly without provider credentials.
func handoffTestRunner(t *testing.T, a *App) (ConfigState, func(*App, ConfigState, ChatRequest, handoffTestResult) []openai.ChatCompletionMessage) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	requests := make(chan []openai.ChatCompletionMessage, 4)
	results := make(chan handoffTestResult, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []openai.ChatCompletionMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var result handoffTestResult
		select {
		case result = <-results:
		default:
			t.Error("unexpected extra model request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		requests <- req.Messages
		text, _ := json.Marshal(result.text)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":%s,\"reasoning_content\":\"private-reasoning-data\"}}]}\n\n", text)
		if result.stop == "tool_calls" {
			fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"suggest-1","type":"function","function":{"name":"suggest","arguments":"{\"items\":[\"private-suggest-data\"]}"}}]}}]}`+"\n\n")
		}
		fmt.Fprintf(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":%q}]}\n\n", result.stop)
		fmt.Fprint(w, `data: {"choices":[],"usage":{"prompt_tokens":12000,"completion_tokens":40,"total_tokens":12040}}`+"\n\n", sseDone)
	}))
	t.Cleanup(server.Close)
	cfg := a.config.Clone()
	cfg.Model, cfg.BaseURL, cfg.APIKeys, cfg.APIFormat = "handoff-test", server.URL, []string{"test-key"}, apiFormatOpenAIChat
	cfg.DisabledContext = []string{"user_instructions", "user_profile", "memory_index", "workspace_map"}
	return cfg, func(a *App, cfg ConfigState, req ChatRequest, result handoffTestResult) []openai.ChatCompletionMessage {
		t.Helper()
		results <- result
		a.runChat(t.Context(), req.SessionID+"-run", req, cfg)
		want := "done"
		if result.stop == "length" {
			want = "error"
		}
		if got := a.sessionRunOutcomes[req.SessionID]; got.Status != want {
			t.Fatalf("run status = %+v, want %s", got, want)
		}
		select {
		case messages := <-requests:
			return messages
		default:
			t.Fatal("no request reached the mock model")
			return nil
		}
	}
}

func assertNoHandoffText(t *testing.T, messages []openai.ChatCompletionMessage, unwanted ...string) {
	t.Helper()
	for _, m := range messages {
		for _, text := range unwanted {
			if strings.Contains(m.Content, text) {
				t.Fatalf("%q leaked into the request", text)
			}
		}
	}
}

func TestSQLiteNoAutomaticWorkspaceHandoff(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	cfg, run := handoffTestRunner(t, a)
	run(a, cfg, ChatRequest{SessionID: "source", Message: "prior workspace question"}, handoffTestResult{"prior workspace answer", "stop"})
	wire := run(a, cfg, ChatRequest{SessionID: "destination", Message: "unrelated new question"}, handoffTestResult{"new reply", "stop"})
	assertNoHandoffText(t, wire, "prior workspace question", "prior workspace answer")
	if got := a.GetContextBreakdown("destination", cfg.Workspace); got.WorkspaceHandoff != 0 {
		t.Fatal("legacy automatic handoff still included")
	}
}

func TestSQLiteWorkspaceCaseIdentity(t *testing.T) {
	root := filepath.Join(t.TempDir(), "CaseWorkspace")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(filepath.Dir(root), "caseworkspace")
	original, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	alternate, err := os.Stat(alias)
	if os.IsNotExist(err) {
		if err := os.Mkdir(alias, 0700); err != nil {
			t.Fatal(err)
		}
		if sessionWorkspaceKey(root) == sessionWorkspaceKey(alias) {
			t.Fatal("distinct workspace paths share database identity")
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(original, alternate) {
		if sessionWorkspaceKey(root) == sessionWorkspaceKey(alias) {
			t.Fatal("distinct case-sensitive workspace paths share database identity")
		}
		return
	}
	if runtime.GOOS != "windows" {
		t.Skip("case-insensitive non-Windows filesystem")
	}
	if sessionWorkspaceKey(root) != sessionWorkspaceKey(alias) {
		t.Fatal("Windows case alias produced a second database")
	}
}
