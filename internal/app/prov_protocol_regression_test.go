// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

func newAuditDecoder(body io.ReadCloser) *responsesSSEDecoder {
	return newResponsesSSEDecoder(&http.Response{Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: body})
}

func protocolConfig(url, format string) ConfigState {
	return ConfigState{BaseURL: url, APIFormat: format, APIKey: "mock-key", APIKeys: []string{"mock-key"}, Model: "gpt-5", ReasoningEffort: "max", LLMRetries: 1, ProxyMode: "off", responsesPromptCacheKey: openAIResponsesPromptCacheKey("protocol-session")}
}

func nativeReply(output []json.RawMessage) string {
	raw, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{"output": output, "usage": map[string]any{"input_tokens": 100, "output_tokens": 20, "output_tokens_details": map[string]any{"reasoning_tokens": 15}, "total_tokens": 120}}})
	return "data: " + string(raw) + "\n\n"
}

func TestSessionDatabaseNativeReplayAndProtectedRestart(t *testing.T) {
	t.Parallel()
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	block, _ := aes.NewCipher(make([]byte, 32))
	gcm, _ := cipher.NewGCM(block)
	protector := oauthTestProtector{gcm}
	a.modelHistoryCodec = &modelHistoryCodec{protector: protector}
	first := []json.RawMessage{
		json.RawMessage(`{"type":"reasoning","id":"rs_1","encrypted_content":"opaque-state-1","summary":[]}`),
		json.RawMessage(`{"type":"message","id":"msg_1","role":"assistant","phase":"commentary","status":"completed","content":[{"type":"output_text","text":"working","annotations":[]}]}`),
		json.RawMessage(`{"type":"function_call","id":"fc_1","call_id":"call_1","name":"read","arguments":"{\"path\":\"mock.txt\"}","status":"completed"}`),
	}
	second := []json.RawMessage{
		json.RawMessage(`{"type":"reasoning","id":"rs_2","encrypted_content":"opaque-state-2","summary":[]}`),
		json.RawMessage(`{"type":"message","id":"msg_2","role":"assistant","phase":"final_answer","status":"completed","content":[{"type":"output_text","text":"done","annotations":[]}]}`),
	}
	var count atomic.Int32
	var sent [][]map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Input     []map[string]any `json:"input"`
			Reasoning struct {
				Effort string `json:"effort"`
			} `json:"reasoning"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body.Reasoning.Effort != "max" {
			t.Errorf("effort=%q", body.Reasoning.Effort)
		}
		sent = append(sent, body.Input)
		w.Header().Set("Content-Type", "text/event-stream")
		if count.Add(1) == 1 {
			io.WriteString(w, nativeReply(first))
		} else {
			io.WriteString(w, nativeReply(second))
		}
	}))
	defer server.Close()
	cfg := protocolConfig(server.URL, apiFormatOpenAIResponses)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	history := []openai.ChatCompletionMessage{{Role: "user", Content: "mock task"}}
	r1, err := a.streamModelResponse(ctx, cfg, cfg.Model, history, nil, nil)
	if err != nil || r1.Content != "working" || len(r1.ToolCalls) != 1 {
		t.Fatalf("terminal-only output lost: %+v %v", r1, err)
	}
	history = append(history, openai.ChatCompletionMessage{Role: "assistant", Content: r1.Content, ToolCalls: r1.ToolCalls}, openai.ChatCompletionMessage{Role: "tool", ToolCallID: r1.ToolCalls[0].ID, Content: "private-tool-result-sentinel"})
	r2, err := a.streamModelResponse(ctx, cfg, cfg.Model, history, nil, nil)
	if err != nil || r2.Content != "done" {
		t.Fatalf("second turn: %+v %v", r2, err)
	}
	history = append(history, openai.ChatCompletionMessage{Role: "assistant", Content: r2.Content})
	if len(sent[1]) != 5 || sent[1][1]["type"] != "reasoning" || sent[1][2]["phase"] != "commentary" || sent[1][3]["type"] != "function_call" || sent[1][4]["call_id"] != "call_1" {
		t.Fatalf("native ordering/pairing: %#v", sent[1])
	}
	for i, raw := range first {
		var original map[string]any
		_ = json.Unmarshal(raw, &original)
		if !reflect.DeepEqual(original, sent[1][i+1]) {
			t.Fatalf("item %d changed: %#v != %#v", i, original, sent[1][i+1])
		}
	}
	sid := "protocol-session"
	if err := a.saveHistory(sid, history); err != nil {
		t.Fatal(err)
	}
	record, err := a.readSessionRecord(sid)
	if err != nil {
		t.Fatal(err)
	}
	raw := record.History
	if strings.Contains(string(raw), "private-tool-result-sentinel") || strings.Contains(string(raw), "opaque-state-1") {
		t.Fatal("protected model state leaked in plaintext")
	}
	var legacy []openai.ChatCompletionMessage
	if json.Unmarshal(raw, &legacy) != nil || legacy[2].Content != toolResultPlaceholder {
		t.Fatal("legacy history compatibility lost")
	}
	b := newIsolatedChatTestApp(t)
	b.historiesDir = a.historiesDir
	b.sessionsDir = a.sessionsDir
	b.sessionDB, err = openSessionDatabase(filepath.Join(a.AppDataDir(), "workspaces"))
	if err != nil {
		t.Fatal(err)
	}
	defer b.sessionDB.close()
	b.modelHistoryCodec = &modelHistoryCodec{protector: protector}
	restored, _, _ := b.sessionHistorySnapshot(sid)
	if restored[2].Content != toolResultPlaceholder {
		t.Fatal("restart resurrected transient tool output")
	}
	_, input := buildOpenAIResponsesInput(restored, b.reasoningStash.get(reasoningReplayKey(cfg, cfg.Model)))
	encoded, _ := json.Marshal(input)
	if !strings.Contains(string(encoded), `"phase":"final_answer"`) || !strings.Contains(string(encoded), "opaque-state-2") {
		t.Fatalf("restart lost ordinary reasoning: %s", encoded)
	}
	// OAuth's public route must preserve native replay while applying its
	// existing namespace normalization, without needing a real credential.
	var wire map[string]any
	request, _ := json.Marshal(buildOpenAIResponsesRequest(cfg, cfg.Model, restored, nil, b.reasoningStash.get(reasoningReplayKey(cfg, cfg.Model))))
	_ = json.Unmarshal(request, &wire)
	if err := chatGPTResponsesRequest(wire); err != nil {
		t.Fatal(err)
	}
	items := wire["input"].([]any)
	if items[3].(map[string]any)["namespace"] != "ally" || items[6].(map[string]any)["phase"] != "final_answer" {
		t.Fatalf("OAuth replay changed: %v", items)
	}
	// Changing the text history invalidates the protected snapshot as a unit.
	var rows []map[string]json.RawMessage
	_ = json.Unmarshal(raw, &rows)
	rows[0]["content"] = json.RawMessage(`"changed history"`)
	tampered, _ := json.Marshal(rows)
	_ = json.Unmarshal(tampered, &legacy)
	_, publish := b.modelHistoryFromStorage(sid, tampered, legacy)
	if publish != nil {
		t.Fatal("stale replay survived changed history")
	}
	other := cfg
	other.BaseURL = "https://other-provider.invalid/v1"
	if b.reasoningStash.get(reasoningReplayKey(other, other.Model)) != nil {
		t.Fatal("opaque state crossed endpoints")
	}
	b.reasoningStash.clearSession(sid)
	if b.reasoningStash.get(reasoningReplayKey(cfg, cfg.Model)) != nil {
		t.Fatal("session cleanup retained replay")
	}
}

func TestResponsesTerminalDoesNotWaitForConnection(t *testing.T) {
	t.Parallel()
	for _, auth := range []string{"", authChatGPTOAuth} {
		t.Run(auth, func(t *testing.T) {
			reader, writer := io.Pipe()
			go func() { _, _ = io.WriteString(writer, nativeReply(nil)) }()
			s := auditStream("", false)
			// Use the same real SSE decoder, with a body which remains open.
			s.decoder = newAuditDecoder(reader)
			a := &App{reasoningStash: newReasoningStash()}
			done := make(chan error, 1)
			go func() {
				_, _, err := a.consumeOpenAIResponsesStream(ConfigState{AuthType: auth}, buildOpenAIResponsesRequest(ConfigState{}, "gpt-5", nil, nil, nil), s, nil)
				done <- err
			}()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				_ = writer.Close()
				t.Fatal("completed response still waits for EOF")
			}
			_ = writer.Close()
		})
	}
}

func TestSubagentDoesNotMultiplyAdapterRetries(t *testing.T) {
	t.Parallel()
	for _, format := range []string{apiFormatOpenAIChat, apiFormatOpenAIResponses} {
		t.Run(format, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			var count atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				w.WriteHeader(503)
				io.WriteString(w, `{"error":{"message":"temporary unavailable","type":"server_error"}}`)
			}))
			defer server.Close()
			cfg := protocolConfig(server.URL, format)
			cfg.Workspace = t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := a.executeDelegate(ctx, cfg, "retry-session", AgentDelegateRequest{Task: "mock task", MaxSteps: 1})
			if err == nil || count.Load() != 2 {
				t.Fatalf("pre-output failure repeated entire retry group: calls=%d err=%v", count.Load(), err)
			}
		})
	}
}

type protocolTailTransport struct {
	body string
	tail error
}
type protocolErrorReader struct{ err error }

func (r protocolErrorReader) Read([]byte) (int, error) { return 0, r.err }
func (tr protocolTailTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(io.MultiReader(strings.NewReader(tr.body), protocolErrorReader{tr.tail})), Request: req}, nil
}

func TestChatRejectsInterruptedStreamWithPartialOutput(t *testing.T) {
	for _, reason := range []string{"insufficient_system_resource", "aborted"} {
		clientCfg := openai.DefaultConfig("mock-key")
		clientCfg.HTTPClient = &http.Client{Transport: protocolTailTransport{body: sseChatChunk("partial") + sseChatFinishChunk(reason), tail: io.EOF}}
		a := &App{reasoningStash: newReasoningStash()}
		cfg := ConfigState{APIFormat: apiFormatOpenAIChat, Model: "deepseek-flash"}
		r, _, err := a.openAIChatStreamAttempt(t.Context(), cfg, openai.NewClientWithConfig(clientCfg), openai.ChatCompletionRequest{Model: cfg.Model}, &sseDoneWatcher{}, nil)
		if err != nil || r == nil || r.Content != "partial" || r.StopReason != reason || modelResponseStopError(cfg, r) == nil {
			t.Fatalf("interruption %q: result=%+v err=%v", reason, r, err)
		}
	}
}

func TestChatKeepsTrailingUsageAndCompletedTransportErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, tail string
		err        error
		wantError  bool
		wantUsage  bool
	}{
		{"usage after finish", `data: {"choices":[],"usage":{"prompt_tokens":100,"completion_tokens":20,"completion_tokens_details":{"reasoning_tokens":15},"total_tokens":120}}` + "\n\n", io.ErrUnexpectedEOF, false, true},
		{"transport error after finish", "", io.ErrUnexpectedEOF, false, false},
		{"idle timeout after finish", "", errStreamIdleTimeout, false, false},
		{"explicit error after finish", `data: {"error":{"message":"explicit server rejection","type":"server_error"}}` + "\n\n", io.EOF, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clientCfg := openai.DefaultConfig("mock-key")
			clientCfg.HTTPClient = &http.Client{Transport: protocolTailTransport{body: sseChatChunk("done") + sseChatFinishChunk("stop") + tc.tail, tail: tc.err}}
			a := &App{reasoningStash: newReasoningStash()}
			r, _, err := a.openAIChatStreamAttempt(context.Background(), ConfigState{}, openai.NewClientWithConfig(clientCfg), openai.ChatCompletionRequest{Model: "gpt-5"}, &sseDoneWatcher{}, nil)
			if (err != nil) != tc.wantError {
				t.Fatalf("result=%v err=%v", r, err)
			}
			if tc.wantError {
				return
			}
			if r.Content != "done" {
				t.Fatalf("answer lost: %v", r)
			}
			if tc.wantUsage && (r.Usage == nil || r.Usage.ReasoningTokens != 15 || r.Usage.TotalTokens != 120 || r.Usage.CompletionTokens != 20) {
				t.Fatalf("usage lost/double counted: %v", r.Usage)
			}
		})
	}
}

func TestRetryModelTurnOnlyOwnsInterruptedOrEmptyResponses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err           error
		emitted, want bool
	}{
		{errors.New("503 temporarily unavailable"), false, false},
		{io.ErrUnexpectedEOF, true, true},
		{errEmptyModelResponse, false, true},
		{context.Canceled, true, false},
		{errors.New("subscription_sharing_usage_limit_exceeded"), true, false},
	} {
		if got := retryModelTurn(tc.err, tc.emitted); got != tc.want {
			t.Errorf("%v emitted=%v: got %v", tc.err, tc.emitted, got)
		}
	}
}

func TestChatSendsSingleSystemAndOneUserTurn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a := newIsolatedChatTestApp(t)
	const question = "What is in this workspace?"
	const sessionID = "workspace-context-chat"
	cfg := protocolConfig("", apiFormatOpenAIChat)
	cfg.LLMRetries = 0
	cfg.Workspace = a.config.Workspace
	cfg.CustomPrompt = "fixture-custom-setting"
	writeTestFile(t, cfg.Workspace, "AGENTS.md", "fixture-project-rule")
	writeTestFile(t, cfg.Workspace, "LESSONS.md", "fixture-lesson-entry")
	writeTestFile(t, cfg.Workspace, "src/example.txt", "example")
	skills := []SkillDefinition{{Name: "fixture-project-skill", Description: "example", Source: "project"}}
	messages := buildModelMessages(a.buildMessages(ChatRequest{SessionID: sessionID, Message: question}, cfg, skills))
	workspaceMap := a.sessionWorkspaceMap(sessionID, cfg)
	if workspaceMap == "" {
		t.Fatal("fixture requires a workspace map")
	}
	before := cloneChatMessages(messages)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request openai.ChatCompletionRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		wire := request.Messages
		if len(wire) != 2 || wire[0].Role != "system" || wire[1].Role != "user" {
			t.Errorf("expected system and one user turn, got %d messages", len(wire))
			http.Error(w, "invalid request message boundaries", http.StatusBadRequest)
			return
		}
		for _, marker := range []string{cfg.CustomPrompt, "fixture-project-rule", "fixture-lesson-entry", "fixture-project-skill", workspaceMap} {
			if !strings.Contains(wire[0].Content, marker) || strings.Contains(wire[1].Content, marker) {
				t.Errorf("session data is not confined to the system: %q", marker)
			}
		}
		if wire[0].Content == "" || wire[1].Name != "" || wire[1].Content != question || strings.Contains(wire[0].Content, question) {
			t.Error("missing base rules, misplaced user question, or internal participant name on the wire")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, sseChatChunk("ok")+sseChatFinishChunk("stop")+sseDone)
	}))
	defer server.Close()
	cfg.BaseURL = server.URL
	result, err := a.streamModelResponse(t.Context(), cfg, cfg.Model, messages, nil, nil)
	if err != nil || result.Content != "ok" {
		t.Fatalf("response = %+v, err = %v", result, err)
	}
	if !reflect.DeepEqual(messages, before) {
		t.Fatal("request adaptation changed the internal messages")
	}
}

func TestModelRequestRejectsAdditionalOrMisplacedSystem(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "unexpected provider request", http.StatusBadRequest)
	}))
	t.Cleanup(server.Close)
	a := newModelTestApp(t)
	core := openai.ChatCompletionMessage{Role: "system", Content: "core rules"}
	extra := openai.ChatCompletionMessage{Role: "system", Content: "extra rules"}
	question := openai.ChatCompletionMessage{Role: "user", Content: "user question"}
	for _, format := range []string{apiFormatOpenAIChat, apiFormatOpenAIResponses, apiFormatAnthropicMessages} {
		t.Run(format, func(t *testing.T) {
			cfg := protocolConfig(server.URL, format)
			cfg.LLMRetries = 0
			for _, messages := range [][]openai.ChatCompletionMessage{{core, extra, question}, {question, extra}, {question, question}} {
				if _, err := a.streamModelResponse(t.Context(), cfg, cfg.Model, messages, nil, nil); err == nil {
					t.Fatal("invalid role sequence was accepted")
				}
			}
		})
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("invalid system placement reached the provider %d times", got)
	}
}

func TestChatRemembersExplicitStreamOptionsRejection(t *testing.T) {
	t.Parallel()
	var requests, rejected atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["reasoning_effort"] != "max" {
			t.Error("reasoning effort changed")
		}
		if body["stream_options"] != nil {
			rejected.Add(1)
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"message":"stream_options is unsupported","type":"invalid_request_error","param":"stream_options"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, sseChatChunk("done")+sseChatFinishChunk("stop")+sseDone)
	}))
	defer server.Close()
	cfg := protocolConfig(server.URL, apiFormatOpenAIChat)
	a := &App{reasoningStash: newReasoningStash()}
	for i := 0; i < 2; i++ {
		if _, err := a.streamModelResponse(context.Background(), cfg, cfg.Model, nil, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if rejected.Load() != 1 || requests.Load() != 3 {
		t.Fatalf("known-invalid capability retried: requests=%d rejections=%d", requests.Load(), rejected.Load())
	}
}

func TestResponsesRepeatedAnswersKeepTheirOwnPhase(t *testing.T) {
	t.Parallel()
	cfg := protocolConfig("https://mock.invalid/v1", apiFormatOpenAIResponses)
	a := &App{reasoningStash: newReasoningStash()}
	var history []openai.ChatCompletionMessage
	for _, phase := range []string{"commentary", "final_answer"} {
		history = append(history, openai.ChatCompletionMessage{Role: "user", Content: "next"})
		raw, _ := json.Marshal(map[string]any{"type": "message", "id": "msg_" + phase, "role": "assistant", "phase": phase, "content": []map[string]string{{"type": "output_text", "text": "same answer"}}})
		a.captureResponsesOutput(cfg, cfg.Model, history, &modelStreamResult{Content: "same answer", StopReason: "stop", responsesOutput: []json.RawMessage{raw}})
		history = append(history, openai.ChatCompletionMessage{Role: "assistant", Content: "same answer"})
	}
	_, input := buildOpenAIResponsesInput(history, a.reasoningStash.get(reasoningReplayKey(cfg, cfg.Model)))
	raw, _ := json.Marshal(input)
	var items []map[string]any
	_ = json.Unmarshal(raw, &items)
	if items[1]["phase"] != "commentary" || items[3]["phase"] != "final_answer" {
		t.Fatalf("identical text borrowed another turn: %s", raw)
	}
}

func TestRunUsageIncludesNestedAndFailedTerminalRequests(t *testing.T) {
	t.Parallel()
	ctx := withModelRunUsage(context.Background())
	child := withModelRunUsage(ctx)
	if ctx.Value(modelRunUsageKey{}) != child.Value(modelRunUsageKey{}) {
		t.Fatal("delegate usage detached from parent")
	}
	failed := `data: {"type":"response.failed","response":{"error":{"code":"server_error","message":"temporary unavailable"},"usage":{"input_tokens":100,"output_tokens":20,"output_tokens_details":{"reasoning_tokens":15},"total_tokens":120}}}` + "\n\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, failed)
	}))
	defer server.Close()
	a := &App{reasoningStash: newReasoningStash()}
	cfg := protocolConfig(server.URL, apiFormatOpenAIResponses)
	cfg.noAdapterRetry = true
	if _, err := a.streamModelResponse(child, cfg, cfg.Model, nil, nil, nil); err == nil {
		t.Fatal("failed terminal accepted")
	}
	noteRunModelUsage(child, &modelUsage{PromptTokens: 50, CompletionTokens: 10, ReasoningTokens: 7}, nil)
	payload := map[string]any{}
	snapshotRunModelUsage(ctx).publish(payload)
	if payload["inputTokens"] != 150 || payload["outputTokens"] != 30 || payload["reasoningTokens"] != 22 || payload["modelRequests"] != 2 {
		t.Fatalf("run usage lost or double counted: %v", payload)
	}
}

func TestChatCacheMissIncludesCompletelyUncachedRequests(t *testing.T) {
	t.Parallel()
	var records []statsRecord
	for _, hit := range []int{80, 0} {
		usage := modelUsageFromLegacy(&openai.Usage{
			PromptTokens: 100, PromptTokensDetails: &openai.PromptTokensDetails{CachedTokens: hit},
		}, nil)
		records = append(records, statsRecord{InputTokens: usage.PromptTokens, CacheHitTokens: usage.CacheHitTokens, CacheMissTokens: usage.CacheMissTokens})
	}
	summary := summarizeStatsRecords(records)
	if summary.CacheHitTokens != 80 || summary.CacheMissTokens != 120 || summary.CacheHitRate != 0.4 {
		t.Fatalf("mixed cached/uncached requests inflated hit rate: %+v", summary)
	}
}

func TestAnthropicFailedAttemptsKeepUsage(t *testing.T) {
	t.Parallel()
	for _, retry := range []bool{false, true} {
		t.Run(fmt.Sprint("retry=", retry), func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempt := requests.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":{\"input_tokens\":100,\"output_tokens\":1}}}\n\n")
				if attempt == 1 {
					// EOF without a terminal event must retain the observed usage.
					return
				}
				io.WriteString(w, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"done\"}}\n\n")
				io.WriteString(w, "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":20}}\n\n")
				io.WriteString(w, "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			}))
			defer server.Close()
			cfg := protocolConfig(server.URL, apiFormatAnthropicMessages)
			cfg.Workspace = a.config.Workspace
			cfg.noAdapterRetry = !retry
			ctx := withModelRunUsage(t.Context())
			result, err := a.streamModelResponse(ctx, cfg, cfg.Model, []openai.ChatCompletionMessage{{Role: "user", Content: "test"}}, nil, nil)
			if retry {
				if err != nil {
					t.Fatal(err)
				}
				a.recordLLMUsageContext(context.Background(), cfg.Model, cfg.Workspace, result.Usage, 0)
			} else if err == nil {
				t.Fatal("truncated response was accepted")
			}
			wantCalls, wantInput, wantOutput := 1, 100, 1
			if retry {
				wantCalls, wantInput, wantOutput = 2, 200, 21
			}
			payload := map[string]any{}
			snapshotRunModelUsage(ctx).publish(payload)
			if payload["modelRequests"] != wantCalls || payload["inputTokens"] != wantInput || payload["outputTokens"] != wantOutput {
				t.Fatalf("run usage = %v", payload)
			}
			stats := a.GetTokenStats().SummaryToday
			if stats.InputTokens != wantInput || stats.OutputTokens != wantOutput || stats.Requests != wantCalls {
				t.Fatalf("dashboard usage = %+v", stats)
			}
		})
	}
}

func TestResponsesIncompleteIsNotACompleteNativeTurn(t *testing.T) {
	t.Parallel()
	cfg := protocolConfig("https://mock.invalid/v1", apiFormatOpenAIResponses)
	a := &App{reasoningStash: newReasoningStash()}
	r, _, err := a.consumeOpenAIResponsesStream(cfg, buildOpenAIResponsesRequest(cfg, cfg.Model, nil, nil, nil), auditStream(`data: {"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":10,"output_tokens":20}}}`+"\n\n", true), nil)
	if err != nil || r.StopReason != "length" || modelResponseStopError(cfg, r) == nil {
		t.Fatalf("incomplete state lost: %v %v", r, err)
	}
	a.captureResponsesOutput(cfg, cfg.Model, nil, r)
	if a.reasoningStash.get(reasoningReplayKey(cfg, cfg.Model)) != nil {
		t.Fatal("incomplete response was persisted as complete")
	}
}

type unavailableHistoryProtector struct{}

func (unavailableHistoryProtector) Seal([]byte) ([]byte, error) {
	return nil, errors.New("unavailable")
}
func (unavailableHistoryProtector) Open([]byte) ([]byte, error) {
	return nil, errors.New("unavailable")
}

func TestProtectedHistoryFailureFallsBackWithoutPlaintextState(t *testing.T) {
	t.Parallel()
	a := newIsolatedChatTestApp(t)
	a.modelHistoryCodec = &modelHistoryCodec{protector: unavailableHistoryProtector{}}
	cfg := protocolConfig("https://mock.invalid/v1", apiFormatOpenAIResponses)
	history := []openai.ChatCompletionMessage{{Role: "user", Content: "task"}, {Role: "assistant", Content: "done"}}
	a.reasoningStash.appendResponses(reasoningReplayKey(cfg, cfg.Model), responsesMessageKey(0, history[1]), []json.RawMessage{json.RawMessage(`{"type":"reasoning","id":"rs_1","encrypted_content":"opaque","summary":[]}`), json.RawMessage(`{"type":"message","id":"msg_1","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"done"}]}`)})
	disk := sanitizeHistoryMessagesForDisk(history)
	raw, err := json.Marshal(a.modelHistoryForStorage("protocol-session", history))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "opaque") || strings.Contains(string(raw), protectedModelStateField) {
		t.Fatal("secure-storage failure exposed model state")
	}
	restored, publish := a.modelHistoryFromStorage("protocol-session", raw, disk)
	if publish != nil || len(restored) != len(history) {
		t.Fatal("legacy fallback broken")
	}
}

func TestResponsesOutputCaptureOrdersCompletionEventsAndHandlesReusedIndex(t *testing.T) {
	t.Parallel()
	var capture responsesOutputCapture
	for _, raw := range []string{
		`{"output_index":2,"item":{"type":"function_call","id":"fc_1","call_id":"one"}}`,
		`{"output_index":0,"item":{"type":"reasoning","id":"rs_1","encrypted_content":"opaque","summary":[]}}`,
		`{"output_index":1,"item":{"type":"message","id":"msg_1","role":"assistant","phase":"commentary"}}`,
		`{"output_index":2,"item":{"type":"function_call","id":"fc_2","call_id":"two"}}`,
	} {
		capture.observe("response.output_item.done", []byte(raw))
	}
	output, _ := capture.indexedOutput()
	want := []string{"rs_1", "msg_1", "fc_1", "fc_2"}
	if len(output) != len(want) {
		t.Fatal("reused index merged separate items")
	}
	for i, raw := range output {
		var item struct{ ID string }
		_ = json.Unmarshal(raw, &item)
		if item.ID != want[i] {
			t.Fatalf("order[%d]=%s", i, item.ID)
		}
	}
}

func TestResponsesInterruptedBeforeTerminalCannotBecomeReplayState(t *testing.T) {
	t.Parallel()
	cfg := protocolConfig("https://mock.invalid/v1", apiFormatOpenAIResponses)
	a := &App{reasoningStash: newReasoningStash()}
	r, _, err := a.consumeOpenAIResponsesStream(cfg, buildOpenAIResponsesRequest(cfg, cfg.Model, nil, nil, nil), auditStream(`data: {"type":"response.output_text.delta","delta":"unfinished"}`+"\n\n", true), nil)
	if err == nil || r != nil || a.reasoningStash.get(reasoningReplayKey(cfg, cfg.Model)) != nil {
		t.Fatalf("interrupted stream accepted: %v %v", r, err)
	}
}

func TestResponsesCallIDsIndependentOfNativeReplay(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, terminal string
		scope, native  bool
	}{
		{"no-native-output", "response.completed", true, false},
		{"no-replay-scope", "response.completed", false, true},
		{"incomplete", "response.incomplete", true, true},
		{"legacy-ledger", "response.completed", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			items := []json.RawMessage{
				json.RawMessage(`{"type":"reasoning","id":"rs_duplicate","encrypted_content":"opaque","summary":[]}`),
				json.RawMessage(`{"type":"function_call","id":"fc_a","call_id":"shared","name":"read","arguments":"{}"}`),
				json.RawMessage(`{"type":"function_call","id":"fc_b","call_id":"shared","name":"read","arguments":"{}"}`),
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for i, item := range items {
					kind := "response.output_item.added"
					if tc.native {
						kind = "response.output_item.done"
					}
					raw, _ := json.Marshal(map[string]any{"type": kind, "output_index": i, "item": item})
					io.WriteString(w, "data: "+string(raw)+"\n\n")
				}
				io.WriteString(w, `data: {"type":"`+tc.terminal+`","response":{}}`+"\n\n")
			}))
			defer server.Close()
			cfg := protocolConfig(server.URL, apiFormatOpenAIResponses)
			if !tc.scope {
				cfg.responsesPromptCacheKey = ""
			}
			history := []openai.ChatCompletionMessage{
				{Role: "assistant", ToolCalls: []openai.ToolCall{{ID: "shared", Type: "function", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}}}},
				{Role: "tool", ToolCallID: "shared", Content: "previous result"},
			}
			r, err := a.streamOpenAIResponses(context.Background(), cfg, cfg.Model, history, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(r.ToolCalls) != 2 || r.ToolCalls[0].ID != "shared__2" || r.ToolCalls[1].ID != "shared__3" {
				t.Fatalf("call identities: %+v", r.ToolCalls)
			}
			if tc.native {
				p := a.reasoningStash.get(reasoningReplayKey(cfg, cfg.Model))
				if p == nil || len(p.turns) != 1 || !reflect.DeepEqual(p.turns[0].callIDs, []string{"shared__2", "shared__3"}) {
					t.Fatalf("legacy ledger uses stale ids: %+v", p)
				}
				if p.turns[0].responsesItems["shared__2"] != "fc_a" || p.turns[0].responsesItems["shared__3"] != "fc_b" {
					t.Fatalf("item pairing lost: %+v", p.turns[0].responsesItems)
				}
				if tc.scope && tc.terminal == "response.completed" {
					m := openai.ChatCompletionMessage{Role: "assistant", ToolCalls: r.ToolCalls}
					output := p.nativeResponses(1, m)
					if len(output) != 3 {
						t.Fatal("native replay missing after id normalization")
					}
					for i, id := range []string{"shared__2", "shared__3"} {
						var call struct {
							CallID string `json:"call_id"`
						}
						if json.Unmarshal(output[i+1], &call) != nil || call.CallID != id {
							t.Fatalf("native replay has stale call id: %s", output[i+1])
						}
					}
				}
			}
		})
	}
}

func TestProtectedHistoryOmitsImagesAndTransientToolResults(t *testing.T) {
	t.Parallel()
	a := newIsolatedChatTestApp(t)
	block, _ := aes.NewCipher(make([]byte, 32))
	gcm, _ := cipher.NewGCM(block)
	a.modelHistoryCodec = &modelHistoryCodec{protector: oauthTestProtector{gcm}}
	cfg := protocolConfig("https://provider.invalid", apiFormatOpenAIResponses)
	call := openai.ToolCall{ID: "call_image", Type: "function", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}}
	history := []openai.ChatCompletionMessage{
		{Role: "user", MultiContent: []openai.ChatMessagePart{
			{Type: openai.ChatMessagePartTypeText, Text: "look at image"},
			{Type: openai.ChatMessagePartTypeImageURL, ImageURL: &openai.ChatMessageImageURL{URL: "data:image/png;base64," + strings.Repeat("A", maxProtectedModelStateBytes)}},
		}},
		{Role: "assistant", ToolCalls: []openai.ToolCall{call}},
		{Role: "tool", ToolCallID: call.ID, Content: "real private tool evidence"},
	}
	a.captureResponsesOutput(cfg, cfg.Model, history[:1], &modelStreamResult{StopReason: "stop", ToolCalls: []openai.ToolCall{call}, responsesOutput: []json.RawMessage{json.RawMessage(`{"type":"function_call","id":"fc_image","call_id":"call_image","name":"read","arguments":"{}"}`)}})
	a.reasoningStash.recordToolStatus(openAIResponsesPromptCacheKey("protocol-session"), history[2], toolResult{OK: false})
	disk := sanitizeHistoryMessagesForDisk(history)
	raw, err := json.Marshal(a.modelHistoryForStorage("protocol-session", history))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), protectedModelStateField) {
		t.Fatal("image caused protected history fallback")
	}
	restored, publish := a.modelHistoryFromStorage("protocol-session", raw, disk)
	if publish == nil || len(restored) != 3 || restored[2].Content != toolResultPlaceholder || restored[2].ToolCallID != call.ID {
		t.Fatal("tool pairing/replay lost or transient output persisted")
	}
	a.reasoningStash.clearSession("protocol-session")
	publish()
	if !a.reasoningStash.toolStatuses(openAIResponsesPromptCacheKey("protocol-session"))[toolStatusIdentity(restored[2])] {
		t.Fatal("tool failure status was lost alongside protected replay state")
	}
	if len(restored[0].MultiContent) != 0 || !strings.Contains(restored[0].Content, "image attachment(s) omitted") {
		t.Fatal("image payload persisted")
	}
	if history[0].MultiContent[1].ImageURL.URL == "" {
		t.Fatal("in-memory image was modified")
	}
}

func TestProtectedRestartFiltersLegacyObservationsWithoutLosingPairing(t *testing.T) {
	t.Parallel()
	a := newIsolatedChatTestApp(t)
	block, _ := aes.NewCipher(make([]byte, 32))
	gcm, _ := cipher.NewGCM(block)
	protector := oauthTestProtector{gcm}
	a.modelHistoryCodec = &modelHistoryCodec{protector: protector}
	names := []string{"read", "remote_read", "command", "remote_run_command", "edit", "plan", "mcp__example"}
	history := []openai.ChatCompletionMessage{{Role: "user", Content: "task"}}
	for i, name := range names {
		id := fmt.Sprint("call-", i)
		history = append(history, openai.ChatCompletionMessage{Role: "assistant", ReasoningContent: "reasoning", ToolCalls: []openai.ToolCall{{ID: id, Type: "function", Function: openai.FunctionCall{Name: name, Arguments: `{"path":"main.go"}`}}}}, openai.ChatCompletionMessage{Role: "tool", ToolCallID: id, Content: fmt.Sprint("raw-observation-", i)})
	}
	// A reused call ID must be classified at its own chronological call, not
	// by a later call's tool name elsewhere in the same saved history.
	history = append(history, openai.ChatCompletionMessage{Role: "assistant", ToolCalls: []openai.ToolCall{{ID: "call-0", Type: "function", Function: openai.FunctionCall{Name: "plan", Arguments: "{}"}}}}, openai.ChatCompletionMessage{Role: "tool", ToolCallID: "call-0", Content: "latest plan"})
	disk := sanitizeHistoryMessagesForDisk(history)
	// Simulate the previous protected format, which still stored raw results.
	state := protectedModelState{Version: 1, Session: "legacy", DiskHash: modelHistoryHash(disk), History: history}
	plain, _ := json.Marshal(state)
	sealed, err := protector.Seal(plain)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(disk)
	var rows []map[string]json.RawMessage
	_ = json.Unmarshal(raw, &rows)
	rows[0][protectedModelStateField], _ = json.Marshal(sealed)
	raw, _ = json.Marshal(rows)
	restored, publish := a.modelHistoryFromStorage("legacy", raw, disk)
	if publish == nil || len(restored) != len(history) {
		t.Fatal("protected state rejected or message structure changed")
	}
	for i, name := range names {
		call, result := restored[i*2+1], restored[i*2+2]
		if len(call.ToolCalls) != 1 || call.ToolCalls[0].ID != result.ToolCallID || call.ToolCalls[0].Function.Arguments != history[i*2+1].ToolCalls[0].Function.Arguments || call.ReasoningContent != "reasoning" {
			t.Fatal("tool pairing, arguments or reasoning lost")
		}
		want := history[i*2+2].Content
		switch name {
		case "read", "remote_read", "command", "remote_run_command":
			want = toolResultPlaceholder
		}
		if result.Content != want {
			t.Fatalf("%s result=%q", name, result.Content)
		}
		if history[i*2+2].Content == toolResultPlaceholder {
			t.Fatal("in-memory evidence modified")
		}
	}
	if restored[len(restored)-1].Content != "latest plan" {
		t.Fatal("later non-transient result lost")
	}
	// Each protocol keeps one non-empty result for every retained call.
	chatJSON, err := json.Marshal(openai.ChatCompletionRequest{Model: "test", Messages: restored})
	if err != nil {
		t.Fatal(err)
	}
	var chat struct {
		Messages []openai.ChatCompletionMessage `json:"messages"`
	}
	if err := json.Unmarshal(chatJSON, &chat); err != nil {
		t.Fatal(err)
	}
	results := 0
	for _, m := range chat.Messages {
		if m.Role == "tool" && m.ToolCallID != "" && m.Content != "" {
			results++
		}
	}
	if results != len(names)+1 {
		t.Fatalf("Chat result pairing changed: %d", results)
	}
	_, input := buildOpenAIResponsesInput(restored, nil)
	results = 0
	for _, raw := range input {
		if item, ok := raw.(openai.ResponseFunctionCallOutput); ok && item.Type == "function_call_output" && item.CallID != "" && item.Output != "" {
			results++
		}
	}
	if results != len(names)+1 {
		t.Fatalf("Responses result pairing changed: %d", results)
	}
	_, anthropicMessages := buildAnthropicMessages(restored, nil, false)
	results = 0
	for _, m := range anthropicMessages {
		for _, block := range m.Content {
			if block.OfToolResult != nil && block.OfToolResult.ToolUseID != "" && len(block.OfToolResult.Content) > 0 {
				results++
			}
		}
	}
	if results != len(names)+1 {
		t.Fatalf("Anthropic result pairing changed: %d", results)
	}
}

func TestProtectedHistoryClassifiesRepeatedIDsByDeclarationOrder(t *testing.T) {
	t.Parallel()
	for _, names := range [][]string{{"read", "plan"}, {"plan", "read"}} {
		history := []openai.ChatCompletionMessage{{Role: "user", Content: "task"}, {Role: "assistant", ToolCalls: []openai.ToolCall{
			{ID: "same", Type: "function", Function: openai.FunctionCall{Name: names[0], Arguments: "{}"}},
			{ID: "same", Type: "function", Function: openai.FunctionCall{Name: names[1], Arguments: "{}"}},
		}}, {Role: "tool", ToolCallID: "same", Content: "first result"}, {Role: "tool", ToolCallID: "same", Content: "second result"}}
		protected := sanitizeHistoryMessagesFor(history, historyProfileProtected)
		if len(protected) != len(history) || len(protected[1].ToolCalls) != 2 {
			t.Fatal("paired repeated IDs changed")
		}
		for i, name := range names {
			want := history[i+2].Content
			if name == "read" {
				want = toolResultPlaceholder
			}
			if protected[i+2].Content != want {
				t.Fatalf("%v result %d misclassified: %q", names, i, protected[i+2].Content)
			}
		}
	}
	// Filtered empty messages do not close the preceding tool turn during
	// pairing repair, and must not erase its persistence classification either.
	history := []openai.ChatCompletionMessage{{Role: "user", Content: "task"}, {Role: "assistant", ToolCalls: []openai.ToolCall{
		{ID: "read", Type: "function", Function: openai.FunctionCall{Name: "read", Arguments: "{}"}},
	}}, {Role: "assistant"}, {Role: "user"}, {Role: "tool", ToolCallID: "read", Content: "raw result"}}
	protected := sanitizeHistoryMessagesFor(history, historyProfileProtected)
	if len(protected) != 3 || protected[2].Content != toolResultPlaceholder {
		t.Fatal("filtered empty messages lost the read result classification")
	}
}

func TestResponsesSparseOutputIndexesDoNotDuplicateCalls(t *testing.T) {
	t.Parallel()
	a := newIsolatedChatTestApp(t)
	cfg := protocolConfig("https://mock.invalid", apiFormatOpenAIResponses)
	wire := ""
	for _, event := range []string{
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_missing_done","role":"assistant"}}`,
		`{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","call_id":"one_call","name":"command","arguments":"{}"}}`,
		`{"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","call_id":"one_call","name":"command","arguments":"{}"}}`,
		`{"type":"response.completed","response":{}}`,
	} {
		wire += "data: " + event + "\n\n"
	}
	r, _, err := a.consumeOpenAIResponsesStream(cfg, buildOpenAIResponsesRequest(cfg, cfg.Model, nil, nil, nil), auditStream(wire, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.ToolCalls) != 1 || r.ToolCalls[0].ID != "one_call" {
		t.Fatalf("sparse output duplicated a side-effecting call: %+v", r.ToolCalls)
	}
}

func TestProtectedReplayRebasesOnlyUnchangedTurns(t *testing.T) {
	t.Parallel()
	call := func(name, args string) openai.ToolCall {
		return openai.ToolCall{ID: "bad_call", Type: "function", Function: openai.FunctionCall{Name: name, Arguments: args}}
	}
	for _, tc := range []struct {
		name       string
		message    openai.ChatCompletionMessage
		withResult bool
	}{
		{"reasoning-only", openai.ChatCompletionMessage{Role: "assistant", ReasoningContent: "unfinished reasoning"}, false},
		{"dangling", openai.ChatCompletionMessage{Role: "assistant", ToolCalls: []openai.ToolCall{call("read", "{}")}}, false},
		{"concatenated-name", openai.ChatCompletionMessage{Role: "assistant", Content: "same", ToolCalls: []openai.ToolCall{call("readedit", "{}")}}, true},
		{"truncated-arguments", openai.ChatCompletionMessage{Role: "assistant", Content: "same", ToolCalls: []openai.ToolCall{call("read", `{"path":`)}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			block, _ := aes.NewCipher(make([]byte, 32))
			gcm, _ := cipher.NewGCM(block)
			protector := oauthTestProtector{gcm}
			a.modelHistoryCodec = &modelHistoryCodec{protector: protector}
			cfg := protocolConfig("https://mock.invalid", apiFormatOpenAIResponses)
			history := []openai.ChatCompletionMessage{{Role: "user", Content: "start"}}
			appendAnswer := func(id string) {
				raw := json.RawMessage(`{"type":"message","id":"` + id + `","role":"assistant","phase":"final_answer","content":[{"type":"output_text","text":"same"}]}`)
				a.captureResponsesOutput(cfg, cfg.Model, history, &modelStreamResult{Content: "same", StopReason: "stop", responsesOutput: []json.RawMessage{raw}})
				history = append(history, openai.ChatCompletionMessage{Role: "assistant", Content: "same"})
			}
			appendAnswer("msg_first")
			// Give the malformed turn its own native state; it must never be
			// restored after its call projection changes during hygiene.
			if len(tc.message.ToolCalls) > 0 {
				c := tc.message.ToolCalls[0]
				item, _ := json.Marshal(map[string]any{"type": "function_call", "id": "fc_bad", "call_id": c.ID, "name": c.Function.Name, "arguments": c.Function.Arguments})
				a.captureResponsesOutput(cfg, cfg.Model, history, &modelStreamResult{Content: tc.message.Content, ToolCalls: tc.message.ToolCalls, StopReason: "stop", responsesOutput: []json.RawMessage{item}})
			}
			history = append(history, tc.message)
			if tc.withResult {
				history = append(history, openai.ChatCompletionMessage{Role: "tool", ToolCallID: "bad_call", Content: "old result"})
			}
			history = append(history, openai.ChatCompletionMessage{Role: "user", Content: "continue"})
			appendAnswer("msg_last")
			// Another identical answer catches ordinal collisions: retaining an
			// old key could otherwise attach msg_last to this later answer.
			appendAnswer("msg_tail")
			disk := sanitizeHistoryMessagesForDisk(history)
			raw, err := json.Marshal(a.modelHistoryForStorage("protocol-session", history))
			if err != nil {
				t.Fatal(err)
			}
			b := newIsolatedChatTestApp(t)
			b.modelHistoryCodec = &modelHistoryCodec{protector: protector}
			restored, publish := b.modelHistoryFromStorage("protocol-session", raw, disk)
			if publish == nil {
				t.Fatal("cleaning a preceding turn discarded all replay")
			}
			publish()
			p := b.reasoningStash.get(reasoningReplayKey(cfg, cfg.Model))
			ordinal := 0
			var found []string
			for _, m := range restored {
				if m.Role != "assistant" {
					continue
				}
				output := p.nativeResponses(ordinal, m)
				ordinal++
				if len(output) == 0 {
					continue
				}
				var item struct{ ID string }
				if json.Unmarshal(output[0], &item) != nil {
					t.Fatal("invalid native item")
				}
				found = append(found, item.ID)
			}
			if !reflect.DeepEqual(found, []string{"msg_first", "msg_last", "msg_tail"}) {
				t.Fatalf("replay lost, mispaired, or resurrected a removed call: %v", found)
			}
		})
	}
}

// Even a fully parsed tool call is only a preview until a terminal event.
// Conversely a broken HTTP tail must not force regeneration after completion.
func TestModelStreamToolCallsAtInterruptedTransport(t *testing.T) {
	const anthropicPrefix = "event: content_block_start\ndata: " + `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"seen"}}` + "\n\n" +
		"event: content_block_stop\ndata: " + `{"type":"content_block_stop","index":0}` + "\n\n" +
		"event: content_block_start\ndata: " + `{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call_1","name":"read","input":{}}}` + "\n\n" +
		"event: content_block_stop\ndata: " + `{"type":"content_block_stop","index":1}` + "\n\n"
	const reason = "event: message_delta\ndata: " + `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":12}}` + "\n\n"
	const stop = "event: message_stop\ndata: " + `{"type":"message_stop"}` + "\n\n"
	const failure = "event: error\ndata: " + `{"type":"error","error":{"type":"api_error","message":"failed"}}` + "\n\n"
	for _, tc := range []struct {
		name, format, frames string
		completed            bool
	}{
		{"chat", apiFormatOpenAIChat, sseChatChunk("seen") + sseChatToolCallChunk("call_1", "read", "{}"), false},
		{"responses", apiFormatOpenAIResponses, `data: {"type":"response.output_text.delta","delta":"seen"}` + "\n\n" +
			`data: {"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"read","arguments":"{}"}}` + "\n\n", false},
		{"anthropic", apiFormatAnthropicMessages, anthropicPrefix, false},
		{"anthropic_error_before_stop", apiFormatAnthropicMessages, anthropicPrefix + reason + failure, false},
		{"anthropic_after_stop", apiFormatAnthropicMessages, anthropicPrefix + reason + stop, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				w.Header().Set("Content-Length", fmt.Sprint(len(tc.frames)+1)) // transport returns unexpected EOF
				io.WriteString(w, tc.frames)
			}))
			defer server.Close()
			a := newIsolatedChatTestApp(t)
			cfg := protocolConfig(server.URL, tc.format)
			cfg.Workspace = a.config.Workspace
			var visible strings.Builder
			preview := false
			r, err := a.streamModelResponse(t.Context(), cfg, cfg.Model, nil, nil, func(e modelStreamEvent) {
				visible.WriteString(e.ContentDelta)
				preview = preview || len(e.ToolCalls) > 0
			})
			if visible.String() != "seen" || !preview || requests.Load() != 1 {
				t.Fatalf("visible=%q preview=%v requests=%d, err=%v", visible.String(), preview, requests.Load(), err)
			}
			if !tc.completed {
				if err == nil || r != nil {
					t.Fatalf("interrupted stream returned executable data: %+v err=%v", r, err)
				}
			} else if err != nil || r == nil || r.Content != "seen" || len(r.ToolCalls) != 1 || r.ToolCalls[0].ID != "call_1" || r.Usage == nil || r.Usage.CompletionTokens != 12 {
				t.Fatalf("terminal result lost: %+v err=%v", r, err)
			}
		})
	}
}

func TestResponsesFinalImageEventsDoNotRepeat(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg := protocolConfig("https://mock.invalid/v1", apiFormatOpenAIResponses)
	wire := ""
	for _, event := range []string{
		`{"type":"response.image_generation_call.partial_image","item_id":"img_a","partial_image_b64":"YQ=="}`,
		`{"type":"response.image_generation_call.partial_image","item_id":"img_a","partial_image_b64":"YQ=="}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"image_generation_call","id":"img_a","result":"YQ=="}}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"type":"image_generation_call","id":"img_b","result":"Yg=="}}`,
		`{"type":"response.image_generation_call.partial_image","item_id":"img_a","partial_image_b64":"Yw=="}`,
		`{"type":"response.completed","response":{"output":[{"type":"image_generation_call","id":"img_a","result":"YQ=="},{"type":"image_generation_call","id":"img_b","result":"Yw=="},{"type":"image_generation_call","id":"img_c","result":"YQ=="}]}}`,
	} {
		wire += "data: " + event + "\n\n"
	}
	var emitted []modelImage
	r, _, err := a.consumeOpenAIResponsesStream(cfg, buildOpenAIResponsesRequest(cfg, cfg.Model, nil, nil, nil), auditStream(wire, false), func(e modelStreamEvent) {
		if e.Image != nil {
			emitted = append(emitted, *e.Image)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	image := func(id, data string, partial bool) modelImage {
		return modelImage{ID: id, DataURL: "data:image/png;base64," + data, MimeType: "image/png", Partial: partial}
	}
	want := []modelImage{
		image("img_a", "YQ==", true), image("img_a", "YQ==", true), image("img_a", "YQ==", false),
		image("img_b", "Yg==", false), image("img_b", "Yw==", false), image("img_c", "YQ==", false),
	}
	if !reflect.DeepEqual(emitted, want) {
		t.Fatalf("image events = %+v, want %+v", emitted, want)
	}
	want = []modelImage{want[2], want[4], want[5]}
	if !reflect.DeepEqual(r.Images, want) {
		t.Fatalf("final images = %+v, want %+v", r.Images, want)
	}
}

func TestAgentTurnKeepsArchiveSeparateFromAutomaticBudgetAndUserText(t *testing.T) {
	h := newSubagentReportHarness(t, subagentTextReply("ok"))
	a := newIsolatedChatTestApp(t)
	cfg := subagentReportBaseConfig(h.server.URL, a.config.Workspace)
	archive := encodeFastCompactHistory([]fastCompactEntry{{Role: "assistant", Content: strings.Repeat("x", AutomaticContextBudgetBytes)}})
	question := fastCompactHistoryMarker + "[]"
	records := []openai.ChatCompletionMessage{{Role: "system", Content: "rules"}, newRequestContextMessage("background"), archive, {Role: "user", Content: question}}
	if _, err := a.streamAgentTurn(t.Context(), cfg, records, nil, nil); err != nil {
		t.Fatal(err)
	}
	sent := h.recorded()
	if len(sent) != 1 || len(sent[0].Messages) != 2 {
		t.Fatal("expected system plus one question")
	}
	wire := sent[0].Messages
	if wire[0].Role != "system" || !strings.Contains(wire[0].Content, archive.Content) || strings.Contains(wire[0].Content, question) || wire[1].Role != "user" || wire[1].Content != question {
		t.Fatal("the archive must stay in the reference section and user-supplied markers must stay in the question")
	}
}

func TestAgentTurnPreservesQueuedImagesAndPreviousUsage(t *testing.T) {
	status := completedTurnNotice(time.Unix(10, 0), 100, 1, &modelRunUsageTotals{calls: 1, input: 12, output: 3})
	records := []openai.ChatCompletionMessage{{Role: "user", Content: "first"}, {Role: "assistant", Content: "answer"}, status}
	if got := buildModelMessages(records); len(got) != 2 {
		t.Fatal("a completed turn cannot create a standalone user message")
	}
	for _, s := range []string{"a", "b"} {
		records = appendUserMessageWithAttachments(records, s, []AttachmentInput{{Name: s + ".png", Kind: "image", DataURL: "data:image/png;base64," + s + "A=="}})
	}
	before := cloneChatMessages(records)
	wire := buildModelMessages(records)
	if len(wire) != 3 || wire[2].Role != "user" || !reflect.DeepEqual(records, before) {
		t.Fatal("queued input changed history or produced extra turns")
	}
	parts := wire[2].MultiContent
	if len(parts) != 5 || parts[0].Text != records[3].MultiContent[0].Text || parts[2].Text != records[4].MultiContent[0].Text || parts[4].Text != status.Content || !reflect.DeepEqual(parts[1], records[3].MultiContent[1]) || !reflect.DeepEqual(parts[3], records[4].MultiContent[1]) {
		t.Fatal("expected both text/image pairs in order, followed by previous usage")
	}
}
