// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"slices"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

// A feature can count from its own checkpoint, optionally stopping at the
// last successful cleanup batch. No counter needs to survive a history rewrite.
type toolResultWindow struct {
	After          string // exclusive tool call ID, empty for the whole history
	ResetOnCleanup bool
}

func (w toolResultWindow) count(messages []openai.ChatCompletionMessage) (count int, newest string) {
	add := func(id string) bool {
		if w.After != "" && id == w.After {
			return false
		}
		if count == 0 {
			newest = id
		}
		count++
		return true
	}
	batchCount := 0
	for i := len(messages) - 1; i >= 0; i-- {
		m := &messages[i]
		if m.Role != openai.ChatMessageRoleTool {
			batchCount = 0
			// Archived batches already mark the last result as the boundary.
			entries, _ := decodeFastCompactHistory(*m)
			for _, e := range slices.Backward(entries) {
				if w.ResetOnCleanup && e.CleanupReset {
					return count, newest
				}
				if e.CleanupResult && !add(e.ToolCallID) {
					return count, newest
				}
			}
			continue
		}
		// A clear happens after all siblings, regardless of receipt order.
		if w.ResetOnCleanup && isSuccessfulMicrocompactReceipt(m.Content) {
			if count == batchCount {
				return 0, ""
			}
			return count - batchCount, newest
		}
		if !ordinaryToolResult(m.Content) {
			continue
		}
		if !add(m.ToolCallID) {
			break
		}
		batchCount++
	}
	return count, newest
}

const maxToolHistoryHeaderBytes = 8192
const maxToolHistoryPurposeBytes = 512

// Captured at the producer boundary, before bodies are discarded on disk.
// Never discover batch headers by scanning arbitrary file/command/MCP output.
type toolHistoryMetadata struct {
	DurationMS int64  `json:"durationMs,omitempty"`
	Purpose    string `json:"purpose,omitempty"`
	Headers    string `json:"headers,omitempty"`
	Status     string `json:"status,omitempty"`
}

func toolHistoryPurpose(call openai.ToolCall, field string) string {
	return toolArgsPurpose(call.Function.Name, call.Function.Arguments, field)
}

func toolArgsPurpose(name, arguments, field string) string {
	if field == "" {
		if isMcpToolFunctionName(name) {
			return ""
		}
		field = "purpose"
	}
	var args map[string]json.RawMessage
	var purpose string
	if json.Unmarshal([]byte(arguments), &args) == nil {
		_ = json.Unmarshal(args[field], &purpose)
	}
	return strings.Clone(utf8Prefix(strings.TrimSpace(purpose), maxToolHistoryPurposeBytes))
}

func toolHistoryMetadataFor(call openai.ToolCall, field string, result toolResult, formatted string) toolHistoryMetadata {
	meta := toolHistoryMetadata{Purpose: toolHistoryPurpose(call, field), Status: result.outcome().displayStatus()}
	var headers []string
	if result.OK {
		if spec, ok := toolSpecs[normalizeToolName(call.Function.Name)]; ok && spec.historyHeaders != nil {
			headers = spec.historyHeaders(&result)
		}
	}
	if len(headers) == 0 {
		headers = []string{firstToolHistoryLine(formatted)}
	}
	meta.Headers = boundedToolHistoryHeaders(headers)
	return meta
}

func firstToolHistoryLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	if !strings.HasPrefix(line, "// ") {
		return ""
	}
	return line
}

func boundedToolHistoryHeaders(headers []string) string {
	const marker = "\n// metadata | truncated"
	var out strings.Builder
	for _, header := range headers {
		if header == "" {
			continue
		}
		if out.Len()+len(header)+1 > maxToolHistoryHeaderBytes {
			budget := maxToolHistoryHeaderBytes - len(marker)
			if out.Len() > budget {
				return strings.Clone(utf8Prefix(out.String(), budget) + marker)
			}
			if out.Len() > 0 && out.Len() < budget {
				out.WriteByte('\n')
			}
			out.WriteString(utf8Prefix(header, max(0, budget-out.Len())))
			out.WriteString(marker)
			break
		}
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(header)
	}
	return strings.Clone(out.String())
}

func decodeToolHistoryData[T any](data any, target *T) bool {
	return decodeToolData(data, target)
}
