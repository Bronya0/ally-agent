// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"slices"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

// The name marks automatic user-role context in memory only, never a
// participant on the wire or a user turn in persisted conversation history.
const requestContextMessageName = "ally-request-context"

func newRequestContextMessage(content string) openai.ChatCompletionMessage {
	return openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Name: requestContextMessageName, Content: content}
}

func isRequestContextMessage(m openai.ChatCompletionMessage) bool {
	return m.Role == openai.ChatMessageRoleUser && m.Name == requestContextMessageName
}

func isRequestPrefixMessage(m openai.ChatCompletionMessage) bool {
	return m.Role == openai.ChatMessageRoleSystem || isRequestContextMessage(m)
}

func leadingRequestPrefixCount(messages []openai.ChatCompletionMessage) int {
	if len(messages) == 0 || messages[0].Role != openai.ChatMessageRoleSystem {
		return 0
	}
	if len(messages) > 1 && isRequestContextMessage(messages[1]) {
		return 2
	}
	return 1
}

// withSessionContextBlock adds host-owned preload data inside the existing
// user-priority prefix, never after or as part of a real user message.
func withSessionContextBlock(messages []openai.ChatCompletionMessage, block string) []openai.ChatCompletionMessage {
	if block == "" || leadingRequestPrefixCount(messages) != 2 {
		return messages
	}
	body, ok := strings.CutSuffix(messages[1].Content, promptBlockClose)
	if !ok {
		return messages
	}
	out := slices.Clone(messages)
	out[1].Content = body + promptBlockGap + block + promptBlockClose
	return out
}

// splitLeadingSystemMessage extracts the single system message checked by
// streamModelResponse for adapters that put it in a top-level request field.
func splitLeadingSystemMessage(messages []openai.ChatCompletionMessage) (string, []openai.ChatCompletionMessage) {
	if len(messages) > 0 && messages[0].Role == openai.ChatMessageRoleSystem {
		return messageText(messages[0]), messages[1:]
	}
	return "", messages
}

// wireRequestMessages strips the internal marker without joining the automatic
// context and the user's own message. Neither gets written back to history here.
func wireRequestMessages(messages []openai.ChatCompletionMessage) []openai.ChatCompletionMessage {
	if leadingRequestPrefixCount(messages) != 2 {
		return messages
	}
	wire := slices.Clone(messages)
	wire[1].Name = ""
	return wire
}
