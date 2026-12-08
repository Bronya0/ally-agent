// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	toolerrors "ally-dev/internal/tools/shared"
)

const maxMcpDefinitionPageBytes = 64 * 1024
const maxMcpDefinitionPageItems = 20

type mcpSearchResult struct {
	Tools      []mcpSearchMatch `json:"tools"`
	NextOffset int              `json:"nextOffset,omitempty"`
	Total      int              `json:"total"`
}

func (r mcpSearchResult) toolOutcome() toolOutcomeState {
	failed := 0
	for _, tool := range r.Tools {
		if tool.Error != "" {
			failed++
		}
	}
	return batchToolOutcome(len(r.Tools)-failed, failed)
}

// Inputs reference the registry under its read lock; only the returned page is
// copied. Budget JSON bytes before copying, and never cut a schema in half.
func pageMcpDefinitions(matches []mcpSearchMatch, offset int) (mcpSearchResult, error) {
	result := mcpSearchResult{Tools: make([]mcpSearchMatch, 0, min(len(matches), maxMcpDefinitionPageItems)), Total: len(matches)}
	if offset < 0 || offset > len(matches) {
		return result, codedToolError("E_BAD_ARGS", errors.New("offset is outside the current tool list; restart with offset=0"))
	}
	used := 256 // reserve envelope, separators and pagination metadata
	for i := offset; i < len(matches); i++ {
		match := matches[i]
		raw, err := json.Marshal(match)
		if err != nil {
			return result, err
		}
		if len(raw) > maxMcpDefinitionPageBytes-256 {
			match.Definition = nil
			match.Name = strings.Clone(utf8Prefix(match.Name, 512))
			match.ErrorCode, match.Error = "E_MCP_SCHEMA_TOO_LARGE", "definition exceeds the 64 KiB page budget; narrow this tool's server-side schema"
			raw, _ = json.Marshal(match)
		}
		if len(result.Tools) >= maxMcpDefinitionPageItems || used+len(raw)+1 > maxMcpDefinitionPageBytes {
			result.NextOffset = i
			break
		}
		used += len(raw) + 1
		if match.Definition != nil {
			match.Definition = deepCopyJSONValue(match.Definition).(map[string]any)
		}
		result.Tools = append(result.Tools, match)
	}
	return result, nil
}

func retainToolTextError(workspace string, err error) error {
	if err == nil || len(err.Error()) <= maxModelToolOutput {
		return err
	}
	r := retainToolTextOutput(workspace, err.Error())
	preview := r.Output
	r.Output = ""
	return toolerrors.NewWithDetails(toolErrorCode(err), errors.New(preview), r)
}

type toolTextOutput struct {
	Output               string `json:"output"`
	OutputFilePath       string `json:"outputFilePath,omitempty"`
	OutputFileBytes      int64  `json:"outputFileBytes,omitempty"`
	OutputFileIncomplete bool   `json:"outputFileIncomplete,omitempty"`
	OutputWarning        string `json:"outputWarning,omitempty"`
	Truncated            bool   `json:"truncated,omitempty"`
}

// Retain a bounded preview before event/history JSON marshaling. Reuse command
// log quotas and eviction, with streaming writes so large text isn't copied as
// one extra byte slice. The third-party SDK's initial receive is still upstream.
func retainToolTextOutput(workspace, output string) toolTextOutput {
	r := toolTextOutput{Output: output}
	if len(output) <= maxModelToolOutput {
		return r
	}
	r.Output, _ = compactTextForModel(output, compactTextSpec{limit: maxModelToolOutput - 256})
	r.Output = strings.Clone(r.Output)
	r.Truncated = true
	if workspace == "" {
		r.OutputWarning = "No workspace available to retain the complete result."
		return r
	}
	buf := &limitedBuffer{limit: maxModelToolOutput, tail: newRollingBuffer(maxModelToolOutput)}
	tw := &teeWriter{primary: buf, spillDir: filepath.Join(workspace, ".tmp", "command-logs")}
	buf.onTruncate = tw.startSpill
	_, _ = io.Copy(tw, strings.NewReader(output))
	r.OutputFilePath, r.OutputFileBytes = finalizeCommandSpill(tw, buf)
	r.OutputWarning = commandLogWarning(tw, buf)
	r.OutputFileIncomplete = r.OutputWarning != ""
	return r
}

func renderToolTextOutput(r toolTextOutput) string {
	header := "// mcp"
	if r.Truncated {
		header += " | truncated"
	}
	if r.OutputFilePath != "" {
		kind := "full"
		if r.OutputFileIncomplete {
			kind = "partial"
		}
		header += " | " + kind + "=" + strconv.Quote(r.OutputFilePath) + " | bytes=" + strconv.FormatInt(r.OutputFileBytes, 10)
	}
	body := r.Output
	if r.OutputFilePath != "" {
		body += "\n[Use read with the returned local path to retrieve more output.]"
	}
	if r.OutputWarning != "" {
		body += "\n" + r.OutputWarning
	}
	return modelResultBody(header, body)
}
