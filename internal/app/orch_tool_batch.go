// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 tangssst <tangssst@qq.com>
package app

import (
	"context"
	"encoding/json"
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
	results := make([]toolResult, len(calls))
	durations := make([]int64, len(calls))
	var wg sync.WaitGroup
	for index := range calls {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			defer func() {
				publish(index, calls[index], results[index], durations[index])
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
			results[index] = execute(ctx, index, calls[index])
			durations[index] = max(1, time.Since(started).Milliseconds()) // executed sub-millisecond calls are not missing timings
		}(index)
	}
	wg.Wait()
}

// A model response is an ordered batch for the next model request, not a
// single UI event. This outcome belongs to one tool call only.
type toolOutcome struct {
	index           int
	callID, name    string
	result          toolResult
	json, modelJSON string
	duration        int64
}

func (a *App) emitMainToolOutcome(runID, sessionID, batchID, args string, o toolOutcome) {
	payload := mergeToolEventMeta(map[string]any{
		"runId": runID, "sessionId": sessionID, "toolBatchId": batchID,
		"toolCallIndex": o.index, "toolCallId": o.callID, "name": o.name, "durationMs": o.duration,
	}, mcpExecEventMeta(o.name, args))
	if o.result.OK {
		payload["result"] = a.toolEventResult(o)
		a.emit("tool:result", payload)
	} else {
		a.emitToolError("tool:error", payload, o.result)
	}
}

// Only cards with on-demand details need a reference to the model result
// before the rest of their batch finishes.
func usesToolContextDetail(name string) bool {
	name = normalizeToolName(name)
	return name == "command" || isMCPContextTool(name)
}

func isMCPContextTool(name string) bool {
	return name == mcpExecName || name == mcpSearchName || isMcpToolFunctionName(name)
}

// The main agent's actual per-call event path. Ordinary UI results are sent
// before model-only projection work and before any batch join. On-demand
// details must first register their bounded projection so a reader can open
// the result immediately. Successful microcompact is the only exception:
// its receipt is materialized after the live history rewrite in runChat.
func (a *App) executeMainToolBatch(ctx context.Context, cfg ConfigState, runID, sessionID, batchID string, calls []openai.ToolCall) []toolOutcome {
	toolCfg := a.cfgWithLiveExtraRoots(sessionID, cfg)
	conflicts := detectToolBatchConflicts(toolCfg, calls)
	outcomes := make([]toolOutcome, len(calls))
	execute := func(callCtx context.Context, idx int, c openai.ToolCall) toolResult {
		// Streamed names/arguments are previews. This event means a worker
		// slot was actually acquired for this call.
		a.emit("tool:execute", map[string]any{
			"runId": runID, "sessionId": sessionID, "toolBatchId": batchID,
			"toolCallIndex": idx, "toolCallId": c.ID, "name": c.Function.Name, "startedAtMs": time.Now().UnixMilli(),
		})
		toolCtx := context.WithValue(callCtx, toolExecutionMetaContextKey{}, toolExecutionMeta{
			runID: runID, sessionID: sessionID, toolBatchID: batchID,
			toolCallIndex: idx, toolCallID: c.ID, toolName: c.Function.Name, toolArgs: c.Function.Arguments,
		})
		return a.executeTool(toolCtx, toolCfg, sessionID, c.Function.Name, []byte(c.Function.Arguments))
	}
	publish := func(idx int, c openai.ToolCall, r toolResult, duration int64) {
		raw, _ := json.Marshal(r)
		o := toolOutcome{index: idx, callID: c.ID, name: c.Function.Name, result: r, json: string(raw), duration: duration}
		onDemand := usesToolContextDetail(c.Function.Name)
		if onDemand {
			o.modelJSON = compactToolResultForModel(c.Function.Name, r, o.json)
			a.rememberToolContext(sessionID, c.ID, o.modelJSON)
		}
		if !isMicrocompactTool(c.Function.Name) || !r.OK {
			a.emitMainToolOutcome(runID, sessionID, batchID, c.Function.Arguments, o)
		}
		if !onDemand {
			o.modelJSON = compactToolResultForModel(c.Function.Name, r, o.json)
		}
		outcomes[idx] = o
	}
	a.executeToolBatch(ctx, toolCfg, calls, conflicts, execute, publish)
	return outcomes
}
