// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestMcpDefinitionPageBudgetAndIsolation(t *testing.T) {
	var matches []mcpSearchMatch
	for i := range 45 {
		matches = append(matches, mcpSearchMatch{Name: fmt.Sprintf("server.tool%02d", i), Definition: map[string]any{"description": strings.Repeat("中", 1400), "inputSchema": map[string]any{"type": "object"}}})
	}
	var names []string
	for offset := 0; ; {
		page, err := pageMcpDefinitions(matches, offset)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(finishToolResult(toolResult{OK: true, Data: page}))
		if err != nil || len(raw) > maxMcpDefinitionPageBytes || len(page.Tools) == 0 || len(page.Tools) > maxMcpDefinitionPageItems || page.Total != len(matches) {
			t.Fatalf("invalid page: bytes=%d, %+v, %v", len(raw), page, err)
		}
		for i, item := range page.Tools {
			names = append(names, item.Name)
			item.Definition["inputSchema"].(map[string]any)["type"] = "changed"
			if matches[offset+i].Definition["inputSchema"].(map[string]any)["type"] != "object" {
				t.Fatal("page mutated registry")
			}
		}
		if page.NextOffset == 0 {
			break
		}
		if page.NextOffset <= offset {
			t.Fatal("pagination made no progress")
		}
		offset = page.NextOffset
	}
	if len(names) != len(matches) {
		t.Fatalf("lost definitions: %d", len(names))
	}
	for i, name := range names {
		if name != matches[i].Name {
			t.Fatal("page order changed")
		}
	}
	giant := []mcpSearchMatch{{Name: strings.Repeat("x", maxMcpDefinitionPageBytes), Definition: map[string]any{"description": strings.Repeat("x", maxMcpDefinitionPageBytes)}}}
	page, err := pageMcpDefinitions(giant, 0)
	raw, _ := json.Marshal(page)
	if err != nil || len(page.Tools) != 1 || page.Tools[0].Definition != nil || page.Tools[0].ErrorCode != "E_MCP_SCHEMA_TOO_LARGE" || len(raw) > maxMcpDefinitionPageBytes {
		t.Fatal("oversized definition was sliced or prevented progress")
	}
	if _, err := pageMcpDefinitions(matches, len(matches)+1); toolErrorCode(err) != "E_BAD_ARGS" {
		t.Fatalf("invalid offset: %v", err)
	}
}

func TestMcpDefinitionPageAdvancesAtByteBoundary(t *testing.T) {
	match := mcpSearchMatch{Name: "server.boundary", Definition: map[string]any{"description": ""}}
	raw, err := json.Marshal(match)
	if err != nil {
		t.Fatal(err)
	}
	description := strings.Repeat("x", mcpDefinitionPageContentBytes-len(raw))
	match.Definition["description"] = description
	matches := []mcpSearchMatch{{Name: "server.first"}, match}
	first, err := pageMcpDefinitions(matches, 0)
	if err != nil || len(first.Tools) != 1 || first.NextOffset != 1 {
		t.Fatalf("first page: entries=%d next=%d err=%v", len(first.Tools), first.NextOffset, err)
	}
	page, err := pageMcpDefinitions(matches, first.NextOffset)
	if err != nil || len(page.Tools) != 1 || page.NextOffset != 0 {
		t.Fatalf("boundary item was not consumed: entries=%d next=%d err=%v", len(page.Tools), page.NextOffset, err)
	}
	if page.Tools[0].Definition["description"] != description {
		t.Fatal("a definition that fits by itself was not returned intact")
	}
	raw, err = json.Marshal(finishToolResult(toolResult{OK: true, Data: page}))
	if err != nil || len(raw) > maxMcpDefinitionPageBytes {
		t.Fatalf("boundary page exceeds the JSON budget: bytes=%d err=%v", len(raw), err)
	}
}

func TestRetainToolTextOutputAndError(t *testing.T) {
	root := t.TempDir()
	if got := retainToolTextOutput(root, "small"); got.Output != "small" || got.Truncated || got.OutputFilePath != "" {
		t.Fatalf("small result: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(root, ".tmp")); !os.IsNotExist(err) {
		t.Fatal("small result wrote a log")
	}
	text := strings.Repeat("中文 output\n", 20000)
	r := retainToolTextOutput(root, text)
	if !r.Truncated || len(r.Output) > maxModelToolOutput || !utf8.ValidString(r.Output) || r.OutputFileIncomplete || r.OutputFilePath == "" {
		t.Fatalf("unbounded or incomplete result: %+v", r)
	}
	raw, err := os.ReadFile(r.OutputFilePath)
	if err != nil || string(raw) != text || r.OutputFileBytes != int64(len(text)) {
		t.Fatal("full result was not retained exactly")
	}
	err = retainToolTextError(root, codedToolError("E_MCP_CALL", errors.New(text)))
	result := toolErrorResult(err)
	encoded, _ := json.Marshal(result)
	if result.outcome() != toolFailed || result.ErrorCode != "E_MCP_CALL" || len(encoded) > 2*maxModelToolOutput {
		t.Fatalf("error lost status or retained full payload: %d, %s", len(encoded), result.ErrorCode)
	}
	info, ok := result.Details.(toolTextLogInfo)
	if !ok || info.OutputFilePath == "" {
		t.Fatal("large error lost the full-result path")
	}
}

func TestReadSnapshotSharesRanges(t *testing.T) {
	a := &App{}
	root := t.TempDir()
	path := filepath.Join(root, "sample.txt")
	if err := os.WriteFile(path, []byte("first\r\nsecond\r\nthird\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := a.loadReadFileSnapshot(ConfigState{Workspace: root}, ReadFileRequest{Path: "sample.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	first, err := snapshot(ReadFileRequest{StartLine: 1, EndLine: 1})
	if err != nil {
		t.Fatal(err)
	}
	third, err := snapshot(ReadFileRequest{StartLine: 3, EndLine: 3})
	if err != nil || first.RawContent != "first\n" || third.RawContent != "third\n" || first.SHA256 == "" || first.SHA256 != third.SHA256 || first.LineEnding != "CRLF" || first.LineEnding != third.LineEnding {
		t.Fatalf("ranges did not share snapshot: %+v / %+v, %v", first, third, err)
	}
}
