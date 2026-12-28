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
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRunStreamEmitterUsesHostPayload(t *testing.T) {
	for _, headless := range []bool{false, true} {
		sink, err := newNetworkEventSink("127.0.0.1:0", "", 8)
		if err != nil {
			t.Fatal(err)
		}
		a := &App{events: sink}
		if !headless {
			// Capture the native payload through the same JSON boundary.
			a.events = nativeEventSink{send: sink.Emit}
		}
		emitter := a.runStreamEmitter("run", "session")
		emitter.add("", "思考")
		emitter.flush()
		events, _ := sink.ring.since(0)
		if len(events) != 1 || events[0].Name != "run:stream" {
			t.Fatalf("headless=%v: unexpected events: %+v", headless, events)
		}
		var payload struct {
			RunID, SessionID string
			ReasoningLen     int
			Reasoning        *string
		}
		if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.RunID != "run" || payload.SessionID != "session" || payload.ReasoningLen != len("思考") {
			t.Fatalf("headless=%v: lost routing or reasoning length: %+v", headless, payload)
		}
		if headless && (payload.Reasoning == nil || *payload.Reasoning != "思考") || !headless && payload.Reasoning != nil {
			t.Fatalf("headless=%v: incorrect reasoning payload: %s", headless, events[0].Payload)
		}
	}
}

func TestNativeThinkingPreviewTracksLivePreference(t *testing.T) {
	var payload map[string]any
	a := &App{events: nativeEventSink{send: func(_ string, value any) { payload = value.(map[string]any) }}}
	emitter := a.runStreamEmitter("run", "session")
	a.SetNativeThinkingPreview(true)
	text := strings.Repeat("中", 100) + "文"
	emitter.add("", text)
	emitter.flush()
	tail, _ := payload["reasoningPreview"].(string)
	if tail == "" || !strings.HasSuffix(text, tail) || len(tail) > 256 || payload["reasoningLen"] != len(text) || payload["reasoning"] != nil {
		t.Fatalf("expected a bounded UTF-8 tail and full byte count, got %v", payload)
	}
	emitter.add("answer", text)
	emitter.flush()
	if payload["content"] != "answer" || payload["reasoningPreview"] != nil {
		t.Fatalf("answer retained thinking preview: %v", payload)
	}
	a.SetNativeThinkingPreview(false)
	emitter.add("", "next")
	emitter.finish()
	if payload["reasoningPreview"] != nil || payload["reasoningLen"] != len("next") {
		t.Fatalf("preview remained enabled: %v", payload)
	}
}

func TestNetworkToolErrorPreservesMcpLogDetails(t *testing.T) {
	for _, tc := range []struct {
		name, event, fragment string
		omitPreview           bool
	}{
		{"preview", "tool:error", "普通错误\n", false},
		{"escaped preview exceeds wire budget", "sub:tool:error", "<>&", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink, err := newNetworkEventSink("127.0.0.1:0", "", 8)
			if err != nil {
				t.Fatal(err)
			}
			text := strings.Repeat(tc.fragment, maxModelToolOutput)
			result := toolErrorResult(retainToolTextError(t.TempDir(), codedToolError("E_MCP_CALL", errors.New(text))))
			logInfo, ok := result.Details.(toolTextLogInfo)
			if !ok || logInfo.OutputFilePath == "" {
				t.Fatal("fixture did not retain an error log")
			}
			a := &App{events: sink}
			a.emitToolError(tc.event, map[string]any{"sessionId": "session", "toolCallId": "call"}, result)
			events, _ := sink.ring.since(0)
			if len(events) != 1 || events[0].Name != tc.event || len(events[0].Payload) > maxNetworkPayloadBytes {
				t.Fatal("missing error event or its payload exceeded the bound")
			}
			var payload struct {
				SessionID, ToolCallID, Error, ErrorCode string
				Outcome                                 toolOutcomeState
				Details                                 toolTextLogInfo
				Truncated                               bool
			}
			if err := json.Unmarshal(events[0].Payload, &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Details != logInfo || payload.SessionID != "session" || payload.ToolCallID != "call" || payload.ErrorCode != "E_MCP_CALL" || payload.Outcome != toolFailed {
				t.Fatal("event lost the log path, routing, or failure status")
			}
			if payload.Truncated != tc.omitPreview || (payload.Error == "") != tc.omitPreview {
				t.Fatal("only an over-budget preview should be omitted")
			}
		})
	}
}

// ---- eventRing ----

func TestEventRingAddAndSince(t *testing.T) {
	r := newEventRing(3)
	for i := 0; i < 5; i++ {
		r.add(networkEvent{Name: "e", Payload: json.RawMessage(`{}`), TS: time.Now()})
	}
	// 超过容量：旧事件被覆盖，序号仍单调。
	ev, next := r.since(0)
	if len(ev) != 3 {
		t.Fatalf("since(0) = %d events, want 3", len(ev))
	}
	if ev[0].Seq != 2 || ev[2].Seq != 4 {
		t.Fatalf("seq order wrong: %d..%d", ev[0].Seq, ev[2].Seq)
	}
	if next != 5 {
		t.Fatalf("next = %d, want 5", next)
	}
	// since(3) 返回 seq 3、4（>= 3）。
	ev, _ = r.since(3)
	if len(ev) != 2 || ev[0].Seq != 3 || ev[1].Seq != 4 {
		t.Fatalf("since(3) = %+v, want [seq3 seq4]", ev)
	}
	// 空 / 最新 seq。
	ev, next = r.since(5)
	if len(ev) != 0 || next != 5 {
		t.Fatalf("since(5) = %v/%d, want empty/5", ev, next)
	}
}

func TestNewNetworkEventSinkRejectsNonLoopbackWithoutToken(t *testing.T) {
	// 非回环地址必须带 token（fail closed）。
	if _, err := newNetworkEventSink("0.0.0.0:39876", "", 10); err == nil {
		t.Fatal("expected error for non-loopback without token")
	}
	if _, err := newNetworkEventSink("127.0.0.1:0", "", 10); err != nil {
		t.Fatalf("loopback without token should be allowed: %v", err)
	}
	// 空 host 会绑定所有网卡（net.Listen 通配），必须按非回环处理（fail-closed）。
	if _, err := newNetworkEventSink(":39876", "", 10); err == nil {
		t.Fatal("expected error for empty-host address without token")
	}
	if _, err := newNetworkEventSink("0.0.0.0:39876", "secret", 10); err != nil {
		t.Fatalf("non-loopback with token should be allowed: %v", err)
	}
}

func TestNetworkEventSinkPollAndAuth(t *testing.T) {
	s, err := newNetworkEventSink("127.0.0.1:0", "tok123", 10)
	if err != nil {
		t.Fatal(err)
	}
	a := &App{events: s}
	a.emit("run:start", map[string]any{"a": 1})
	a.emit("tool:result", map[string]any{"b": 2})
	for _, token := range []string{"", "tok123"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/events/poll?since=0", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		s.handlePoll(w, req)
		if token == "" {
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("without token: %d", w.Code)
			}
			continue
		}
		var body struct {
			Events []networkEvent `json:"events"`
			Next   uint64         `json:"next"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if w.Code != http.StatusOK || len(body.Events) != 2 || body.Next != 2 || body.Events[0].Name != "run:start" || body.Events[1].Name != "tool:result" {
			t.Fatalf("poll: %d %+v", w.Code, body)
		}
	}
}

// 大 payload 截断后必须是合法 JSON（不能切断 UTF-8/token 毒化 ring）。
func TestNetworkEventSinkTruncatesLargePayloadToValidJSON(t *testing.T) {
	s, err := newNetworkEventSink("127.0.0.1:0", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("a", maxNetworkPayloadBytes*2)
	s.Emit("tool:result", map[string]any{"sessionId": "session", "runId": "run", "toolCallId": "call", "output": big})
	ev, _ := s.ring.since(0)
	if len(ev) != 1 {
		t.Fatalf("ring has %d events, want 1", len(ev))
	}
	if len(ev[0].Payload) > maxNetworkPayloadBytes {
		t.Fatalf("payload not truncated: %d bytes", len(ev[0].Payload))
	}
	if !json.Valid(ev[0].Payload) {
		t.Fatalf("payload is invalid JSON after truncation: %s", string(ev[0].Payload[:min(120, len(ev[0].Payload))]))
	}
	// 截断哨兵：超大 payload 被替换为合法标记，客户端可感知。
	var probe map[string]any
	if err := json.Unmarshal(ev[0].Payload, &probe); err != nil {
		t.Fatalf("truncated payload unmarshal: %v", err)
	}
	if probe["truncated"] != true {
		t.Fatalf("expected truncated marker, got %v", probe)
	}
	if probe["sessionId"] != "session" || probe["runId"] != "run" || probe["toolCallId"] != "call" {
		t.Fatalf("truncated event lost its routing identity: %v", probe)
	}
}

func TestNetworkEventSinkKeepsLargeSubagentTerminalIdentity(t *testing.T) {
	for _, tc := range []struct {
		event, status string
		err           error
	}{
		{"sub:done", "completed", nil},
		{"sub:error", "failed", errors.New("worker failed")},
	} {
		t.Run(tc.event, func(t *testing.T) {
			s, err := newNetworkEventSink("127.0.0.1:0", "", 8)
			if err != nil {
				t.Fatal(err)
			}
			a := &App{events: s}
			g := newDelegateGroup()
			g.active = 1
			r := &SubagentRun{ID: "a1", SessionID: "parent", control: &delegateControl{group: g}}
			// The full report appears twice (summary and exchange) on the original event.
			report := strings.Repeat("review detail ", 2600)
			_, _ = a.finishDelegate(t.Context(), r, &AgentDelegateResult{Status: tc.status, Summary: report}, tc.err)

			// Poll and SSE both consume the same serialized event ring.
			res := httptest.NewRecorder()
			s.handlePoll(res, httptest.NewRequest(http.MethodGet, "/poll?since=0", nil))
			var body struct {
				Events []networkEvent `json:"events"`
			}
			if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || res.Code != http.StatusOK {
				t.Fatalf("poll status=%d, error=%v", res.Code, err)
			}
			if len(body.Events) != 1 || body.Events[0].Name != tc.event {
				t.Fatalf("unexpected event list: %+v", body.Events)
			}
			payload := body.Events[0].Payload
			var got map[string]any
			if err := json.Unmarshal(payload, &got); err != nil || len(payload) > maxNetworkPayloadBytes {
				t.Fatalf("invalid or oversized event: length=%d, error=%v", len(payload), err)
			}
			if got["truncated"] != true || got["id"] != "a1" || got["sessionId"] != "parent" || got["status"] != tc.status {
				t.Fatalf("terminal event lost its child identity: %v", got)
			}
			if got["summary"] != nil || got["exchange"] != nil || r.Summary != report {
				t.Fatal("network truncation must omit large fields without losing the stored report")
			}
		})
	}
}

// Cover the history replay and the first live event through the real handler,
// without binding TCP ports or sleeping for a guessed subscription delay.
func TestNetworkEventSinkSSEStreamsAndHistory(t *testing.T) {
	for _, replay := range []bool{false, true} {
		s, err := newNetworkEventSink("127.0.0.1:0", "", 10)
		if err != nil {
			t.Fatal(err)
		}
		if replay {
			s.Emit("run:start", nil)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		w := &sseEventRecorder{ResponseRecorder: httptest.NewRecorder(), cancel: cancel}
		done := make(chan struct{})
		go func() {
			defer close(done)
			s.handleSSE(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/events", nil))
		}()
		ticker := time.NewTicker(time.Millisecond)
		subscribed := false
		for !subscribed && ctx.Err() == nil {
			s.mu.Lock()
			subscribed = len(s.subs) != 0
			s.mu.Unlock()
			if !subscribed {
				select {
				case <-ticker.C:
				case <-ctx.Done():
				}
			}
		}
		ticker.Stop()
		if subscribed {
			s.Emit("run:stream", nil)
		} else {
			cancel()
		}
		<-done
		cancel()
		if !subscribed || !strings.Contains(w.Body.String(), "event: run:stream") || (replay && !strings.Contains(w.Body.String(), "event: run:start")) {
			t.Fatalf("replay=%v response=%q", replay, w.Body.String())
		}
	}
}

type sseEventRecorder struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w *sseEventRecorder) Flush() {
	w.ResponseRecorder.Flush()
	if strings.Contains(w.Body.String(), "event: run:stream") {
		w.cancel()
	}
}

type sseFlushFixture struct {
	*httptest.ResponseRecorder
	steps       []string
	flushes     int
	failAt      int
	legacyFlush bool
}

func (w *sseFlushFixture) SetWriteDeadline(deadline time.Time) error {
	step := "arm"
	if deadline.IsZero() {
		step = "clear"
	}
	w.steps = append(w.steps, step)
	return nil
}

func (w *sseFlushFixture) Flush() {
	w.legacyFlush = true
}

func (w *sseFlushFixture) FlushError() error {
	w.steps = append(w.steps, "flush")
	w.flushes++
	if w.flushes == w.failAt {
		return io.ErrClosedPipe
	}
	return nil
}

func TestNetworkEventSinkSSEFlushFailureReleasesStream(t *testing.T) {
	for _, tc := range []struct {
		name   string
		failAt int
		steps  []string
	}{
		{"headers", 1, []string{"arm", "flush", "clear"}},
		{"replay", 2, []string{"arm", "flush", "clear", "arm", "clear", "arm", "flush", "clear"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := newNetworkEventSink("127.0.0.1:0", "", 10)
			if err != nil {
				t.Fatal(err)
			}
			s.Emit("run:start", nil)
			w := &sseFlushFixture{ResponseRecorder: httptest.NewRecorder(), failAt: tc.failAt}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			s.handleSSE(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/events", nil))
			if ctx.Err() != nil || w.legacyFlush || !slices.Equal(w.steps, tc.steps) {
				t.Fatalf("stream did not stop on flush failure with cleared deadline: ctx=%v, legacy=%v, got %v, want %v", ctx.Err(), w.legacyFlush, w.steps, tc.steps)
			}
			if s.sses != 0 || len(s.subs) != 0 {
				t.Fatalf("failed stream leaked connection or subscriber: connections=%d subscribers=%d", s.sses, len(s.subs))
			}
		})
	}
}

// SSE connection admission is checked by the live handler before subscribing.
func TestNetworkEventSinkSSEConnectionLimit(t *testing.T) {
	s, err := newNetworkEventSink("127.0.0.1:0", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	s.sses = maxSSEConnections
	w := httptest.NewRecorder()
	s.handleSSE(w, httptest.NewRequest(http.MethodGet, "/api/v1/events", nil))
	if w.Code != http.StatusServiceUnavailable || len(s.subs) != 0 {
		t.Fatalf("status=%d subscriptions=%d", w.Code, len(s.subs))
	}
}

// 订阅者 channel 满时 Emit 必须丢弃新事件而非阻塞（fire-and-forget 核心保证）。
func TestNetworkEventSinkEmitDoesNotBlockWhenSubscriberFull(t *testing.T) {
	s, err := newNetworkEventSink("127.0.0.1:0", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	sub := s.subscribe()
	for i := 0; i < subscriberQueueSize; i++ {
		sub.ch <- networkEvent{Name: "x"}
	}
	// 填满后再 Emit：必须在有限时间内返回（不阻塞）。
	done := make(chan struct{})
	go func() {
		s.Emit("run:start", map[string]any{"a": 1})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Emit blocked on full subscriber channel")
	}
}

// writeSSE 必须清洗事件名里的 CR/LF，防止破坏 SSE 协议字段行；
// data 行是完整信封 JSON（含 name/payload/seq/ts）。
func TestWriteSSESanitizesEventName(t *testing.T) {
	var buf strings.Builder
	e := networkEvent{Name: "run:\nstream\r", Payload: json.RawMessage(`{"a":1}`), Seq: 1}
	if err := writeSSE(&buf, e); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.Contains(out, "\nstream") || strings.Contains(out, "\r") {
		t.Fatalf("event name not sanitized: %q", out)
	}
	if !strings.Contains(out, "event: run:stream") {
		t.Fatalf("expected sanitized event name, got %q", out)
	}
	if !strings.Contains(out, `"payload":{"a":1}`) {
		t.Fatalf("data line missing payload: %q", out)
	}
}
