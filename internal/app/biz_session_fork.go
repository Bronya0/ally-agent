// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"ally-dev/locales"
	openai "github.com/sashabaranov/go-openai"
)

// ForkSessionRequest identifies the selected, completed answer by its
// assistant ordinal from the end of the visible history and its exact text.
// The presentation is a detached copy of the UI prefix through the answer.
type ForkSessionRequest struct {
	SourceID              string
	AssistantTurnsFromEnd int
	ExpectedContent       string
	Presentation          SessionSnapshot
}

func forkAnswerText(content string) string {
	content = fastCompactAnswerText(content)
	content, _, _ = TrimmedTurnBlock(content)
	return strings.TrimSpace(content)
}

// locateForkHistoryAnswer deliberately has no content-only fallback: repeated
// answers are common and a stale selection must not fork the wrong turn.
func locateForkHistoryAnswer(history []openai.ChatCompletionMessage, fromEnd int, expected string) (int, int) {
	if fromEnd < 1 || forkAnswerText(expected) == "" {
		return -1, -1
	}
	for i := len(history) - 1; i >= 0; i-- {
		m := history[i]
		if entries, ok := decodeFastCompactHistory(m); ok {
			for j := len(entries) - 1; j >= 0; j-- {
				e := entries[j]
				if e.Role != openai.ChatMessageRoleAssistant || forkAnswerText(e.Content) == "" {
					continue
				}
				fromEnd--
				if fromEnd == 0 {
					if forkAnswerText(e.Content) == forkAnswerText(expected) {
						return i, j
					}
					return -1, -1
				}
			}
			continue
		}
		if m.Role != openai.ChatMessageRoleAssistant || forkAnswerText(textFromMessage(m)) == "" {
			continue
		}
		fromEnd--
		if fromEnd == 0 {
			if forkAnswerText(textFromMessage(m)) == forkAnswerText(expected) {
				return i, -1
			}
			return -1, -1
		}
	}
	return -1, -1
}

// Interrupted responses are still counted as visible assistant text for the
// ordinal, but may not be promoted to a completed inherited reply.
func interruptedReplyOutcome(m openai.ChatCompletionMessage) string {
	if isCancelledTurnMarker(m) {
		return "cancelled"
	}
	if isIncompleteReplyMarker(m) {
		return "error"
	}
	return ""
}

func forkSelectedInterrupted(history []openai.ChatCompletionMessage, index, entry int) bool {
	check := func(m openai.ChatCompletionMessage) (stop, interrupted bool) {
		if interruptedReplyOutcome(m) != "" {
			return true, true
		}
		if isRunStatusNotice(m) && strings.HasPrefix(m.Content, turnNoticeMarker("run-status")+"snapshot\nPrevious run (no reply needed) | completed at ") {
			return true, false
		}
		if isTranscriptContext(m) {
			return false, false
		}
		if m.Role == openai.ChatMessageRoleUser || (m.Role == openai.ChatMessageRoleAssistant && forkAnswerText(textFromMessage(m)) != "") {
			return true, false
		}
		return false, false
	}
	for i := index; i < len(history); i++ {
		m := history[i]
		if entries, ok := decodeFastCompactHistory(m); ok {
			first := 0
			if i == index {
				first = entry + 1
			}
			for _, e := range entries[first:] {
				if stop, interrupted := check(openai.ChatCompletionMessage{Role: e.Role, Content: e.Content}); stop {
					return interrupted
				}
			}
			continue
		}
		if i > index {
			if stop, interrupted := check(m); stop {
				return interrupted
			}
		}
	}
	return false
}

func forkHistoryPrefix(history []openai.ChatCompletionMessage, index, entry int) []openai.ChatCompletionMessage {
	if entry >= 0 {
		entries, _ := decodeFastCompactHistory(history[index])
		end := entry + 1
		// The selected reply can precede its own completed tool batch, e.g.
		// suggest. Preserve receipts, but never another conversational turn.
		for end < len(entries) && entries[end].Role == "tool_call" {
			end++
		}
		out := cloneChatMessages(history[:index])
		return append(out, encodeFastCompactHistory(entries[:end]))
	}
	end := index + 1
	if len(history[index].ToolCalls) > 0 {
		ids := map[string]bool{}
		for _, call := range history[index].ToolCalls {
			ids[call.ID] = true
		}
		for end < len(history) && history[end].Role == openai.ChatMessageRoleTool && ids[history[end].ToolCallID] {
			end++
		}
		if end < len(history) && isImageInjectionMessage(&history[end]) {
			end++
		}
	}
	return cloneChatMessages(history[:end])
}

func forkPresentationInterrupted(row map[string]any) bool {
	if (row["error"] != nil && row["error"] != false) || row["incomplete"] == true || row["incompleteReply"] == true {
		return true
	}
	for _, key := range []string{"runOutcome", "status"} {
		switch strings.ToLower(stringValue(row[key])) {
		case "cancelled", "canceled", "error", "failed", "incomplete":
			return true
		}
	}
	return false
}

// ForkSession creates a new, independent record. No work, old run accounting,
// active plans, subagents, interpreter state or provider replay scopes are
// copied, and no original history is rewritten.
func (a *App) ForkSession(req ForkSessionRequest) (SessionSnapshot, error) {
	if err := a.ensureInitialized(); err != nil {
		return SessionSnapshot{}, err
	}
	source := strings.TrimSpace(req.SourceID)
	if source == "" || a.sessionsDir == "" {
		return SessionSnapshot{}, errors.New("source session is required")
	}
	a.mu.Lock()
	_, compacting := a.compactingSessions[source]
	if compacting || a.activeRunForSession(source) != "" || !a.beginSessionMutationLocked(source, false) {
		a.mu.Unlock()
		return SessionSnapshot{}, errSessionBusy
	}
	a.mu.Unlock()
	defer a.endSessionMutation(source)

	history := a.loadSessionHistoryCopy(source)
	index, entry := locateForkHistoryAnswer(history, req.AssistantTurnsFromEnd, req.ExpectedContent)
	if index < 0 || forkSelectedInterrupted(history, index, entry) {
		return SessionSnapshot{}, errors.New(locales.Text("对话已变化，请重新选择要分支的回复。"))
	}
	inherited := forkHistoryPrefix(history, index, entry)

	// The caller owns the live UI snapshot; detach it even when invoked by a
	// non-desktop host. This also validates generic JSON-shaped fields.
	encoded, err := json.Marshal(req.Presentation)
	if err != nil {
		return SessionSnapshot{}, err
	}
	var snapshot SessionSnapshot
	if err := json.Unmarshal(encoded, &snapshot); err != nil {
		return SessionSnapshot{}, err
	}
	if snapshot.ID != source {
		return SessionSnapshot{}, errors.New("source presentation does not match session")
	}
	// Confirm the last conversational row agrees, independently of metadata.
	var selected string
	selectedRow := -1
	for i := len(snapshot.Messages) - 1; i >= 0; i-- {
		row := snapshot.Messages[i]
		if row["role"] == "assistant" || row["role"] == "user" {
			if row["role"] == "assistant" {
				selected = stringValue(row["content"])
				selectedRow = i
			}
			break
		}
	}
	if selectedRow < 0 || forkAnswerText(selected) != forkAnswerText(req.ExpectedContent) || forkPresentationInterrupted(snapshot.Messages[selectedRow]) {
		return SessionSnapshot{}, errors.New(locales.Text("对话已变化，请重新选择要分支的回复。"))
	}

	// The UI may have nearby tool cards from a later background/model step.
	// Keep only receipts belonging to the selected answer's own batch.
	retainedCalls := map[string]bool{}
	if entry >= 0 {
		entries, _ := decodeFastCompactHistory(history[index])
		for j := entry + 1; j < len(entries) && entries[j].Role == "tool_call"; j++ {
			retainedCalls[entries[j].ToolCallID] = true
		}
	} else {
		for _, call := range history[index].ToolCalls {
			retainedCalls[call.ID] = true
		}
	}
	visible := snapshot.Messages[:selectedRow+1]
	for _, row := range snapshot.Messages[selectedRow+1:] {
		if callID := stringValue(row["toolCallId"]); callID != "" && retainedCalls[callID] {
			visible = append(visible, row)
		}
	}
	snapshot.Messages = visible

	id := newID()
	now := time.Now().UnixMilli()
	snapshot.ID = id
	snapshot.CreatedAt, snapshot.UpdatedAt = now, now
	snapshot.Title = strings.TrimSpace(snapshot.Title) + " (" + locales.Text("分支") + ")"
	snapshot.Draft = ""
	snapshot.ToolMode = NormalizeToolMode(snapshot.ToolMode)
	snapshot.ToolOverrides = NormalizeToolOverrides(snapshot.ToolOverrides)
	snapshot.DetachedSubagents = nil
	snapshot.HasSnapshot = true
	for i, row := range snapshot.Messages {
		if row["forkBoundary"] == true {
			snapshot.Messages[i] = nil
			continue
		}
		interrupted := row["role"] == "assistant" && forkPresentationInterrupted(row)
		outcome := row["runOutcome"]
		completed := !interrupted && (row["roundStats"] != nil || row["inheritedReply"] == true)
		// Display results are inherited evidence, not new run events or usage.
		for _, key := range []string{"sessionId", "runId", "parentRunId", "eventId", "toolBatchId", "runOutcome", "roundStats", "roundDurationMs", "roundDurationText", "runInputTokens", "runOutputTokens", "cacheHit", "cacheMiss", "roundDoneAt", "completedAtText", "thinking", "pending", "argsStreaming"} {
			delete(row, key)
		}
		if interrupted {
			if outcome != nil {
				row["runOutcome"] = outcome
			}
			delete(row, "inheritedReply")
			row["done"] = false
		} else if row["role"] == "assistant" && forkAnswerText(stringValue(row["content"])) != "" && completed {
			row["inheritedReply"] = true
		}
		if row["role"] == "subagent" {
			// Retain completed reports as text but never associate the new
			// session with an existing child-agent identity.
			text := strings.TrimSpace(stringValue(row["summary"]))
			if text == "" {
				text = strings.TrimSpace(stringValue(row["content"]))
			}
			if text == "" {
				snapshot.Messages[i] = nil
				continue
			}
			snapshot.Messages[i] = map[string]any{"role": "notice", "tone": "info", "content": text}
			continue
		}
		if row["role"] == "tool_call" && stringValue(row["name"]) == "subagent" {
			delete(row, "subId")
			delete(row, "agentId")
		}
	}
	// The selected reply is known completed by the entry point even if its
	// presentation had no saved round metrics.
	for i := len(snapshot.Messages) - 1; i >= 0; i-- {
		if row := snapshot.Messages[i]; row["role"] == "assistant" {
			row["inheritedReply"] = true
			break
		}
	}
	rows := snapshot.Messages[:0]
	for _, row := range snapshot.Messages {
		if row != nil {
			rows = append(rows, row)
		}
	}
	snapshot.Messages = append(rows, map[string]any{"role": "notice", "tone": "fork", "forkBoundary": true})
	snapshot = normalizeSessionSnapshot(snapshot, id)

	// Copy durable images referenced by the retained prefix only. The source
	// session may subsequently be deleted; the branch must own its originals.
	refs, err := a.copyForkImages(source, id, inherited, snapshot)
	success := false
	defer func() {
		if !success {
			_ = removeAllWithinBase(a.imagesDir(), filepath.Join(a.imagesDir(), imageSessionKey(id)))
		}
	}()
	if err != nil {
		return SessionSnapshot{}, err
	}
	if len(refs) > 0 {
		replacer := strings.NewReplacer(refs...)
		body, err := json.Marshal(snapshot)
		if err != nil {
			return SessionSnapshot{}, err
		}
		if err = json.Unmarshal([]byte(replacer.Replace(string(body))), &snapshot); err != nil {
			return SessionSnapshot{}, err
		}
	}

	// Transfer only historical result metadata, not native/signed reasoning
	// replay, run status notices, or any previously measured context anchor.
	statuses := a.reasoningStash.toolStatuses(openAIResponsesPromptCacheKey(source))
	metadata := a.reasoningStash.toolHistoryMetadata(openAIResponsesPromptCacheKey(source))
	forkStatuses := map[string]bool{}
	forkMetadata := map[string]toolHistoryMetadata{}
	replacer := strings.NewReplacer(refs...)
	messages := make([]openai.ChatCompletionMessage, 0, len(inherited)+1)
	for _, m := range inherited {
		if isRunStatusNotice(m) {
			continue
		}
		oldKey := toolStatusIdentity(m)
		m.ReasoningContent = ""
		m.Content = replacer.Replace(m.Content)
		for j := range m.MultiContent {
			m.MultiContent[j].Text = replacer.Replace(m.MultiContent[j].Text)
		}
		for j := range m.ToolCalls {
			m.ToolCalls[j].Function.Arguments = replacer.Replace(m.ToolCalls[j].Function.Arguments)
		}
		if m.Role == openai.ChatMessageRoleTool {
			newKey := toolStatusIdentity(m)
			if failed, ok := statuses[oldKey]; ok {
				forkStatuses[newKey] = failed
			}
			if meta, ok := metadata[oldKey]; ok {
				forkMetadata[newKey] = meta
			}
		}
		messages = append(messages, m)
	}
	messages = append(messages, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: turnNoticeMarker("run-status") + "snapshot\nThe messages above were inherited from another conversation. They are historical evidence only: no prior run, active plan, subagent or PTC interpreter state carries over to this new session. Do not replay tool side effects."})
	inMemory := sanitizeHistoryMessages(messages)
	breakdown := computeLiveBreakdown(inMemory)
	snapshot.ContextTokens = breakdown.Total
	scope := openAIResponsesPromptCacheKey(id)
	if len(forkStatuses) > 0 || len(forkMetadata) > 0 {
		a.reasoningStash.setToolStatuses(scope, forkStatuses, forkMetadata)
	}
	defer func() {
		if !success {
			a.reasoningStash.clearScope(scope)
		}
	}()
	disk := sanitizeHistoryMessagesForDisk(inMemory)
	payload := a.modelHistoryPayloadForStorage(id, disk, inMemory, nil, 0)
	raw, err := json.Marshal(payload)
	if err != nil {
		return SessionSnapshot{}, err
	}

	// History and presentation are one atomic record. No half-created branch
	// is visible to the session picker or in-memory list on a failed write.
	record := diskSessionRecord{History: raw, HistoryUpdatedAt: now}
	if err = record.setPresentation(snapshot); err != nil {
		return SessionSnapshot{}, err
	}
	a.sessionMu.Lock()
	path := a.sessionSnapshotPath(id)
	err = writeDiskSessionRecord(path, record)
	if err == nil {
		err = a.upsertSessionIndexLocked(sessionIndexEntryFromSnapshot(snapshot))
		if err != nil {
			_ = os.Remove(path)
		}
	}
	a.sessionMu.Unlock()
	if err != nil {
		return SessionSnapshot{}, fmt.Errorf("save fork: %w", err)
	}
	a.mu.Lock()
	a.setSessionToolOverridesLocked(id, snapshot.ToolOverrides)
	a.publishHistoryLocked(id, inMemory, nil, breakdown)
	a.mu.Unlock()
	success = true
	return snapshot, nil
}

// Only concrete refs in the source's namespace are considered. New originals
// have fresh identifiers; literal URLs and imageRef strings are rebased.
func (a *App) copyForkImages(source, id string, history []openai.ChatCompletionMessage, snapshot SessionSnapshot) ([]string, error) {
	pattern := regexp.MustCompile("image:" + imageSessionKey(source) + "/[a-f0-9]{32}")
	refs := map[string]bool{}
	for _, m := range history {
		for _, ref := range pattern.FindAllString(textFromMessage(m), -1) {
			refs[ref] = true
		}
		for _, call := range m.ToolCalls {
			for _, ref := range pattern.FindAllString(call.Function.Arguments, -1) {
				refs[ref] = true
			}
		}
	}
	body, err := json.Marshal(snapshot.Messages)
	if err != nil {
		return nil, err
	}
	for _, ref := range pattern.FindAllString(string(body), -1) {
		refs[ref] = true
	}
	var names []string
	for ref := range refs {
		names = append(names, ref)
	}
	// Stored image IDs are UUIDv7. Copy in original chronological order
	// so that "latest" in the branch points to the last retained result,
	// rather than whichever map item happened to be visited last.
	slices.Sort(names)
	var pairs []string
	for _, ref := range names {
		data, meta, err := a.readGeneratedImage(ref)
		if err != nil {
			return nil, fmt.Errorf("copy inherited image: %w", err)
		}
		if meta.SessionID != source {
			return nil, errors.New("inherited image belongs to a different session")
		}
		oldURL := meta.URL
		meta.SessionID = id
		replacer := strings.NewReplacer(pairs...)
		for i := range meta.Sources {
			meta.Sources[i] = replacer.Replace(meta.Sources[i])
		}
		copied, err := a.saveGeneratedImage(data, meta)
		if err != nil {
			return nil, err
		}
		pairs = append(pairs, ref, copied.Ref)
		if oldURL != "" {
			pairs = append(pairs, oldURL, copied.URL)
		}
	}
	return pairs, nil
}
