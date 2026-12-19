// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"

	"github.com/google/uuid"
)

const editorTabKeyPrefix = "@editor-tab-"

// editorScope separates a top-level tab's editor state from its physical
// workspace. The slot ID stays the same when its conversation is replaced.
// Paths passed to the backend always use root, never the editor key.
type editorScope struct {
	root string
	id   string
}

// Opening another top-level tab never reuses a remembered conversation's
// old slot; replacing the conversation inside a live tab keeps its slot.
func (a *desktop) appendWorkspaceTab(tab *conversation) {
	tab.editorTabID = uuid.NewString()
	a.tabs = append(a.tabs, tab)
}

func (a *desktop) replaceWorkspaceTabSession(index int, tab *conversation) {
	tab.editorTabID = a.tabs[index].editorTabID
	a.tabs[index] = tab
}

func editorScopeForTab(tab *conversation) editorScope {
	if tab == nil {
		return editorScope{}
	}
	return editorScope{root: tab.Workspace, id: tab.editorTabID}
}

func (s editorScope) key() string {
	if s.id == "" {
		return workspaceKey(s.root)
	}
	return editorTabKeyPrefix + s.id
}

// A native callback can recover the view key without needing the disk root.
func editorScopeForKey(key string) editorScope {
	if id, ok := strings.CutPrefix(key, editorTabKeyPrefix); ok {
		return editorScope{id: id}
	}
	return editorScope{root: key}
}

// Workspace mutations touch the physical file; notify every tab viewing it.
func (a *desktop) editorScopesInWorkspace(root string) []editorScope {
	var scopes []editorScope
	for _, tab := range a.tabs {
		if sameWorkspace(tab.Workspace, root) && tab.editorTabID != "" {
			scopes = append(scopes, editorScopeForTab(tab))
		}
	}
	// Standalone editor views (without a top-level slot) retain a root key.
	fallback := editorScope{root: root}
	if a.editorDocumentsByTab[fallback.key()] != nil || a.workspaceFiles[fallback.key()] != nil {
		scopes = append(scopes, fallback)
	}
	return scopes
}

func (a *desktop) isCurrentEditorScope(scope editorScope) bool {
	if current := a.current(); current != nil {
		return scope.owns(current)
	}
	return scope.id == ""
}

func (s editorScope) owns(tab *conversation) bool {
	return tab != nil && editorScopeForTab(tab).key() == s.key()
}
