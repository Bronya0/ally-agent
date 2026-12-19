// SPDX-License-Identifier: GPL-3.0-only
package desktop

import "strings"

func clearOfficePreview(file *workspaceFile) {
	if file != nil && workspaceFileKindForPath(file.Path).isOfficeDocument() {
		file.PreviewHTML = ""
	}
}

func (a *desktop) dropWorkspaceOfficePreviews(scope editorScope) {
	if scope == (editorScope{}) {
		return
	}
	key := scope.key()
	for _, file := range a.editorDocumentsByTab[key] {
		clearOfficePreview(file)
	}
	for id, load := range a.editorFileLoads {
		workspace, path, _ := strings.Cut(id, "\x00")
		if workspace == key && workspaceFileKindForPath(path).isOfficeDocument() {
			delete(a.editorFileLoads, id)
			load.cancel()
		}
	}
}

// Refreshing an Office tab: retire the old document URL while
// retaining a healthy surface so the new version can take the same slot.
func (l *workspacePreviewLifecycle) invalidateOffice(root, path string) {
	key := workspaceKey(root) + "\x00" + normalizeExplorerPath(path)
	if l.scheduled != nil && l.scheduled.key == key {
		l.cancelScheduled()
	}
	mounted := l.mounted[workspaceKey(root)]
	if mounted != nil && mounted.key == key && !mounted.stale {
		mounted.stale = true
		if mounted.surface != nil && !mounted.surface.IsDestroyed() {
			mounted.surface.Reset()
		}
	}
}

// Office documents are remountable from a bounded snapshot. None needs to
// retain a hidden WebView when the resource tree is no longer being shown.
func (l *workspacePreviewLifecycle) releaseOfficeSurfaces() {
	for workspace, mounted := range l.mounted {
		_, path, _ := strings.Cut(mounted.key, "\x00")
		if workspaceFileKindForPath(path).isOfficeDocument() {
			releasePreviewSlot(l.mounted, workspace)
		}
	}
}
