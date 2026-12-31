// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"encoding/json"

	"github.com/egoist/mygo/ui"
	"reflect"
	"strings"
	"testing"
)

func TestLocalCommandEventRetainsMetadataOnly(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "events"}
	a.applyToolEvent(conv, "tool:start", map[string]any{"toolCallId": "cmd", "name": "command", "args": `{"command":"go test"}`})
	a.applyToolEvent(conv, "tool:result", map[string]any{"toolCallId": "cmd", "name": "command", "result": `{"ok":true,"data":{"output":"FULL_OUTPUT_MARKER","exitCode":1,"durationMs":12,"outputFilePath":"full.log"}}`})
	msg := conv.Messages[0]
	encoded, _ := json.Marshal(msg)
	if strings.Contains(string(encoded), "FULL_OUTPUT_MARKER") || strings.Contains(string(encoded), "full.log") {
		t.Fatal("transcript retained output payload")
	}
	if int(num(toolResult(msg), "exitCode")) != 1 {
		t.Fatal("exit metadata lost")
	}
	if len(conv.uiState().CommandDetails) != 0 {
		t.Fatal("result event eagerly loaded closed details")
	}
	saved, _ := json.Marshal(snapshot(conv))
	if strings.Contains(string(saved), "FULL_OUTPUT_MARKER") {
		t.Fatal("UI snapshot persisted output")
	}
}

func TestMCPContextDetailLoadsOnlyAfterOpenAndCompletion(t *testing.T) {
	for _, early := range []bool{false, true} {
		a := &desktop{}
		conv := &conversation{ID: "session"}
		st := conv.uiState()
		const key = "mcp-call"
		a.applyToolEvent(conv, "tool:start", map[string]any{"toolCallId": key, "name": "ToolExec"})
		if early {
			a.setContextDetailOpen(conv, 0, key, true)
			if len(st.CommandDetails) != 0 {
				t.Fatal("requested a result before completion")
			}
		}
		a.applyToolEvent(conv, "tool:result", map[string]any{"toolCallId": key, "name": "ToolExec", "result": map[string]any{"outcome": "succeeded"}})
		if !early {
			if len(st.CommandDetails) != 0 {
				t.Fatal("closed card fetched a result")
			}
			a.setContextDetailOpen(conv, 0, key, true)
		}
		detail := st.CommandDetails[key]
		if detail == nil || !detail.MCP {
			t.Fatal("no MCP request after both click and result")
		}
		const body = `{"data":{"output":"MCP_DETAIL_MARKER"},"more":"two"}`
		if !publishCommandDetail(conv, conv.ID, key, detail, "// mcp | id=t1\n\n"+body, nil) || detail.Text != body || detail.Error != "" {
			t.Fatal("response lost MCP fields or remained in the error state")
		}
		if data, err := json.Marshal(snapshot(conv)); err != nil || strings.Contains(string(data), "MCP_DETAIL_MARKER") {
			t.Fatalf("opened detail must stay out of the snapshot: %v", err)
		}
		a.setContextDetailOpen(conv, 0, key, false)
		if st.ToolOpen[key] || st.CommandDetails[key] != nil {
			t.Fatal("folded MCP card retained output")
		}
		a.setContextDetailOpen(conv, 0, key, true)
		if st.CommandDetails[key] == nil || publishCommandDetail(conv, conv.ID, key, detail, "late", nil) {
			t.Fatal("a previous request can overwrite a reopened card")
		}
		conv.releaseCommandDetailsForRow(0)
		if st.ToolOpen[key] || st.CommandDetails[key] != nil {
			t.Fatal("unmounted row retained MCP output")
		}
	}
}

func TestMCPDetailPreservesDiagnostics(t *testing.T) {
	for _, content := range []string{"// mcp | truncated | id=t1\n\npartial", "// toolexec | outcome=failed\n\ndenied", "plain\n\ntext"} {
		if got := mcpDetailText(content); got != content {
			t.Fatalf("changed MCP result: %q", got)
		}
	}
}

func TestCommandDetailUsesContextAndDropsLateResponse(t *testing.T) {
	conv := &conversation{ID: "context"}
	st := conv.uiState()
	st.ToolOpen["call"] = true
	current := &commandDetail{Loading: true}
	st.CommandDetails = map[string]*commandDetail{"call": current}
	if !publishCommandDetail(conv, "context", "call", current, "<ally-command>CONTEXT_ONLY</ally-command>", nil) || current.Loading {
		t.Fatal("current context result was not accepted")
	}
	want := commandContextResult("<ally-command>CONTEXT_ONLY</ally-command>")
	if len(current.Result) == 0 || !reflect.DeepEqual(current.Result, want) {
		t.Fatalf("context result = %v", current.Result)
	}
	st.ToolOpen["call"] = false
	delete(st.CommandDetails, "call")
	if publishCommandDetail(conv, "context", "call", current, "LATE_RESULT", nil) || !reflect.DeepEqual(current.Result, want) {
		t.Fatal("closed detail accepted a late response")
	}
}

func TestLocalReadChipsAreEmpty(t *testing.T) {
	result := map[string]any{"totalLines": 100, "nextStartLine": 11, "truncated": true}
	if chips := toolChips("read", "success", nil, result); len(chips) != 0 {
		t.Fatalf("read retained badges: %v", chips)
	}
}

func TestCommandGroupCollapseReleasesChildResults(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "release", Messages: []map[string]any{groupCommand("child", "command", "success"), groupCommand("peer", "command", "success")}}
	st := conv.uiState()
	st.ToolOpen["release-explore-0"] = true
	st.ToolOpen["child"] = true
	st.CommandDetails = map[string]*commandDetail{"child": {Result: map[string]any{"_text": "CACHED_RESULT"}}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.DisableAnimations()
		ui.Column().Children(func() { a.chatMessages(conv, 0) })
	}, 800, 500)
	if !tt.HasText("CACHED_RESULT") {
		t.Fatal("test requires expanded child")
	}
	if err := tt.Click("工具分组 release-explore-0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(st.CommandDetails) != 0 || st.ToolOpen["child"] {
		t.Fatal("group retained expanded child output")
	}
}

func TestCommandEventProjectionDoesNotQueueOrMutateFullPayload(t *testing.T) {
	original := map[string]any{"name": "Command", "result": `{"ok":true,"data":{"output":"DO_NOT_QUEUE","exitCode":0}}`}
	displayed := toolEventForDisplay("tool:result", original)
	encoded, _ := json.Marshal(displayed)
	if strings.Contains(string(encoded), "DO_NOT_QUEUE") {
		t.Fatal("full payload reached UI queue")
	}
	if !strings.Contains(str(original, "result"), "DO_NOT_QUEUE") {
		t.Fatal("projection mutated backend event")
	}
	if str(commandContextResult(`{"ok":false,"error":"context failure"}`), "_text") != "context failure" {
		t.Fatal("failed command context lost error")
	}
}
