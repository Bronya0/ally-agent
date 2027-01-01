// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

func modeHasTool(tools []openai.Tool, name string) bool {
	for _, tool := range tools {
		if tool.Function != nil && normalizeToolName(tool.Function.Name) == normalizeToolName(name) {
			return true
		}
	}
	return false
}

func TestSessionToolOverridesWinWithoutChangingGlobalOrOtherSession(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg := a.config
	cfg.DisabledTools = []string{"calculate"}
	first := a.buildToolsForSession("one", cfg)
	if modeHasTool(first, "calculate") || !modeHasTool(first, "read") {
		t.Fatal("incorrect baseline")
	}
	if err := a.SetSessionToolOverrides("one", map[string]bool{"calculate": true, "read": false}); err != nil {
		t.Fatal(err)
	}
	tools, ctx := a.toolsForRunMode(t.Context(), "one", cfg, StandardMode)
	if !modeHasTool(tools, "calculate") || modeHasTool(tools, "read") {
		t.Fatal("session overrides didn't override global defaults")
	}
	if got := a.executeTool(ctx, cfg, "one", "calculate", []byte(`{"expression":"6*7"}`)); !got.OK {
		t.Fatalf("re-enabled calculation refused: %+v", got)
	}
	if got := a.executeTool(ctx, cfg, "one", "read", []byte("{}")); got.ErrorCode != "E_TOOL_DISABLED" {
		t.Fatalf("disabled read escaped: %+v", got)
	}
	other := a.buildToolsForSession("two", cfg)
	if modeHasTool(other, "calculate") || !modeHasTool(other, "read") {
		t.Fatal("override leaked to other session")
	}
	bound, pctx := a.toolsForRunMode(t.Context(), "one", cfg, PTCMode)
	if !modeHasTool(bound, ptcToolName) {
		t.Fatal("PTC missing")
	}
	program, _ := pctx.Value(ptcBindingsKey{}).([]openai.Tool)
	if !modeHasTool(program, "calculate") || modeHasTool(program, "read") {
		t.Fatal("PTC bindings ignored override")
	}
	if err := a.SetSessionToolOverrides("one", nil); err != nil {
		t.Fatal(err)
	}
	restored := a.buildToolsForSession("one", cfg)
	if modeHasTool(restored, "calculate") || !modeHasTool(restored, "read") {
		t.Fatal("reset didn't restore session defaults")
	}
}

func TestChatModeNoToolsOrCatalogAndRestoresConfiguredTools(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg := a.config
	id := "chat-only"
	base := a.buildToolsForSession(id, cfg)
	if len(base) == 0 {
		t.Fatal("fixture has no tools")
	}
	a.mu.Lock()
	catalog := measureMcpCatalog("mcp fixture catalog")
	a.requestPrefixLocked(id).mcpCatalog = &catalog
	a.mu.Unlock()
	tools, ctx := a.toolsForRunMode(t.Context(), id, cfg, ChatMode)
	if len(tools) != 0 || !chatOnly(ctx) {
		t.Fatal("chat exposed tools")
	}
	for _, name := range []string{"command", "read", "ask", "ToolExec", "http_request", "run_code", "some_unknown_tool"} {
		got := a.executeTool(ctx, cfg, id, name, []byte("{}"))
		if got.OK || got.ErrorCode != "E_TOOL_DISABLED" {
			t.Fatalf("%s escaped Chat mode: %+v", name, got)
		}
	}
	dump, err := a.ExportSessionContext(id, cfg, ChatMode)
	if err != nil || strings.Contains(dump, catalog.content) || strings.Contains(dump, "# PTC SDK") {
		t.Fatalf("chat export exposed tool catalog: %v", err)
	}
	chat := a.GetContextBreakdown(id, cfg.Workspace, ChatMode)
	if chat.ToolSchemas != 0 || chat.MCPCatalog != 0 {
		t.Fatalf("chat meter counts disabled tools: %+v", chat)
	}
	standard := a.GetContextBreakdown(id, cfg.Workspace, StandardMode)
	if standard.ToolSchemas <= 0 || standard.MCPCatalog == 0 {
		t.Fatal("standard mode lost its configured catalog")
	}
	restored, ctx := a.toolsForRunMode(ctx, id, cfg, StandardMode)
	if chatOnly(ctx) || len(restored) != len(base) {
		t.Fatal("chat projection contaminated standard")
	}
}

func TestChatModeThroughMainLoopRejectsUnexpectedTool(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	recorder := &compactRecorder{done: make(chan struct{})}
	a.events = nativeEventSink{send: recorder.Emit}
	srv := &planCheckServer{script: func(round int, request string) string {
		var req openai.ChatCompletionRequest
		if err := json.Unmarshal([]byte(request), &req); err != nil {
			t.Error(err)
		}
		if round <= 2 {
			if len(req.Tools) != 0 {
				t.Error("chat request exposed tools")
			}
			if round == 1 {
				return sseChatToolCallChunk("unexpected", "create", `{"path":"must-not-exist.txt","content":"blocked"}`) + sseChatFinishChunk("tool_calls") + sseDone
			}
			if !strings.Contains(request, "E_TOOL_DISABLED") {
				t.Error("no explicit refusal for unsolicited tool")
			}
			return sseChatChunk("chat done") + sseChatFinishChunk("stop") + sseDone
		}
		if !modeHasTool(req.Tools, "calculate") || modeHasTool(req.Tools, "read") {
			t.Error("switched Standard request did not apply overrides")
		}
		return sseChatChunk("standard done") + sseChatFinishChunk("stop") + sseDone
	}}
	server := httptest.NewServer(srv.handler())
	defer server.Close()
	cfg := a.config
	cfg.APIFormat = apiFormatOpenAIChat
	cfg.BaseURL, cfg.Model, cfg.APIKeys, cfg.MaxTokens = server.URL+"/v1", "test-model", []string{"test-key"}, 128
	cfg.DisabledTools = []string{"calculate"}
	req := ChatRequest{SessionID: "mode-run", Message: "chat", Config: cfg, ToolMode: ChatMode, ToolOverrides: map[string]bool{"calculate": true, "read": false}}
	run := func() {
		t.Helper()
		if _, err := a.StartChat(req); err != nil {
			t.Fatal(err)
		}
		select {
		case <-recorder.done:
		case <-time.After(10 * time.Second):
			t.Fatal("run timed out")
		}
		if recorder.endStatus() != "run:done" {
			t.Fatalf("run failed: %v", recorder.errorEvents())
		}
	}
	run()
	if idle := a.GetContextBreakdown(req.SessionID, cfg.Workspace, ChatMode); idle.ToolSchemas != 0 || idle.MCPCatalog != 0 {
		t.Fatalf("idle chat footer includes tools: %+v", idle)
	}
	if _, err := os.Stat(filepath.Join(cfg.Workspace, "must-not-exist.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected tool wrote a file: %v", err)
	}
	recorder = &compactRecorder{done: make(chan struct{})}
	a.events = nativeEventSink{send: recorder.Emit}
	req.ToolMode, req.Message = StandardMode, "standard"
	run()
	if srv.count() != 3 {
		t.Fatalf("requests: %d", srv.count())
	}
}
