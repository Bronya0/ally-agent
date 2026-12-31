// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	openai "github.com/sashabaranov/go-openai"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func commandContextHistory(content string) []openai.ChatCompletionMessage {
	return []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "run command"},
		{Role: openai.ChatMessageRoleAssistant, ToolCalls: []openai.ToolCall{{ID: "call", Type: "function", Function: openai.FunctionCall{Name: "command", Arguments: `{"command":"echo test"}`}}}},
		{Role: openai.ChatMessageRoleTool, ToolCallID: "call", Content: content},
	}
}

func TestCommandContextReturnsModelProjectionNotOutputFile(t *testing.T) {
	t.Parallel()
	a := newIsolatedChatTestApp(t)
	fullPath := filepath.Join(t.TempDir(), "output.log")
	full := strings.Repeat("FULL_OUTPUT_NOT_IN_CONTEXT\n", 10000)
	if err := os.WriteFile(fullPath, []byte(full), 0600); err != nil {
		t.Fatal(err)
	}
	expected := renderCommandResultForModel(CommandResult{Output: full, OutputFilePath: fullPath})
	if strings.Count(expected, "FULL_OUTPUT_NOT_IN_CONTEXT") >= 10000 {
		t.Fatal("test requires a reduced model output")
	}
	a.saveHistory("command-context", commandContextHistory(expected))
	got, err := a.GetCommandContextResult("command-context", "call")
	if err != nil || got != expected {
		t.Fatalf("context changed: %v, got %d bytes want %d", err, len(got), len(expected))
	}
	// A later disk output is neither necessary nor consulted by the reader.
	if err := os.Remove(fullPath); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	delete(a.histories, "command-context")
	a.mu.Unlock()
	got, err = a.GetCommandContextResult("command-context", "call")
	if err != nil || got != toolResultPlaceholder {
		t.Fatalf("must show the restored context placeholder, not resurrect output: %q %v", got, err)
	}
}

func TestMCPContextAvailableAtCompletionEvent(t *testing.T) {
	a := newIsolatedToolTestApp(t)
	const session = "in-flight"
	call := newToolCall("ToolExec", `{"name":"invalid"}`)
	call.ID = "failed-call"
	var got string
	var readErr error
	a.events = nativeEventSink{send: func(name string, p any) {
		if name == "tool:error" {
			got, readErr = a.GetMCPContextResult(session, call.ID)
		}
	}}
	out := a.executeMainToolBatch(t.Context(), a.config, "run", session, "batch", []openai.ToolCall{call})
	if readErr != nil || got == "" || got != out[0].modelJSON || !strings.Contains(got, out[0].result.Error) {
		t.Fatalf("failure not readable at event time: %q, %v", got, readErr)
	}
}

func TestMCPNativeEventOmitsOutputOnlyForDesktop(t *testing.T) {
	a := &App{}
	const body = "MCP_OUTPUT"
	o := toolOutcome{name: "ToolExec", result: toolResult{OK: true, Data: toolTextOutput{Output: body}}, json: `{"ok":true,"data":{"output":"MCP_OUTPUT"}}`}
	if a.toolEventResult(o) != o.json {
		t.Fatal("non-native host lost its wire result")
	}
	var receipt map[string]any
	a.events = nativeEventSink{send: func(name string, p any) {
		if name == "tool:result" {
			receipt = p.(map[string]any)
		}
	}}
	a.emitMainToolOutcome("run", "session", "batch", "{}", o)
	meta, _ := receipt["result"].(map[string]any)
	if meta["outcome"] != "succeeded" || meta["ok"] != true {
		t.Fatalf("missing MCP status: %+v", receipt)
	}
	if data, err := json.Marshal(receipt); err != nil || strings.Contains(string(data), body) {
		t.Fatalf("native receipt retained output: %s, %v", data, err)
	}
}

func TestMCPContextTracksLiveAndRestoredResults(t *testing.T) {
	t.Parallel()
	a := newIsolatedChatTestApp(t)
	const session = "mcp-context"
	const text = "// mcp | id=t1\n\n{\"items\":[1,2]}"
	history := commandContextHistory(text)
	for _, name := range []string{"mcp__demo__query", "ToolSearch", "ToolExec"} {
		history[1].ToolCalls[0].Function.Name = name
		a.syncToolContext(session, history)
		if got, err := a.GetMCPContextResult(session, "call"); err != nil || got != text {
			t.Fatalf("%s: %q, %v", name, got, err)
		}
	}
	a.saveHistory(session, history)
	a.syncToolContext(session, nil)
	if _, err := a.GetMCPContextResult(session, "call"); err == nil {
		t.Fatal("compaction resurrected a stale MCP result")
	}
	a.mu.Lock()
	delete(a.liveToolContext, session)
	a.mu.Unlock()
	if got, err := a.GetMCPContextResult(session, "call"); err != nil || got != text {
		t.Fatalf("in-memory history: %q, %v", got, err)
	}
	a.mu.Lock()
	delete(a.histories, session)
	a.mu.Unlock()
	if got, err := a.GetMCPContextResult(session, "call"); err == nil || got != "" {
		t.Fatalf("disk placeholder shown as output: %q, %v", got, err)
	}
}

func TestCommandContextLiveProjectionTracksCompaction(t *testing.T) {
	t.Parallel()
	a := newIsolatedChatTestApp(t)
	a.saveHistory("live", commandContextHistory("OLD_SAVED_CONTEXT"))
	a.syncToolContext("live", commandContextHistory("CURRENT_CONTEXT"))
	got, err := a.GetCommandContextResult("live", "call")
	if err != nil || got != "CURRENT_CONTEXT" {
		t.Fatalf("live context lost: %q %v", got, err)
	}
	a.rememberToolContext("live", "pending", "BOUNDED_PENDING_RESULT")
	got, err = a.GetCommandContextResult("live", "pending")
	if err != nil || got != "BOUNDED_PENDING_RESULT" {
		t.Fatalf("in-flight result lost: %q %v", got, err)
	}
	a.syncToolContext("live", []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleAssistant, Content: "compacted summary"}})
	if _, err := a.GetCommandContextResult("live", "call"); err == nil {
		t.Fatal("compaction resurrected saved old output")
	}
	if _, err := a.GetCommandContextResult("live", "pending"); err == nil {
		t.Fatal("compaction retained discarded pending output")
	}
}
