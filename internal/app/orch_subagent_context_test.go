// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 tangssst <tangssst@qq.com>
package app

import (
	"context"
	"reflect"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestSubagentWorkspaceContext(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	redirectAppStateDir(t)
	workspace := t.TempDir()
	writeTestFile(t, workspace, "AGENTS.md", "project rule")
	writeTestFile(t, workspace, "CODEGRAPH.md", "# Code Graph\n\n- entry: internal/main.go\n")
	writeTestFile(t, workspace, "source-dir/workspace-file.go", "package source\n")
	for _, tc := range []struct {
		name         string
		disableGraph bool
		disableMap   bool
		restricted   bool
	}{
		{name: "default"},
		{name: "graph disabled", disableGraph: true},
		{name: "map disabled", disableMap: true},
		{name: "without ToolExec", restricted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			harness := newSubagentReportHarness(t, subagentTextReply("Done."))
			a := newIsolatedTestApp(t)
			a.stats = nil
			m := NewMcpManager("", nil)
			a.mcpManager = m
			m.clients["demo"] = &McpClientHandle{ServerName: "demo", Status: "connected", ToolDefs: []McpDiscoveredTool{
				{ServerName: "demo", Name: "delegate-catalog-fixture"},
			}}
			cfg := subagentReportBaseConfig(harness.server.URL, workspace)
			cfg.CustomPrompt = "custom rule"
			if tc.disableMap {
				cfg.DisabledContext = []string{"workspace_map"}
			}
			if tc.disableGraph {
				cfg.DisabledContext = []string{"code_graph"}
			}
			req := AgentDelegateRequest{Task: "fixture delegated task", Role: "fixture-reviewer", MaxSteps: 2}
			if tc.restricted {
				req.tools = []openai.Tool{rawFunctionTool("read", "", nil)}
			}
			_, err := a.executeDelegate(t.Context(), cfg, "test", req)
			if err != nil {
				t.Fatal(err)
			}
			requests := harness.recorded()
			if len(requests) != 1 {
				t.Fatalf("got %d model requests, want 1", len(requests))
			}
			messages := requests[0].Messages
			if len(messages) < 3 || messages[0].Role != "system" || messages[1].Role != "user" || messages[2].Role != "user" {
				t.Fatal("sub-agent should send one system, independent context, then its delegated task")
			}
			prompt, task := messages[1].Content, messages[2].Content
			if got := strings.Contains(prompt, "delegate-catalog-fixture"); got == tc.restricted {
				t.Fatal("MCP catalog did not follow the sub-agent's injected tools")
			}
			for i, message := range messages {
				if i != 1 && strings.Contains(message.Content, "delegate-catalog-fixture") {
					t.Fatal("MCP catalog leaked outside the sub-agent's automatic context")
				}
			}
			for _, data := range []string{"project rule", "custom rule"} {
				mustContain(t, prompt, data)
				mustNotContain(t, messages[0].Content, data)
				mustNotContain(t, task, data)
			}
			for _, data := range []string{"fixture-reviewer", "fixture delegated task"} {
				mustContain(t, task, data)
				mustNotContain(t, messages[0].Content, data)
				mustNotContain(t, prompt, data)
			}
			mustNotContain(t, prompt, "workspace-file.go")
			if got, want := strings.Contains(prompt, "source-dir/"), !tc.disableMap; got != want {
				t.Fatalf("directory presence = %t, want %t", got, want)
			}
			if got := strings.Contains(prompt, "internal/main.go"); got == tc.disableGraph {
				t.Fatalf("code graph presence = %t for disableGraph = %t", got, tc.disableGraph)
			}
		})
	}
}

func TestSubagentFileTrackingSeparatesReadsAndSuccessfulWrites(t *testing.T) {
	var reads, edits []string
	seenReads, seenEdits := map[string]bool{}, map[string]bool{}
	read := toolResult{OK: true, Data: BatchReadResult{Files: []BatchReadResultItem{{Path: "a.go"}, {Path: "missing.go", Error: "missing"}}}}
	trackFileFromToolResult("read", `{}`, &read, &reads, &edits, seenReads, seenEdits)
	ok := toolResult{OK: true}
	trackFileFromToolResult("edit", `{"path":"a.go"}`, &ok, &reads, &edits, seenReads, seenEdits)
	failed := toolResult{OK: false}
	trackFileFromToolResult("create", `{"path":"failed.go"}`, &failed, &reads, &edits, seenReads, seenEdits)
	if !reflect.DeepEqual(reads, []string{"a.go"}) || !reflect.DeepEqual(edits, []string{"a.go"}) {
		t.Fatalf("reads=%v edits=%v", reads, edits)
	}
}

func TestSubagentTracksRemoteFilesByTarget(t *testing.T) {
	var reads, edits []string
	seenReads, seenEdits := map[string]bool{}, map[string]bool{}
	result := toolResult{OK: true, Data: BatchReadResult{Files: []BatchReadResultItem{{Path: "a.go"}, {Path: "missing.go", Error: "missing"}}}}
	for _, host := range []string{"one", "two"} {
		args := `{"alias":"` + host + `","path":"a.go"}`
		trackFileFromToolResult("remote_read", args, &result, &reads, &edits, seenReads, seenEdits)
		trackFileFromToolResult("remote_edit", args, &result, &reads, &edits, seenReads, seenEdits)
		trackFileFromToolResult("remote_create_file", args, &result, &reads, &edits, seenReads, seenEdits)
	}
	want := []string{"one :: a.go", "two :: a.go"}
	if !reflect.DeepEqual(reads, want) || !reflect.DeepEqual(edits, want) {
		t.Fatalf("reads=%v edits=%v", reads, edits)
	}
}

func TestSubagentUsesFrozenParentBackgroundWithoutChatHistory(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg := ConfigState{Workspace: t.TempDir(), CustomPrompt: "original parent rules"}
	writeTestFile(t, cfg.Workspace, "AGENTS.md", "original instruction")
	parent := a.buildSessionPrefixMessages("parent", cfg, nil)
	if len(parent) != 2 {
		t.Fatalf("unexpected parent prefix: %#v", parent)
	}
	a.saveHistory("parent", []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "private conversation text"}})
	cfg.CustomPrompt = "later changed settings"
	writeTestFile(t, cfg.Workspace, "AGENTS.md", "later changed instruction")
	ctx := context.WithValue(t.Context(), delegateGroupKey{}, newDelegateGroup())
	got := a.subagentPrefix(ctx, cfg, "parent", "worker rules")
	if len(got) != 2 || got[0].Content != "worker rules" {
		t.Fatalf("worker did not keep its own rules: %#v", got)
	}
	for _, want := range []string{"original parent rules", "original instruction"} {
		mustContain(t, got[1].Content, want)
	}
	for _, avoid := range []string{"later changed", "private conversation text"} {
		mustNotContain(t, got[1].Content, avoid)
	}
}
