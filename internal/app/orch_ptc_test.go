// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"unicode/utf8"

	openai "github.com/sashabaranov/go-openai"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Stop and reap the interpreter before testing.TempDir cleanup: Windows
// cannot remove a workspace while the worker still holds it as its cwd.
func stopPTCTestWorkers(t *testing.T, a *App) {
	t.Helper()
	a.ptcMu.Lock()
	workers := make([]*ptcWorker, 0, len(a.ptcWorkers))
	for _, w := range a.ptcWorkers {
		workers = append(workers, w)
	}
	a.ptcMu.Unlock()
	a.stopAllPTC()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for _, w := range workers {
		select {
		case <-w.done:
		case <-deadline.C:
			t.Error("PTC worker did not exit during test cleanup")
			return
		}
	}
	a.ptcMu.Lock()
	defer a.ptcMu.Unlock()
	if len(a.ptcWorkers) != 0 {
		t.Error("PTC cleanup left a live worker")
	}
}
func ptcTestContext(ctx context.Context) context.Context {
	_, ctx = ptcPresentation(ctx, chatTools(), true)
	return ctx
}
func ptcTestRun(t *testing.T, a *App, ctx context.Context, cfg ConfigState, id, code string) ptcResult {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"code": code, "description": "test cell"})
	r := a.execPTC(ctx, cfg, id, b)
	if !r.OK {
		t.Fatalf("PTC: %+v", r)
	}
	v, ok := r.Data.(ptcResult)
	if !ok {
		t.Fatalf("unexpected result %+v", r)
	}
	return v
}
func TestPTCProbeRejectsVersionOnlyLauncher(t *testing.T) {
	dir := t.TempDir()
	name, script := "python3", "#!/bin/sh\nprintf 'Python 3.11.7\\n'\n"
	if runtime.GOOS == "windows" {
		name, script = "python3.cmd", "@echo off\r\necho Python 3.11.7\r\n"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if exe, err := findPTCPython(t.Context()); !errors.Is(err, ErrPTCUnavailable) {
		t.Fatalf("version-only launcher admitted as PTC worker: %q, %v", exe, err)
	}
}

func TestPTCWindowsPrefersExecutableOverShim(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows launcher regression")
	}
	real, err := findPTCPython(t.Context())
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "python3.cmd"), []byte("@echo off\r\necho Python 3.11.7\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+filepath.Dir(real))
	exe, err := findPTCPython(t.Context())
	if err != nil || !strings.EqualFold(exe, real) {
		t.Fatalf("expected executable %q, got %q: %v", real, exe, err)
	}
	a := &App{}
	defer stopPTCTestWorkers(t, a)
	r := ptcTestRun(t, a, ptcTestContext(t.Context()), ConfigState{Workspace: t.TempDir()}, "shim", "print(123)")
	if r.Output != "123\n" || r.Error != "" {
		t.Fatalf("worker handshake/output failed: %+v", r)
	}
}
func TestPTCPersistentAndIsolatedSessions(t *testing.T) {
	a := &App{}
	if err := a.PTCAvailable(); err != nil {
		t.Skip(err)
	}
	defer stopPTCTestWorkers(t, a)
	ctx := ptcTestContext(t.Context())
	cfg := ConfigState{Workspace: t.TempDir()}
	r := ptcTestRun(t, a, ctx, cfg, "one", "x=41\nprint(x)")
	if !r.StateReset || r.Output != "41\n" || r.Error != "" {
		t.Fatalf("first: %+v", r)
	}
	r = ptcTestRun(t, a, ctx, cfg, "one", "x+=1\nprint(x)")
	if r.StateReset || r.Output != "42\n" || r.Error != "" {
		t.Fatalf("second: %+v", r)
	}
	r = ptcTestRun(t, a, ctx, cfg, "two", "print('x' in globals())")
	if r.Output != "False\n" || !r.StateReset {
		t.Fatalf("isolation: %+v", r)
	}
	a.dropPTC("one")
	r = ptcTestRun(t, a, ctx, cfg, "one", "print('x' in globals())")
	if r.Output != "False\n" || !r.StateReset {
		t.Fatalf("reset: %+v", r)
	}
}
func TestPTCBindingAndOutput(t *testing.T) {
	a := &App{}
	if err := a.PTCAvailable(); err != nil {
		t.Skip(err)
	}
	defer stopPTCTestWorkers(t, a)
	ctx := ptcTestContext(t.Context())
	cfg := ConfigState{Workspace: t.TempDir()}
	r := ptcTestRun(t, a, ctx, cfg, "one", `r=tools.call("not_a_real_tool", {})
print(r["errorCode"])`)
	if !strings.Contains(r.Output, "E_TOOL_DISABLED") || len(r.Calls) != 1 {
		t.Fatalf("binding: %+v", r)
	}
	r = ptcTestRun(t, a, ctx, cfg, "one", "print(1+2)")
	if r.Output != "3\n" {
		t.Fatalf("output: %+v", r)
	}
}
func TestPTCCancellationClearsState(t *testing.T) {
	a := &App{}
	if err := a.PTCAvailable(); err != nil {
		t.Skip(err)
	}
	defer stopPTCTestWorkers(t, a)
	ctx := ptcTestContext(t.Context())
	cfg := ConfigState{Workspace: t.TempDir()}
	ptcTestRun(t, a, ctx, cfg, "one", "x=1")
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	r := ptcTestRun(t, a, short, cfg, "one", "while True: pass")
	if r.Error == "" {
		t.Fatal("expected cancellation")
	}
	r = ptcTestRun(t, a, ctx, cfg, "one", "print('x' in globals())")
	if !r.StateReset || r.Output != "False\n" {
		t.Fatalf("reset: %+v", r)
	}
}
func TestPTCPresentationAndExclusiveBatch(t *testing.T) {
	src := chatTools()
	standard, ctx := ptcPresentation(t.Context(), src, false)
	if len(standard) != len(src) {
		t.Fatal("standard changed")
	}
	a := &App{}
	r := a.execPTC(ctx, ConfigState{}, "one", []byte("{}"))
	if r.OK {
		t.Fatal("PTC in standard mode")
	}
	visible, ctx := ptcPresentation(t.Context(), src, true)
	if builtinToolDisabled(ctx, ConfigState{}, ptcToolName) || !builtinToolDisabled(ctx, ConfigState{}, "read") {
		t.Fatal("presentation mismatch")
	}
	for _, tool := range visible {
		if tool.Function.Name == "read" {
			t.Fatal("read leaked into direct schema")
		}
	}
	if len(detectToolBatchConflicts(ConfigState{}, []openai.ToolCall{
		{Function: openai.FunctionCall{Name: ptcToolName}},
		{Function: openai.FunctionCall{Name: "plan"}},
	})) != 2 {
		t.Fatal("PTC must be exclusive")
	}
}

func TestPTCParallelRealTools(t *testing.T) {
	a := NewApp()
	if err := a.PTCAvailable(); err != nil {
		t.Skip(err)
	}
	defer stopPTCTestWorkers(t, a)
	cfg := ConfigState{Workspace: t.TempDir(), ToolConcurrency: 2}
	r := ptcTestRun(t, a, ptcTestContext(t.Context()), cfg, "real", `results = tools.parallel([("calculate", {"expression":"1+2"}), {"name":"calculate","args":{"expression":"3*4"}}])
print([r["data"]["value"] for r in results])`)
	if r.Output != "[3, 12]\n" || r.Error != "" || len(r.Calls) != 2 || r.ParallelBatches != 1 {
		t.Fatalf("parallel: %+v", r)
	}
}

func TestPTCChatThroughMainLoop(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	if err := a.PTCAvailable(); err != nil {
		t.Skip(err)
	}
	defer stopPTCTestWorkers(t, a)
	recorder := &compactRecorder{done: make(chan struct{})}
	a.events = nativeEventSink{send: recorder.Emit}
	srv := &planCheckServer{script: func(round int, request string) string {
		var req openai.ChatCompletionRequest
		if err := json.Unmarshal([]byte(request), &req); err != nil {
			t.Error(err)
		}
		if len(req.Messages) == 0 || req.Messages[0].Role != openai.ChatMessageRoleSystem {
			t.Error("missing system prompt")
		} else {
			system := req.Messages[0].Content
			if !strings.Contains(system, "Program-only tools") || strings.Contains(system, "Plan the next exploration batch before calling tools") || strings.Contains(system, "x-ally-purpose-field") {
				t.Error("incorrect PTC-specific wire prompt")
			}
			if strings.Count(system, `<prompt-block name="ptc-sdk"`) != 1 {
				t.Error("SDK duplicated")
			}
		}
		if round == 1 {
			hasPTC, hasRead := false, false
			for _, tool := range req.Tools {
				if tool.Function != nil {
					hasPTC = hasPTC || tool.Function.Name == ptcToolName
					hasRead = hasRead || tool.Function.Name == "read"
				}
			}
			if !hasPTC || hasRead {
				t.Error("incorrect tool presentation")
			}
			return sseChatToolCallChunk("ptc1", ptcToolName, `{"code":"schema = tools.describe('calculate')[0]; a, b = tools.parallel([('calculate', {'expression':'40'}), ('calculate', {'expression':'2'})]); x = a['data']['value'] + b['data']['value']; print(x)","description":"discover and batch calculations"}`) + sseChatFinishChunk("tool_calls") + sseDone
		}
		if round == 2 {
			if !strings.Contains(request, "state_reset=true") || !strings.Contains(request, "42") || !strings.Contains(request, "parallel batches=1; schema lookups=1") {
				t.Error("missing PTC output")
			}
			return sseChatToolCallChunk("ptc2", ptcToolName, `{"code":"print(x+1)","description":"reuse variable"}`) + sseChatFinishChunk("tool_calls") + sseDone
		}
		if !strings.Contains(request, "43") {
			t.Error("missing retained value")
		}
		return sseChatChunk("done") + sseChatFinishChunk("stop") + sseDone
	}}
	server := httptest.NewServer(srv.handler())
	defer server.Close()
	cfg := a.config
	cfg.APIFormat = apiFormatOpenAIChat
	cfg.BaseURL = server.URL + "/v1"
	cfg.Model = "test-model"
	cfg.APIKeys = []string{"test-key"}
	cfg.MaxTokens = 128
	_, err := a.StartChat(ChatRequest{SessionID: "ptc-chat", Message: "test", Config: cfg, ToolMode: PTCMode})
	if err != nil {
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
}

func TestPTCPromptProjectionModeSwitchAndExport(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg := a.config
	id := "same-conversation"
	all := a.buildToolsForSession(id, cfg)
	base := a.buildSessionPrefixMessages(id, cfg, nil)
	direct, ctx := ptcPresentation(t.Context(), all, true)
	projected := withPTCSystemPrompt(base, ctx, direct)
	if projected[0].Content == base[0].Content || base[0].Content != mainSystemPrompt {
		t.Fatal("mutated frozen Standard prompt")
	}
	if strings.Contains(projected[0].Content, "If the next call needs a value from an earlier result, make it in a new response") {
		t.Fatal("native batching instructions leaked")
	}
	standard, standardCtx := ptcPresentation(t.Context(), all, false)
	if got := withPTCSystemPrompt(base, standardCtx, standard); got[0].Content != mainSystemPrompt {
		t.Fatal("PTC leaked after switching to Standard")
	}
	if again := withPTCSystemPrompt(base, ctx, direct); again[0].Content != projected[0].Content {
		t.Fatal("PTC system prefix not stable")
	}
	noSystem := withPTCSystemPrompt([]openai.ChatCompletionMessage{{Role: "user", Content: "task"}}, ctx, direct)
	if len(noSystem) != 2 || noSystem[0].Role != "system" || !strings.Contains(noSystem[0].Content, "ptc-sdk") {
		t.Fatal("PTC guidance missing with built-in context disabled")
	}
	p, err := a.ExportSessionContext(id, cfg, PTCMode)
	if err != nil || !strings.Contains(p, "ptc-sdk") || strings.Contains(p, "Plan the next exploration batch before calling tools") {
		t.Fatalf("PTC export incorrect: %v", err)
	}
	p, err = a.ExportSessionContext(id, cfg, StandardMode)
	if err != nil || strings.Contains(p, "ptc-sdk") {
		t.Fatalf("Standard export incorrect: %v", err)
	}
}

func TestPTCDiscoveryUsesFrozenBindings(t *testing.T) {
	a := NewApp()
	if err := a.PTCAvailable(); err != nil {
		t.Skip(err)
	}
	defer stopPTCTestWorkers(t, a)
	all := chatTools()
	var enabled []openai.Tool
	var want ptcDefinition
	for _, t := range all {
		if t.Function.Name == "remote_read" || t.Function.Name == "ask" {
			enabled = append(enabled, t)
			if t.Function.Name == "remote_read" {
				want = ptcToolDefinition(t.Function)
			}
		}
	}
	_, ctx := ptcPresentation(t.Context(), enabled, true)
	cfg := ConfigState{Workspace: t.TempDir()}
	r := ptcTestRun(t, a, ctx, cfg, "discover", `definition = tools.describe("remote_read")[0]
inspect(definition)`)
	var got ptcDefinition
	wantJSON, _ := json.Marshal(want)
	if err := json.Unmarshal([]byte(r.Output), &got); err != nil {
		t.Fatalf("lookup returned invalid JSON: %v; %s", err, r.Output)
	}
	gotJSON, _ := json.Marshal(got)
	if r.Error != "" || len(r.Calls) != 0 || r.SchemaLookups != 1 || string(gotJSON) != string(wantJSON) || want.Name == "" {
		t.Fatalf("schema mismatch: %+v", r)
	}
	for _, name := range []string{"ask", "command", "unknown"} {
		r = ptcTestRun(t, a, ctx, cfg, "discover", fmt.Sprintf("tools.describe(%q)", name))
		if r.StateReset || !strings.Contains(r.Error, "unavailable PTC binding") || len(r.Calls) != 0 {
			t.Fatalf("disabled/direct tool exposed or worker reset: %+v", r)
		}
	}
	r = ptcTestRun(t, a, ctx, cfg, "discover", `print(definition["name"])`)
	if r.StateReset || r.Error != "" || r.Output != "remote_read\n" {
		t.Fatalf("schema did not persist: %+v", r)
	}
}

func TestPTCSDKInitialBudget(t *testing.T) {
	direct, ctx := ptcPresentation(t.Context(), chatTools(), true)
	bound := ctx.Value(ptcBindingsKey{}).([]openai.Tool)
	// Compare against the previous eager catalog's full-definition payload.
	full := 0
	for _, t := range bound {
		d := ptcToolDefinition(t.Function)
		raw, _ := json.Marshal(d.Parameters)
		full += len(fmt.Sprintf("\n%s: %s\nArguments: %s\n", d.Name, d.Description, raw))
	}
	sdk := ptcSDKSection(bound, direct)
	t.Logf("initial SDK: %d bytes vs %d bytes of eager full definitions (excluding previous examples and headings)", len(sdk), full)
	if len(sdk) >= full*3/4 {
		t.Fatalf("initial SDK no longer saves at least 25%% of eager definition bytes")
	}
	for _, tdef := range bound {
		if !strings.Contains(sdk, tdef.Function.Name+":") {
			t.Errorf("available tool missing from catalog: %s", tdef.Function.Name)
		}
	}
}

func TestPTCInvalidBatchAndUTF8Output(t *testing.T) {
	a := NewApp()
	if err := a.PTCAvailable(); err != nil {
		t.Skip(err)
	}
	defer stopPTCTestWorkers(t, a)
	ctx := ptcTestContext(t.Context())
	cfg := ConfigState{Workspace: t.TempDir()}
	r := ptcTestRun(t, a, ctx, cfg, "unicode", `x = "中文"
tools.parallel([("calculate", {"expression":"2+2"}), ("calculate", [])])`)
	if r.Error == "" || len(r.Calls) != 0 || r.ParallelBatches != 0 {
		t.Fatalf("malformed batch must not execute peers: %+v", r)
	}
	r = ptcTestRun(t, a, ctx, cfg, "unicode", `print(x)
print("你好" * 10000)`)
	if r.Error != "" || r.StateReset || !utf8.ValidString(r.Output) || len(r.Output) > 12*1024 ||
		!strings.HasPrefix(r.Output, "中文\n你好") || !strings.HasSuffix(r.Output, "[output truncated]") {
		t.Fatalf("bad UTF-8 output: bytes=%d reset=%v error=%q", len(r.Output), r.StateReset, r.Error)
	}
}
