// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 tangssst <tangssst@qq.com>
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	toolshared "ally-dev/internal/tools/shared"
	"ally-dev/internal/tools/toolcall"
	openai "github.com/sashabaranov/go-openai"
)

// prepareToolCallsForExecution keeps replay and execution on one normalized
// copy. The marker makes truncated arguments valid JSON for providers while
// refusing execution with E_TRUNCATED_ARGS until the model resends the call.
func prepareToolCallsForExecution(calls []openai.ToolCall) []openai.ToolCall {
	prepared := cloneToolCalls(calls)
	for i := range prepared {
		raw := toolcall.CleanArguments(prepared[i].Function.Arguments)
		if strings.TrimSpace(raw) == "" {
			raw = "{}"
		}
		prepared[i].Function.Arguments = toolcall.RepairTruncatedArguments(raw)
	}
	return prepared
}

// toolCallStage reads scheduling metadata without changing the tool arguments.
// ToolExec uses its built-in envelope stage. Target arguments remain opaque.
func toolCallStage(call openai.ToolCall) (int64, error) {
	if !toolshared.IsBuiltinTool(normalizeToolName(call.Function.Name)) {
		return 0, nil
	}
	var args map[string]json.RawMessage
	if call.Function.Arguments == "" {
		return 0, nil
	}
	if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
		return 0, codedToolError("E_BAD_ARGS", fmt.Errorf("invalid tool arguments: %w", err))
	}
	raw, exists := args["stage"]
	if !exists {
		return 0, nil
	}
	var stage int64
	if string(raw) == "null" || json.Unmarshal(raw, &stage) != nil || stage < 0 || stage > toolshared.MaxToolStage {
		return 0, codedToolError("E_BAD_ARGS", fmt.Errorf("stage must be an integer between 0 and %d", toolshared.MaxToolStage))
	}
	return stage, nil
}

// A tool can return structured results for an incomplete operation. Preserve
// that detail but do not run dependent stages as though it had succeeded.
func toolStageSucceeded(result toolResult) bool {
	// Deduplication did not execute another operation. Its original call still
	// determines whether the stage succeeded; a real failure there is not masked.
	if result.ErrorCode == "E_DUPLICATE_TOOL_CALL" {
		return true
	}
	return result.outcome() == toolSucceeded
}

// executeStagedToolBatch is the only scheduler for main and child agents.
// A stage drains completely, including calls queued behind the concurrency
// limit. Failures block later stages; same-stage edit calls commit independently
// so one file's failure does not discard successful peer edits. Completed work
// is not rolled back.
// Every call receives one result. Only execution cancellation stops queued work.
func (a *App) executeStagedToolBatch(ctx context.Context, cfg ConfigState, calls []openai.ToolCall, conflicts map[int]error,
	execute func(context.Context, int, openai.ToolCall) toolResult,
	publish func(int, openai.ToolCall, toolResult, int64),
) {
	groups := map[int64][]int{}
	invalid := map[int]error{}
	for i, call := range calls {
		stage, err := toolCallStage(call)
		if err != nil {
			invalid[i] = codedToolError("E_BAD_ARGS", fmt.Errorf("toolCallIndex %d (%s): %w", i, call.Function.Name, err))
			continue
		}
		groups[stage] = append(groups[stage], i)
	}
	if len(invalid) > 0 {
		for i, call := range calls {
			err := invalid[i]
			if err == nil {
				err = codedToolError("E_STAGE_BLOCKED", fmt.Errorf("batch not executed: another call has invalid stage arguments"))
			}
			publish(i, call, toolErrorResult(err), 0)
		}
		return
	}
	stages := make([]int64, 0, len(groups))
	for stage := range groups {
		stages = append(stages, stage)
	}
	sort.Slice(stages, func(i, j int) bool { return stages[i] < stages[j] })
	sem := make(chan struct{}, clampToolConcurrency(cfg.ToolConcurrency))
	blocked := false
	for _, stage := range stages {
		indices := groups[stage]
		if blocked {
			for _, i := range indices {
				err := conflicts[i]
				if err == nil {
					err = codedToolError("E_STAGE_BLOCKED", fmt.Errorf("skipped: previous stage failed"))
				}
				publish(i, calls[i], toolErrorResult(err), 0)
			}
			continue
		}
		budget := &batchValidationBudget{remaining: autoValidationTimeout}
		results := make([]toolResult, len(indices))
		durations := make([]int64, len(indices))
		published := make([]bool, len(indices))
		var wg sync.WaitGroup
		for slot, index := range indices {
			wg.Add(1)
			go func(slot, index int) {
				defer wg.Done()
				// Calls without local write validation retain immediate UI updates.
				defer func() {
					if !results[slot].OK || len(localMutationPathsForValidation(calls[index])) == 0 {
						publish(index, calls[index], results[slot], durations[slot])
						published[slot] = true
					}
				}()
				if err := conflicts[index]; err != nil {
					results[slot] = toolErrorResult(err)
					return
				}
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					results[slot] = toolErrorResult(codedToolError("E_CANCELLED", ctx.Err()))
					return
				}
				if ctx.Err() != nil {
					results[slot] = toolErrorResult(codedToolError("E_CANCELLED", ctx.Err()))
					return
				}
				started := time.Now()
				// Validate successful local writes together after all peers finish;
				// validators must never race another write in the same stage.
				callCtx := context.WithValue(ctx, batchValidationPathsContextKey{}, []string{})
				results[slot] = execute(callCtx, index, calls[index])
				durations[slot] = time.Since(started).Milliseconds()
			}(slot, index)
		}
		wg.Wait()
		stageCalls := make([]openai.ToolCall, len(indices))
		skip := map[int]bool{}
		for slot, index := range indices {
			stageCalls[slot] = calls[index]
			skip[slot] = !results[slot].OK
		}
		roots, _ := workspaceRoots(cfg)
		validationPlan := planBatchValidation(roots, stageCalls, skip)
		for slot, index := range indices {
			if paths := validationPlan[slot]; len(paths) > 0 {
				started := time.Now()
				checkCtx := context.WithValue(ctx, batchValidationBudgetContextKey{}, budget)
				results[slot].Data = attachValidation(results[slot].Data, a.validateChangedFilesForCall(checkCtx, cfg, paths))
				durations[slot] += time.Since(started).Milliseconds()
			}
			if !published[slot] {
				publish(index, calls[index], results[slot], durations[slot])
			}
			if !toolStageSucceeded(results[slot]) {
				blocked = true
			}
		}
	}
}
