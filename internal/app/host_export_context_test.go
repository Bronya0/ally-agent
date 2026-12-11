// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

func TestStampExportNameDatesTheFile(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 9, 15, 30, 45, 0, time.Local)
	for _, tc := range []struct{ name, want string }{
		{"ally-session.md", "ally-session-20261209-153045.md"},
		{"ally-context.json", "ally-context-20261209-153045.json"},
		{"diagram", "diagram-20261209-153045"},
	} {
		if got := stampExportName(tc.name, now); got != tc.want {
			t.Fatalf("stampExportName(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestExportSessionContextRendersRequestMessages(t *testing.T) {
	t.Parallel()
	app := newIsolatedChatTestApp(t)
	sessionID := "export-context"
	m := NewMcpManager("", nil)
	app.mcpManager = m
	m.clients["demo"] = &McpClientHandle{ServerName: "demo", Status: "connected", ToolDefs: []McpDiscoveredTool{
		{ServerName: "demo", Name: "export-mcp-fixture"},
	}}
	app.histories[sessionID] = []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "read the file"},
		{Role: openai.ChatMessageRoleUser, Content: legacyMcpCatalogPrefix + "<mcp_tools>\n[demo]\n- obsolete-tool: description\n</mcp_tools>"},
		{
			Role:    openai.ChatMessageRoleAssistant,
			Content: "checking",
			ToolCalls: []openai.ToolCall{{
				ID:       "call-1",
				Type:     openai.ToolTypeFunction,
				Function: openai.FunctionCall{Name: "read", Arguments: `{"path":"a.go"}`},
			}},
		},
		{Role: openai.ChatMessageRoleTool, Content: "file body", ToolCallID: "call-1"},
	}

	cfg := ConfigState{CustomPrompt: "export-custom-setting"}
	raw, err := app.ExportSessionContext(sessionID, cfg)
	if err != nil {
		t.Fatal(err)
	}

	var got []map[string]any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("export is not a JSON array: %v", err)
	}
	if len(got) != 5 || got[0]["role"] != openai.ChatMessageRoleSystem || got[1]["role"] != openai.ChatMessageRoleUser || got[2]["role"] != openai.ChatMessageRoleUser {
		t.Fatal("expected system, independent automatic context, user question, assistant and tool result")
	}
	system, _ := got[0]["content"].(string)
	preload, _ := got[1]["content"].(string)
	if system == "" || strings.Contains(system, cfg.CustomPrompt) || !strings.Contains(preload, cfg.CustomPrompt) || strings.Contains(preload, "read the file") || got[2]["content"] != "read the file" {
		t.Fatal("export did not keep custom settings separate from the system rules and user's task")
	}
	if strings.Contains(raw, "obsolete-tool") || strings.Contains(system, "export-mcp-fixture") || !strings.Contains(preload, "export-mcp-fixture") {
		t.Fatal("export did not replace the old history notice with the current catalog in the automatic context")
	}
	for _, block := range []string{"system-rules", "session-context", "platform", "custom-instructions", "mcp-tools"} {
		if !strings.Contains(raw, `<prompt-block name=\"`+block+`\" priority=\"`) {
			t.Fatalf("expected a readable, uniformly marked %s block", block)
		}
	}
	if app.sessionRequestPrefixes[sessionID] != nil || len(app.sessionContextSettings) != 0 {
		t.Fatal("export prematurely froze the next request")
	}
	if _, ok := got[1]["name"]; ok {
		t.Fatal("export exposed the internal prefix marker as a participant name")
	}

	var toolCalls []any
	var toolMessage map[string]any
	for _, message := range got {
		switch message["role"] {
		case openai.ChatMessageRoleAssistant:
			toolCalls, _ = message["tool_calls"].([]any)
		case openai.ChatMessageRoleTool:
			toolMessage = message
		}
	}
	if len(toolCalls) != 1 {
		t.Fatalf("assistant tool_calls = %#v, want the saved call", toolCalls)
	}
	if toolMessage == nil {
		t.Fatalf("export has no tool message: %#v", got)
	}
	if toolMessage["tool_call_id"] != "call-1" || toolMessage["content"] != "file body" {
		t.Fatalf("tool message = %#v, want the saved result", toolMessage)
	}
}

func TestExportSessionContextCarriesReasoningAndImageContent(t *testing.T) {
	t.Parallel()
	app := newModelTestApp(t)
	sessionID := "export-content-shapes"
	app.histories[sessionID] = []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, MultiContent: []openai.ChatMessagePart{
			{Type: openai.ChatMessagePartTypeText, Text: "what is this"},
			{Type: openai.ChatMessagePartTypeImageURL, ImageURL: &openai.ChatMessageImageURL{URL: "data:image/png;base64,AA=="}},
		}},
		{Role: openai.ChatMessageRoleAssistant, Content: "a pixel", ReasoningContent: "look at the bytes"},
	}

	raw, err := app.ExportSessionContext(sessionID, ConfigState{})
	if err != nil {
		t.Fatal(err)
	}

	var got []map[string]any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("export is not a JSON array: %v", err)
	}
	if len(got) != 4 || got[1]["role"] != openai.ChatMessageRoleUser || got[2]["role"] != openai.ChatMessageRoleUser || got[3]["role"] != openai.ChatMessageRoleAssistant {
		t.Fatal("export must keep the context separate from the saved image and answer")
	}
	imageMessage, assistantMessage := got[2], got[3]
	if _, ok := imageMessage["MultiContent"]; ok {
		t.Fatalf("image parts leaked under a Go field name: %#v", imageMessage)
	}
	parts, ok := imageMessage["content"].([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("image message content = %#v, want only the original text and image", imageMessage["content"])
	}
	text, _ := parts[0].(map[string]any)
	image, _ := parts[1].(map[string]any)
	url, _ := image["image_url"].(map[string]any)
	if text["text"] != "what is this" || url["url"] != "data:image/png;base64,AA==" {
		t.Fatal("adding context changed the original multimodal parts")
	}
	if assistantMessage["reasoning_content"] != "look at the bytes" {
		t.Fatalf("assistant reasoning = %#v, want the saved thinking", assistantMessage["reasoning_content"])
	}
}
