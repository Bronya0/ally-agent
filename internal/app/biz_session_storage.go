// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"crypto/sha256"
	"encoding/json"
	"maps"

	openai "github.com/sashabaranov/go-openai"
)

// The canonical disk history has already projected completed turns. Reuse that
// same checkpoint rather than recompacting the live model history during a UI save.
func projectArchivedToolRows(snapshot SessionSnapshot, history []openai.ChatCompletionMessage) SessionSnapshot {
	return applyArchivedToolProjection(snapshot, collectArchivedToolProjection(history))
}

type archivedToolProjection struct {
	Edits  map[string]map[int]fastCompactEntry
	Counts map[string]int
}

func (p archivedToolProjection) digest() [32]byte {
	raw, _ := json.Marshal(p)
	return sha256.Sum256(raw)
}
func collectArchivedToolProjection(history []openai.ChatCompletionMessage) archivedToolProjection {
	edits := map[string]map[int]fastCompactEntry{}
	occurrences := map[string]int{}
	for i := len(history) - 1; i >= 0; i-- {
		m := history[i]
		if m.Role == openai.ChatMessageRoleTool {
			occurrences[m.ToolCallID]++
		}
		if entries, ok := decodeFastCompactHistory(m); ok {
			for j := len(entries) - 1; j >= 0; j-- {
				entry := entries[j]
				if entry.Role != "tool_call" {
					continue
				}
				occurrences[entry.ToolCallID]++
				if edits[entry.ToolCallID] == nil {
					edits[entry.ToolCallID] = map[int]fastCompactEntry{}
				}
				edits[entry.ToolCallID][occurrences[entry.ToolCallID]] = entry
			}
		}
	}
	counts := make(map[string]int, len(edits))
	for id := range edits {
		if id == "" {
			delete(edits, id)
			continue
		}
		counts[id] = occurrences[id]
	}
	return archivedToolProjection{Edits: edits, Counts: counts}
}

func applyArchivedToolProjection(snapshot SessionSnapshot, projection archivedToolProjection) SessionSnapshot {
	if len(projection.Edits) == 0 || len(snapshot.Messages) == 0 {
		return snapshot
	}
	// If the UI is ahead of or behind the model checkpoint, an ID reused in a
	// later turn must not accidentally inherit an old archived tool receipt.
	uiCounts := map[string]int{}
	for _, row := range snapshot.Messages {
		if row["role"] == "tool_call" {
			id, _ := row["toolCallId"].(string)
			uiCounts[id]++
		}
	}
	edits := make(map[string]map[int]fastCompactEntry, len(projection.Edits))
	for id, entries := range projection.Edits {
		if uiCounts[id] == projection.Counts[id] {
			edits[id] = entries
		}
	}
	if len(edits) == 0 {
		return snapshot
	}
	rows := append([]map[string]any(nil), snapshot.Messages...)
	occurrences := map[string]int{}
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i]
		if row["role"] != "tool_call" {
			continue
		}
		id, _ := row["toolCallId"].(string)
		occurrences[id]++
		entry, ok := edits[id][occurrences[id]]
		if !ok || (entry.Name != "" && row["name"] != nil && row["name"] != entry.Name) {
			continue
		}
		copy := maps.Clone(row)
		delete(copy, "args")
		delete(copy, "content")
		copy["body"], copy["purpose"], copy["fastCompacted"] = entry.Content, entry.Purpose, true
		result := map[string]any{"_text": entry.Content}
		copy["result"] = result
		// Keep scalar execution outcomes even for legacy records without a
		// producer status. No result body or nested payload is copied.
		if outcome, ok := row["result"].(map[string]any); ok {
			for _, key := range []string{"ok", "exitCode", "exitSignal", "remoteExitUnconfirmed", "timedOut", "cancelled", "errorCode"} {
				switch value := outcome[key].(type) {
				case string, bool, float64, int, int64:
					result[key] = value
				}
			}
		}
		if entry.Status != "" && entry.Status != "unknown" {
			copy["status"] = entry.Status
		}
		rows[i] = copy
	}
	snapshot.Messages = rows
	return snapshot
}
