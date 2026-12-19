// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log"
	"reflect"
	"strings"
	"sync"

	"ally-dev/internal/chatgpt"
	openai "github.com/sashabaranov/go-openai"
)

// The optional protected payload lives INSIDE the atomically replaced history
// file. Older versions ignore its extra JSON field and retain the existing
// text-only history profile. No sidecar lifecycle or second file commit exists.
// The system protector uses DPAPI / the OS keychain, with no plaintext fallback.
type modelHistoryCodec struct {
	mu        sync.Mutex
	protector chatgpt.Protector
}

func newModelHistoryCodec() *modelHistoryCodec {
	return &modelHistoryCodec{protector: chatgpt.NewSystemProtector()}
}

const maxProtectedModelStateBytes = 16 * 1024 * 1024
const protectedModelStateField = "ally_model_state_v1"

// protectedModelState is the legacy v1 encrypted full-history format.
type protectedModelState struct {
	Version   int                                     `json:"version"`
	Session   string                                  `json:"session"`
	DiskHash  string                                  `json:"disk_hash"`
	History   []openai.ChatCompletionMessage          `json:"history"`
	Responses map[string]map[string][]json.RawMessage `json:"responses"`
}

type protectedModelOverlay struct {
	Version   int                                        `json:"version"`
	Session   string                                     `json:"session"`
	DiskHash  string                                     `json:"disk_hash"`
	Reasoning map[int]string                             `json:"reasoning,omitempty"`
	Responses map[string]map[int][]protectedResponseItem `json:"responses,omitempty"`
}

func modelHistoryHash(messages []openai.ChatCompletionMessage) string {
	raw, _ := json.Marshal(messages)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// Embed SDK messages in application-owned storage rows so metadata is attached
// without encoding and decoding the entire history before its final disk write.
// Only the first row carries metadata; the on-disk format remains unchanged.
type storedModelHistoryMessage struct {
	openai.ChatCompletionMessage
	modelHistoryMetadata
}

type modelHistoryMetadata struct {
	ProtectedState []byte                         `json:"ally_model_state_v1,omitempty"`
	ToolStatuses   map[string]bool                `json:"ally_tool_status_v1,omitempty"`
	ToolMetadata   map[string]toolHistoryMetadata `json:"ally_tool_metadata_v1,omitempty"`
	Task           *historyTaskBoundary           `json:"ally_task_v1,omitempty"`
}

func (m storedModelHistoryMessage) MarshalJSON() ([]byte, error) {
	// Preserve the SDK's custom message encoding (including multimodal content)
	// while adding storage-only fields to the first message object.
	message, err := json.Marshal(m.ChatCompletionMessage)
	if err != nil {
		return nil, err
	}
	metadata, err := json.Marshal(m.modelHistoryMetadata)
	if err != nil {
		return nil, err
	}
	return append(append(message[:len(message)-1], ','), metadata[1:]...), nil
}

func (a *App) modelHistoryForStorage(sessionID string, disk, history []openai.ChatCompletionMessage) any {
	if len(disk) == 0 {
		return disk
	}
	task := a.historyTaskFor(sessionID, history)
	replayOffset := 0
	if candidate, err := a.projectFastCompactHistory(context.Background(), sessionID, history); err == nil && candidate.messageChange {
		replayOffset = candidate.replayOffset(history)
		history = candidate.history
		disk = sanitizeHistoryMessagesForDisk(history)
		if task != nil {
			task.Start = candidate.tailStart
		}
	}
	return a.modelHistoryPayloadForStorage(sessionID, disk, history, task, replayOffset)
}

// replayOffset maps the rewritten tail to the still-live Responses ordinals.
func (a *App) modelHistoryPayloadForStorage(sessionID string, disk, history []openai.ChatCompletionMessage, task *historyTaskBoundary, replayOffset int) any {
	if len(disk) == 0 {
		return disk
	}
	projected, origins := sanitizeHistoryMessagesWithOrigins(history, historyProfileDisk)
	sealed := a.protectedModelHistoryForStorage(sessionID, disk, history, projected, origins, replayOffset)
	statuses, metadata := a.toolHistoryForStorage(sessionID, history)
	task = projectHistoryTask(task, history, projected, origins)
	if len(sealed) == 0 && len(statuses) == 0 && len(metadata) == 0 && task == nil {
		return disk
	}
	rows := make([]any, len(disk))
	for i := range disk {
		rows[i] = &disk[i]
	}
	rows[0] = storedModelHistoryMessage{disk[0], modelHistoryMetadata{ProtectedState: sealed, ToolStatuses: statuses, ToolMetadata: metadata, Task: task}}
	return rows
}

func (a *App) protectedModelHistoryForStorage(sessionID string, disk, history, projected []openai.ChatCompletionMessage, origins []int, replayOffset int) []byte {
	if len(disk) == 0 || a.modelHistoryCodec == nil || a.reasoningStash == nil {
		return nil
	}
	if !reflect.DeepEqual(projected, disk) {
		return nil
	}
	prefix := protectedReplayScopePrefix(sessionID)
	state := protectedModelOverlay{Version: 2, Session: sessionID}

	// Rebase untouched assistant turns by origin, not by text or call ID:
	// multiple turns may have identical visible content and reused call IDs.
	sourceOrdinals, ordinal := make([]int, len(history)), 0
	for i, m := range history {
		sourceOrdinals[i] = ordinal
		if m.Role == openai.ChatMessageRoleAssistant {
			ordinal++
		}
	}
	valid := make(map[string]int)
	for i, m := range disk {
		if m.Role != openai.ChatMessageRoleAssistant {
			continue
		}
		sourceIndex := origins[i]
		source := history[sourceIndex]
		if responsesMessageKey(0, source) != responsesMessageKey(0, m) {
			continue
		}
		valid[responsesMessageKey(sourceOrdinals[sourceIndex]+replayOffset, source)] = i
		if source.ReasoningContent != "" {
			if state.Reasoning == nil {
				state.Reasoning = make(map[int]string)
			}
			state.Reasoning[i] = source.ReasoningContent
		}
	}

	// Take immutable snapshots under the stash lock, and project the native
	// payload outside it; no storage mutation may block other provider calls.
	type taggedOutput struct {
		scope  string
		index  int
		output []json.RawMessage
	}
	var native []taggedOutput
	a.reasoningStash.mu.Lock()
	for key, entry := range a.reasoningStash.entries {
		if !strings.HasPrefix(key, prefix) || entry.payload == nil {
			continue
		}
		for messageKey, output := range entry.payload.responsesNative {
			if index, ok := valid[messageKey]; ok {
				native = append(native, taggedOutput{key, index, output})
			}
		}
	}
	a.reasoningStash.mu.Unlock()
	for _, turn := range native {
		if items := projectProtectedResponses(turn.output, disk[turn.index]); len(items) != 0 {
			if state.Responses == nil {
				state.Responses = make(map[string]map[int][]protectedResponseItem)
			}
			if state.Responses[turn.scope] == nil {
				state.Responses[turn.scope] = make(map[int][]protectedResponseItem)
			}
			state.Responses[turn.scope][turn.index] = items
		}
	}
	if len(state.Responses) == 0 {
		if len(state.Reasoning) == 0 || !protectedHistoryHasCompaction(disk) {
			return nil
		}
	}
	state.DiskHash = modelHistoryHash(disk)
	raw, err := json.Marshal(state)
	if err != nil {
		log.Print("model replay persistence unavailable: state serialization failed")
		return nil
	}
	if len(raw) > maxProtectedModelStateBytes {
		log.Printf("model replay persistence unavailable: state exceeds size limit (%d > %d bytes)", len(raw), maxProtectedModelStateBytes)
		return nil
	}
	a.modelHistoryCodec.mu.Lock()
	sealed, err := a.modelHistoryCodec.protector.Seal(raw)
	a.modelHistoryCodec.mu.Unlock()
	if err != nil {
		log.Print("model replay persistence unavailable: secure storage failed")
		return nil
	}
	return sealed
}

// Do not newly persist ordinary past reasoning for sessions which previously
// had no protected replay payload. Compaction markers still live on disk.
func protectedHistoryHasCompaction(history []openai.ChatCompletionMessage) bool {
	for _, m := range history {
		if isFastCompactHistory(m) || strings.HasPrefix(m.Content, fastCompactToolMarker) ||
			strings.HasPrefix(m.Content, fastCompactAssistantMarker) || strings.Contains(m.Content, fastCompactReasoningMarker) {
			return true
		}
	}
	return false
}

// Decrypt before taking App.mu; publishing the returned closure only after the
// session load ticket/revision check prevents a cancelled load from restoring
// stale replay state into a released or rewound session.
func (a *App) modelHistoryPayloadFromStorage(sessionID string, raw []byte, disk []openai.ChatCompletionMessage) ([]openai.ChatCompletionMessage, func()) {
	if a.modelHistoryCodec == nil || a.reasoningStash == nil || !bytes.Contains(raw, []byte(`"`+protectedModelStateField+`"`)) {
		return disk, nil
	}
	var rows []map[string]json.RawMessage
	if json.Unmarshal(raw, &rows) != nil || len(rows) == 0 {
		return disk, nil
	}
	var sealed []byte
	if json.Unmarshal(rows[0][protectedModelStateField], &sealed) != nil || len(sealed) > maxProtectedModelStateBytes+1024 {
		return disk, nil
	}
	a.modelHistoryCodec.mu.Lock()
	plain, err := a.modelHistoryCodec.protector.Open(sealed)
	a.modelHistoryCodec.mu.Unlock()
	if err != nil || len(plain) > maxProtectedModelStateBytes {
		return disk, nil
	}
	var header struct{ Version int }
	if json.Unmarshal(plain, &header) != nil {
		return disk, nil
	}
	switch header.Version {
	case 1:
		return a.legacyProtectedModelHistory(sessionID, plain, disk)
	case 2:
		return a.restoreProtectedModelOverlay(sessionID, plain, disk)
	default:
		return disk, nil
	}
}

func protectedReplayScopePrefix(sessionID string) string {
	return reasoningStashScope(openAIResponsesPromptCacheKey(sessionID)) + "\x1f"
}

func (a *App) restoreProtectedModelOverlay(sessionID string, plain []byte, disk []openai.ChatCompletionMessage) ([]openai.ChatCompletionMessage, func()) {
	var state protectedModelOverlay
	if json.Unmarshal(plain, &state) != nil || state.Session != sessionID || state.DiskHash != modelHistoryHash(disk) {
		return disk, nil
	}
	history := disk
	if len(state.Reasoning) != 0 {
		history = append([]openai.ChatCompletionMessage(nil), disk...)
		for i, reasoning := range state.Reasoning {
			if i < 0 || i >= len(history) || history[i].Role != openai.ChatMessageRoleAssistant {
				return disk, nil
			}
			history[i].ReasoningContent = reasoning
		}
	}
	keys, ordinal := make(map[int]string), 0
	for i, m := range disk {
		if m.Role == openai.ChatMessageRoleAssistant {
			keys[i] = responsesMessageKey(ordinal, m)
			ordinal++
		}
	}
	prefix := protectedReplayScopePrefix(sessionID)
	responses := make(map[string]map[string][]json.RawMessage)
	for scope, turns := range state.Responses {
		if !strings.HasPrefix(scope, prefix) {
			continue
		}
		for index, patch := range turns {
			key, ok := keys[index]
			if !ok {
				continue
			}
			if output := restoreProtectedResponses(patch, disk[index]); len(output) != 0 {
				if responses[scope] == nil {
					responses[scope] = make(map[string][]json.RawMessage)
				}
				responses[scope][key] = output
			}
		}
	}
	return history, a.publishProtectedReplay(responses, prefix)
}

// Old protected snapshots may contain raw observations. Apply the current
// legacy profile and validate the projected disk history before restoring them.
func (a *App) legacyProtectedModelHistory(sessionID string, plain []byte, disk []openai.ChatCompletionMessage) ([]openai.ChatCompletionMessage, func()) {
	var state protectedModelState
	if json.Unmarshal(plain, &state) != nil || state.Session != sessionID || state.DiskHash != modelHistoryHash(disk) {
		return disk, nil
	}
	history := sanitizeHistoryMessagesFor(state.History, historyProfileProtected)
	if modelHistoryHash(sanitizeHistoryMessagesForDisk(history)) != state.DiskHash {
		return disk, nil
	}
	return history, a.publishProtectedReplay(state.Responses, protectedReplayScopePrefix(sessionID))
}

func (a *App) publishProtectedReplay(responses map[string]map[string][]json.RawMessage, prefix string) func() {
	return func() {
		for scope, turns := range responses {
			if !strings.HasPrefix(scope, prefix) {
				continue
			}
			for key, output := range turns {
				if responsesOutputReplayable(output) {
					a.reasoningStash.appendResponses(scope, key, output)
				}
			}
		}
	}
}
