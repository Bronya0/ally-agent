// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"ally-dev/locales"
	openai "github.com/sashabaranov/go-openai"
)

// AutomaticContextBudgetBytes bounds automatic prefixes and MCP catalogs, not
// user messages, attachments, tool results, or protocol tool schemas.
const AutomaticContextBudgetBytes = 256 * 1024

type automaticContextBudgetError struct{ message string }

func (err *automaticContextBudgetError) Error() string { return err.message }

// singleLinePrefix takes the first limit runes of Join(Fields(value), " ").
// Count a separator only once another word starts. Copy unchanged runs as
// bytes so malformed input is preserved and already normalized text is free.
func singleLinePrefix(value string, limit int) (string, bool) {
	var b strings.Builder
	value = strings.TrimLeftFunc(value, unicode.IsSpace)
	from, space, count := 0, -1, 0
	prefix := func(end int) string {
		if b.Len() == 0 {
			return value[from:end]
		}
		b.WriteString(value[from:end])
		return b.String()
	}
	for i, r := range value {
		if unicode.IsSpace(r) {
			if space < 0 {
				space = i
			}
			continue
		}
		if space >= 0 {
			if count == limit {
				return prefix(space), true
			}
			if value[space:i] != " " {
				if b.Len() == 0 {
					b.Grow(min(len(value), limit*utf8.UTFMax))
				}
				b.WriteString(value[from:space])
				b.WriteByte(' ')
				from = i
			}
			count++
			space = -1
		}
		if count == limit {
			return prefix(i), true
		}
		count++
	}
	if space >= 0 {
		return prefix(space), false
	}
	return prefix(len(value)), false
}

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
	for i, message := range messages[:leadingRequestPrefixCount(messages)] {
		if isRequestContextMessage(message) {
			remaining -= len(referenceHeader)
			if i > 0 {
				remaining -= len(promptBlockGap)
			}
		}
		if len(message.Content) > remaining {
			return false
		}
		remaining -= len(message.Content)
	}
	return remaining >= 0
}
