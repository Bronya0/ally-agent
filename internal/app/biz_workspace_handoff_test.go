// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

func TestWorkspaceHandoffLatestPair(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg, run := handoffTestRunner(t, a)
	const otherQ, earlierA = "earlier question data", "earlier reply data"
	const question, reply = "最后一条提问", "最终回复：已核对。"
	first := ChatRequest{SessionID: "source", Message: otherQ}
	run(a, cfg, first, handoffTestResult{earlierA, "stop"})
	started := time.Now().UTC().Truncate(time.Second)
	latest := ChatRequest{SessionID: first.SessionID, Message: "base input before queued input"}
	a.runInputs[latest.SessionID+"-run"] = make(chan runInput, 1)
	a.runInputs[latest.SessionID+"-run"] <- runInput{Text: question, Attachments: []AttachmentInput{{Name: "note.txt", Text: "private-attachment-data"}}}
	run(a, cfg, latest, handoffTestResult{reply, "tool_calls"})
	finished := time.Now().UTC()

	// A new app instance must resolve the marker from disk, without needing
	// the source session open or retaining its model/reasoning state in memory.
	b := newAppState(a.AppDataDir())
	b.initialized, b.sessionsDir, b.historiesDir = true, a.sessionsDir, a.historiesDir
	other := cfg.Clone()
	other.Workspace = t.TempDir()
	assertNoHandoffText(t, run(b, other, ChatRequest{SessionID: "other", Message: "different project"}, handoffTestResult{"ok", "stop"}), question, reply)

	current := ChatRequest{SessionID: "destination", Message: "current question"}
	wire := run(b, cfg, current, handoffTestResult{"current reply", "stop"})
	assertNoHandoffText(t, wire, otherQ, earlierA, "private-attachment-data", "private-reasoning-data", "private-suggest-data", latest.Message)
	if len(wire) < 2 || wire[len(wire)-1].Content != current.Message {
		t.Fatal("handoff displaced the current user input")
	}
	count, handoffTokens, handoffText := 0, 0, ""
	for _, m := range wire {
		if !strings.Contains(m.Content, question) {
			continue
		}
		count++
		handoffTokens = messageTokens(m)
		handoffText = m.Content
		var record struct {
			CompletedAt time.Time
			Question    string
			FinalReply  string
		}
		_, data, _ := strings.Cut(m.Content, "\n")
		if err := json.Unmarshal([]byte(data), &record); err != nil {
			t.Fatal(err)
		}
		if m.Role != openai.ChatMessageRoleUser || record.Question != question || record.FinalReply != reply || record.CompletedAt.Before(started) || record.CompletedAt.After(finished) {
			t.Fatalf("unexpected handoff role or data: %q %+v", m.Role, record)
		}
	}
	if count != 1 {
		t.Fatalf("handoff count = %d, want 1", count)
	}
	if anchor := b.contextAnchorFor(current.SessionID); anchor.tokens != 12040 {
		t.Fatalf("provider measurement was not recorded: %+v", anchor)
	}
	bd := b.GetContextBreakdown(current.SessionID, cfg.Workspace)
	want := bd.SystemPrompt + bd.ToolSchemas + bd.MCPCatalog + handoffTokens + bd.UserMessages + bd.AssistantMsgs + bd.ToolResults + bd.Reasoning
	if bd.WorkspaceHandoff != handoffTokens || bd.Estimated != want {
		t.Fatalf("the session's handoff must count in its context: %+v", bd)
	}
	current.Message = "follow-up in existing session"
	follow := run(b, cfg, current, handoffTestResult{"another reply", "stop"})
	seen := 0
	for _, m := range follow {
		if m.Content == handoffText {
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("follow-up requests carry the session handoff %d times, want 1", seen)
	}
	if bd := b.GetContextBreakdown(current.SessionID, cfg.Workspace); bd.WorkspaceHandoff != handoffTokens {
		t.Fatalf("follow-up lost the handoff accounting: %+v", bd)
	}
	c := newAppState(a.AppDataDir())
	c.initialized, c.sessionsDir, c.historiesDir = true, a.sessionsDir, a.historiesDir
	seen = 0
	for _, m := range run(c, cfg, current, handoffTestResult{"third reply", "stop"}) {
		if m.Content == handoffText {
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("a restarted session sent its handoff %d times, want 1", seen)
	}
}

func TestCapturedWorkspaceHandoffRespectsSourceAndWorkspace(t *testing.T) {
	for _, mode := range []string{"deleted source", "different workspace", "legacy record"} {
		t.Run(mode, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			cfg, run := handoffTestRunner(t, a)
			const question, answer = "source handoff question", "source handoff answer"
			run(a, cfg, ChatRequest{SessionID: "source", Message: question}, handoffTestResult{answer, "stop"})
			req := ChatRequest{SessionID: "destination", Message: "first destination question"}
			wire := run(a, cfg, req, handoffTestResult{"destination answer", "stop"})
			if len(wire) < 2 || !strings.Contains(wire[len(wire)-2].Content, question) {
				t.Fatal("destination did not receive the source handoff")
			}
			path := a.sessionHandoffPath(req.SessionID)
			switch mode {
			case "deleted source":
				if err := a.DeleteSession("source"); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("source deletion kept the derived handoff: %v", err)
				}
			case "different workspace":
				cfg.Workspace = t.TempDir()
			case "legacy record":
				data, err := json.Marshal(map[string]string{"content": wire[len(wire)-2].Content})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			b := newAppState(a.AppDataDir())
			b.initialized, b.sessionsDir, b.historiesDir = true, a.sessionsDir, a.historiesDir
			b.config = cfg.Clone()
			if bd := b.GetContextBreakdown(req.SessionID, cfg.Workspace); bd.WorkspaceHandoff != 0 {
				t.Fatalf("preview counted a stale handoff: %d tokens", bd.WorkspaceHandoff)
			}
			req.Message = "continue the destination session"
			assertNoHandoffText(t, run(b, cfg, req, handoffTestResult{"done", "stop"}), question, answer)
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("continuing kept the stale handoff file: %v", err)
			}
		})
	}
}

func TestWorkspaceHandoffBreakdownFollowsRequestBudget(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg, run := handoffTestRunner(t, a)
	cfg.DisabledContext = append(cfg.DisabledContext, "skills", "mcp_catalog")
	cfg.ContextWindow = 1_000_000
	const question = "source question for the budget test"
	run(a, cfg, ChatRequest{SessionID: "source", Message: question}, handoffTestResult{"source answer", "stop"})

	cfg.CustomPrompt = "x"
	systemBytes := 0
	for _, message := range a.buildSystemContextMessages("", cfg, nil) {
		systemBytes += len(message.Content)
	}
	// Leave room for the system context, but too little for the handoff.
	cfg.CustomPrompt = strings.Repeat("x", AutomaticContextBudgetBytes-systemBytes+1-5)
	req := ChatRequest{SessionID: "destination", Message: "destination question"}
	wire := run(a, cfg, req, handoffTestResult{"done", "stop"})
	assertNoHandoffText(t, wire, question)
	if _, err := os.Stat(a.sessionHandoffPath(req.SessionID)); err != nil {
		t.Fatalf("setup did not capture the handoff: %v", err)
	}
	if bd := a.GetContextBreakdown(req.SessionID, cfg.Workspace); bd.WorkspaceHandoff != 0 {
		t.Fatalf("breakdown counted an omitted handoff: %d tokens", bd.WorkspaceHandoff)
	}

	b := newAppState(a.AppDataDir())
	b.initialized, b.sessionsDir, b.historiesDir = true, a.sessionsDir, a.historiesDir
	b.config = cfg.Clone()
	if bd := b.GetContextBreakdown(req.SessionID, cfg.Workspace); bd.WorkspaceHandoff != 0 {
		t.Fatalf("restored breakdown counted an omitted handoff: %d tokens", bd.WorkspaceHandoff)
	}
}

func TestWorkspaceHandoffCompactionLifecycle(t *testing.T) {
	for _, tc := range []struct {
		mode        string
		wantCleared bool
	}{
		{"manual fast", true},
		{"manual summary", true},
		{"automatic fast", true},
		{"fast no-op", false},
		{"summary failure", false},
		{"cancelled fast", false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			cfg, run := handoffTestRunner(t, a)
			const question = "source question captured before compaction"
			run(a, cfg, ChatRequest{SessionID: "source", Message: question}, handoffTestResult{"source answer", "stop"})
			req := ChatRequest{SessionID: "destination", Message: "new task"}
			run(a, cfg, req, handoffTestResult{"first answer", "stop"})
			if bd := a.GetContextBreakdown(req.SessionID, cfg.Workspace); bd.WorkspaceHandoff == 0 {
				t.Fatal("the session must have a handoff before compaction")
			}
			if tc.mode != "fast no-op" {
				if err := a.saveHistory(req.SessionID, fastCompactFixture()); err != nil {
					t.Fatal(err)
				}
			}

			switch tc.mode {
			case "manual fast", "fast no-op":
				result, err := a.FastCompactSession(req.SessionID)
				if err != nil || result["changed"] != tc.wantCleared {
					t.Fatalf("unexpected fast compaction result: %v, %v", result, err)
				}
			case "manual summary", "summary failure":
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if tc.mode == "summary failure" {
						http.Error(w, "summary rejected", http.StatusBadRequest)
						return
					}
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, sseChatChunk("compacted task"), sseChatFinishChunk("stop"), sseDone)
				}))
				defer server.Close()
				summaryConfig := cfg.Clone()
				summaryConfig.BaseURL = server.URL
				result, err := a.CompactSession(req.SessionID, "", summaryConfig)
				if tc.wantCleared && (err != nil || result["tier"] != "summary") || !tc.wantCleared && err == nil {
					t.Fatalf("unexpected summary compaction result: %v, %v", result, err)
				}
			case "automatic fast":
				cfg.AutoCompactMethod = autoCompactMethodRecent
				cfg.CompactThresholdMode, cfg.CompactThresholdTokens = CompactThresholdModeTokens, 1
				events := &compactEventRecorder{}
				a.events = events
				req.Message = "continue after automatic compaction"
				wire := run(a, cfg, req, handoffTestResult{"done", "stop"})
				if payloads := events.payloads("run:compacted"); len(payloads) != 1 || !strings.Contains(payloads[0], `"tier":"fast"`) {
					t.Fatalf("expected fast compaction before sending the request: %v", payloads)
				}
				assertNoHandoffText(t, wire, question)
			case "cancelled fast":
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				if _, err := a.compactSessionWithMode(ctx, req.SessionID, "", ConfigState{}, true); !errors.Is(err, context.Canceled) {
					t.Fatalf("cancelled compaction returned %v", err)
				}
			}
			_, err := os.Stat(a.sessionHandoffPath(req.SessionID))
			if tc.wantCleared && !errors.Is(err, os.ErrNotExist) || !tc.wantCleared && err != nil {
				t.Fatalf("handoff file state after %s: %v", tc.mode, err)
			}
			if bd := a.GetContextBreakdown(req.SessionID, cfg.Workspace); (bd.WorkspaceHandoff == 0) != tc.wantCleared {
				t.Fatalf("breakdown counted %d handoff tokens after %s", bd.WorkspaceHandoff, tc.mode)
			}
		})
	}
}

func TestWorkspaceHandoffSkipsUnusableSource(t *testing.T) {
	for _, mode := range []string{"failed", "pending", "too long", "deleted", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			cfg, run := handoffTestRunner(t, a)
			const question, reply = "source question data", "source reply data"
			source := ChatRequest{SessionID: "source", Message: question}
			run(a, cfg, source, handoffTestResult{reply, "stop"})
			old := cfg.Clone()
			source.Message = "unusable latest input"
			switch mode {
			case "failed":
				run(a, cfg, source, handoffTestResult{"partial reply data", "length"})
			case "pending":
				a.beginWorkspaceHandoff(source, cfg, "unfinished-run", false)
			case "too long":
				run(a, cfg, source, handoffTestResult{strings.Repeat("长", workspaceHandoffTokenLimit+1), "stop"})
			case "deleted":
				if err := a.DeleteSession(source.SessionID); err != nil {
					t.Fatal(err)
				}
			case "disabled":
				cfg.DisabledContext = append(cfg.DisabledContext, workspaceHandoffContext)
			}
			destination := ChatRequest{SessionID: "destination", Message: "new input"}
			wire := run(a, cfg, destination, handoffTestResult{"new reply", "stop"})
			assertNoHandoffText(t, wire, question, reply, source.Message, "partial reply data")
			if bd := a.GetContextBreakdown(destination.SessionID, cfg.Workspace); bd.WorkspaceHandoff != 0 {
				t.Fatalf("an omitted handoff should not appear in the breakdown: %+v", bd)
			}
			if mode == "disabled" {
				next := run(a, old, ChatRequest{SessionID: "reenabled", Message: "reenabled input"}, handoffTestResult{"ok", "stop"})
				assertNoHandoffText(t, next, question, reply, destination.Message, "new reply")
			}
		})
	}
}

func TestWorkspaceHandoffOverflowKeepsTurnRetryBudget(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg, run := handoffTestRunner(t, a)
	const previous = "previous question for overflow test"
	run(a, cfg, ChatRequest{SessionID: "source", Message: previous}, handoffTestResult{"prior answer", "stop"})

	req := ChatRequest{SessionID: "destination", Message: "current request"}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.Contains(string(body), previous) != (n == 1) {
			t.Errorf("request %d: handoff must be present only before overflow recovery", n)
		}
		var wire struct {
			Messages []openai.ChatCompletionMessage
		}
		if err := json.Unmarshal(body, &wire); err != nil {
			t.Error(err)
		}
		var wantHandoff int
		for _, m := range wire.Messages {
			if strings.Contains(m.Content, previous) {
				wantHandoff += messageTokens(m)
			}
		}
		bd := a.GetContextBreakdown(req.SessionID, cfg.Workspace)
		wantTotal := bd.SystemPrompt + bd.ToolSchemas + bd.MCPCatalog + estimateTokensFromText(req.Message) + wantHandoff
		if bd.WorkspaceHandoff != wantHandoff || bd.Total != wantTotal || bd.Estimated != wantTotal {
			t.Errorf("request %d: handoff estimate = %d, total = %d; got %+v", n, wantHandoff, wantTotal, bd)
		}
		if n == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"context length exceeded","code":"context_length_exceeded"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 3 {
			fmt.Fprint(w, sseChatChunk("recovered answer"))
		}
		fmt.Fprint(w, sseChatFinishChunk("stop"), sseDone)
	}))
	defer server.Close()
	cfg.BaseURL, cfg.LLMRetries = server.URL, 1
	a.runChat(t.Context(), "destination-run", req, cfg)
	if got := a.sessionRunOutcomes[req.SessionID]; got.Status != "done" || requests.Load() != 3 {
		t.Fatalf("dropping the handoff consumed the retry: status=%+v requests=%d", got, requests.Load())
	}
	if bd := a.GetContextBreakdown(req.SessionID, cfg.Workspace); bd.WorkspaceHandoff != 0 {
		t.Fatalf("an overflow-rejected handoff should not remain in the breakdown: %+v", bd)
	}
	if _, err := os.Stat(a.sessionHandoffPath(req.SessionID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an overflow-rejected handoff must not come back on the next turn: %v", err)
	}
}
