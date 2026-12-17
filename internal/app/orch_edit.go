// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

// Section 9: Edit (was file_edit.go)
// App-owned edit orchestration that binds internal/tools/edit diff/apply
// algorithms to workspace path resolution, fileOpsMu serialization, atomic
// writes with best-effort rollback, and concurrent-write protection.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ally-dev/internal/tools/edit"
	"ally-dev/internal/tools/read"
)

type preparedFileEdit struct {
	path    string
	display string
	before  []byte
	after   []byte
	perm    os.FileMode
	result  EditResult
}

// editFileError identifies the owner of a failed atomic edit without parsing
// human-readable diagnostics.
type editFileError struct {
	path string
	err  error
}

func (e *editFileError) Error() string { return e.err.Error() }
func (e *editFileError) Unwrap() error { return e.err }

func withEditFileError(path string, err error) error {
	return &editFileError{path: path, err: err}
}

// toEditChanges converts the model-facing change shape into the engine's own. The
// wire struct carries newText as a plain string, and so does the engine: an empty
// string means "delete this text", which is why the declaration marks newText
// required and the argument gate refuses a change that leaves it out.

func (a *App) editFilesWithConfig(cfg ConfigState, files []FileTextEdits) (MultiEditResult, error) {
	return a.editFiles(context.Background(), cfg, files)
}

// Both model entry points check cancellation after acquiring the write lock.
// Preparation also rechecks before the first commit; an already-started commit
// finishes (or rolls back) as one batch rather than stopping halfway through.
func (a *App) editFilesWithContext(ctx context.Context, cfg ConfigState, files []FileTextEdits) (result MultiEditResult, err error) {
	if err = ctx.Err(); err != nil {
		return result, codedToolError("E_CANCELLED", err)
	}
	a.withFileOpsLock(func() {
		if err = ctx.Err(); err != nil {
			err = codedToolError("E_CANCELLED", err)
			return
		}
		result, err = a.editFiles(ctx, cfg, files)
	})
	return result, err
}

func (a *App) editFiles(ctx context.Context, cfg ConfigState, files []FileTextEdits) (MultiEditResult, error) {
	plan, err := planLocalEditBatch(cfg, files, localEditPlanForExecution)
	if err != nil {
		return MultiEditResult{}, err
	}
	if _, err := workspaceRoots(cfg); err != nil {
		return MultiEditResult{}, err
	}
	prepared := make([]preparedFileEdit, 0, len(plan.Files))
	for i, filePlan := range plan.Files {
		file := filePlan.Edit
		resolved := filePlan.ResolvedPath
		if _, err := resolveReadFilePath(cfg, resolved); err != nil {
			return MultiEditResult{}, withEditFileError(file.Path, err)
		}
		rawBefore, info, err := read.ReadRawTextFile(resolved)
		if err != nil {
			return MultiEditResult{}, withEditFileError(file.Path, fmt.Errorf("file %d (%s): %w", i+1, file.Path, err))
		}
		before, err := read.DecodeTextBytes(rawBefore)
		if err != nil {
			return MultiEditResult{}, withEditFileError(file.Path, err)
		}
		beforeHash := read.HashBytes(before)
		text, ending, _ := normalizeText(before)
		applied, replacements, err := edit.ApplyBatchTextChanges(text, toEditChanges(file.Changes))
		if err != nil {
			err = fmt.Errorf("file %d (%s): %w", i+1, file.Path, err)
			return MultiEditResult{}, withEditFileError(file.Path, err)
		}
		after, afterHash := rawBefore, beforeHash
		if applied.Content != text {
			var decodedAfter []byte
			after, decodedAfter, err = read.EncodeLikeWithDecoded(rawBefore, applied.Content)
			if err != nil {
				return MultiEditResult{}, withEditFileError(file.Path, err)
			}
			afterHash = read.HashBytes(decodedAfter)
		}
		diff, removed, added := edit.GenerateEditDiffPreviewWithCounts(text, applied.Content, maxToolOutput)
		classification := "edit"
		if bytes.Equal(after, rawBefore) {
			classification = "noop"
		} else if len(after) > len(rawBefore) {
			classification = "addition"
		} else if len(after) < len(rawBefore) {
			classification = "deletion"
		}
		display := filepath.ToSlash(file.Path)
		prepared = append(prepared, preparedFileEdit{
			path:    resolved,
			display: display,
			before:  rawBefore,
			after:   after,
			perm:    info.Mode().Perm(),
			result: EditResult{
				Path:              display,
				BeforeSHA256:      beforeHash,
				AfterSHA256:       afterHash,
				BeforeBytes:       len(rawBefore),
				AfterBytes:        len(after),
				Replacements:      replacements,
				AddedLines:        added,
				RemovedLines:      removed,
				LineEnding:        ending,
				Summary:           fmt.Sprintf("%s updated: %d -> %d bytes", display, len(rawBefore), len(after)),
				Diff:              diff,
				FirstChanged:      applied.FirstChangedLine,
				LastChanged:       applied.LastChangedLine,
				Warnings:          applied.Warnings,
				Classification:    classification,
				ChangedLinesBlock: edit.BuildLineNumberContextBlockBounded(applied.Content, applied.FirstChangedLine, applied.LastChangedLine),
			},
		})
	}
	if err := ctx.Err(); err != nil {
		return MultiEditResult{}, codedToolError("E_CANCELLED", err)
	}
	committed := make([]int, 0, len(prepared))
	rollback := func() error {
		var rollbackErrors []string
		for i := len(committed) - 1; i >= 0; i-- {
			item := prepared[committed[i]]
			current, _, err := read.ReadRawTextFile(item.path)
			if err != nil || !bytes.Equal(current, item.after) {
				rollbackErrors = append(rollbackErrors, item.display+": changed again; rollback skipped to preserve concurrent edits")
				continue
			}
			if err := safeWriteFile(item.path, item.before, item.perm); err != nil {
				rollbackErrors = append(rollbackErrors, item.display+": "+err.Error())
			}
		}
		if len(rollbackErrors) > 0 {
			return errors.New(strings.Join(rollbackErrors, "; "))
		}
		return nil
	}
	for i, item := range prepared {
		if bytes.Equal(item.before, item.after) {
			continue
		}
		current, _, err := read.ReadRawTextFile(item.path)
		if err != nil || !bytes.Equal(current, item.before) {
			rollbackErr := rollback()
			msg := fmt.Sprintf("file changed before commit: %s; inspect the current contents before retrying", item.display)
			if rollbackErr != nil {
				msg += "; rollback errors: " + rollbackErr.Error()
			}
			return MultiEditResult{}, withEditFileError(item.path, codedToolError("E_EDIT_CONFLICT", errors.New(msg)))
		}
		if err := safeWriteFile(item.path, item.after, item.perm); err != nil {
			rollbackErr := rollback()
			msg := fmt.Sprintf("failed to commit %s: %v", item.display, err)
			if rollbackErr != nil {
				msg += "; rollback errors: " + rollbackErr.Error()
			}
			return MultiEditResult{}, withEditFileError(item.path, codedToolError("E_EDIT_COMMIT", errors.New(msg)))
		}
		committed = append(committed, i)
	}
	result := MultiEditResult{Files: make([]EditResult, 0, len(prepared)), FileCount: len(prepared)}
	var diffs []string
	for _, item := range prepared {
		result.Files = append(result.Files, item.result)
		result.Replacements += item.result.Replacements
		result.AddedLines += item.result.AddedLines
		result.RemovedLines += item.result.RemovedLines
		for _, warning := range item.result.Warnings {
			result.Warnings = append(result.Warnings, item.display+": "+warning)
		}
		if item.result.Diff != "" {
			diffs = append(diffs, "### "+item.display+"\n"+item.result.Diff)
		}
	}
	result.Summary = fmt.Sprintf("updated %d file(s) with %d replacement(s)", result.FileCount, result.Replacements)
	if result.Replacements == 0 {
		result.Summary = fmt.Sprintf("no content changes needed in %d file(s)", result.FileCount)
	}
	result.Diff = strings.Join(diffs, "\n\n")
	return result, nil
}

func validateModelEditToolRequest(files []FileTextEdits) error {
	if len(files) == 0 {
		return codedToolError("E_BAD_EDIT", errors.New("edit requires top-level path and changes (exactly one file per call)"))
	}
	if len(files) > 20 {
		return codedToolError("E_BAD_EDIT", errors.New("edit supports at most 20 files per call"))
	}
	totalChanges := 0
	for i, file := range files {
		if strings.TrimSpace(file.Path) == "" {
			return codedToolError("E_BAD_EDIT", fmt.Errorf("file %d requires a non-empty path", i+1))
		}
		if err := edit.ValidateBatchTextChanges(toEditChanges(file.Changes)); err != nil {
			return fmt.Errorf("file %d: %w", i+1, err)
		}
		totalChanges += len(file.Changes)
	}
	if totalChanges > 200 {
		return codedToolError("E_BAD_EDIT", errors.New("edit supports at most 200 total changes per call"))
	}
	return nil
}

func toEditChanges(in []TextChange) []edit.TextChange {
	if len(in) == 0 {
		return nil
	}
	out := make([]edit.TextChange, len(in))
	for i, c := range in {
		out[i] = edit.TextChange{
			OldText:    c.OldText,
			NewText:    c.NewText,
			ReplaceAll: c.ReplaceAll,
		}
	}
	return out
}
