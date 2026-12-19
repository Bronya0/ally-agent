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
	count := 0
	if len(messages) > 0 && messages[0].Role == openai.ChatMessageRoleSystem {
		count++
	}
	if count < len(messages) && isRequestContextMessage(messages[count]) {
		count++
	}
	return count
}

// sessionContextBlockCost matches withSessionContextBlock without copying the
// request messages or rebuilding the entire prefix for a budget estimate.
func sessionContextBlockCost(messages []openai.ChatCompletionMessage, block string) int {
	n := leadingRequestPrefixCount(messages)
	if n > 0 && isRequestContextMessage(messages[n-1]) {
		return len(promptBlockGap) + len(block)
	}
	return len(sessionContextOpen) + len(block) + len(promptBlockClose)
}

// withSessionContextBlock keeps late automatic data before the real user turn.
func withSessionContextBlock(messages []openai.ChatCompletionMessage, block string) []openai.ChatCompletionMessage {
	if block == "" {
		return messages
	}
	n := leadingRequestPrefixCount(messages)
	out := slices.Clone(messages)
	if n > 0 && isRequestContextMessage(out[n-1]) {
		body, ok := strings.CutSuffix(out[n-1].Content, promptBlockClose)
		if !ok {
			return messages
		}
		out[n-1].Content = body + promptBlockGap + block + promptBlockClose
		return out
	}
	return slices.Insert(out, n, newRequestContextMessage(sessionContextOpen+block+promptBlockClose))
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
	n := leadingRequestPrefixCount(messages)
	if n == 0 || !isRequestContextMessage(messages[n-1]) {
		return messages
	}
	wire := slices.Clone(messages)
	wire[n-1].Name = ""
	return wire
}
