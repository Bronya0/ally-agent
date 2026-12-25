// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

func TestChatModeProjectsToolOnlyBackgroundAndMeter(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg := a.config
	id := "project-chat-context"
	// Explicit fixtures exercise the exact frozen prefix used by main, export,
	// preview, and compaction, even when the machine has no user skills.
	base := &sessionContext{system: mainSystemPrompt, parts: []contextPart{
		{label: skillListingPartLabel, content: promptBlock("skills", "background", "fixture_skill_ONLY")},
		{label: memoryIndexPartLabel, content: promptBlock("memory-index", "reference-only", "fixture_memory_ONLY")},
		{label: "project", content: promptBlock("project-instructions", "lower-than-core", "keep_project_fact")},
	}}
	a.mu.Lock()
	prefix := a.requestPrefixLocked(id)
	prefix.context, prefix.workspaceMapReady = base, true
	a.mu.Unlock()
	check := func(msgs []openai.ChatCompletionMessage, wantTools bool) {
		t.Helper()
		raw, _ := json.Marshal(msgs)
		text := string(raw)
		if !strings.Contains(text, "keep_project_fact") {
			t.Fatal("project context lost")
		}
		for _, x := range []string{"fixture_skill_ONLY", "fixture_memory_ONLY"} {
			if strings.Contains(text, x) != wantTools {
				t.Fatalf("wrong mode background %s: %s", x, text)
			}
		}
	}
	check(a.buildSessionPrefixMessages(id, cfg, nil, ChatMode), false)
	check(a.buildSessionPrefixMessages(id, cfg, nil, StandardMode), true)
	check(a.buildMessages(ChatRequest{SessionID: id, ToolMode: ChatMode, Message: "hi"}, cfg, nil), false)
	dump, err := a.ExportSessionContext(id, cfg, ChatMode)
	if err != nil || strings.Contains(dump, "fixture_skill_ONLY") || strings.Contains(dump, "fixture_memory_ONLY") || !strings.Contains(dump, "keep_project_fact") {
		t.Fatalf("chat export: %v %s", err, dump)
	}
	chat := a.GetContextBreakdown(id, cfg.Workspace, ChatMode)
	if chat.ToolSchemas != 0 || chat.MCPCatalog != 0 {
		t.Fatalf("chat meter includes tools: %+v", chat)
	}
	for _, p := range chat.SystemPromptParts {
		if p.Label == skillListingPartLabel || p.Label == memoryIndexPartLabel {
			t.Fatalf("chat meter includes hidden tool-only part: %+v", p)
		}
	}
	standard := a.GetContextBreakdown(id, cfg.Workspace, StandardMode)
	if standard.SystemPrompt <= chat.SystemPrompt || standard.ToolSchemas == 0 {
		t.Fatalf("restoring standard lost prefix/schema: %+v", standard)
	}
	check(a.buildSessionPrefixMessages(id, cfg, nil, PTCMode), true)
}

func TestPTCRewindDropsWorkerAndNotifiesBeforeFirstCell(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	if err := a.PTCAvailable(); err != nil {
		t.Skip(err)
	}
	defer stopPTCTestWorkers(t, a)
	cfg := a.config
	id := "rewind-cell-state"
	// Seed history and actual interpreter data in the turn that will be deleted.
	if err := a.saveHistory(id, []openai.ChatCompletionMessage{{Role: "user", Content: "first"}, {Role: "assistant", Content: "first answer"}, {Role: "user", Content: "delete me"}, {Role: "assistant", Content: "deleted answer"}}); err != nil {
		t.Fatal(err)
	}
	ctx := ptcTestContext(t.Context())
	ptcTestRun(t, a, ctx, cfg, id, `deleted_turn_value = 42`)
	if _, err := a.TruncateSessionHistory(TruncateSessionHistoryRequest{SessionID: id, UserMessageIndex: 1, ExpectedContent: "delete me"}); err != nil {
		t.Fatal(err)
	}
	r := ptcTestRun(t, a, ctx, cfg, id, `print("deleted_turn_value" in globals())`)
	if !r.StateReset || r.Output != "False\n" {
		t.Fatalf("rewind retained deleted-turn PTC data: %+v", r)
	}
	a.dropPTC(id)
	recorder := &compactRecorder{done: make(chan struct{})}
	a.events = nativeEventSink{send: recorder.Emit}
	srv := &planCheckServer{script: func(round int, request string) string {
		fresh := strings.Contains(request, "The Python namespace is fresh")
		if round == 1 {
			if !fresh {
				t.Error("model received no pre-execution namespace notice")
			}
			return sseChatToolCallChunk("ptc-new", ptcToolName, `{"code":"x=2;print(x)","description":"initialize new state"}`) + sseChatFinishChunk("tool_calls") + sseDone
		}
		if round == 2 {
			if fresh {
				t.Error("fresh-state notice leaked after successful call")
			}
			return sseChatToolCallChunk("ptc-next", ptcToolName, `{"code":"print(x+1)","description":"reuse state"}`) + sseChatFinishChunk("tool_calls") + sseDone
		}
		if !strings.Contains(request, "state_reset=false") || !strings.Contains(request, "3") {
			t.Error("expected retained state")
		}
		return sseChatChunk("done") + sseChatFinishChunk("stop") + sseDone
	}}
	server := httptest.NewServer(srv.handler())
	defer server.Close()
	cfg.APIFormat = apiFormatOpenAIChat
	cfg.BaseURL, cfg.Model, cfg.APIKeys, cfg.MaxTokens = server.URL+"/v1", "test-model", []string{"test-key"}, 128
	if _, err := a.StartChat(ChatRequest{SessionID: id, Message: "new turn", Config: cfg, ToolMode: PTCMode}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-recorder.done:
	case <-time.After(15 * time.Second):
		t.Fatal("run timed out")
	}
	if recorder.endStatus() != "run:done" || srv.count() != 3 {
		t.Fatalf("status=%s rounds=%d errors=%v", recorder.endStatus(), srv.count(), recorder.errorEvents())
	}
	for _, m := range a.loadSessionHistoryCopy(id) {
		if strings.Contains(m.Content, "The Python namespace is fresh") {
			t.Fatal("transient reset notice entered history")
		}
	}
}

func TestForkRejectsInterruptedReplyAndLegacyRecovery(t *testing.T) {
	for _, marker := range []openai.ChatCompletionMessage{cancelledTurnMarker(), incompleteReplyMarker()} {
		t.Run(interruptedReplyOutcome(marker), func(t *testing.T) {
			a := newIsolatedChatTestApp(t)
			id := "interrupted-fork"
			h := []openai.ChatCompletionMessage{{Role: "user", Content: "first"}, {Role: "assistant", Content: "complete"}, {Role: "user", Content: "second"}, {Role: "assistant", Content: "partial"}, marker}
			if err := a.saveHistory(id, h); err != nil {
				t.Fatal(err)
			}
			legacy := legacySessionSnapshot(id, h)
			if len(legacy.Messages) != 4 || legacy.Messages[3]["done"] != false || legacy.Messages[3]["runOutcome"] != interruptedReplyOutcome(marker) || legacy.Messages[1]["done"] != true {
				t.Fatalf("legacy lost interruption status: %+v", legacy.Messages)
			}
			if _, err := a.ForkSession(ForkSessionRequest{SourceID: id, AssistantTurnsFromEnd: 1, ExpectedContent: "partial", Presentation: legacy}); err == nil {
				t.Fatal("interrupted reply forked as completed")
			}
			legacy.Messages = legacy.Messages[:2]
			if _, err := a.ForkSession(ForkSessionRequest{SourceID: id, AssistantTurnsFromEnd: 2, ExpectedContent: "complete", Presentation: legacy}); err != nil {
				t.Fatalf("prior completed reply cannot fork: %v", err)
			}
			compacted := []openai.ChatCompletionMessage{encodeFastCompactHistory([]fastCompactEntry{{Role: "user", Content: "first"}, {Role: "assistant", Content: "partial"}, {Role: marker.Role, Content: marker.Content}})}
			if !forkSelectedInterrupted(compacted, 0, 1) || legacySessionSnapshot("compact", compacted).Messages[1]["done"] != false {
				t.Fatal("fast compaction lost interruption")
			}
		})
	}
}

// Both routes preserve the native multimodal wire input, and an idle expiry
// between inference and execution refuses a mutating script before any writes.
func TestPTCMainLoopImagesAndExpiredCell(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	if err := a.PTCAvailable(); err != nil {
		t.Skip(err)
	}
	defer stopPTCTestWorkers(t, a)
	cfg := a.config
	cfg.Workspace = t.TempDir()
	id := "ptc-image-and-expiry"
	data := imageTestPNG(t)
	dataURL := generatedImageDataURL(data, "image/png")
	filePath := filepath.Join(cfg.Workspace, "fixture.png")
	if err := os.WriteFile(filePath, data, 0600); err != nil {
		t.Fatal(err)
	}
	recorder := &compactRecorder{done: make(chan struct{})}
	a.events = nativeEventSink{send: recorder.Emit}
	srv := &planCheckServer{script: func(round int, request string) string {
		var req openai.ChatCompletionRequest
		if err := json.Unmarshal([]byte(request), &req); err != nil {
			t.Error(err)
		}
		images := 0
		for _, m := range req.Messages {
			if m.Role != openai.ChatMessageRoleUser {
				continue
			}
			for _, part := range m.MultiContent {
				if part.ImageURL != nil && part.ImageURL.URL == dataURL {
					images++
				}
			}
		}
		switch round {
		case 1:
			if images != 1 {
				t.Errorf("user image not supplied natively: %d", images)
			}
			return sseChatToolCallChunk("ptc-read", ptcToolName, `{"code":"r=tools.read(files=[{'path':'fixture.png'}]); print(r['outcome']); x=1","description":"read image"}`) + sseChatFinishChunk("tool_calls") + sseDone
		case 2:
			if images != 2 {
				t.Errorf("nested read image did not reach native model inputs: %d", images)
			}
			if strings.Contains(request, "The Python namespace is fresh") {
				t.Error("unexpected first-cell state notice")
			}
			// Simulate the idle timer expiring after the provider has received
			// the old-state request, but before it returns the next cell.
			a.dropPTC(id)
			return sseChatToolCallChunk("stale-cell", ptcToolName, `{"code":"tools.create(path='must-not-exist.txt',content='unexpected'); print(x)","description":"stale mutation"}`) + sseChatFinishChunk("tool_calls") + sseDone
		default:
			if !strings.Contains(request, "E_PTC_STATE_RESET") || !strings.Contains(request, "The Python namespace is fresh") {
				t.Error("expiry was not reported before retry")
			}
			return sseChatChunk("done") + sseChatFinishChunk("stop") + sseDone
		}
	}}
	server := httptest.NewServer(srv.handler())
	defer server.Close()
	cfg.APIFormat = apiFormatOpenAIChat
	cfg.BaseURL, cfg.Model, cfg.APIKeys, cfg.MaxTokens = server.URL+"/v1", "test-model", []string{"test-key"}, 128
	if _, err := a.StartChat(ChatRequest{SessionID: id, Message: "look at images", Config: cfg, ToolMode: PTCMode, Attachments: []AttachmentInput{{ID: "fixture-paste", Name: "paste.png", Kind: "image", Type: "image/png", DataURL: dataURL}}}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-recorder.done:
	case <-time.After(15 * time.Second):
		t.Fatal("run timed out")
	}
	if recorder.endStatus() != "run:done" || srv.count() != 3 {
		t.Fatalf("status=%s rounds=%d errors=%v", recorder.endStatus(), srv.count(), recorder.errorEvents())
	}
	if _, err := os.Stat(filepath.Join(cfg.Workspace, "must-not-exist.txt")); !os.IsNotExist(err) {
		t.Fatalf("expired script performed a mutation: %v", err)
	}
}
