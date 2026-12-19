// SPDX-License-Identifier: GPL-3.0-only
package app

import "context"

// desktopRunInterrupt is protected by App.mu. Cancellation state is sticky:
// the second shortcut cancels the outer run even if the main model is still
// unwinding when the user presses it.
type desktopRunInterrupt struct {
	cancelParent context.CancelFunc
	parked       bool
	interrupted  bool
}

func (a *App) InterruptDesktopRun(runID string) error {
	a.mu.Lock()
	p := a.desktopRunInterrupts[runID]
	if p == nil || p.parked || p.interrupted {
		cancel := a.runs[runID]
		a.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return nil
	}
	p.interrupted = true
	cancel := p.cancelParent
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func (a *App) desktopParentContext(ctx context.Context, runID string) (context.Context, context.CancelFunc) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.desktopRunInterrupts[runID]
	if p == nil {
		return ctx, func() {}
	}
	parentCtx, cancel := context.WithCancel(ctx)
	p.cancelParent = cancel
	if p.interrupted {
		cancel()
	}
	return parentCtx, cancel
}

func (a *App) setDesktopParentParked(runID string, parked bool) {
	a.mu.Lock()
	if p := a.desktopRunInterrupts[runID]; p != nil {
		p.parked = parked
	}
	a.mu.Unlock()
}

func (a *App) desktopParentFinished(runID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.desktopRunInterrupts[runID]
	if p == nil {
		return false
	}
	p.parked = true
	return p.interrupted
}

// Keep the session's single writer and child resources alive until the
// remaining workers settle or the whole run is cancelled. Unseen terminal
// reports stay in the child exchange and are replayed on the next turn.
func (a *App) waitAfterDesktopParentInterrupt(ctx context.Context, runID, sessionID string, g *delegateGroup) {
	announced := false
	for ctx.Err() == nil {
		a.subRunsMu.Lock()
		active := g.active
		a.subRunsMu.Unlock()
		if active == 0 {
			return
		}
		if !announced {
			a.emit("run:waiting_children", map[string]any{"sessionId": sessionID, "runId": runID, "parentInterrupted": true})
			announced = true
		}
		select {
		case <-ctx.Done():
		case <-g.wake:
		}
	}
}

// A child inherits tool/Blackboard/usage values but never the main phase's
// cancellation. WithCancel attaches to the outer run's own cancellation key.
type delegateWorkerContext struct {
	context.Context
	values context.Context
}

func (c delegateWorkerContext) Value(key any) any {
	if v := c.values.Value(key); v != nil {
		return v
	}
	return c.Context.Value(key)
}
