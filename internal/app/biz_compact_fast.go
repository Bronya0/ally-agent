// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"ally-dev/locales"
	openai "github.com/sashabaranov/go-openai"
)

// These legacy markers are still recognized when loading older histories.
const fastCompactToolMarker = "[Fast-compacted tool result; partial excerpt, not the full output. Do not repeat mutations.]\n"
const fastCompactReasoningMarker = "[Earlier reasoning excerpt; incomplete]\n"
const fastCompactAssistantMarker = "[Earlier assistant reply; partial excerpt]\n"
const archiveName = "ally-archive"
const fastCompactHistoryMarker = "## 历史对话（已压缩）\n\n"
const fastCompactRecordMarker = "[工具执行记录（已压缩）]\n"

// An explicit archive name distinguishes records from user-supplied text. Keeping its
// original speakers in JSON also lets snapshot recovery rebuild real UI rows,
// without displaying an application-generated record as a new user question.
type fastCompactEntry struct {
	Role       string `json:"role"`
	Content    string `json:"content"`
	Name       string `json:"name,omitempty"`
	ToolCallID string `json:"toolCallId,omitempty"`
	Purpose    string `json:"purpose,omitempty"`
	Status     string `json:"status,omitempty"`
	// Archiving removes result bodies and addresses. Keep reminder boundaries
	// and the issued ordinal so new results cannot reuse those addresses.
	CleanupResult       bool `json:"cleanupResult,omitempty"`
	CleanupReset        bool `json:"cleanupReset,omitempty"`
	MicrocompactOrdinal int  `json:"microcompactOrdinal,omitempty"`
}

type fastCompactCandidate struct {
	history       []openai.ChatCompletionMessage
	cutoff        int
	tailStart     int
	messageChange bool
	result        map[string]any
}

func isFastCompactHistory(m openai.ChatCompletionMessage) bool {
	return m.Role == openai.ChatMessageRoleUser && m.Name == archiveName && strings.HasPrefix(m.Content, fastCompactHistoryMarker)
}

func decodeFastCompactHistory(m openai.ChatCompletionMessage) ([]fastCompactEntry, bool) {
	if !isFastCompactHistory(m) {
		return nil, false
	}
	var entries []fastCompactEntry
	if json.Unmarshal([]byte(strings.TrimPrefix(m.Content, fastCompactHistoryMarker)), &entries) != nil {
		return nil, false
	}
	return entries, true
}

func encodeFastCompactHistory(entries []fastCompactEntry) openai.ChatCompletionMessage {
	data, _ := json.Marshal(entries) // Entries contain only strings.
	return openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Name: archiveName, Content: fastCompactHistoryMarker + string(data)}
}

// The UI records the original question, while buildAttachmentTextContext
// appends a manifest and optionally the entire file. Match only the visible
// question, never a substring from a file. Require the first metadata row.
func splitHistoryAttachments(content string) (prompt, firstName string) {
	const first = attachmentContextHeader + "1. "
	rest, onlyFiles := strings.CutPrefix(content, first)
	if !onlyFiles {
		var ok bool
		prompt, rest, ok = strings.Cut(content, "\n\n"+first)
		if !ok {
			return content, ""
		}
	}
	line, _, _ := strings.Cut(rest, "\n")
	meta, _, ok := strings.Cut(line, " bytes): ")
	start, comma := strings.LastIndex(meta, " ("), strings.LastIndex(meta, ", ")
	if !ok || start <= 0 || comma <= start+2 {
		return content, ""
	}
	if _, err := strconv.ParseUint(meta[comma+2:], 10, 64); err != nil {
		return content, ""
	}
	return prompt, meta[:start]
}

// User deletion addresses the visible transcript, including original questions
// inside a compacted reference record. Never match assistant/tool text there as
// if it were the user's question, or count the wrapper as another user input.
// Negative ordinals select a strictly verified suffix position (-1 = last).
func locateHistoryUser(messages []openai.ChatCompletionMessage, ordinal int, expected string) (messageIndex, entryIndex int) {
	messageIndex, entryIndex = -1, -1
	fromEnd := ordinal < 0
	order := slices.All(messages)
	if fromEnd {
		if expected == "" {
			return
		}
		order = slices.Backward(messages)
		ordinal = -(ordinal + 1)
	}
	seen := 0
	foundExact := false
	match := func(i, j int, content string) bool {
		atTarget := seen == ordinal
		seen++
		if fromEnd && !atTarget {
			return false
		}
		content = strings.TrimSpace(content)
		var firstName string
		if expected != "" && content != expected {
			content, firstName = splitHistoryAttachments(content)
		}
		exact := expected != "" && content == expected
		attachmentOnly := content == "" && firstName != "" && expected == locales.Text("附件：")+firstName
		if atTarget && (expected == "" || exact || attachmentOnly) {
			messageIndex, entryIndex = i, j
			return true
		}
		if fromEnd {
			return true // A stale suffix is not permission to delete a different turn.
		}
		if exact || (!foundExact && expected != "" && strings.Contains(content, expected)) {
			messageIndex, entryIndex = i, j
			foundExact = exact
		}
		return false
	}
	for i, m := range order {
		if entries, ok := decodeFastCompactHistory(m); ok {
			entryOrder := slices.All(entries)
			if fromEnd {
				entryOrder = slices.Backward(entries)
			}
			for j, entry := range entryOrder {
				if entry.Role != openai.ChatMessageRoleUser || isTranscriptContext(openai.ChatCompletionMessage{Role: entry.Role, Content: entry.Content}) {
					continue
				}
				if match(i, j, entry.Content) {
					return
				}
			}
		} else if m.Role == openai.ChatMessageRoleUser && !isTranscriptContext(m) && match(i, -1, textFromMessage(m)) {
			return
		}
	}
	return
}

func fastCompactAnswerText(content string) string {
	if before, _, found := strings.Cut(content, "\n\n"+fastCompactReasoningMarker); found {
		return before
	}
	if strings.HasPrefix(content, fastCompactReasoningMarker) {
		return ""
	}
	return content
}

func (a *App) prepareFastCompactHistory(ctx context.Context, sessionID string, history []openai.ChatCompletionMessage, tokensBefore int) (*fastCompactCandidate, error) {
	candidate, err := a.projectFastCompactHistory(ctx, sessionID, history)
	if err != nil {
		return nil, err
	}
	before, after := computeLiveBreakdown(history), computeLiveBreakdown(candidate.history)
	if after.Total >= before.Total && !a.reasoningStash.hasOldCompactReasoning(sessionID, history, candidate.cutoff) {
		candidate.history = cloneChatMessages(history)
		candidate.tailStart = candidate.cutoff
		candidate.messageChange = false
		candidate.result["changed"] = false
		candidate.result["toolSummaries"] = map[string]any{}
		candidate.result["toolRecords"] = []any{}
		after = before
	}
	prefix := a.getContextBreakdown(sessionID, "")
	// The request-only prefix is outside the history being projected. The
	// workspace handoff is dropped on compaction, so only before includes it.
	preload := prefix.SystemPrompt + prefix.ToolSchemas + prefix.MCPCatalog
	beforeTotal := preload + prefix.WorkspaceHandoff + before.Total
	afterTotal := preload + after.Total
	candidate.result["tokensBefore"] = beforeTotal
	candidate.result["tokensAfter"] = afterTotal
	return candidate, ctx.Err()
}

// Pure projection shared by explicit compaction and persistence. It does not
// publish history, clear replay state, or refresh session prompt snapshots.
func (a *App) projectFastCompactHistory(ctx context.Context, sessionID string, history []openai.ChatCompletionMessage) (*fastCompactCandidate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cutoff := inferHistoryTaskStart(history)
	if boundary := a.historyTaskFor(sessionID, history); boundary != nil {
		cutoff = boundary.Start
	}
	metadata := a.reasoningStash.toolHistoryMetadata(openAIResponsesPromptCacheKey(sessionID))
	statuses := a.reasoningStash.toolStatuses(openAIResponsesPromptCacheKey(sessionID))
	tools := map[string]any{}
	toolEntries := map[int]fastCompactEntry{}
	calls := map[string][]openai.ToolCall{}
	reasoningCount, assistantCount, argumentCount := 0, 0, 0
	latestPlan := latestPlanSnapshot(history)
	out := make([]openai.ChatCompletionMessage, 0, len(history))
	var entries []fastCompactEntry
	flush := func() {
		if len(entries) == 0 {
			return
		}
		out = append(out, encodeFastCompactHistory(entries))
		entries = nil
	}
	cleanupInBatch := false
	for i, m := range history[:cutoff] {
		if i%64 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if isRunStatusNotice(m) || isImageInjectionMessage(&m) {
			continue
		}
		if isFastCompactHistory(m) {
			flush()
			out = append(out, m)
			continue
		}
		switch m.Role {
		case openai.ChatMessageRoleUser, openai.ChatMessageRoleAssistant, noticeRole:
			content := messageText(m)
			if m.Role == openai.ChatMessageRoleAssistant {
				content = fastCompactAnswerText(content)
				assistantCount++
				if m.ReasoningContent != "" {
					reasoningCount++
				}
			}
			if content != "" {
				entries = append(entries, fastCompactEntry{Role: m.Role, Name: m.Name, Content: content})
			}
			for _, call := range m.ToolCalls {
				calls[call.ID] = append(calls[call.ID], call)
				argumentCount++
			}
		case openai.ChatMessageRoleTool:
			pending := calls[m.ToolCallID]
			if len(pending) == 0 {
				continue
			} // Normal hygiene owns malformed/orphaned tool messages.
			call := pending[0]
			calls[m.ToolCallID] = pending[1:]
			if len(pending) == 1 {
				delete(calls, m.ToolCallID)
			}
			meta := metadata[toolStatusIdentity(m)]
			if meta.Purpose == "" {
				meta.Purpose = toolHistoryPurpose(call, "")
			}
			status := "unknown"
			if failed, known := statuses[toolStatusIdentity(m)]; known {
				status = "success"
				if failed {
					status = "error"
				}
			}
			if meta.Status != "" {
				status = meta.Status
			}
			// Older histories may only have the formatted successful suggest result.
			// Preserve its outcome before replacing the tool result body with an excerpt.
			if status == "unknown" && normalizeToolName(call.Function.Name) == "suggest" && strings.HasPrefix(m.Content, suggestResultPrefix) {
				status = "success"
			}
			if meta.Headers == "" {
				// Legacy records have no producer provenance. Keep a known formatted
				// first header only; never scan a body for more header-looking lines.
				header := firstToolHistoryLine(m.Content)
				if strings.HasPrefix(header, "// "+normalizeToolName(call.Function.Name)+" |") {
					meta.Headers = boundedToolHistoryHeaders([]string{header})
				}
			}
			if meta.Headers == "" {
				// Same shape a live result carries: the tool name, plus an error marker
				// only when the call actually failed. There is no success token to keep
				// in sync with the live header.
				header := "// " + normalizeToolName(call.Function.Name)
				if status == "error" {
					header += " | status=error"
				}
				meta.Headers = header
			}
			content := fastCompactRecordMarker
			if meta.Purpose != "" {
				content += "目的：" + meta.Purpose + "\n"
			}
			content += meta.Headers
			if call.Function.Name == planToolName && latestPlan != "" && strings.TrimSpace(m.Content) == latestPlan {
				content += "\n\n" + m.Content // Latest structured plan is durable task state.
			}
			cleanupInBatch = cleanupInBatch || isSuccessfulMicrocompactReceipt(m.Content)
			entry := fastCompactEntry{Role: "tool_call", Content: content, Name: call.Function.Name, ToolCallID: call.ID, Purpose: meta.Purpose, Status: status, CleanupResult: ordinaryToolResult(m.Content), MicrocompactOrdinal: microcompactIssuedOrdinal(m.Content)}
			if i+1 == cutoff || history[i+1].Role != openai.ChatMessageRoleTool {
				entry.CleanupReset = cleanupInBatch
				cleanupInBatch = false
			}
			entries = append(entries, entry)
			toolEntries[i] = entry
			tools[call.ID] = content
		}
	}
	flush()
	tailStart := len(out)
	out = append(out, cloneChatMessages(history[cutoff:])...)
	changed := cutoff > 0 && (assistantCount > 0 || argumentCount > 0)
	// A user-only prefix has no tool/prompt state to compact. Preserve it verbatim.
	if !changed {
		out = cloneChatMessages(history)
		tailStart = cutoff
	}
	// Match UI cards by occurrence as well as ID. Legacy providers could reuse
	// an ID, including in the retained task, so an ID-only edit can hit it too.
	toolRecords := []any{}
	occurrences := map[string]int{}
	if changed {
		for i := len(history) - 1; i >= 0; i-- {
			m := history[i]
			if m.Role != openai.ChatMessageRoleTool {
				continue
			}
			occurrences[m.ToolCallID]++
			if entry, ok := toolEntries[i]; ok {
				toolRecords = append(toolRecords, map[string]any{"id": m.ToolCallID, "fromEnd": occurrences[m.ToolCallID], "content": entry.Content, "purpose": entry.Purpose})
			}
		}
	}
	return &fastCompactCandidate{history: out, cutoff: cutoff, tailStart: tailStart, messageChange: changed, result: map[string]any{
		"tier": "fast", "changed": changed, "keepRecent": 1,
		"toolSummaries": tools, "toolRecords": toolRecords, "reasoningCount": reasoningCount,
		"toolArgumentsCount": argumentCount, "assistantCount": assistantCount,
	}}, ctx.Err()
}

func (c *fastCompactCandidate) replayOffset(history []openai.ChatCompletionMessage) int {
	offset := 0
	for _, m := range history[:c.cutoff] {
		if m.Role == openai.ChatMessageRoleAssistant {
			offset++
		}
	}
	return offset
}

// commitFastCompactHistory applies a candidate only after its caller accepts
// the rewrite. Automatic compaction can discard an insufficient candidate and
// summarize the untouched history instead.
func (a *App) commitFastCompactHistory(sessionID string, history []openai.ChatCompletionMessage, candidate *fastCompactCandidate) (map[string]any, error) {
	if !candidate.messageChange {
		return candidate.result, nil
	}
	prefixBefore := a.getContextBreakdown(sessionID, "")
	before := computeLiveBreakdown(history)
	beforeTotal := prefixBefore.SystemPrompt + prefixBefore.ToolSchemas + prefixBefore.MCPCatalog + prefixBefore.WorkspaceHandoff + before.Total
	var task *historyTaskBoundary
	if candidate.tailStart < len(candidate.history) {
		task = &historyTaskBoundary{Start: candidate.tailStart, Key: historyTaskKey(candidate.history[candidate.tailStart])}
	}
	if err := a.saveRewrittenHistory(sessionID, candidate.history, task, candidate.replayOffset(history), func() {
		a.reasoningStash.retainFastCompactTail(sessionID, history, candidate.history, candidate.cutoff, candidate.tailStart)
	}); err != nil {
		return nil, err
	}

	result := candidate.result
	// Compare the old and rebuilt prefixes using the same text-estimate basis.
	result["tokensBefore"] = beforeTotal
	result["tokensAfter"] = a.getContextBreakdown(sessionID, "").Total
	return result, nil
}

func (a *App) fastCompactHistory(ctx context.Context, sessionID string, history []openai.ChatCompletionMessage, tokensBefore int) (map[string]any, error) {
	candidate, err := a.prepareFastCompactHistory(ctx, sessionID, history, tokensBefore)
	if err != nil {
		return nil, err
	}
	return a.commitFastCompactHistory(sessionID, history, candidate)
}

func fastCompactLeavesLessThanHalf(tokensBefore, tokensAfter int) bool {
	return tokensBefore > 0 && tokensAfter >= 0 && int64(tokensAfter)*2 < int64(tokensBefore)
}
