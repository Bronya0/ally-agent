// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"ally-dev/locales"
	openai "github.com/sashabaranov/go-openai"
)

// AutomaticContextBudgetBytes bounds automatic prefixes and MCP catalogs, not
// user messages, attachments, tool results, or protocol tool schemas.
const AutomaticContextBudgetBytes = 256 * 1024

type automaticContextBudgetError struct{ message string }

func (err *automaticContextBudgetError) Error() string { return err.message }

// Keep at most one complete rune beyond the budget. An oversized source stays
// detectably oversized without allocating its entire body. The request guard
// rejects it; this bounded preview must never become a silently truncated prompt.
func appendAutomaticContextText(b *strings.Builder, text string) {
	remaining := AutomaticContextBudgetBytes + 1 - b.Len()
	if remaining <= 0 {
		return
	}
	if len(text) > remaining {
		end := remaining
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end++
		}
		text = text[:end]
	}
	b.WriteString(text)
}

func validateAutomaticContext(messages []openai.ChatCompletionMessage) error {
	if automaticContextFits(messages, 0) {
		return nil
	}
	return &automaticContextBudgetError{message: fmt.Sprintf(locales.Text("自动加载上下文超过 %d KiB，未发送模型请求。请精简项目指令、自定义提示词或清单，或在设置中关闭不需要的加载项后新建会话；不会静默丢弃规则或清单项。"), AutomaticContextBudgetBytes/1024)}
}

func automaticContextFits(messages []openai.ChatCompletionMessage, extraBytes int) bool {
	remaining := AutomaticContextBudgetBytes - extraBytes
	for _, message := range messages[:leadingRequestPrefixCount(messages)] {
		if len(message.Content) > remaining {
			return false
		}
		remaining -= len(message.Content)
	}
	return remaining >= 0
}
