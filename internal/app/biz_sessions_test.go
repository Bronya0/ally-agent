// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ally-dev/internal/tools/toolcall"

	openai "github.com/sashabaranov/go-openai"
)

func TestRenameSessionPersistsIndexAndSnapshot(t *testing.T) {
	t.Parallel()
	app := newIsolatedChatTestApp(t)
	original := SessionSnapshot{ID: "rename-me", Title: "Original", Workspace: app.config.Workspace, Messages: []map[string]any{{"role": "user", "content": "keep this"}}}
	if err := app.SaveSession(original); err != nil {
		t.Fatal(err)
	}
	if err := app.RenameSession(original.ID, "  New   title "); err != nil {
		t.Fatal(err)
	}
	entries, err := app.ListSessionIndex()
	if err != nil || len(entries) != 1 || entries[0].Title != "New title" {
		t.Fatalf("index title not renamed: %+v, %v", entries, err)
	}
	loaded, err := app.LoadSession(original.ID)
	if err != nil || loaded.Title != "New title" || len(loaded.Messages) != 1 || loaded.Messages[0]["content"] != "keep this" {
		t.Fatalf("snapshot rename damaged session: %+v, %v", loaded, err)
	}
	if _, err := app.repairSessionIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	entries, err = app.ListSessionIndex()
	if err != nil || len(entries) != 1 || entries[0].Title != "New title" {
		t.Fatalf("repair reverted rename: %+v, %v", entries, err)
	}
	if err := app.RenameSession(original.ID, "   "); err == nil {
		t.Fatal("empty title was accepted")
	}
	if err := app.RenameSession("missing", "Title"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing session error = %v", err)
	}
}

func TestCommitSessionRenameRollsBackOnIndexWriteFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	snapshotPath := filepath.Join(dir, "session.json.gz")
	indexPath := filepath.Join(dir, "index.json")
	oldJSON := []byte(`{"id":"session-1","title":"Before"}`)
	newJSON := []byte(`{"id":"session-1","title":"After"}`)
	if err := writeCompressedJSONAtomic(snapshotPath, oldJSON); err != nil {
		t.Fatal(err)
	}
	oldSnapshot, err := os.ReadFile(snapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	oldIndex := []byte("[{\"id\":\"session-1\",\"title\":\"Before\"}]")
	if err := os.WriteFile(indexPath, oldIndex, 0o600); err != nil {
		t.Fatal(err)
	}
	writeErr := errors.New("simulated index write failure")
	err = commitSessionRename(snapshotPath, newJSON, oldSnapshot, true, indexPath, oldIndex, true, func() error { return writeErr })
	if !errors.Is(err, writeErr) {
		t.Fatalf("commit error = %v", err)
	}
	afterSnapshot, err := os.ReadFile(snapshotPath)
	if err != nil || !bytes.Equal(oldSnapshot, afterSnapshot) {
		t.Fatalf("snapshot was not rolled back: %v", err)
	}
	afterIndex, err := os.ReadFile(indexPath)
	if err != nil || !bytes.Equal(oldIndex, afterIndex) {
		t.Fatalf("index changed after failed commit: %v", err)
	}
}

func TestStartupSessionIndexDoesNotScanOrphanedSnapshots(t *testing.T) {
	t.Parallel()
	app := newIsolatedChatTestApp(t)
	snapshot := SessionSnapshot{ID: "orphan", Title: "Recovered", Messages: []map[string]any{{"role": "user", "content": "recover me"}}}
	if err := writeCompressedJSONAtomic(app.sessionSnapshotPath(snapshot.ID), mustJSON(snapshot)); err != nil {
		t.Fatal(err)
	}
	entries, err := app.ListSessionIndex()
	if err != nil || len(entries) != 0 {
		t.Fatalf("startup must read only the index: %+v, %v", entries, err)
	}
	if _, err := os.Stat(app.sessionIndexPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("fast listing unexpectedly wrote an index")
	}
	if _, err := app.repairSessionIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	entries, err = app.ListSessionIndex()
	if err != nil || len(entries) != 1 || entries[0].FirstPrompt != "recover me" {
		t.Fatalf("repair did not publish recovered metadata: %+v, %v", entries, err)
	}
}

func TestSessionIndexRepairRejectsConcurrentEditsAndDeletes(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"rename", "delete"} {
		t.Run(action, func(t *testing.T) {
			app := newIsolatedChatTestApp(t)
			snapshot := SessionSnapshot{ID: "session", Title: "Original", Workspace: app.config.Workspace,
				Messages: []map[string]any{{"role": "user", "content": "hello"}}}
			if err := app.SaveSession(snapshot); err != nil {
				t.Fatal(err)
			}
			// Simulate legacy metadata so reconciliation has something to change.
			if err := app.SaveSessionIndex(SessionIndexEntry{ID: snapshot.ID, Title: "Original", HasSnapshot: true}); err != nil {
				t.Fatal(err)
			}
			entries, err := app.ListSessionIndex()
			if err != nil {
				t.Fatal(err)
			}
			revision := app.sessionIndexRevision
			repaired, changed, err := app.reconcileSessionEntries(context.Background(), entries)
			if err != nil || !changed {
				t.Fatalf("expected metadata repair: %v, changed=%v", err, changed)
			}
			if action == "delete" {
				err = app.DeleteSession(snapshot.ID)
			} else {
				entries[0].Title = "Renamed"
				err = app.SaveSessionIndex(entries[0])
			}
			if err != nil {
				t.Fatal(err)
			}
			if committed, err := app.commitSessionIndexRepair(revision, repaired, changed); err != nil || committed {
				t.Fatalf("stale repair must be rejected: committed=%v, err=%v", committed, err)
			}
			entries, err = app.repairSessionIndex(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if action == "delete" {
				if len(entries) != 0 {
					t.Fatalf("deleted session resurrected: %+v", entries)
				}
			} else if len(entries) != 1 || entries[0].Title != "Renamed" {
				t.Fatalf("rename overwritten: %+v", entries)
			}
		})
	}
}

func TestSessionRepairCancellationDoesNotWriteIndex(t *testing.T) {
	t.Parallel()
	app := newIsolatedChatTestApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := app.repairSessionIndex(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(app.sessionsDir, "index.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("cancelled repair wrote an index")
	}
}

func TestSessionFilesUseIndexAndOnDemandSnapshot(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	app.initialized = true
	app.sessionsDir = t.TempDir()
	app.historiesDir = t.TempDir()

	const sessionID = "session/one"
	snapshot := SessionSnapshot{
		ID:            sessionID,
		Title:         "Build session",
		Workspace:     "/tmp/workspace",
		CreatedAt:     100,
		UpdatedAt:     200,
		ContextTokens: 42,
		Messages: []map[string]any{
			{"role": "user", "content": "hello from disk"},
			{"role": "assistant", "content": "answer"},
		},
	}
	if err := app.SaveSession(snapshot); err != nil {
		t.Fatalf("SaveSession() error = %v", err)
	}

	entries, err := app.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions() error = %v", err)
	}
	if len(entries) != 1 || entries[0].ID != sessionID {
		t.Fatalf("unexpected session index: %#v", entries)
	}
	indexData, err := os.ReadFile(app.sessionIndexPath())
	if err != nil {
		t.Fatalf("read session index: %v", err)
	}
	// The index may store a short FirstPrompt preview (used by the session
	// list UI), but must not contain the full conversation message bodies
	// or assistant replies — those live only in the compressed snapshot.
	if bytes.Contains(indexData, []byte(`"messages"`)) {
		t.Fatal("session index must not contain conversation message bodies")
	}
	if bytes.Contains(indexData, []byte("answer")) {
		t.Fatal("session index must not contain assistant reply bodies")
	}

	loaded, err := app.LoadSession(sessionID)
	if err != nil {
		t.Fatalf("LoadSession() error = %v", err)
	}
	if loaded.Title != snapshot.Title || len(loaded.Messages) != 2 || loaded.Messages[0]["content"] != "hello from disk" {
		t.Fatalf("unexpected loaded snapshot: %#v", loaded)
	}

	imageDir := filepath.Join(app.imagesDir(), imageSessionKey(sessionID))
	if err := os.MkdirAll(imageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(imageDir, "test.png"), []byte("image"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := app.DeleteSession(sessionID); err != nil {
		t.Fatalf("DeleteSession() error = %v", err)
	}
	if _, err := os.Stat(app.sessionSnapshotPath(sessionID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session snapshot still exists after delete, stat error = %v", err)
	}
	if _, err := os.Stat(imageDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("session image directory still exists after delete, stat error = %v", err)
	}
	entries, err = app.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions() after delete error = %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("deleted session remains in index: %#v", entries)
	}
}

func TestListSessionsRecoversSnapshotWhenIndexIsMissing(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	app.initialized = true
	app.sessionsDir = t.TempDir()
	app.historiesDir = t.TempDir()

	snapshot := SessionSnapshot{
		ID:        "orphaned-snapshot",
		Title:     "Recovered",
		CreatedAt: 100,
		UpdatedAt: 100,
		Messages:  []map[string]any{{"role": "user", "content": "recover me"}},
	}
	if err := writeCompressedJSONAtomic(app.sessionSnapshotPath(snapshot.ID), mustJSON(snapshot)); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}

	entries, err := app.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions() error = %v", err)
	}
	if len(entries) != 1 || entries[0].ID != snapshot.ID || !entries[0].HasSnapshot {
		t.Fatalf("snapshot was not recovered into index: %#v", entries)
	}
}

func TestHistoryLoadRepairsTruncatedToolCallArguments(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	app.initialized = true
	app.sessionsDir = t.TempDir()
	app.historiesDir = t.TempDir()
	const sessionID = "poisoned"

	// Simulate a history persisted by a build without the truncation repair:
	// the provider stream was cut off mid-arguments, so the saved assistant
	// tool call carries an invalid JSON string that makes providers with
	// server-side arguments parsing reject every subsequent request.
	poisoned := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "fix AGENTS.md"},
		{
			Role: openai.ChatMessageRoleAssistant,
			ToolCalls: []openai.ToolCall{{
				ID:       "call_1",
				Type:     openai.ToolTypeFunction,
				Function: openai.FunctionCall{Name: "edit", Arguments: `{"path":"AGENTS.md","changes":[{"oldText":"sandbox is`},
			}},
		},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_1", Content: `{"ok":false,"error":"tool arguments JSON was truncated"}`},
	}
	paths := app.historyDiskPaths(sessionID)
	if err := writeCompressedHistoryPayload(paths[0], poisoned); err != nil {
		t.Fatalf("writeCompressedHistoryPayload() error = %v", err)
	}

	loaded := app.loadSessionHistoryCopy(sessionID)
	// Truncated-arguments tool calls are now dropped entirely (along with
	// their orphan tool result) so the session can continue without the
	// provider rejecting every request.
	if len(loaded) != 1 {
		t.Fatalf("expected only the user message to survive, got %d: %#v", len(loaded), loaded)
	}
	if loaded[0].Role != openai.ChatMessageRoleUser || loaded[0].Content != "fix AGENTS.md" {
		t.Fatalf("the user message must survive, got %#v", loaded[0])
	}
}

func TestHistoryLoadCollapsesRepeatedToolCallNames(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	app.initialized = true
	app.sessionsDir = t.TempDir()
	app.historiesDir = t.TempDir()
	const sessionID = "relay-duplicate-name"

	// Exactly what the relay-duplicate-name bug persisted: the merged name is
	// "http_request" repeated 7 times, the tool result explains the unknown
	// tool, and every later request for the session died with provider 400.
	repeated := strings.Repeat("http_request", 7)
	poisoned := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "check the latest release"},
		{
			Role: openai.ChatMessageRoleAssistant,
			ToolCalls: []openai.ToolCall{{
				ID:   "call_dup",
				Type: openai.ToolTypeFunction,
				Function: openai.FunctionCall{
					Name:      repeated,
					Arguments: `{"url":"https://api.github.com/repos/example/repo/releases/latest"}`,
				},
			}},
		},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_dup", Content: "unknown tool: " + repeated},
	}
	paths := app.historyDiskPaths(sessionID)
	if err := writeCompressedHistoryPayload(paths[0], poisoned); err != nil {
		t.Fatalf("writeCompressedHistoryPayload() error = %v", err)
	}

	loaded := app.loadSessionHistoryCopy(sessionID)
	if len(loaded) != 3 {
		t.Fatalf("expected 3 messages, got %d: %#v", len(loaded), loaded)
	}
	calls := loaded[1].ToolCalls
	if len(calls) != 1 || calls[0].Function.Name != "http_request" {
		t.Fatalf("repeated tool name must collapse on load: %#v", calls)
	}
	if calls[0].ID != "call_dup" || loaded[2].ToolCallID != "call_dup" {
		t.Fatalf("pairing must survive the collapse: %#v", loaded)
	}
}

func TestLegacyFetchHistoryReplayedWithCurrentTools(t *testing.T) {
	app := newIsolatedTestApp(t)
	app.initialized = true
	app.sessionsDir, app.historiesDir = t.TempDir(), t.TempDir()
	history := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "open page"},
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{{ID: "legacy-call", Type: openai.ToolTypeFunction, Function: openai.FunctionCall{Name: "web_fetch", Arguments: `{"url":"https://example.test","format":"raw"}`}}}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "legacy-call", Content: "old page"},
		{Role: openai.ChatMessageRoleUser, Content: "continue"},
	}
	if err := writeCompressedHistoryPayload(app.historyDiskPaths("legacy-fetch")[0], history); err != nil {
		t.Fatal(err)
	}
	loaded := app.loadSessionHistoryCopy("legacy-fetch")
	if len(loaded) != 4 || len(loaded[1].ToolCalls) != 1 || loaded[1].ToolCalls[0].Function.Name != "web_fetch" || loaded[2].ToolCallID != "legacy-call" {
		t.Fatalf("history: %#v", loaded)
	}
	request := buildOpenAIResponsesRequest(ConfigState{}, "model", loaded, builtinToolsForConfig(ConfigState{}), nil)
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	var call, output bool
	for _, item := range wire["input"].([]any) {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if m["type"] == "function_call" && m["name"] == "web_fetch" && m["call_id"] == "legacy-call" {
			call = true
		}
		if m["type"] == "function_call_output" && m["call_id"] == "legacy-call" {
			output = true
		}
	}
	if !call || !output {
		t.Fatalf("missing historical call or output: %s", raw)
	}
	tools := builtinToolsForConfig(ConfigState{})
	found := false
	for _, tool := range tools {
		if tool.Function != nil {
			if tool.Function.Name == "fetch" {
				found = true
			}
			if tool.Function.Name == "web_fetch" || tool.Function.Name == "http_request" || tool.Function.Name == "list_files" {
				t.Fatalf("obsolete tool injected: %s", tool.Function.Name)
			}
		}
	}
	if !found {
		t.Fatal("fetch missing")
	}
}

func TestHistoryLoadDropsUnknownToolCallNames(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	app.initialized = true
	app.sessionsDir = t.TempDir()
	app.historiesDir = t.TempDir()
	const sessionID = "concatenated-name"

	// What the same-Index merge bug persisted: "read" + "list_files" was
	// concatenated into "readlist_files", which is not a known tool.
	poisoned := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "go"},
		{
			Role: openai.ChatMessageRoleAssistant,
			ToolCalls: []openai.ToolCall{{
				ID:   "call_concat",
				Type: openai.ToolTypeFunction,
				Function: openai.FunctionCall{
					Name:      "readlist_files",
					Arguments: `{"files":[{"path":"a.txt"}]}`,
				},
			}},
		},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_concat", Content: "unknown tool: readlist_files"},
	}
	paths := app.historyDiskPaths(sessionID)
	if err := writeCompressedHistoryPayload(paths[0], poisoned); err != nil {
		t.Fatalf("writeCompressedHistoryPayload() error = %v", err)
	}

	loaded := app.loadSessionHistoryCopy(sessionID)
	// The unknown tool_call and its orphan tool result must both be gone.
	for _, m := range loaded {
		if m.Role == openai.ChatMessageRoleAssistant {
			for _, call := range m.ToolCalls {
				if call.Function.Name == "readlist_files" {
					t.Fatalf("unknown tool name must be dropped on load: %#v", call)
				}
			}
		}
		if m.Role == openai.ChatMessageRoleTool && m.ToolCallID == "call_concat" {
			t.Fatalf("orphan tool result for dropped call must be removed: %#v", m)
		}
	}
}

func TestHistoryLoadDropsTruncatedArgsMarker(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	app.initialized = true
	app.sessionsDir = t.TempDir()
	app.historiesDir = t.TempDir()
	const sessionID = "truncated-mcp"

	// What a truncated MCP tool call persisted: normalizeToolCalls replaced
	// the cut-off arguments with {"allyTruncatedArguments":true}, the MCP
	// server returned an error, and the pair poisoned the session.
	poisoned := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "search the web"},
		{
			Role: openai.ChatMessageRoleAssistant,
			ToolCalls: []openai.ToolCall{{
				ID:   "call_trunc",
				Type: openai.ToolTypeFunction,
				Function: openai.FunctionCall{
					Name:      "mcp__web__global_search",
					Arguments: `{"allyTruncatedArguments":true}`,
				},
			}},
		},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_trunc", Content: "MCP call failed: query参数必须提供"},
	}
	paths := app.historyDiskPaths(sessionID)
	if err := writeCompressedHistoryPayload(paths[0], poisoned); err != nil {
		t.Fatalf("writeCompressedHistoryPayload() error = %v", err)
	}

	loaded := app.loadSessionHistoryCopy(sessionID)
	for _, m := range loaded {
		if m.Role == openai.ChatMessageRoleAssistant {
			for _, call := range m.ToolCalls {
				if toolcall.IsTruncatedArguments(call.Function.Arguments) {
					t.Fatalf("truncated-args marker must be dropped on load: %#v", call)
				}
			}
		}
		if m.Role == openai.ChatMessageRoleTool && m.ToolCallID == "call_trunc" {
			t.Fatalf("orphan tool result for truncated call must be removed: %#v", m)
		}
	}
}

func TestHistoryLoadRepairsDanglingToolCalls(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	app.initialized = true
	app.sessionsDir = t.TempDir()
	app.historiesDir = t.TempDir()
	const sessionID = "panic-window"

	// What a run that panicked between appending the assistant tool_calls
	// message and appending tool results would have persisted.
	poisoned := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "go"},
		{
			Role: openai.ChatMessageRoleAssistant,
			ToolCalls: []openai.ToolCall{{
				ID: "call_1", Type: openai.ToolTypeFunction,
				Function: openai.FunctionCall{Name: "read", Arguments: `{"files":[{"path":"a.txt"}]}`},
			}},
		},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_1", Content: `{"ok":true,"data":{}}`},
		{
			Role: openai.ChatMessageRoleAssistant,
			ToolCalls: []openai.ToolCall{{
				ID: "call_2", Type: openai.ToolTypeFunction,
				Function: openai.FunctionCall{Name: "edit", Arguments: `{"path":"a.txt","changes":[]}`},
			}},
		},
		// call_2 never received a result: the process died mid-batch.
	}
	paths := app.historyDiskPaths(sessionID)
	if err := writeCompressedHistoryPayload(paths[0], poisoned); err != nil {
		t.Fatalf("writeCompressedHistoryPayload() error = %v", err)
	}

	loaded := app.loadSessionHistoryCopy(sessionID)
	if len(loaded) != 3 {
		t.Fatalf("expected the dangling assistant to be dropped, got %d messages: %#v", len(loaded), loaded)
	}
	last := loaded[len(loaded)-1]
	if last.Role != openai.ChatMessageRoleTool || last.ToolCallID != "call_1" {
		t.Fatalf("history must end with the answered tool result: %#v", last)
	}
	for _, m := range loaded {
		for _, call := range m.ToolCalls {
			answered := false
			for _, r := range loaded {
				if r.Role == openai.ChatMessageRoleTool && r.ToolCallID == call.ID {
					answered = true
				}
			}
			if !answered {
				t.Fatalf("loaded history still carries dangling tool call %s", call.ID)
			}
		}
	}
}

func TestSessionIndexAndLegacyHistoryWithUTF8BOM(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const id = "bom-history"
	index := "\ufeff" + `[{"id":"bom-history","title":"Original title"}]`
	if err := os.WriteFile(a.sessionIndexPath(), []byte(index), 0o600); err != nil {
		t.Fatal(err)
	}
	history := "\ufeff" + `[{"role":"user","content":"first question"}]`
	if err := os.WriteFile(a.historyDiskPaths(id)[1], []byte(history), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := a.ListSessionIndex()
	if err != nil || len(entries) != 1 || entries[0].Title != "Original title" {
		t.Errorf("index lost: %+v (%v)", entries, err)
	}
	snapshot, err := a.LoadSession(id)
	if err != nil || len(snapshot.Messages) != 1 || snapshot.Messages[0]["content"] != "first question" {
		t.Errorf("legacy history lost: %+v (%v)", snapshot, err)
	}
}

func TestSessionIndexUnreadableDegradesToEmpty(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	app.initialized = true
	app.sessionsDir = t.TempDir()
	app.historiesDir = t.TempDir()

	snapshot := SessionSnapshot{
		ID:        "snapshot-survivor",
		Title:     "Recovered from disk",
		Workspace: "/tmp/workspace",
		CreatedAt: 100,
		UpdatedAt: 200,
		Messages: []map[string]any{
			{"role": "user", "content": "hello"},
		},
	}
	if err := app.SaveSession(snapshot); err != nil {
		t.Fatalf("SaveSession() error = %v", err)
	}

	// Simulate an unreadable index (legacy oversized file, truncated write,
	// manual corruption). ListSessions must degrade to the empty-index path
	// instead of failing every session operation.
	if err := os.WriteFile(app.sessionIndexPath(), []byte("not json at all"), 0o600); err != nil {
		t.Fatalf("write index: %v", err)
	}

	entries, err := app.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions() must not fail on an unreadable index: %v", err)
	}
	found := false
	for _, entry := range entries {
		if entry.ID == "snapshot-survivor" && entry.HasSnapshot {
			found = true
		}
	}
	if !found {
		t.Fatalf("session snapshot on disk must be rediscovered after index loss: %#v", entries)
	}
	// The next index write replaces the corrupted file with a healthy one.
	if _, err := app.ListSessions(); err != nil {
		t.Fatalf("second ListSessions() error = %v", err)
	}
	reloaded, err := app.readSessionIndexLocked()
	if err != nil {
		t.Fatalf("read rebuilt index: %v", err)
	}
	if len(reloaded) == 0 {
		t.Fatal("rebuilt index must contain rediscovered entries")
	}
}

func TestNormalizeSessionIndexEntryClampsFirstPrompt(t *testing.T) {
	t.Parallel()
	longPrompt := strings.Repeat("很长的提问字符", 200) // > maxSessionIndexFirstPromptChars runes
	entry := normalizeSessionIndexEntry(SessionIndexEntry{
		ID:          "prompt-clamp",
		Title:       "Prompt clamp",
		FirstPrompt: longPrompt,
	})
	if got := []rune(entry.FirstPrompt); len(got) > maxSessionIndexFirstPromptChars {
		t.Fatalf("FirstPrompt length = %d, want <= %d", len(got), maxSessionIndexFirstPromptChars)
	}
	if !strings.HasSuffix(entry.FirstPrompt, "\u2026") {
		t.Fatalf("clamped FirstPrompt must end with an ellipsis: %q", entry.FirstPrompt[len(entry.FirstPrompt)-3:])
	}
	// Long multi-line input collapses to single-spaced single line.
	messy := normalizeSessionIndexEntry(SessionIndexEntry{
		ID:          "prompt-messy",
		FirstPrompt: "hello \n\n world \t tab",
	}).FirstPrompt
	if messy != "hello world tab" {
		t.Fatalf("whitespace-collapsed FirstPrompt = %q", messy)
	}
}

func mustJSON(value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}

// TestDiskProfileDropsReasoningAndToolOutput pins the persistence profile: the
// disk copy keeps the conversation and the tool-call structure but drops the
// reasoning text and the tool output, while the in-memory profile keeps both
// verbatim (a running session replays it as-is).
func TestDiskProfileDropsReasoningAndToolOutput(t *testing.T) {
	t.Parallel()
	bigOutput := strings.Repeat("file contents ", 400)
	// Tool arguments must stay valid JSON: anything else is treated as a
	// truncated call and stripped by the repair pass.
	readArgs := string(mustJSON(map[string]string{"path": "a.go"}))
	messages := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "read the file"},
		{Role: openai.ChatMessageRoleAssistant, ReasoningContent: "I should call read", ToolCalls: []openai.ToolCall{{
			ID:       "call_1",
			Type:     openai.ToolTypeFunction,
			Function: openai.FunctionCall{Name: "read", Arguments: readArgs},
		}}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_1", Content: bigOutput},
		{Role: openai.ChatMessageRoleAssistant, Content: "done", ReasoningContent: "final thoughts"},
	}

	disk := sanitizeHistoryMessagesForDisk(messages)
	if len(disk) != len(messages) {
		t.Fatalf("the disk profile must keep the message structure, got %d of %d messages", len(disk), len(messages))
	}
	if disk[1].ReasoningContent != "" || disk[3].ReasoningContent != "" {
		t.Fatalf("reasoning text must not be persisted: %+v", disk)
	}
	if disk[2].Content != toolResultPlaceholder {
		t.Fatalf("tool output = %q, want the placeholder", disk[2].Content)
	}
	// The call itself must survive so the restored model can re-run the tool.
	if len(disk[1].ToolCalls) != 1 || disk[1].ToolCalls[0].Function.Name != "read" || disk[1].ToolCalls[0].Function.Arguments != readArgs || disk[1].ToolCalls[0].ID != "call_1" {
		t.Fatalf("tool call must survive for re-running: %+v", disk[1].ToolCalls)
	}
	if disk[0].Content != "read the file" || disk[3].Content != "done" {
		t.Fatalf("conversation text must survive: %+v", disk)
	}

	memory := sanitizeHistoryMessages(messages)
	if memory[1].ReasoningContent != "I should call read" {
		t.Fatalf("the in-memory profile must keep the reasoning text: %+v", memory[1])
	}
	if memory[2].Content != bigOutput {
		t.Fatal("the in-memory profile must keep the tool output verbatim")
	}
}

// TestDiskProfileKeepsToolPairing: dropping tool output must not orphan the tool
// call, otherwise the restored history would be repaired by deleting the call.
func TestDiskProfileKeepsToolPairing(t *testing.T) {
	t.Parallel()
	commandArgs := string(mustJSON(map[string]string{"command": "echo hi"}))
	messages := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "run"},
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{{
			ID:       "call_1",
			Type:     openai.ToolTypeFunction,
			Function: openai.FunctionCall{Name: "command", Arguments: commandArgs},
		}}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call_1", Content: "hi"},
	}
	disk := sanitizeHistoryMessagesForDisk(messages)
	if len(disk) != 3 {
		t.Fatalf("tool round must survive with its pairing intact, got %d messages", len(disk))
	}
	if len(disk[1].ToolCalls) != 1 || disk[2].Role != openai.ChatMessageRoleTool {
		t.Fatalf("pairing broken by the disk profile: %+v", disk)
	}
}

func TestLegacyHistoryOnlyLoadDoesNotMigrate(t *testing.T) {
	t.Parallel()
	a := newIsolatedTestApp(t)
	if err := a.ensureInitialized(); err != nil {
		t.Fatal(err)
	}
	const id = "legacy-migrate-on-read"
	history := []openai.ChatCompletionMessage{{Role: "user", Content: "keep my question"}, {Role: "assistant", Content: "keep my answer"}}
	path := a.historyDiskPaths(id)[0]
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeCompressedHistoryPayload(path, history); err != nil {
		t.Fatal(err)
	}
	first, err := a.LoadSession(id)
	if err != nil || first.HasSnapshot || len(first.Messages) != 2 {
		t.Fatalf("legacy history did not load: %+v %v", first, err)
	}
	if _, err := os.Stat(a.sessionSnapshotPath(id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy read wrote a canonical snapshot: %v", err)
	}
	reopened := newAppState(a.AppDataDir())
	second, err := reopened.LoadSession(id)
	if err != nil || second.HasSnapshot || len(second.Messages) != len(first.Messages) || second.Messages[1]["content"] != "keep my answer" {
		t.Fatalf("reopened legacy session: %+v %v", second, err)
	}
}

func TestLegacySessionIndexReadsOriginalQuestionFromCompactedHistory(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const id = "packed-index"
	history := []openai.ChatCompletionMessage{
		turnNoticeMessage(extraRootsTurnNotice, ConfigState{}),
		encodeFastCompactHistory([]fastCompactEntry{
			{Role: "user", Content: "first question"},
			{Role: "tool_call", Name: "read", ToolCallID: "one"},
			{Role: "assistant", Content: "answer"},
		}),
		{Role: "assistant"},
		{Role: "user", Content: "next question"},
	}
	if err := writeCompressedHistoryPayload(a.historyDiskPaths(id)[0], history); err != nil {
		t.Fatal(err)
	}
	got := a.legacySessionIndexEntry(id)
	if got.Title != "first question" || got.FirstPrompt != got.Title || got.MessageCount != 3 {
		t.Errorf("legacy index disagrees with the recovered transcript: %+v", got)
	}
	if prompt := firstPromptFromHistory(history); prompt != "first question" {
		t.Fatalf("backfill exposed a compression wrapper as the prompt: %q", prompt)
	}
}

func TestHistorySyncUpdatesPreviouslyMaterializedSnapshot(t *testing.T) {
	t.Parallel()
	a := newIsolatedChatTestApp(t)
	const id = "headless-follow-up"
	history := []openai.ChatCompletionMessage{{Role: "user", Content: "first"}, {Role: "assistant", Content: "answer one"}}
	a.saveHistory(id, history)
	if err := a.syncSessionIndexFromHistory(id); err != nil {
		t.Fatal(err)
	}
	snapshot, err := a.LoadSession(id)
	if err != nil {
		t.Fatal(err)
	}
	snapshot.Messages = append(snapshot.Messages, map[string]any{"role": "tool_call", "name": "read", "result": "original"})
	if err := a.SaveSession(snapshot); err != nil {
		t.Fatal(err)
	}
	history = append(history, openai.ChatCompletionMessage{Role: "user", Content: "next"}, openai.ChatCompletionMessage{Role: "assistant", Content: "answer two"})
	a.saveHistory(id, history)
	if err := a.syncSessionIndexFromHistory(id); err != nil {
		t.Fatal(err)
	}
	snapshot, err = a.LoadSession(id)
	if err != nil || len(snapshot.Messages) != 5 || snapshot.Messages[2]["name"] != "read" || snapshot.Messages[4]["content"] != "answer two" {
		t.Fatalf("history sync lost existing records or new messages: %+v, %v", snapshot, err)
	}
}

func TestSessionWorkspacePreservesExactDirectoryName(t *testing.T) {
	app := newIsolatedChatTestApp(t)
	base := t.TempDir()
	for i, suffix := range []string{"", "\u00a0"} {
		root := filepath.Join(base, "Project"+suffix)
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		id := []string{"plain", "spaced"}[i]
		entry := SessionSnapshot{ID: id, Workspace: root, Messages: []map[string]any{{"role": "user", "content": "keep this"}}}
		if err := app.SaveSession(entry); err != nil {
			t.Fatal(err)
		}
	}

	// Force disk reload, as after restarting the app.
	app.sessionMu.Lock()
	app.sessionIndexCache = nil
	app.sessionMu.Unlock()

	entries, err := app.ListSessionIndex()
	if err != nil || len(entries) != 2 {
		t.Fatalf("list session index: %v, %v", entries, err)
	}
	for _, entry := range entries {
		root := filepath.Join(base, "Project")
		if entry.ID == "spaced" {
			root += "\u00a0"
		}
		if entry.Workspace != root {
			t.Errorf("index workspace for %s = %q, want %q", entry.ID, entry.Workspace, root)
		}
		loaded, err := app.LoadSession(entry.ID)
		if err != nil || loaded.Workspace != root {
			t.Errorf("reloaded workspace for %s = %q, %v; want %q", entry.ID, loaded.Workspace, err, root)
		}
	}
}

func TestSessionEditorWritesOnlyExactWorkspace(t *testing.T) {
	app := newIsolatedChatTestApp(t)
	base := t.TempDir()
	plain := filepath.Join(base, "Project")
	spaced := plain + "\u00a0"
	for _, root := range []string{plain, spaced} {
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("same"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	if roots, err := workspaceRoots(ConfigState{Workspace: plain, ExtraRoots: normalizeExtraRoots([]string{spaced})}); err != nil || len(roots) != 2 || !samePath(roots[1], spaced) {
		t.Errorf("extra root merged into its neighbor: %q, %v", roots, err)
	}
	if workspaceUsageKey(plain) == workspaceUsageKey(spaced) {
		t.Error("neighboring workspaces share a token usage key")
	}

	// Use the same config write that persists an actual directory picker result.
	if err := app.updateConfigAndPersist(func(cfg *ConfigState) { cfg.Workspace = spaced }); err != nil {
		t.Fatal(err)
	}
	cfg, err := app.GetConfig()
	if err != nil || cfg.Workspace != spaced {
		t.Fatalf("configured workspace = %q, %v; want %q", cfg.Workspace, err, spaced)
	}
	if got := app.sessionContextConfig("new", cfg.Workspace).Workspace; got != spaced {
		t.Errorf("explicit session workspace = %q, want %q", got, spaced)
	}
	snap, err := app.ReadWorkspaceFileAt(WorkspacePathRequest{Workspace: cfg.Workspace, Path: "note.txt"})
	if err != nil {
		t.Fatal(err)
	}
	req := SaveWorkspaceFileRequest{Workspace: cfg.Workspace, Path: "note.txt", Version: snap.Version, Content: "saved only here"}
	if _, err := app.SaveWorkspaceFile(req); err != nil {
		t.Fatal(err)
	}
	for root, want := range map[string]string{plain: "same", spaced: req.Content} {
		data, err := os.ReadFile(filepath.Join(root, req.Path))
		if err != nil || string(data) != want {
			t.Errorf("workspace %q: %q, %v; want %q", root, data, err, want)
		}
	}
	if err := os.Rename(spaced, filepath.Join(base, "Moved")); err != nil {
		t.Fatal(err)
	}
	// Use the neighbors' identical initial version so a misrouted save cannot
	// appear to pass this check merely by rejecting a stale edit.
	if _, err := app.SaveWorkspaceFile(req); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing spaced workspace did not report not-exist: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(plain, req.Path)); err != nil || string(data) != "same" {
		t.Errorf("neighbor changed after folder move: %q, %v", data, err)
	}
	// Keep support for padded human-entered paths that aren't absolute until trimmed.
	if _, err := app.ReadWorkspaceFileAt(WorkspacePathRequest{Workspace: " " + plain + " ", Path: req.Path}); err != nil {
		t.Errorf("padded input compatibility: %v", err)
	}
}
