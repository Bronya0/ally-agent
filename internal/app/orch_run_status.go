// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"fmt"
	"strings"
	"time"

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

// An immutable tail notice gives the next request the previous run's
// timing and usage without rewriting the cached prefix or the visible answer.
func completedTurnNotice(finishedAt time.Time, durationMS int64, steps int, usage *modelRunUsageTotals) openai.ChatCompletionMessage {
	input := runStatusTokenCount(usage.input)
	if usage.unknown == usage.calls {
		input = "unknown"
	} else if usage.unknown > 0 {
		input += " (partial)"
	}
	unit := "steps"
	if steps == 1 {
		unit = "step"
	}
	text := fmt.Sprintf("%s | %s | %d %s | %s input / %s output tokens",
		finishedAt.Format(runCompletionMinute), runStatusDuration(durationMS), steps, unit, input, runStatusTokenCount(usage.output))
	return openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: completedRunMarker + text}
}

const completedRunMarker = turnNoticePrefix + "run-status]\n"
const runCompletionMinute = "2006-01-02 15:04"

func runStatusDuration(ms int64) string {
	if text := FormatDurationMS(ms); text != "" {
		return text
	}
	return "0s"
}

func runStatusTokenCount(n int) string {
	text := compactTokenCount(n)
	if value, unit, ok := strings.Cut(text, ".0"); ok && (unit == "K" || unit == "M") {
		text = value + unit
	}
	return strings.ToLower(text)
}

func isRunStatusNotice(message openai.ChatCompletionMessage) bool {
	id, _, ok := parseTurnNotice(message)
	return ok && id == "run-status"
}
