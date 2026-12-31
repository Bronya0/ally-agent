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
		e.previewEnabled = a.thinkingPreview.Load
	}
	return e
}

func (a *App) runStreamEmitter(runID, sessionID string) *textDeltaCoalescer {
	emitter := newRunStreamDeltaEmitter(runID, sessionID, a.emitMap())
	_, emitter.includeReasoning = a.events.(*networkEventSink)
	return a.withThinkingPreview(emitter)
}
