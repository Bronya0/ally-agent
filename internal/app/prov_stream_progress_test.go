// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	legacyopenai "github.com/sashabaranov/go-openai"
)

func TestHeadlessPollIncludesModelReasoning(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"mixed","choices":[{"index":0,"delta":{"reasoning_content":"思考","content":"answer"}}]}`+"\n\n")
		fmt.Fprint(w, sseChatFinishChunk("stop"), `data: {"choices":[],"usage":{"prompt_tokens":100,"completion_tokens":20,"prompt_tokens_details":{"cached_tokens":70}}}`+"\n\n", sseDone)
	}))
	defer server.Close()
	a := newIsolatedChatTestApp(t)
	cfg := a.config
	cfg.APIFormat, cfg.BaseURL, cfg.APIKey, cfg.Model = apiFormatOpenAIChat, server.URL, "test", "test-model"
	sink, err := newNetworkEventSink("127.0.0.1:0", "secret", 200)
	if err != nil {
		t.Fatal(err)
	}
	a.events = sink
	if err := a.SaveSessionIndex(SessionIndexEntry{ID: "session-1", Workspace: cfg.Workspace}); err != nil {
		t.Fatal(err)
	}
	a.runChat(t.Context(), "run-1", ChatRequest{SessionID: "session-1", Message: "hi"}, cfg)
	usageRec, usagePayload := apiRequest(t, a.apiMux(), http.MethodGet, "/api/v1/sessions/session-1/usage?runId=run-1", "", "")
	usageData := apiRequireOK(t, usageRec, usagePayload)
	usage := usageData["runUsage"].(map[string]any)
	if usage["inputTokens"] != float64(100) || usage["outputTokens"] != float64(20) || usage["cacheHitTokens"] != float64(70) {
		t.Fatalf("run usage was not attributed: %v", usage)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/events/poll?since=0", nil)
	req.Header.Set("Authorization", "Bearer secret")
	a.headlessHandler("secret", sink).ServeHTTP(rec, req)
	var result struct {
		Events []networkEvent `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("poll: status=%d body=%s error=%v", rec.Code, rec.Body, err)
	}
	for _, event := range result.Events {
		if event.Name != runStreamEvent {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload["reasoning"] == "思考" && payload["content"] == "answer" && payload["sessionId"] == "session-1" && payload["runId"] == "run-1" {
			return
		}
	}
	t.Fatalf("reasoning event missing: %s", rec.Body)
}

// TestOpenAIChatStreamEmitsToolStartDuringStreaming reproduces the reported
// "tool cards jump straight to completed" regression at the adapter level:
// while tool-call arguments stream in gradually, the frontend must receive
// tool:start (and subsequent tool:update events) BEFORE the stream ends, so
// the running card ("Creating"/"Editing") is visible during argument
// streaming — not only after tool:result lands.
func TestOpenAIChatStreamEmitsToolStartDuringStreaming(t *testing.T) {
	t.Parallel()
	const argsPayload = `{"path":"/tmp/demo.txt","content":"line1\nline2\nline3\n"}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)

		chunk := func(payload string) {
			fmt.Fprintf(w, "data: %s\n\n", payload)
			flusher.Flush()
		}
		chunk(`{"id":"1","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"create","arguments":""}}]}}]}`)
		// Stream the arguments in small deltas with real delays, the way a
		// provider streams tokens. The card must appear mid-stream.
		for i := 0; i < len(argsPayload); i += 8 {
			end := i + 8
			if end > len(argsPayload) {
				end = len(argsPayload)
			}
			time.Sleep(5 * time.Millisecond)
			chunk(fmt.Sprintf(`{"id":"1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":%q}}]}}]}`, argsPayload[i:end]))
		}
		chunk(`{"id":"1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)
		chunk(`{"id":"1","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer server.Close()

	a := newIsolatedTestApp(t)
	cfg := ConfigState{
		APIFormat: apiFormatOpenAIChat,
		BaseURL:   server.URL,
		APIKey:    "test",
		Model:     "test-model",
		MaxTokens: 1024,
	}

	var events []string
	var argsAtStart string
	toolProgress := newToolCallProgressTracker()
	_, err := a.streamModelResponse(context.Background(), cfg, "test-model", nil, nil, func(event modelStreamEvent) {
		if event.ToolCalls != nil {
			for _, ev := range toolProgress.events("run-1", "sess-1", "0", event.ToolCalls, nil) {
				if ev.Name == "tool:start" {
					if s, ok := ev.Payload["args"].(string); ok {
						argsAtStart = s
					}
				}
				events = append(events, ev.Name)
			}
		}
	})
	if err != nil {
		t.Fatalf("streamModelResponse failed: %v", err)
	}
	// After the provider returns, runChat force-flushes the final state.
	for _, ev := range toolProgress.forceEvents("run-1", "sess-1", "0", []legacyopenai.ToolCall{{
		ID:   "call_1",
		Type: legacyopenai.ToolTypeFunction,
		Function: legacyopenai.FunctionCall{
			Name:      "create",
			Arguments: argsPayload,
		},
	}}, nil) {
		events = append(events, ev.Name)
	}

	if len(events) == 0 || events[0] != "tool:start" {
		t.Fatalf("expected first progress event to be tool:start during streaming, got %v", events)
	}
	// The tool:start must be emitted with only partial args (mid-stream), not
	// the full payload — proving it fires while arguments are still streaming.
	if argsAtStart == argsPayload {
		t.Fatalf("tool:start carried the complete arguments (%q); it should arrive mid-stream with partial args", argsAtStart)
	}
	updateCount := 0
	for _, e := range events {
		if e == "tool:update" {
			updateCount++
		}
	}
	if updateCount < 1 {
		t.Fatalf("expected at least one tool:update during streaming, got events %v", events)
	}
}

func TestRunChatKeepsMixedReasoningAndContentTogether(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"mixed","choices":[{"index":0,"delta":{"reasoning_content":"tail","content":"answer"}}]}`+"\n\n")
		fmt.Fprint(w, sseChatFinishChunk("stop"), sseDone)
	}))
	defer server.Close()

	a := newIsolatedChatTestApp(t)
	cfg := a.config
	cfg.APIFormat = apiFormatOpenAIChat
	cfg.BaseURL = server.URL
	cfg.APIKey = "test"
	cfg.Model = "test-model"
	var deltas []map[string]any
	var terminal string
	a.events = nativeEventSink{send: func(name string, payload any) {
		if name == runStreamEvent {
			deltas = append(deltas, payload.(map[string]any))
		}
		if name == "run:done" || name == "run:error" {
			terminal = name
		}
	}}
	a.runChat(t.Context(), "mixed-run", ChatRequest{SessionID: "mixed-session", Message: "hi"}, cfg)
	if terminal != "run:done" {
		t.Fatalf("run ended with %q, want run:done", terminal)
	}
	if len(deltas) != 1 || deltas[0]["content"] != "answer" || deltas[0]["reasoningLen"] != len("tail") {
		t.Fatalf("mixed chunk must not emit thinking after its answer: %#v", deltas)
	}
	history := a.histories["mixed-session"]
	if n := len(history); n < 2 || !isRunStatusNotice(history[n-1]) {
		t.Fatal("missing the run completion notice")
	}
	last := history[len(history)-2]
	if last.Content != "answer" || last.ReasoningContent != "tail" {
		t.Fatalf("mixed chunk lost model history: %+v", last)
	}
}
