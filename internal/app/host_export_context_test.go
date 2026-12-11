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
	app := newModelTestApp(t)
	sessionID := "export-context"
	app.histories[sessionID] = []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleUser, Content: "read the file"},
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

	raw, err := app.ExportSessionContext(sessionID, ConfigState{})
	if err != nil {
		t.Fatal(err)
	}

	var got []map[string]any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("export is not a JSON array: %v", err)
	}
	want := app.buildMessages(ChatRequest{SessionID: sessionID}, ConfigState{}, nil)
	if len(got) != len(want) {
		t.Fatalf("exported %d messages, a request would send %d", len(got), len(want))
	}
	if role, _ := got[0]["role"].(string); role != openai.ChatMessageRoleSystem {
		t.Fatalf("first message role = %q, want a system prompt", role)
	}
	if content, _ := got[0]["content"].(string); content == "" {
		t.Fatalf("system prompt content is empty")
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
	var imageMessage, assistantMessage map[string]any
	for _, message := range got {
		switch message["role"] {
		case openai.ChatMessageRoleUser:
			imageMessage = message
		case openai.ChatMessageRoleAssistant:
			assistantMessage = message
		}
	}
	if imageMessage == nil || assistantMessage == nil {
		t.Fatalf("export lost the saved turns: %#v", got)
	}
	if _, ok := imageMessage["MultiContent"]; ok {
		t.Fatalf("image parts leaked under a Go field name: %#v", imageMessage)
	}
	parts, ok := imageMessage["content"].([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("image message content = %#v, want text and image parts", imageMessage["content"])
	}
	if assistantMessage["reasoning_content"] != "look at the bytes" {
		t.Fatalf("assistant reasoning = %#v, want the saved thinking", assistantMessage["reasoning_content"])
	}
}
