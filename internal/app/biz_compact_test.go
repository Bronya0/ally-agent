package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

// compactEventRecorder captures the compaction event stream, so a test can
// assert what the UI would have seen while the summary was produced.
type compactEventRecorder struct {
	mu     sync.Mutex
	events map[string][]string
}

func (r *compactEventRecorder) Emit(name string, payload any) {
	encoded, _ := json.Marshal(payload)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.events == nil {
		r.events = map[string][]string{}
	}
	r.events[name] = append(r.events[name], string(encoded))
}

func (r *compactEventRecorder) payloads(name string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events[name]...)
}

// TestNewAppInitializesCompactionMaps guards the compactSession in-flight
// state: a nil map write while a.mu is held panics and leaves the mutex
// locked forever, deadlocking the whole app (ESC cancel, window shutdown and
// every later binding call hang). The maps must be initialized eagerly.
func TestNewAppInitializesCompactionMaps(t *testing.T) {
	app := NewApp()
	if app.compactingCancels == nil {
		t.Fatal("NewApp() must initialize compactingCancels")
	}
	if app.sessionModelConfigs == nil {
		t.Fatal("NewApp() must initialize sessionModelConfigs")
	}
	// compactFailures is written under a.mu from the run path (noteCompactFailure),
	// so it carries the same eager-init requirement as the maps above.
	if app.compactFailures == nil {
		t.Fatal("NewApp() must initialize compactFailures")
	}
}

// TestCompactSessionCleansUpCompactionState drives the manual compaction
// entry point so its in-flight state is always cleaned up: the call fails its
// validation before any summary request, and compactingCancels must not keep
// the session.
func TestCompactSessionCleansUpCompactionState(t *testing.T) {
	app := newIsolatedChatTestApp(t)
	app.config.Model = "test-model"
	app.config.APIKey = "test-key"
	const sessionID = "session-compact-guard"

	if _, err := app.CompactSession(sessionID, "", ConfigState{}); err == nil || !strings.Contains(err.Error(), "no messages to compact") {
		t.Fatalf("CompactSession() error = %v, want no messages to compact", err)
	}
	if app.compactSessionRunning(sessionID) {
		t.Fatal("compaction in-flight state must be cleaned up after the call ends")
	}
	if err := app.CancelCompaction(sessionID); err != nil {
		t.Fatalf("CancelCompaction() error = %v", err)
	}
}

func TestCompactionWriteFailureKeepsSessionHistory(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, sseChatChunk("summary"), sseChatFinishChunk("stop"), sseDone)
	}))
	defer server.Close()

	for _, mode := range []string{"manual fast", "automatic fast", "summary"} {
		t.Run(mode, func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			a.config.Model, a.config.APIKey, a.config.BaseURL = "test-model", "test-key", server.URL
			a.config.APIFormat = apiFormatOpenAIChat
			a.config.AutoCompactMethod = autoCompactMethodRecent
			recorder := &compactEventRecorder{}
			a.events = recorder
			const sid = "failed-rewrite"
			history := []openai.ChatCompletionMessage{
				{Role: "user", Content: "first task"},
				{Role: "assistant", Content: "first reply", ReasoningContent: strings.Repeat("old reasoning ", 4000)},
				{Role: "user", Content: "current task"},
				{Role: "assistant", Content: "current reply"},
			}
			if err := a.saveHistory(sid, history[:2]); err != nil {
				t.Fatal(err)
			}
			a.beginHistoryTask(sid, history)
			if err := a.saveHistory(sid, history); err != nil {
				t.Fatal(err)
			}
			a.buildSessionPrefixMessages(sid, a.config, nil)
			prefix := a.sessionRequestPrefixes[sid]
			a.noteRequestPrefix(sid, contextLockLaneChat, a.config, history, nil)
			lock := a.contextLocks[sid]
			a.recordContextAnchor(sid, history, &modelUsage{PromptTokens: 50000})
			anchor := a.contextAnchorFor(sid)
			a.recordMicrocompactNotice(sid, "old-checkpoint")
			_, state, revision := a.sessionHistorySnapshot(sid)
			task := state.task
			replayCfg := ConfigState{Model: "m", APIFormat: apiFormatOpenAIResponses, responsesPromptCacheKey: openAIResponsesPromptCacheKey(sid)}
			key := reasoningReplayKey(replayCfg, "m")
			a.reasoningStash.appendResponses(key, responsesMessageKey(1, history[3]), []json.RawMessage{json.RawMessage(`{"type":"message","id":"msg_current"}`)})
			handoff := a.sessionHandoffPath(sid)
			if err := os.MkdirAll(filepath.Dir(handoff), 0o700); err != nil {
				t.Fatal(err)
			}
			const handoffContent = "workspace handoff"
			if err := os.WriteFile(handoff, []byte(handoffContent), 0o600); err != nil {
				t.Fatal(err)
			}

			path := a.sessionSnapshotPath(sid)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			dir := a.sessionsDir
			a.sessionsDir = filepath.Join(t.TempDir(), "not-a-directory")
			if err := os.WriteFile(a.sessionsDir, nil, 0o600); err != nil {
				t.Fatal(err)
			}

			var result map[string]any
			switch mode {
			case "manual fast":
				result, err = a.FastCompactSession(sid)
			case "automatic fast":
				_, result, err = a.compactRunHistory(t.Context(), a.config, sid, compactReasonThreshold, ChatRequest{}, history, 50000)
			case "summary":
				result, err = a.CompactSession(sid, "", ConfigState{})
			}
			a.sessionsDir = dir
			var writeErr *os.PathError
			if !errors.As(err, &writeErr) || result != nil {
				t.Fatalf("compaction returned %v, %v, want a write error without a result", result, err)
			}
			if mode == "summary" {
				done := recorder.payloads("compact:done")
				var payload struct{ OK *bool }
				if len(done) != 1 || json.Unmarshal([]byte(done[0]), &payload) != nil || payload.OK == nil || *payload.OK {
					t.Fatalf("compact:done = %v, want one failure event", done)
				}
			}
			after, current, afterRevision := a.sessionHistorySnapshot(sid)
			if current.microcompactNoticeAfter != "old-checkpoint" {
				t.Fatal("failed rewrite consumed the previous cleanup reminder")
			}
			if !reflect.DeepEqual(after, history) || afterRevision != revision || state.task != task || a.contextAnchorFor(sid) != anchor || a.sessionRequestPrefixes[sid] != prefix || a.contextLocks[sid] != lock {
				t.Fatal("failed compaction changed the live history or its context state")
			}
			if replay := a.reasoningStash.get(key); replay == nil || len(replay.nativeResponses(1, history[3])) != 1 {
				t.Fatal("failed compaction lost the original Responses replay")
			}
			if data, err := os.ReadFile(handoff); err != nil || string(data) != handoffContent {
				t.Fatalf("failed compaction changed the handoff: %v", err)
			}
			if data, err := os.ReadFile(path); err != nil || !reflect.DeepEqual(data, before) {
				t.Fatalf("failed compaction changed persisted history: %v", err)
			}
			if mode == "manual fast" {
				result, err := a.FastCompactSession(sid)
				if err != nil || result["changed"] != true {
					t.Fatalf("retry returned %v, %v, want a committed rewrite", result, err)
				}
			}
		})
	}
}

// TestCompactSessionReplaysSessionModelConfig guards the config-drift fix for
// manual compaction: the persisted config carries the DEFAULT model while a
// chat Tab's overlay (reaching the backend only via StartChat) may point at a
// different model with different credentials. compactSession must replay the
// session's frozen model fields — model, base URL, key pool and custom
// headers — instead of summarizing with the default model. The LLM call
// itself is not exercised (no messages to compact stops before it); the
// assertion hooks the cfg that reaches the compaction request.
func TestCompactSessionReplaysSessionModelConfig(t *testing.T) {
	app := &App{initialized: true}
	app.config = defaultConfigState()
	app.config.Model = "default-model"
	app.config.BaseURL = "https://default.example.com/v1"
	app.config.APIKeys = []string{"default-key"}
	app.config.CustomHeaders = map[string]string{"X-Default": "1"}

	const sessionID = "session-compact-model-config"
	// Simulate the StartChat record for a Tab whose model differs from the
	// persisted default (frontend switchToModel never persists the overlay).
	app.sessionModelConfigs = map[string]sessionModelConfig{
		sessionID: sessionModelConfigFrom(ConfigState{
			ProviderName:  "Relay",
			APIFormat:     apiFormatOpenAIChat,
			BaseURL:       "https://relay.example.com/v1",
			APIKeys:       []string{"relay-key"},
			Model:         "relay-model",
			CustomHeaders: map[string]string{"X-Gateway": "abc"},
		}),
	}

	got := app.sessionModelConfigFor(sessionID).apply(app.effectiveConfigSafe())
	if got.Model != "relay-model" {
		t.Fatalf("apply().Model = %q, want relay-model", got.Model)
	}
	if got.BaseURL != "https://relay.example.com/v1" {
		t.Fatalf("apply().BaseURL = %q, want relay base URL", got.BaseURL)
	}
	if len(resolveKeyPool(got)) != 1 || resolveKeyPool(got)[0] != "relay-key" {
		t.Fatalf("apply() key pool = %v, want [relay-key]", resolveKeyPool(got))
	}
	if got.CustomHeaders["X-Gateway"] != "abc" {
		t.Fatalf("apply().CustomHeaders[X-Gateway] = %q, want abc", got.CustomHeaders["X-Gateway"])
	}
	if _, leaked := got.CustomHeaders["X-Default"]; leaked {
		t.Fatal("apply() must replace, not merge, the default model's custom headers")
	}
	// Non-model context must keep flowing from the persisted config so
	// compaction timeout / threshold / workspace still apply.
	if got.Workspace != app.config.Workspace {
		t.Fatalf("apply().Workspace = %q, want persisted %q", got.Workspace, app.config.Workspace)
	}

	// Sessions without a record (pre-fix histories loaded after a restart)
	// fall back to the persisted default unchanged.
	fallback := app.sessionModelConfigFor("session-no-record").apply(app.effectiveConfigSafe())
	if fallback.Model != "default-model" || fallback.CustomHeaders["X-Default"] != "1" {
		t.Fatalf("fallback config drifted: model=%q headers=%v", fallback.Model, fallback.CustomHeaders)
	}
}

// TestCompactSessionConfigModelPrecedence pins the model-selection order of the
// single compaction decision point (manual, threshold and overflow all read it):
// the caller's overlay wins, the session's frozen StartChat record is the
// fallback for callers without Tab context (local HTTP API), and the persisted
// config is the last resort. The overlay is the GUI path right after restoring a
// session: no frozen record exists yet, so reading the persisted default used to
// send the summary to an endpoint the user never selected.
func TestCompactSessionConfigModelPrecedence(t *testing.T) {
	app := &App{initialized: true}
	app.config = defaultConfigState()
	app.config.Model = "stale-default"
	app.config.BaseURL = "http://127.0.0.1:1234/v1"
	app.config.APIKeys = []string{"stale-key"}

	const sessionID = "session-compact-precedence"
	app.sessionModelConfigs = map[string]sessionModelConfig{
		sessionID: sessionModelConfigFrom(ConfigState{
			ProviderName:    "FrozenProvider",
			APIFormat:       apiFormatOpenAIChat,
			BaseURL:         "https://frozen.example.com/v1",
			APIKeys:         []string{"frozen-key"},
			Model:           "frozen-model",
			ReasoningEffort: "high",
		}),
	}

	// 1. Overlay (the Tab the user is talking to) wins over the frozen record.
	got, err := app.compactSessionConfig(sessionID, ConfigState{
		ProviderName: "TabProvider",
		APIFormat:    apiFormatOpenAIChat,
		BaseURL:      "https://tab.example.com/v1",
		APIKeys:      []string{"tab-key"},
		Model:        "tab-model",
	})
	if err != nil {
		t.Fatalf("compactSessionConfig() error = %v", err)
	}
	if got.Model != "tab-model" || got.BaseURL != "https://tab.example.com/v1" {
		t.Fatalf("overlay lost: model=%q baseURL=%q", got.Model, got.BaseURL)
	}
	if pool := resolveKeyPool(got); len(pool) != 1 || pool[0] != "tab-key" {
		t.Fatalf("overlay key pool = %v, want [tab-key]", pool)
	}

	// 2. No overlay (local HTTP API) → the frozen record.
	got, err = app.compactSessionConfig(sessionID, ConfigState{})
	if err != nil {
		t.Fatalf("compactSessionConfig() error = %v", err)
	}
	if got.ReasoningEffort != "high" || got.Model != "frozen-model" || got.BaseURL != "https://frozen.example.com/v1" {
		t.Fatalf("frozen record lost: model=%q baseURL=%q", got.Model, got.BaseURL)
	}

	// 3. Neither → the persisted config, unchanged.
	got, err = app.compactSessionConfig("session-without-record", ConfigState{})
	if err != nil {
		t.Fatalf("compactSessionConfig() error = %v", err)
	}
	if got.Model != "stale-default" || got.BaseURL != "http://127.0.0.1:1234/v1" {
		t.Fatalf("persisted fallback drifted: model=%q baseURL=%q", got.Model, got.BaseURL)
	}
}

// TestCompactSessionManualAlwaysRunsTheSummaryTier pins the single compaction
// strategy: manual, threshold and overflow all go through one LLM summary that
// rewrites the history. Below the auto threshold the manual button used to stop
// at the (now deleted) micro-compaction tier, which rewrote the middle of the
// history in place and broke the provider prompt cache from that point on.
func TestCompactSessionManualAlwaysRunsTheSummaryTier(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, sseChatChunk("## 已完成工作\n- 压缩前的历史"))
		fmt.Fprint(w, sseChatFinishChunk("stop"))
		fmt.Fprint(w, sseDone)
	}))
	defer server.Close()

	app := newIsolatedTestApp(t)
	app.initialized = true
	app.stats = nil // skip token-stat persistence
	app.config = defaultConfigState()
	app.config.Model = "stale-default-model"
	app.config.APIKey = "stale-key"
	app.config.APIFormat = apiFormatOpenAIChat
	// The persisted default points at a dead endpoint on purpose: manual
	// compaction must run on the caller's overlay (the active Tab's model), not
	// on this leftover, so the request has to reach server.URL.
	app.config.BaseURL = "http://127.0.0.1:9/v1"
	recorder := &compactEventRecorder{}
	app.events = recorder
	// Session-level LLM calls outside a run must run on the model the user is
	// actually talking to; the overlay is the same shape StartChat receives.
	overlay := ConfigState{
		ProviderName: "TabProvider",
		APIFormat:    apiFormatOpenAIChat,
		BaseURL:      server.URL,
		APIKey:       "tab-key",
		Model:        "test-model",
	}
	const sessionID = "session-manual-single-tier"

	// The todo list of the plan tool only lives in its tool result: the rewrite
	// must carry it over verbatim instead of trusting the prose summary.
	history := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "go"},
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{{ID: "p1", Function: openai.FunctionCall{Name: "plan", Arguments: `{"steps":[]}`}}}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "p1", Content: "Todos:\n- [ ] 收尾前端"},
	}
	app.saveHistory(sessionID, history)
	app.recordMicrocompactNotice(sessionID, "p1")

	result, err := app.CompactSession(sessionID, "", overlay)
	if err != nil {
		t.Fatalf("CompactSession() error = %v", err)
	}
	if result["tier"] != "summary" {
		t.Fatalf("tier = %v, want summary (one LLM tier only)", result["tier"])
	}
	// A provider can reuse a call ID from before the summary.
	fresh := microcompactSizedHistory(microcompactNoticeThreshold)
	fresh[0].ToolCalls[0].ID, fresh[1].ToolCallID = "p1", "p1"
	if notice, _ := app.microcompactNotice(sessionID, fresh, microcompactNoticeTools()); notice == "" {
		t.Fatal("a pre-summary checkpoint suppressed the first new reminder")
	}
	summary, _ := result["summary"].(string)
	if !strings.Contains(summary, "已完成工作") {
		t.Fatalf("summary = %q, want the model summary", summary)
	}

	// The streamed deltas and the one completion event are what the UI renders.
	if len(recorder.payloads("compact:delta")) == 0 {
		t.Fatal("the summary call must stream compact:delta events")
	}
	done := recorder.payloads("compact:done")
	if len(done) != 1 || !strings.Contains(done[0], `"ok":true`) {
		t.Fatalf("compact:done = %#v, want exactly one with ok=true", done)
	}

	after := app.loadSessionHistoryCopy(sessionID)
	if len(after) != 1 || after[0].Role != openai.ChatMessageRoleUser {
		t.Fatalf("history after compaction = %#v, want the single summary message", after)
	}
	if !strings.Contains(after[0].Content, "<ally-plan-snapshot>") || !strings.Contains(after[0].Content, "收尾前端") {
		t.Fatalf("the plan snapshot must survive the rewrite: %q", after[0].Content)
	}
	if after[0].Content != summary {
		t.Fatalf("the persisted summary and the reported one must not drift apart:\n%q\n%q", after[0].Content, summary)
	}
	if app.compactSessionRunning(sessionID) {
		t.Fatal("in-flight compaction state must be cleaned up")
	}
}

// TestLatestPlanSnapshot pins the lookup: the newest plan result wins, but a
// result already replaced by the placeholder carries no todo state and must be
// skipped in favour of the newest one that still has some.
func TestLatestPlanSnapshot(t *testing.T) {
	messages := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{{ID: "p1", Function: openai.FunctionCall{Name: "plan"}}}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "p1", Content: "Todos:\n- [ ] old"},
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{{ID: "r1", Function: openai.FunctionCall{Name: "read"}}}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "r1", Content: "file body"},
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{{ID: "p2", Function: openai.FunctionCall{Name: "plan"}}}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "p2", Content: toolResultPlaceholder},
	}
	if got := latestPlanSnapshot(messages); got != "Todos:\n- [ ] old" {
		t.Fatalf("latestPlanSnapshot() = %q, want the newest result that still carries state", got)
	}
	if got := latestPlanSnapshot(messages[3:]); got != "" {
		t.Fatalf("latestPlanSnapshot() without a plan call = %q, want empty", got)
	}
}

func TestLatestPlanSnapshotSurvivesFurtherCompaction(t *testing.T) {
	const previous = "Todos:\n- [ ] carry state"
	const archived = "Todos:\n- [x] carry state"
	messages := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "Previous summary\n\n" + planSnapshotTagOpen + "\n" + previous + "\n" + planSnapshotTagClose},
	}
	if got := latestPlanSnapshot(messages); got != previous {
		t.Fatalf("plan in prior summary lost: %q", got)
	}
	if got := latestPlanSnapshot([]openai.ChatCompletionMessage{encodeFastCompactHistory([]fastCompactEntry{
		{Role: "user", Content: messages[0].Content},
	})}); got != previous {
		t.Fatalf("plan in archived prior summary lost: %q", got)
	}
	messages = append(messages, encodeFastCompactHistory([]fastCompactEntry{
		{Role: "tool_call", Name: "plan", Content: fastCompactRecordMarker + "// plan\n\n" + archived},
	}))
	messages = append(messages,
		openai.ChatCompletionMessage{Role: "assistant", ToolCalls: []openai.ToolCall{{ID: "p1", Function: openai.FunctionCall{Name: "plan"}}}},
		openai.ChatCompletionMessage{Role: "tool", ToolCallID: "p1", Content: "// id=p1\n\n" + toolResultPlaceholder},
		openai.ChatCompletionMessage{Role: "assistant", ToolCalls: []openai.ToolCall{{ID: "p1", Function: openai.FunctionCall{Name: "read"}}}},
		openai.ChatCompletionMessage{Role: "tool", ToolCallID: "p1", Content: "not plan state"},
		openai.ChatCompletionMessage{Role: "assistant", ToolCalls: []openai.ToolCall{{ID: "p3", Function: openai.FunctionCall{Name: "plan"}}}},
		openai.ChatCompletionMessage{Role: "tool", ToolCallID: "p3", Content: "// plan | outcome=failed | id=p3\n\nnot a valid plan"},
	)
	if got := latestPlanSnapshot(messages); got != archived {
		t.Fatalf("newest archived plan lost or replaced by a reused ID: %q", got)
	}
}

func TestLatestCompactUserInputSkipsGeneratedUserMessages(t *testing.T) {
	latest := openai.ChatCompletionMessage{Role: "user", MultiContent: []openai.ChatMessagePart{
		{Type: openai.ChatMessagePartTypeText, Text: "Actually do the new thing"},
	}}
	messages := []openai.ChatCompletionMessage{
		{Role: "user", Content: "original request"},
		{Role: "assistant", Content: "previous response"},
		latest,
		{Role: "user", Content: turnNoticeMarker("run-status") + "snapshot\ncontext status"},
		encodeFastCompactHistory([]fastCompactEntry{{Role: "assistant", Content: "archived"}}),
	}
	got, ok := latestCompactUserInput(messages)
	if !ok || len(got.MultiContent) != 1 || got.MultiContent[0].Text != latest.MultiContent[0].Text {
		t.Fatalf("wrong active user input recovered: %+v, %v", got, ok)
	}
}

func TestUpdateStopsAndRejectsManualCompaction(t *testing.T) {
	a := newModelTestApp(t)
	const sessionID = "compacting"
	cancelled := false
	a.compactingCancels[sessionID] = func() {
		cancelled = true
		a.mu.Lock()
		delete(a.compactingCancels, sessionID)
		a.mu.Unlock()
	}
	if err := a.stopAllRuns(); err != nil || !cancelled {
		t.Fatalf("update did not stop manual compaction: %v, cancelled=%t", err, cancelled)
	}
	if err := a.beginUpdateOperation("applying"); err != nil {
		t.Fatal(err)
	}
	defer a.endUpdateOperation()
	if _, err := a.FastCompactSession(sessionID); err == nil || !strings.Contains(err.Error(), "applying an update") {
		t.Fatalf("new manual compaction not blocked by update: %v", err)
	}
}

func TestSuccessfulHistoryRewriteRearmsCompaction(t *testing.T) {
	a := newModelTestApp(t)
	const sessionID = "rearm-compact"
	for range maxConsecutiveCompactFailures {
		a.noteCompactFailure(sessionID)
	}
	if a.autoCompactAllowed(sessionID) {
		t.Fatal("breaker did not open")
	}
	history := []openai.ChatCompletionMessage{{Role: "user", Content: "retained request"}}
	if err := a.saveRewrittenHistory(sessionID, history, nil, 0, func() {}); err != nil {
		t.Fatal(err)
	}
	if !a.autoCompactAllowed(sessionID) {
		t.Fatal("committed rewrite did not rearm threshold compaction")
	}
}

// TestCompactRunHistoryBreakerStopsRepeatFailures pins the threshold tier's
// circuit breaker. The threshold is re-evaluated at the top of every agent step
// so a persistent failure used to pay for a fresh long-context
// summary request on every remaining step of the same run; ZCode stops auto
// compaction after MAX_CONSECUTIVE_AUTOCOMPACT_FAILURES. The failing answer here
// is a summary the provider cut off at the token limit, which must never replace
// the history either — and overflow recovery must stay available while the
// breaker is open, because that is what rearms it.
func TestCompactRunHistoryBreakerStopsRepeatFailures(t *testing.T) {
	t.Parallel()
	var requests int32
	var truncated atomic.Bool
	truncated.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&requests, 1)
		w.Header().Set("Content-Type", "text/event-stream")
		if truncated.Load() {
			fmt.Fprint(w, sseChatChunk("## What Has Been Done\n- 被截断的总结"))
			fmt.Fprint(w, sseChatFinishChunk("length"))
		} else {
			fmt.Fprint(w, sseChatChunk("## What Has Been Done\n- 完整总结"))
			fmt.Fprint(w, sseChatFinishChunk("stop"))
		}
		fmt.Fprint(w, sseDone)
	}))
	defer server.Close()

	app := newIsolatedTestApp(t)
	app.initialized = true
	app.stats = nil // skip token-stat persistence
	app.events = &compactEventRecorder{}
	app.config = defaultConfigState()
	app.config.APIFormat = apiFormatOpenAIChat
	app.config.BaseURL = server.URL
	app.config.Model = "test-model"
	app.config.APIKey = "test-key"

	const sessionID = "session-compact-breaker"
	history := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "go"},
		{Role: openai.ChatMessageRoleAssistant, Content: "working on it"},
		{Role: openai.ChatMessageRoleUser, Content: "keep going"},
	}
	app.saveHistory(sessionID, history)
	ctx := context.Background()

	for attempt := 1; attempt <= maxConsecutiveCompactFailures; attempt++ {
		if _, _, err := app.compactRunHistory(ctx, app.config, sessionID, compactReasonThreshold, ChatRequest{}, history, 5000); err == nil {
			t.Fatalf("attempt %d: compactRunHistory() error = nil, want the truncated-summary failure", attempt)
		}
		if got := atomic.LoadInt32(&requests); got != int32(attempt) {
			t.Fatalf("after attempt %d the provider saw %d requests, want %d", attempt, got, attempt)
		}
	}
	if app.autoCompactAllowed(sessionID) {
		t.Fatalf("the threshold tier must stop after %d consecutive failures", maxConsecutiveCompactFailures)
	}
	if after := app.loadSessionHistoryCopy(sessionID); len(after) != len(history) {
		t.Fatalf("history = %d messages, want the original %d: a truncated summary must not replace it", len(after), len(history))
	}

	// Breaker open: the threshold tier must return before paying for a request,
	// and the skip must not be reported as an error the user has to act on.
	_, _, err := app.compactRunHistory(ctx, app.config, sessionID, compactReasonThreshold, ChatRequest{}, history, 5000)
	if !errors.Is(err, errAutoCompactCircuitOpen) {
		t.Fatalf("compactRunHistory() error = %v, want errAutoCompactCircuitOpen", err)
	}
	if !isCompactSkip(err) {
		t.Fatalf("an open breaker must classify as a skip, got %v", err)
	}
	if got := atomic.LoadInt32(&requests); got != maxConsecutiveCompactFailures {
		t.Fatalf("the provider saw %d requests, want no request while the breaker is open", got)
	}

	// Overflow recovery still tries (and fails while the server keeps truncating).
	if _, _, err := app.compactRunHistory(ctx, app.config, sessionID, compactReasonOverflow, ChatRequest{}, history, 5000); err == nil {
		t.Fatal("the overflow tier must still attempt a summary while the breaker is open")
	}
	if got := atomic.LoadInt32(&requests); got != maxConsecutiveCompactFailures+1 {
		t.Fatalf("the overflow attempt must reach the provider, requests = %d", got)
	}

	// A successful compaction rewrites the history and rearms the threshold tier.
	truncated.Store(false)
	if _, _, err := app.compactRunHistory(ctx, app.config, sessionID, compactReasonOverflow, ChatRequest{}, history, 5000); err != nil {
		t.Fatalf("the overflow tier must compact once the provider answers: %v", err)
	}
	if !app.autoCompactAllowed(sessionID) {
		t.Fatal("a successful compaction must clear the failure count")
	}
	if after := app.loadSessionHistoryCopy(sessionID); len(after) != 1 {
		t.Fatalf("history = %d messages, want the single summary message", len(after))
	}
}
