// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"crypto/rand"
	"path/filepath"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// Only a live cut from this window can request a move. Native file lists from
// other applications (including a later copy of the same path) are copy-only.
const explorerCutFormat transfer.Format = "application/x-ally-explorer-cut"

type explorerCut struct {
	root, path, token string
	source            *backend.ExplorerCut
	pendingTarget     *string
}

func explorerFileListClipboard(uri []byte) transfer.Data {
	return transfer.New(transfer.NewItem(transfer.Bytes(transfer.FileList, uri), transfer.Bytes(transfer.URIList, uri)))
}

func explorerCutClipboard(source, token string) (transfer.Data, error) {
	data, err := transfer.FileData(source)
	if err != nil {
		return transfer.Data{}, err
	}
	uri, err := data.Read(transfer.FileList)
	if err != nil {
		return transfer.Data{}, err
	}
	if token == "" {
		return explorerFileListClipboard(uri), nil
	}
	return transfer.New(transfer.NewItem(transfer.Bytes(transfer.FileList, uri), transfer.Bytes(transfer.URIList, uri), transfer.Bytes(explorerCutFormat, []byte(token)))), nil
}

// replaceExplorerCutWithCopy turns our own cut clipboard entry into an ordinary
// file copy, but only while it still carries the same cut token.
func (a *desktop) replaceExplorerCutWithCopy(c *ui.Context, cut *explorerCut, rel string) {
	if c == nil || cut == nil {
		return
	}
	board := c.Clipboard()
	token, err := board.Data(explorerCutFormat).Read(explorerCutFormat)
	if err != nil || string(token) != cut.token {
		return
	}
	data, err := explorerCutClipboard(filepath.Join(cut.root, filepath.FromSlash(rel)), "")
	if err != nil {
		uri, readErr := board.Data(transfer.FileList).Read(transfer.FileList)
		if readErr == nil {
			board.SetData(explorerFileListClipboard(uri))
		} else {
			board.SetData(transfer.Data{})
		}
		return
	}
	board.SetData(data)
}

func (a *desktop) cancelExplorerCut(c *ui.Context) {
	cut := a.filesF.Cut.Peek()
	a.filesF.Cut.Set(nil)
	if cut != nil {
		a.replaceExplorerCutWithCopy(c, cut, cut.path)
	}
}

func (a *desktop) cutExplorerFile(c *ui.Context, path string) {
	t := a.current()
	node, ok := a.fileIndex.nodes[path]
	if t == nil || a.core == nil || !ok || node.entry.Symlink || a.filesF.Moving != nil {
		return
	}
	cut := &explorerCut{root: t.Workspace, path: path, token: rand.Text()}
	data, err := explorerCutClipboard(filepath.Join(cut.root, filepath.FromSlash(path)), cut.token)
	if err != nil {
		a.notifyError(err.Error())
		return
	}
	c.Clipboard().SetData(data)
	a.filesF.Cut.Set(cut)
	post := c.Post
	if a.win != nil {
		post = a.win.Update
	}
	go func() {
		source, err := a.core.PrepareExplorerCut(cut.root, cut.path)
		post(func() {
			if a.filesF.Cut.Peek() != cut {
				return
			}
			if err != nil {
				a.filesF.Cut.Set(nil)
				a.replaceExplorerCutWithCopy(c, cut, cut.path)
				a.notifyError(err.Error())
				return
			}
			cut.source = source
			if cut.pendingTarget != nil {
				target := *cut.pendingTarget
				cut.pendingTarget = nil
				if current := a.current(); current != nil && current.Workspace == cut.root {
					a.pasteFiles(c, target)
				}
			}
		})
	}()
}

func (a *desktop) pasteExplorerCut(c *ui.Context, cut *explorerCut, target string) {
	if a.filesF.Moving != nil {
		return
	}
	if cut.source == nil {
		cut.pendingTarget = &target
		return
	}
	var open []string
	for _, scope := range a.editorScopesInWorkspace(cut.root) {
		for _, file := range a.editorDocuments(scope) {
			if file.Saving.Peek() && workspacePathContains(cut.path, file.Path) {
				a.notify(locales.Text("文件正在保存，请稍后移动"))
				return
			}
			open = append(open, file.Path)
		}
	}
	a.filesF.Moving = cut
	post := c.Post
	if a.win != nil {
		post = a.win.Update
	}
	go func() {
		dest, err := a.core.MoveExplorerEntry(cut.source, target, open)
		post(func() {
			a.filesF.Moving = nil
			if err != nil {
				a.notifyError(locales.Text("移动失败：") + err.Error())
				return
			}
			if a.filesF.Cut.Peek() == cut {
				a.filesF.Cut.Set(nil)
			}
			a.replaceExplorerCutWithCopy(c, cut, dest)
			if dest != cut.path {
				a.relocateExplorerDocuments(cut.root, cut.path, dest)
				a.refreshWorkspaceFiles(cut.root)
				a.notifySuccess(locales.Text("已移动到 ") + dest)
			}
		})
	}()
}

// Re-key the existing buffers in every pane, including unsaved descendants.
func (a *desktop) relocateExplorerDocuments(root, from, to string) {
	a.cancelEditorLoadsUnder(root, from)
	for _, scope := range a.editorScopesInWorkspace(root) {
		a.relocateEditorTabDocuments(scope, from, to)
	}
}

func (a *desktop) relocateEditorTabDocuments(scope editorScope, from, to string) {
	docs := a.editorDocuments(scope)
	state := a.editorStates[scope.key()]
	paths := map[string]string{}
	for key, file := range docs {
		if !workspacePathContains(from, file.Path) {
			continue
		}
		rel, err := filepath.Rel(filepath.FromSlash(from), filepath.FromSlash(file.Path))
		if err != nil {
			continue
		}
		next := filepath.ToSlash(filepath.Join(to, rel))
		oldName := filepath.Base(file.Path)
		// Both the queued mount and native callbacks belong to the old path.
		// Retire them before changing the key a subsequent close will use.
		owner := state != nil && state.PreviewGroupSet && editorDocumentKey(state.PreviewFile) == key
		a.workspacePreview.releaseDocument(workspaceFilePreviewKeyFor(scope, file), owner)
		paths[key] = next
		delete(docs, key)
		file.Path = next
		if file.PreviewPath != "" {
			file.PreviewPath = filepath.Join(scope.root, next)
		}
		if file.PreviewHTML != "" && workspaceFileKindForPath(next) == workspaceFileSVG {
			file.PreviewHTML = retitleSVGPreview(file.PreviewHTML, oldName, filepath.Base(next))
		}
		docs[editorDocumentKey(next)] = file
	}
	if len(paths) == 0 {
		return
	}
	replace := func(path string) string {
		if next, ok := paths[editorDocumentKey(path)]; ok {
			return next
		}
		return path
	}
	if state != nil {
		state.PreviewFile = replace(state.PreviewFile)
		for _, group := range state.Groups {
			group.Active = replace(group.Active)
			for i, path := range group.Tabs {
				next := replace(path)
				group.Tabs[i] = next
				if search := group.markdownFind[editorDocumentKey(path)]; search != nil && editorDocumentKey(path) != editorDocumentKey(next) {
					delete(group.markdownFind, editorDocumentKey(path))
					group.markdownFind[editorDocumentKey(next)] = search
				}
			}
		}
	}
	if scope.owns(a.current()) {
		if a.explorer {
			// A visible Office tab may have lost its pending restore above.
			a.retainDocumentPreviews(scope)
		}
		a.refreshEditorLayout()
		a.touchUI("active-file")
	}
}
