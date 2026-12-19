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
	if delegateGroupFrom(ctx) == nil || builtinToolDisabled(ctx, cfg, "skill") {
		return ctx
	}
	a.mu.Lock()
	parent := a.sessionRequestPrefixes[sessionID]
	frozen := parent != nil && parent.context != nil
	var skills []SkillDefinition
	if frozen {
		skills = slices.Clone(parent.skills)
	}
	a.mu.Unlock()
	if !frozen {
		skills = skillsForSessionContext(cfg, a.listCachedSkillsForConfig(cfg))
	}
	return context.WithValue(ctx, delegateSkillScopeKey{}, delegateSkillScope{skills: skills})
}
