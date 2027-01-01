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
	"path/filepath"
	"runtime"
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
	if len(wire) != 2 || wire[1].Role != openai.ChatMessageRoleUser || wire[1].Content != current.Message {
		t.Fatal("handoff must stay inside the automatic context without displacing the current user input")
	}
	handoffText := wire[0].Content
	_, data, found := strings.Cut(handoffText, workspaceHandoffIntro)
	if !found || strings.Count(handoffText, workspaceHandoffIntro) != 1 {
		t.Fatal("expected one bounded handoff block before the current user message")
	}
	dump, err := b.ExportSessionContext(current.SessionID, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var exported []openai.ChatCompletionMessage
	if err := json.Unmarshal([]byte(dump), &exported); err != nil {
		t.Fatal(err)
	}
	if len(exported) != 3 || exported[0].Role != "system" || !strings.Contains(exported[0].Content, workspaceHandoffIntro+data) || exported[1].Content != current.Message || exported[2].Content != "current reply" {
		t.Fatal("export must keep the captured handoff in system and preserve the visible exchange")
	}
	handoffTokens := estimateTokensFromText(workspaceHandoffPromptBlock(workspaceHandoffIntro + data))
	var record struct {
		CompletedAt time.Time
		Question    string
		FinalReply  string
	}
	if err := json.Unmarshal([]byte(data), &record); err != nil {
		t.Fatal(err)
	}
	if record.Question != question || record.FinalReply != reply || record.CompletedAt.Before(started) || record.CompletedAt.After(finished) {
		t.Fatalf("unexpected handoff data: %+v", record)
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
		if strings.Contains(m.Content, workspaceHandoffIntro+data) {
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
		if strings.Contains(m.Content, workspaceHandoffIntro+data) {
			seen++
		}
	}
	if seen != 1 {
		t.Fatalf("a restarted session sent its handoff %d times, want 1", seen)
	}
}

func TestWorkspaceHandoffWindowsCaseSpelling(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires Windows case-insensitive path lookup")
	}
	for _, mode := range []string{"alternate spelling", "obsolete alternate marker", "canonical marker wins", "disabled clears both", "disable then alternate spelling"} {
		t.Run(mode, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			cfg, run := handoffTestRunner(t, a)
			root := filepath.Join(cfg.Workspace, "CaseWorkspace")
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			root, err := filepath.EvalSymlinks(root)
			if err != nil {
				t.Fatal(err)
			}
			alias := filepath.Join(filepath.Dir(root), "caseworkspace")
			originalInfo, err := os.Stat(root)
			if err != nil {
				t.Fatal(err)
			}
			aliasInfo, err := os.Stat(alias)
			if errors.Is(err, os.ErrNotExist) || (err == nil && !os.SameFile(originalInfo, aliasInfo)) {
				t.Skip("test temp directory does not resolve case-only spellings to the same directory")
			}
			if err != nil {
				t.Fatal(err)
			}

			cfg.Workspace = root
			const question, answer = "prior workspace question", "prior workspace reply"
			run(a, cfg, ChatRequest{SessionID: "source", Message: question}, handoffTestResult{answer, "stop"})
			cfg.Workspace = alias
			markerDir := filepath.Join(a.sessionsDir, "handoff")
			canonical := filepath.Join(markerDir, workspaceHandoffDigest(root)+".json")
			legacy := filepath.Join(markerDir, workspaceHandoffDigest(alias)+".json")
			if mode != "alternate spelling" {
				data, err := os.ReadFile(canonical)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(legacy, data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			switch mode {
			case "obsolete alternate marker":
				if err := os.Remove(canonical); err != nil {
					t.Fatal(err)
				}
			case "canonical marker wins":
				if err := writeWorkspaceHandoffMarker(canonical, workspaceHandoffMarker{RunID: "pending", SessionID: "newer-source"}); err != nil {
					t.Fatal(err)
				}
			case "disable then alternate spelling":
				cfg.Workspace = root
				fallthrough
			case "disabled clears both":
				cfg.DisabledContext = append(cfg.DisabledContext, workspaceHandoffContext)
			}

			wire := run(a, cfg, ChatRequest{SessionID: "destination", Message: "new question"}, handoffTestResult{"new reply", "stop"})
			switch mode {
			case "alternate spelling":
				if len(wire) < 2 || !strings.Contains(wire[0].Content, question) || !strings.Contains(wire[0].Content, answer) {
					t.Fatal("destination did not receive the prior conversation from the same workspace")
				}
			case "obsolete alternate marker", "canonical marker wins", "disabled clears both", "disable then alternate spelling":
				assertNoHandoffText(t, wire, question, answer)
			}
			markerSession := "destination"
			if mode == "disable then alternate spelling" {
				cfg.Workspace = alias
				cfg.DisabledContext = cfg.DisabledContext[:len(cfg.DisabledContext)-1]
				markerSession = "reenabled"
				wire := run(a, cfg, ChatRequest{SessionID: markerSession, Message: "question after re-enabling"}, handoffTestResult{"another reply", "stop"})
				assertNoHandoffText(t, wire, question, answer)
			}
			if _, err := os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("legacy marker was not removed: %v", err)
			}
			marker := readWorkspaceHandoffMarker(canonical)
			if mode == "disabled clears both" {
				if _, err := os.Stat(canonical); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("disabling handoff did not remove the canonical marker: %v", err)
				}
			} else if marker.SessionID != markerSession || marker.FinishedAt <= 0 {
				t.Fatalf("destination did not complete the canonical marker: %+v", marker)
			}
			if mode == "alternate spelling" {
				cfg.Workspace = root
				if bd := a.GetContextBreakdown("destination", root); bd.WorkspaceHandoff == 0 {
					t.Fatal("preview lost the captured handoff for the same workspace")
				}
				wire := run(a, cfg, ChatRequest{SessionID: "destination", Message: "follow-up"}, handoffTestResult{"follow-up reply", "stop"})
				if len(wire) < 2 || !strings.Contains(wire[1].Content, question) || !strings.Contains(wire[1].Content, answer) {
					t.Fatal("continuing with the original spelling lost the captured handoff")
				}
			}
		})
	}
}

func TestWorkspaceHandoffDistinguishesCaseSensitiveDirectories(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg, run := handoffTestRunner(t, a)
	other := cfg.Clone()
	cfg.Workspace, other.Workspace = filepath.Join(cfg.Workspace, "CaseWorkspace"), filepath.Join(cfg.Workspace, "caseworkspace")
	if err := os.Mkdir(cfg.Workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(other.Workspace, 0o700); errors.Is(err, os.ErrExist) {
		t.Skip("test temp directory is not case sensitive")
	} else if err != nil {
		t.Fatal(err)
	}
	const question, answer = "other workspace question", "other workspace reply"
	run(a, cfg, ChatRequest{SessionID: "source", Message: question}, handoffTestResult{answer, "stop"})
	recipient := ChatRequest{SessionID: "recipient", Message: "new question in original workspace"}
	wire := run(a, cfg, recipient, handoffTestResult{"new reply", "stop"})
	if len(wire) < 2 || !strings.Contains(wire[0].Content, question) {
		t.Fatal("original workspace did not capture the handoff")
	}
	wire = run(a, other, ChatRequest{SessionID: "destination", Message: "new question"}, handoffTestResult{"new reply", "stop"})
	assertNoHandoffText(t, wire, question, answer)
	if bd := a.GetContextBreakdown(recipient.SessionID, other.Workspace); bd.WorkspaceHandoff != 0 {
		t.Fatalf("preview reused the handoff from the distinct workspace: %d tokens", bd.WorkspaceHandoff)
	}
	recipient.Message = "follow-up in distinct workspace"
	wire = run(a, other, recipient, handoffTestResult{"follow-up reply", "stop"})
	assertNoHandoffText(t, wire, question, answer)
	if _, err := os.Stat(a.sessionHandoffPath(recipient.SessionID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("continuing in a separate workspace kept the old handoff: %v", err)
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
			if len(wire) < 2 || !strings.Contains(wire[0].Content, question) {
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
				data, err := json.Marshal(map[string]string{"content": wire[0].Content})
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
	for _, message := range buildModelMessages(a.buildSessionPrefixMessages("", cfg, nil)) {
		systemBytes += len(message.Content)
	}
	// Leave room for the system context, but too little for the handoff.
	cfg.CustomPrompt = strings.Repeat("x", AutomaticContextBudgetBytes-systemBytes+1-5)
	req := ChatRequest{SessionID: "destination", Message: "destination question"}
	wire := run(a, cfg, req, handoffTestResult{"done", "stop"})
	assertNoHandoffText(t, wire, question)
	if dump, err := a.ExportSessionContext(req.SessionID, cfg); err != nil || strings.Contains(dump, question) {
		t.Fatalf("export must respect the handoff budget: %v", err)
	}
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
func TestWorkspaceHandoffOverflowUsesCompaction(t *testing.T) {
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

		if n == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"context length exceeded","code":"context_length_exceeded"}}`)
			return
		}
		t.Errorf("unexpected request after compaction failed")
	}))
	defer server.Close()
	cfg.BaseURL, cfg.LLMRetries = server.URL, 1
	a.runChat(t.Context(), "destination-run", req, cfg)
	if got := a.sessionRunOutcomes[req.SessionID]; got.Status != "error" || !strings.Contains(got.Error, "history is too short to compact") || requests.Load() != 1 {
		t.Fatalf("expected compaction failure without dropping handoff: status=%+v requests=%d", got, requests.Load())
	}
	if _, err := os.Stat(a.sessionHandoffPath(req.SessionID)); err != nil {
		t.Fatalf("failed compaction must preserve the handoff: %v", err)
	}
}
