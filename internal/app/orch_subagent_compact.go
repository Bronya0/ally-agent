// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"fmt"
	"slices"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

// This state belongs to one delegate, not to its parent session. The original
// task and budget are pinned verbatim, as are the delegate's own instructions
// and tool grants; only its accumulated work history is replaced.
type subagentCompaction struct {
	initial                 []openai.ChatCompletionMessage
	taskStart               int
	prefixTokens            int
	catalogTokens           int
	breakdown               liveBreakdownAccumulator
	anchor                  contextAnchor
	failures                int
	recovered               bool // one overflow recovery per logical turn, including retries
	microcompactNoticeAfter string
}

func newSubagentCompaction(initial []openai.ChatCompletionMessage, taskStart int, tools []openai.Tool) *subagentCompaction {
	prefix := estimateToolSchemaTokens(tools)
	for _, m := range initial[:leadingRequestPrefixCount(initial)] {
		prefix += estimateMessageBodyTokens(m)
		if isRequestContextMessage(m) {
			prefix += estimateTokensFromText(referenceHeader)
		}
	}
	return &subagentCompaction{initial: initial, taskStart: taskStart, prefixTokens: prefix}
}

func (c *subagentCompaction) tokens(messages []openai.ChatCompletionMessage) int {
	b := c.breakdown.update(messages)
	b.SystemPrompt = c.prefixTokens // includes the fixed tool schema cost
	b.MCPCatalog = c.catalogTokens
	applyContextAnchor(&b, messages, c.anchor)
	return b.Total
}

func (c *subagentCompaction) withMcpCatalog(a *App, ctx context.Context, cfg ConfigState, messages []openai.ChatCompletionMessage) []openai.ChatCompletionMessage {
	catalog := measureMcpCatalog(a.mcpCatalogFor(ctx, cfg))
	c.catalogTokens = catalog.tokens
	return withSessionContextBlock(messages, catalog.content)
}

// Called before a work or report turn, not before every transient retry.
func (c *subagentCompaction) prepareTurn(a *App, ctx context.Context, cfg ConfigState, run *SubagentRun, messages *[]openai.ChatCompletionMessage, resumeNotice string) {
	c.recovered = false
	if used := c.tokens(*messages); used > compactThresholdLimit(cfg) {
		// No new work to reduce yet (e.g. the fixed prefix itself is large).
		for _, m := range (*messages)[len(c.initial):] {
			if m.Role == openai.ChatMessageRoleAssistant {
				// A threshold failure leaves the original history usable. The
				// shared breaker bounds repeated attempts; overflow is separate.
				_ = c.compact(a, ctx, cfg, run, messages, resumeNotice, compactReasonThreshold, used)
				break
			}
		}
	}
}

func (c *subagentCompaction) streamTurn(a *App, ctx context.Context, cfg ConfigState, run *SubagentRun, messages *[]openai.ChatCompletionMessage, instructions []openai.ChatCompletionMessage, tools []openai.Tool, resumeNotice string, step, budget int) (*modelStreamResult, bool, error) {
	ctx = withModelRetryBudget(ctx, cfg)
	canMicrocompact := toolsContainBuiltin(tools, microcompactName)
	for {
		emitted := false
		var partial []string
		// The first valid response acknowledges these exact instructions.
		// Keep them out of history until then so overflow cannot summarize them.
		request := append(*messages, instructions...)
		wire := request
		used := c.tokens(request)
		noticeAfter := ""
		if canMicrocompact {
			if notice, after := microcompactAvailableNotice(request, c.microcompactNoticeAfter); notice != "" {
				hint := openai.ChatCompletionMessage{Role: noticeRole, Content: notice}
				wire = append(wire, hint)
				// The history accumulator only caches durable/accepted
				// messages, never this temporary extra request message.
				used += estimateMessageBodyTokens(hint)
				noticeAfter = after
			}
		}
		a.publishSubagentContext(run, used)
		resp, err := a.streamAgentTurn(ctx, cfg, wire, tools, func(event modelStreamEvent) {
			// Only public text becomes a partial report if the stream breaks.
			if event.ContentDelta != "" {
				partial = append(partial, event.ContentDelta)
			}
			if event.ContentDelta != "" || event.ReasoningDelta != "" || len(event.ToolCalls) > 0 || event.Image != nil {
				emitted = true
			}
		})
		if err != nil && len(partial) > 0 {
			if text := strings.TrimSpace(strings.Join(partial, "")); text != "" {
				a.subRunsMu.Lock()
				run.Progress = text
				a.subRunsMu.Unlock()
			}
		}
		if !hasModelRetry(ctx) || !shouldRecoverContextOverflow(err, emitted, c.recovered) {
			if err == nil && resp != nil && modelResponseStopError(cfg, resp) == nil && emptyModelResponseError(resp) == nil {
				*messages = request
				if noticeAfter != "" {
					// A reminder is transient, so the provider's measurement
					// for this request must not anchor the saved prefix.
					c.microcompactNoticeAfter = noticeAfter
				} else if resp.Usage != nil && resp.Usage.PromptTokens > 0 {
					c.anchor = contextAnchor{covered: conversationMessageCount(request), tokens: resp.Usage.PromptTokens}
				}
			}
			return resp, emitted, err
		}
		c.recovered = true
		takeModelRetry(ctx)
		compactCtx := context.WithValue(ctx, modelRetryBudgetKey{}, (*modelRetryBudget)(nil))
		if compactErr := c.compact(a, compactCtx, cfg, run, messages, resumeNotice, compactReasonOverflow, c.tokens(*messages)); compactErr != nil {
			return nil, false, fmt.Errorf("%w; context overflow compaction failed: %v", err, compactErr)
		}
		if runStatusDue(step) {
			*messages = appendRunStatus(*messages, step, c.tokens(*messages), cfg, budget-step, budget)
		}
	}
}

func (c *subagentCompaction) compact(a *App, ctx context.Context, cfg ConfigState, run *SubagentRun, messages *[]openai.ChatCompletionMessage, resumeNotice, reason string, tokensBefore int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	history, _, err := prepareRunCompaction(cfg, reason, c.failures < maxConsecutiveCompactFailures, (*messages)[c.taskStart:], nil)
	if err != nil {
		return err
	}
	event := map[string]any{"id": run.ID, "sessionId": run.SessionID, "reason": reason, "tokensBefore": tokensBefore}
	a.emit("sub:compact", event)
	summary, usage, err := a.summarizeCompactHistory(ctx, cfg, "", history, nil)
	if err != nil {
		c.failures++
		a.emit("sub:compacted", map[string]any{"id": run.ID, "sessionId": run.SessionID, "reason": reason, "ok": false})
		return err
	}

	c.failures = 0
	c.microcompactNoticeAfter = ""
	c.anchor = contextAnchor{}
	a.reasoningStash.clearScope(reasoningReplayScope(cfg))
	next := slices.Insert(cloneChatMessages(c.initial), c.taskStart, openai.ChatCompletionMessage{Role: noticeRole, Name: summaryName, Content: summary})
	if resumeNotice != "" {
		next = append(next, openai.ChatCompletionMessage{Role: noticeRole, Content: resumeNotice})
	}
	*messages = c.withMcpCatalog(a, ctx, cfg, next)
	c.breakdown.reset(nil)
	a.recordSubagentUsage(ctx, run, cfg.Model, cfg.Workspace, &modelStreamResult{Content: summary, Usage: usage})
	a.subRunsMu.Lock()
	run.ContextTokens = c.tokens(*messages)
	payload := subagentEventPayload(run, map[string]any{"id": run.ID, "sessionId": run.SessionID, "reason": reason, "ok": true})
	a.subRunsMu.Unlock()
	a.emit("sub:compacted", payload)
	return nil
}
