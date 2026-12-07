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

func (f runFinish) statusNotice(usage *modelRunUsageTotals, durationMS int64) openai.ChatCompletionMessage {
	window := "unknown"
	if f.contextWindow > 0 {
		window = runStatusTokens(f.contextWindow)
	}
	input := runStatusTokens(usage.input)
	if usage.unknown == usage.calls {
		input = "unknown"
	} else if usage.unknown > 0 {
		input += " (partial)"
	}
	cache := "cache unknown"
	if reported := usage.hit + usage.miss; reported > 0 {
		cache = fmt.Sprintf("cache %.1f%% (%s hit / %s miss)", 100*float64(usage.hit)/float64(reported), runStatusTokens(usage.hit), runStatusTokens(usage.miss))
	}
	status := fmt.Sprintf("Previous run (no reply needed) | context ~%s/%s (auto-compaction threshold %s) | total input %s / total output %s | %s | total time %.1fs",
		runStatusTokens(f.contextTokens), window, runStatusTokens(f.compactThreshold), input, runStatusTokens(usage.output), cache, float64(durationMS)/1000)
	return openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: turnNoticeMarker("run-status") + "snapshot\n" + status}
}

func runStatusTokens(tokens int) string {
	if tokens > 0 && tokens < 50 {
		return "<0.1k"
	}
	return fmt.Sprintf("%.1fk", float64(tokens)/1000)
}

func isRunStatusNotice(message openai.ChatCompletionMessage) bool {
	id, _, ok := parseTurnNotice(message)
	return ok && id == "run-status"
}
