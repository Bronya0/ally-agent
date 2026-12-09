// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"log"
	"sync"
)

// eventSink is the narrow boundary from Agent/runtime code to a host UI.
// The core only publishes an event name and payload; Wails is one adapter.
type eventSink interface {
	Emit(name string, payload any)
}

// appEventSink lets long-lived runtime modules publish through App's host
// adapter without depending on Wails runtime APIs themselves.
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

// The host chooses the event payload: headless clients consume reasoning text,
// while the desktop only needs its length and avoids buffering the text.
func (a *App) runStreamEmitter(runID, sessionID string) *textDeltaCoalescer {
	emitter := newRunStreamDeltaEmitter(runID, sessionID, a.emitMap())
	_, emitter.includeReasoning = a.events.(*networkEventSink)
	return emitter
}

// fanoutEventSink 把同一事件串行投递给多个下游（桌面 Wails + 可选网络端）。
// 下游 panic 被隔离（不打断 chat loop），慢消费由各下游自行保证不阻塞。
// 用法：保留原 a.events（Wails），另挂网络 sink。
type fanoutEventSink struct {
	mu   sync.Mutex
	subs []eventSink
}

func newFanoutEventSink() *fanoutEventSink {
	return &fanoutEventSink{}
}

func (f *fanoutEventSink) Add(s eventSink) {
	if s == nil {
		return
	}
	f.mu.Lock()
	f.subs = append(f.subs, s)
	f.mu.Unlock()
}

func (f *fanoutEventSink) Emit(name string, payload any) {
	f.mu.Lock()
	subs := make([]eventSink, len(f.subs))
	copy(subs, f.subs)
	f.mu.Unlock()
	for _, s := range subs {
		// 下游 panic（如第三方 adapter 的 bug）必须隔离，不能打穿
		// chat loop 等核心 goroutine；但 panic 不能静默吞掉，要记日志。
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("fanout event sink: downstream %T panicked on %q: %v", s, name, r)
				}
			}()
			s.Emit(name, payload)
		}()
	}
}
