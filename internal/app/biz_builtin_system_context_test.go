// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestBuiltinSystemContextSwitchOmitsOnlyItsOwnData(t *testing.T) {
	app := newIsolatedChatTestApp(t)
	on := app.config.Clone()
	off := on.Clone()
	off.CustomPrompt = "custom-context-fixture"
	off.DisabledContext = []string{BuiltinSystemContext}
	old := app.buildSessionPrefixMessages("old", on, nil)
	if len(old) < 2 || old[0].Role != openai.ChatMessageRoleSystem || !strings.Contains(old[1].Content, "name=\"platform\"") {
		t.Fatal("default is missing the system prompt or runtime")
	}
	newPrefix := app.buildSessionPrefixMessages("new", off, nil)
	if len(newPrefix) != 1 || !isRequestContextMessage(newPrefix[0]) ||
		!strings.Contains(newPrefix[0].Content, off.CustomPrompt) || strings.Contains(newPrefix[0].Content, "name=\"platform\"") {
		t.Fatalf("unexpected prefix with built-in prompt off: %+v", newPrefix)
	}
	if got := app.buildSessionPrefixMessages("old", off, nil); got[0].Content != old[0].Content || got[1].Content != old[1].Content {
		t.Fatal("switch changed a started session")
	}
	app.refreshSessionPromptPrefix("old")
	if got := app.buildSessionPrefixMessages("old", off, nil); len(got) < 2 || got[0].Content != old[0].Content {
		t.Fatal("compaction dropped the frozen built-in setting")
	}
	allOff := off.Clone()
	allOff.DisabledContext = nil
	for _, option := range ContextLoadingOptions() {
		allOff.DisabledContext = append(allOff.DisabledContext, option.ID)
	}
	msgs := app.buildMessages(ChatRequest{SessionID: "pure", Message: "hello"}, allOff, nil)
	if len(msgs) != 1 || msgs[0].Content != "hello" || msgs[0].Role != openai.ChatMessageRoleUser {
		t.Fatalf("all switches off did not send just the user message: %+v", msgs)
	}
	total, parts, size := measureSessionPrefix(app.buildSessionContext(allOff, nil), "")
	if total != 0 || len(parts) != 0 || size != 0 {
		t.Fatalf("all switches off left phantom context: %d, %v, %d", total, parts, size)
	}
	if len(app.buildToolsForConfig(allOff)) != len(app.buildToolsForConfig(on)) {
		t.Fatal("context switch changed available tools")
	}
}

func TestAutomaticContextCanPrecedeConversationWithoutSystemPrompt(t *testing.T) {
	user := openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: "hello"}
	messages := withSessionContextBlock([]openai.ChatCompletionMessage{user}, promptBlock("mcp-tools", "reference-only", "lookup"))
	if len(messages) != 2 || leadingRequestPrefixCount(messages) != 1 || !isRequestContextMessage(messages[0]) || messages[1].Content != user.Content {
		t.Fatalf("automatic block was not sent before the user input: %+v", messages)
	}
	const budget = AutomaticContextBudgetBytes
	if automaticContextFits(messages, budget) || wireRequestMessages(messages)[0].Name != "" || !isRequestContextMessage(messages[0]) {
		t.Fatal("automatic block was not budgeted or its private name leaked")
	}
}
