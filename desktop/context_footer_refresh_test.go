// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"testing"
)

func TestDraftFooterInvalidationKeepsStartedTabsAndDropsStaleResults(t *testing.T) {
	first := &conversation{ID: "draft-one", Workspace: "one", ContextTokens: 10}
	second := &conversation{ID: "draft-two", Workspace: "two", ContextTokens: 20}
	started := &conversation{ID: "started", ContextTokens: 30, Messages: []map[string]any{{"role": "user"}}}
	a := &desktop{page: "chat", tabs: []*conversation{first, second, started}}
	first.uiState().FooterBusy = true
	a.applyEvent(backend.ContextChangedEvent, nil)
	if !first.uiState().FooterDirty || !second.uiState().FooterDirty || started.uiState().FooterDirty {
		t.Fatal("only unstarted tabs should be marked stale")
	}

	a.active = 1
	a.completeSessionFooter(first, first.ID, first.Workspace, true, true, backend.ContextBreakdown{Total: 99}, backend.WorkspaceTokenUsage{})
	if first.ContextTokens != 10 || second.ContextTokens != 20 || !first.uiState().FooterDirty {
		t.Fatal("a stale result was displayed or crossed tabs")
	}

	first.uiState().FooterDirty = false
	first.Messages = []map[string]any{{"role": "user"}}
	a.completeSessionFooter(first, first.ID, first.Workspace, true, true, backend.ContextBreakdown{Total: 88}, backend.WorkspaceTokenUsage{})
	if first.ContextTokens != 10 || started.ContextTokens != 30 {
		t.Fatal("a draft refresh overwrote a started conversation")
	}

	second.uiState().FooterDirty = false
	a.completeSessionFooter(second, second.ID, second.Workspace, true, true, backend.ContextBreakdown{Total: 42}, backend.WorkspaceTokenUsage{})
	if second.ContextTokens != 42 || first.ContextTokens != 10 {
		t.Fatal("fresh result was not scoped to its own tab")
	}
	a.completeSessionFooter(second, second.ID, second.Workspace, true, true, backend.ContextBreakdown{}, backend.WorkspaceTokenUsage{})
	if second.ContextTokens != 0 {
		t.Fatal("a valid zero estimate left the previous badge value in place")
	}
}
