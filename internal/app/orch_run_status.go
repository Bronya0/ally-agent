// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"fmt"

	openai "github.com/sashabaranov/go-openai"
)

func runStatusDue(step int) bool { return step > 0 && step%5 == 0 }

// appendRunStatus adds a transient request message after each five completed
// work turns. The caller retains the original history, including on retries.
func appendRunStatus(messages []openai.ChatCompletionMessage, step, used int, cfg ConfigState, remaining, budget int) []openai.ChatCompletionMessage {
	if !runStatusDue(step) {
		return messages
	}
	window := "unknown"
	if cfg.ContextWindow > 0 {
		window = fmt.Sprintf("%dK", (cfg.ContextWindow+500)/1000)
	}
	status := fmt.Sprintf("[Status note — no reply needed] Approximate context: %dK / %s tokens; automatic compaction threshold: %dK tokens.", (used+500)/1000, window, (compactThresholdLimit(cfg)+500)/1000)
	if budget > 0 {
		status += fmt.Sprintf(" Tool-call rounds remaining: %d / %d.", remaining, budget)
	}
	status += " Plan and adjust tool use according to the task, for example by retrieving only the output needed. Preserve task quality and obtain necessary evidence; avoid unnecessary context growth."
	request := make([]openai.ChatCompletionMessage, len(messages), len(messages)+1)
	copy(request, messages)
	return append(request, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: status})
}

type subagentRunStatusKey struct{}
type subagentRunStatus struct {
	step, used, budget int
	cfg                ConfigState
}

func withSubagentRunStatus(ctx context.Context, step, used int, cfg ConfigState, budget int) context.Context {
	if !runStatusDue(step) {
		return ctx
	}
	return context.WithValue(ctx, subagentRunStatusKey{}, subagentRunStatus{step: step, used: used, budget: budget, cfg: cfg})
}

func appendSubagentRunStatus(ctx context.Context, messages []openai.ChatCompletionMessage) []openai.ChatCompletionMessage {
	s, ok := ctx.Value(subagentRunStatusKey{}).(subagentRunStatus)
	if !ok {
		return messages
	}
	return appendRunStatus(messages, s.step, s.used, s.cfg, s.budget-s.step, s.budget)
}
