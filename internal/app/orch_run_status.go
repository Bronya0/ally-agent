// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"fmt"

	openai "github.com/sashabaranov/go-openai"
)

func runStatusDue(step int) bool { return step > 0 && step%5 == 0 }

// appendRunStatus appends the subagent's progress after each five completed turns.
// Once sent it remains in the model history until normal compaction.
func appendRunStatus(messages []openai.ChatCompletionMessage, step, used int, cfg ConfigState, remaining, budget int) []openai.ChatCompletionMessage {
	if !runStatusDue(step) {
		return messages
	}
	window := "unknown"
	if cfg.ContextWindow > 0 {
		window = fmt.Sprintf("%dK", (cfg.ContextWindow+500)/1000)
	}
	status := turnNoticeMarker("run-status") + "snapshot\n" + fmt.Sprintf("[Status note — no reply needed] Approximate context: %dK / %s tokens; automatic compaction threshold: %dK tokens.", (used+500)/1000, window, (compactThresholdLimit(cfg)+500)/1000)
	if budget > 0 {
		status += fmt.Sprintf(" Tool-call rounds remaining: %d / %d.", remaining, budget)
	}
	status += " Plan appropriately and optimize tool use according to the task, for example by retrieving only the output needed. Preserve task quality and obtain necessary evidence; avoid unnecessary context growth."
	return append(messages, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: status})
}

func isRunStatusNotice(message openai.ChatCompletionMessage) bool {
	id, _, ok := parseTurnNotice(message)
	return ok && id == "run-status"
}
