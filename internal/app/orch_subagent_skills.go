// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"slices"
)

type delegateSkillScopeKey struct{}
type delegateSkillScope struct{ skills []SkillDefinition }

// Use the same immutable permission list for discovery and loading. A
// parent compaction or settings refresh cannot change a running child.
func (a *App) withDelegateSkillScope(ctx context.Context, cfg ConfigState, sessionID string) context.Context {
	if builtinToolDisabled(ctx, cfg, "skill") {
		return ctx
	}
	var scope delegateSkillScope
	if delegateGroupFrom(ctx) != nil {
		a.mu.Lock()
		parent := a.sessionRequestPrefixes[sessionID]
		frozen := parent != nil && parent.context != nil
		if frozen {
			scope.skills = slices.Clone(parent.skills)
		}
		a.mu.Unlock()
		if frozen {
			return context.WithValue(ctx, delegateSkillScopeKey{}, scope)
		}
	}
	// Scheduled runs have no parent snapshot. Build once for both the
	// listing and the loader, including an empty scope when disabled.
	if cfg.ContextEnabled("skills") {
		scope.skills = a.listCachedSkillsForConfig(cfg)
	}
	return context.WithValue(ctx, delegateSkillScopeKey{}, scope)
}
