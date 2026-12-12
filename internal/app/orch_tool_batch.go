// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 tangssst <tangssst@qq.com>
package app

import (
	"context"
	"strings"
	"sync"
	"time"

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

// executeToolBatch is the only scheduler for main and child agents. Every call
// of one response runs in the same concurrent pool, so a failure never stops a
// peer and completed work is not rolled back.
// Every call receives one result. Only execution cancellation stops queued work.
func (a *App) executeToolBatch(ctx context.Context, cfg ConfigState, calls []openai.ToolCall, conflicts map[int]error,
	execute func(context.Context, int, openai.ToolCall) toolResult,
	publish func(int, openai.ToolCall, toolResult, int64),
) {
	sem := make(chan struct{}, clampToolConcurrency(cfg.ToolConcurrency))
	budget := &batchValidationBudget{remaining: autoValidationTimeout}
	results := make([]toolResult, len(calls))
	durations := make([]int64, len(calls))
	published := make([]bool, len(calls))
	var wg sync.WaitGroup
	for index := range calls {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			// Calls without local write validation retain immediate UI updates.
			defer func() {
				if !results[index].OK || len(localMutationPathsForValidation(calls[index])) == 0 {
					publish(index, calls[index], results[index], durations[index])
					published[index] = true
				}
			}()
			if err := conflicts[index]; err != nil {
				results[index] = toolErrorResult(err)
				return
			}
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[index] = toolErrorResult(codedToolError("E_CANCELLED", ctx.Err()))
				return
			}
			if ctx.Err() != nil {
				results[index] = toolErrorResult(codedToolError("E_CANCELLED", ctx.Err()))
				return
			}
			started := time.Now()
			// Validate successful local writes together after all peers finish;
			// validators must never race another write in the same batch.
			callCtx := context.WithValue(ctx, batchValidationPathsContextKey{}, []string{})
			results[index] = execute(callCtx, index, calls[index])
			durations[index] = time.Since(started).Milliseconds()
		}(index)
	}
	wg.Wait()
	skip := make(map[int]bool, len(calls))
	for index := range calls {
		skip[index] = !results[index].OK
	}
	roots, _ := workspaceRoots(cfg)
	validationPlan := planBatchValidation(roots, calls, skip)
	for index := range calls {
		if paths := validationPlan[index]; len(paths) > 0 {
			started := time.Now()
			checkCtx := context.WithValue(ctx, batchValidationBudgetContextKey{}, budget)
			results[index].Data = attachValidation(results[index].Data, a.validateChangedFilesForCall(checkCtx, cfg, paths))
			durations[index] += time.Since(started).Milliseconds()
		}
		if !published[index] {
			publish(index, calls[index], results[index], durations[index])
		}
	}
}
