// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

// eventSink is the narrow boundary from Agent/runtime code to a host UI.
// The core only publishes an event name and payload.
type eventSink interface {
	Emit(name string, payload any)
}

// appEventSink lets long-lived runtime modules publish through App's host
// adapter without depending on desktop or HTTP APIs.
type appEventSink struct {
	app *App
}

func (s appEventSink) Emit(name string, payload any) {
	if s.app != nil {
		s.app.emit(name, payload)
	}
}

// emit is the sole event publication boundary used by Agent/runtime modules.
// A host adapter may be absent in tests or future headless embeddings.
func (a *App) emit(name string, payload any) {
	if web := a.webEvents.Load(); web != nil {
		switch name {
		case "run:start", "run:attempt", "run:retry", "run:stream", "run:inject", "run:waiting_children", "run:compacted", "run:error", "run:done",
			"ssh:clusters-changed", "plan:update", "ask:ready", "ask:closed", "tool:start", "tool:update", "tool:execute", "tool:result", "tool:error":
			web.Emit(name, payload)
		}
	}
	if a.events == nil {
		return
	}
	a.events.Emit(name, payload)
}

// The native transcript reads MCP output from context on click. Other hosts
// still receive the complete wire result, including tool definitions.
func (a *App) toolEventResult(o toolOutcome) any {
	if _, native := a.events.(nativeEventSink); native && isMCPContextTool(normalizeToolName(o.name)) {
		return map[string]any{"ok": o.result.OK, "outcome": string(o.result.outcome())}
	}
	return o.json
}

// Publish only the bounded log metadata, not arbitrary internal error details.
func (a *App) emitToolError(name string, payload map[string]any, result toolResult) {
	payload["error"] = result.Error
	payload["errorCode"] = result.ErrorCode
	payload["outcome"] = result.outcome()
	if logInfo, ok := result.Details.(toolTextLogInfo); ok {
		payload["details"] = logInfo
	}
	a.emit(name, payload)
}

// SetNativeThinkingPreview applies to active streams too. Only the native
// sink may subscribe to a bounded preview; headless payloads are unchanged.
func (a *App) SetNativeThinkingPreview(enabled bool) { a.thinkingPreview.Store(enabled) }

func (a *App) withThinkingPreview(e *textDeltaCoalescer) *textDeltaCoalescer {
	if _, native := a.events.(nativeEventSink); native {
		e.previewEnabled = func() bool { return a.thinkingPreview.Load() || a.webEvents.Load() != nil }
	}
	return e
}

func (a *App) runStreamEmitter(runID, sessionID string) *textDeltaCoalescer {
	emitter := newRunStreamDeltaEmitter(runID, sessionID, a.emitMap())
	_, emitter.includeReasoning = a.events.(*networkEventSink)
	return a.withThinkingPreview(emitter)
}

// API writes bypass the desktop save queue, which normally publishes the index.
func (a *App) notifyNativeSessionIndex() {
	if native, ok := a.events.(nativeEventSink); ok {
		native.Emit("sessions:index-changed", nil)
	}
}

// The native composer already displays local inputs. Forward API inputs to
// open tabs, and include the selected model and prompt for connected browsers.
func (a *App) emitRunStart(runID string, req ChatRequest, cfg ConfigState) {
	sessionID := req.SessionID
	start := map[string]any{"runId": runID, "sessionId": sessionID}
	if _, native := a.events.(nativeEventSink); (native && req.apiRun != nil) || a.webEvents.Load() != nil {
		start["workspace"], start["modelId"], start["reasoningEffort"] = cfg.Workspace, activePresetID(cfg), cfg.ReasoningEffort
		start["input"], start["api"] = req.Message, req.apiRun != nil
		if n := len(req.Messages); n > 0 && req.Messages[n-1].Role == "user" {
			start["input"] = req.Messages[n-1].Content
		}
	}
	a.emit("run:start", start)
}

// Every accepted input reaches the browser. The native composer already
// renders its own submissions and only needs to receive those from the API.
func (a *App) emitQueuedWebInput(sessionID, runID, message string) {
	if web := a.webEvents.Load(); web != nil {
		web.Emit("run:queued", map[string]any{"runId": runID, "sessionId": sessionID, "input": message})
	}
}

func (a *App) emitQueuedAPIInput(sessionID, runID, message string) {
	if native, ok := a.events.(nativeEventSink); ok {
		native.Emit("run:queued", map[string]any{"runId": runID, "sessionId": sessionID, "input": message})
	}
}
