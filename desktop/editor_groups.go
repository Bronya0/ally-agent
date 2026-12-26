// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

type pendingEditorFileLoad struct {
	key    string
	scope  editorScope
	path   string
	pane   *editorGroupState
	ctx    context.Context
	cancel context.CancelFunc
}

type editorOpenIntent struct {
	pane              *editorGroupState
	revision          uint64
	preferHTMLPreview bool
}

func (i *editorOpenIntent) previewMarkupByDefault(kind workspaceFileKind) bool {
	return kind == workspaceFileMarkdown || kind == workspaceFileHTML && i != nil && i.preferHTMLPreview
}

func (i *editorOpenIntent) stale(pane *editorGroupState) bool {
	return i != nil && (i.pane != pane || i.revision != pane.selectionRevision)
}

func (a *desktop) beginEditorOpen(scope editorScope, group int) *editorOpenIntent {
	state := a.editorState(scope)
	if state.Groups[group] == nil || !editorLayoutHasGroup(state.Layout, group) {
		group = a.editorGroupIndex(scope)
	}
	pane := state.Groups[group]
	if pane == nil {
		return nil
	}
	pane.selectionRevision++
	return &editorOpenIntent{pane: pane, revision: pane.selectionRevision}
}

type editorGroupState struct {
	markdownFind      map[string]*markdownPreviewFind // keyed by each tab in this pane
	selectionRevision uint64
	// A pane can remount, but a retired pane's ID is never reused.
	strip         tabStrip
	Tabs          []string
	Active        string
	DragMode      int // 0 idle, 1 reorder within the group, 2 dock to another pane
	DragOrigin    ui.Point
	DragInsertion int
	// TabBounds reads a tab's box in window DIPs. The layout is only known after
	// a frame is laid out, so a drag asks for the box instead of remembering it.
	TabBounds map[string]func() ui.Rect
}

type editorSplitDirection uint8

const (
	splitLeft editorSplitDirection = iota
	splitRight
	splitUp
	splitDown
)

type editorLayoutNode struct {
	ID        uint64
	Group     int
	Direction editorSplitDirection
	First     *editorLayoutNode
	Second    *editorLayoutNode
	SplitSize float32
}

func (n *editorLayoutNode) leaf() bool { return n != nil && n.First == nil && n.Second == nil }

const editorDockDragSlop float32 = 10
const tabReorderHysteresis float32 = 8
const tabReorderDragSlop float32 = 10
const tabDropAtEnd = "\x00end"

type tabPosition struct {
	id    string
	x     float32
	width float32
}

func absTabDelta(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

func editorTabDragMode(current int, dx, dy float32) int {
	if current == 2 || absTabDelta(dy) >= editorDockDragSlop {
		return 2
	}
	if current == 0 && absTabDelta(dx) >= tabReorderDragSlop && absTabDelta(dx) > absTabDelta(dy) {
		return 1
	}
	return current
}

type editorPaneDrag struct {
	Active, Pending bool
	Source          int
	FilePath        string
	PointerX        float32
	PointerY        float32
	Drop, Merge     bool
	TargetGroup     int
	Direction       editorSplitDirection
}

type editorGroupBounds struct {
	X, Y, W, H float32
}

type workspaceEditorState struct {
	Groups            map[int]*editorGroupState
	Layout            *editorLayoutNode
	NextGroup         int
	NextLayoutID      uint64
	ActiveGroup       int
	ActiveGroupPinned bool
	Split             bool
	ChatVisible       bool
	ChatOnly          bool
	ChatWidth         float32
	PreviewGroup      int
	PreviewFile       string
	PreviewGroupSet   bool
	PaneDrag          editorPaneDrag
	PaneDragRevision  *ui.Signal[uint64]
	PaneBounds        map[int]editorGroupBounds
	GroupBounds       map[int]func() ui.Rect
	LayoutBounds      func() ui.Rect
}

// resolveEditorPaneDrag recomputes where a dragged document tab would land. It
// runs from the pointer move, so the drop marker does not wait for another frame.
func notifyEditorPaneDragChanged(state *workspaceEditorState) {
	if state != nil && state.PaneDragRevision != nil {
		state.PaneDragRevision.Update(func(revision uint64) uint64 { return revision + 1 })
	}
}

func (a *desktop) resolveEditorPaneDrag(state *workspaceEditorState) {
	if state == nil || !state.PaneDrag.Active {
		return
	}
	state.PaneDrag.Drop = false
	state.PaneDrag.Merge = false
	state.PaneDrag.TargetGroup = -1
	bounds := ui.Rect{}
	if state.LayoutBounds != nil {
		bounds = state.LayoutBounds()
	}
	localX, localY := state.PaneDrag.PointerX-bounds.X, state.PaneDrag.PointerY-bounds.Y
	for group, get := range state.GroupBounds {
		if group == state.PaneDrag.Source || get == nil {
			continue
		}
		pane := get()
		if pane.W <= 0 || pane.H <= 0 || state.PaneDrag.PointerX < pane.X || state.PaneDrag.PointerX >= pane.X+pane.W || state.PaneDrag.PointerY < pane.Y || state.PaneDrag.PointerY >= pane.Y+pane.H {
			continue
		}
		if _, edge := editorDockDirection(state.PaneDrag.PointerX-pane.X, state.PaneDrag.PointerY-pane.Y, pane.W, pane.H); !edge {
			state.PaneDrag.Merge = true
			state.PaneDrag.TargetGroup = group
		}
		break
	}
	if state.PaneDrag.Merge {
		return
	}
	if direction, ok := editorDockDirection(localX, localY, bounds.W, bounds.H); ok {
		state.PaneDrag.Direction = direction
		state.PaneDrag.Drop = true
	}
}

func editorFileLoadKey(scope editorScope, path string) string {
	return scope.key() + "\x00" + editorDocumentKey(path)
}

func (a *desktop) beginEditorFileLoad(scope editorScope, path string) (*pendingEditorFileLoad, context.Context) {
	key := editorFileLoadKey(scope, path)
	if a.editorFileLoads == nil {
		a.editorFileLoads = make(map[string]*pendingEditorFileLoad)
	}
	if previous := a.editorFileLoads[key]; previous != nil {
		delete(a.editorFileLoads, key)
		previous.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	load := &pendingEditorFileLoad{key: key, scope: scope, path: path, ctx: ctx, cancel: cancel}
	a.editorFileLoads[key] = load
	return load, ctx
}

func (a *desktop) finishEditorFileLoad(load *pendingEditorFileLoad) bool {
	if load == nil || a.editorFileLoads[load.key] != load || load.ctx.Err() != nil {
		return false
	}
	delete(a.editorFileLoads, load.key)
	load.cancel()
	return true
}

func (a *desktop) cancelEditorFileLoad(scope editorScope, path string) {
	key := editorFileLoadKey(scope, path)
	if load := a.editorFileLoads[key]; load != nil {
		delete(a.editorFileLoads, key)
		load.cancel()
	}
}

func (a *desktop) cancelEditorFileLoads(scope editorScope) {
	prefix := scope.key() + "\x00"
	for key, load := range a.editorFileLoads {
		if scope == (editorScope{}) || strings.HasPrefix(key, prefix) {
			delete(a.editorFileLoads, key)
			load.cancel()
		}
	}
}

// A first read has no document to close yet. Invalidate it alongside
// existing buffers so a late result cannot reopen the old path after a move.
func (a *desktop) cancelEditorLoadsUnder(root, path string) {
	for key, load := range a.editorFileLoads {
		if sameWorkspace(load.scope.root, root) && workspacePathContains(path, load.path) {
			delete(a.editorFileLoads, key)
			load.cancel()
		}
	}
}

func (a *desktop) editorOpenPaneExists(scope editorScope, intent *editorOpenIntent) bool {
	if intent == nil {
		return true
	}
	if state := a.editorStates[scope.key()]; state != nil {
		for _, pane := range state.Groups {
			if pane == intent.pane {
				return true
			}
		}
	}
	return false
}

func editorDocumentKey(path string) string {
	// Match workspacePathContains: distinct Linux filenames must not
	// share a pending read or editor buffer.
	path = filepath.ToSlash(filepath.Clean(path))
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.ToLower(path)
	}
	return path
}

func (a *desktop) editorState(scope editorScope) *workspaceEditorState {
	key := scope.key()
	if a.editorStates == nil {
		a.editorStates = make(map[string]*workspaceEditorState)
	}
	state := a.editorStates[key]
	if state == nil {
		state = &workspaceEditorState{
			Groups:       map[int]*editorGroupState{0: {}},
			Layout:       &editorLayoutNode{Group: 0},
			NextGroup:    1,
			NextLayoutID: 1,
			ChatWidth:    chatEditorDefaultWidth,
		}
		a.editorStates[key] = state
		if current := a.workspaceFiles[key]; current != nil {
			docs := a.editorDocuments(scope)
			docs[editorDocumentKey(current.Path)] = current
			state.Groups[0] = &editorGroupState{Tabs: []string{current.Path}, Active: current.Path}
		}
	}
	return state
}

func (a *desktop) editorDocuments(scope editorScope) map[string]*workspaceFile {
	key := scope.key()
	if a.editorDocumentsByTab == nil {
		a.editorDocumentsByTab = make(map[string]map[string]*workspaceFile)
	}
	docs := a.editorDocumentsByTab[key]
	if docs == nil {
		docs = make(map[string]*workspaceFile)
		a.editorDocumentsByTab[key] = docs
	}
	if current := a.workspaceFiles[key]; current != nil {
		docs[editorDocumentKey(current.Path)] = current
	}
	return docs
}

func (a *desktop) editorDocument(scope editorScope, path string) *workspaceFile {
	if path == "" {
		return nil
	}
	key := scope.key()
	if docs := a.editorDocumentsByTab[key]; docs != nil {
		return docs[editorDocumentKey(path)]
	}
	if file := a.workspaceFiles[key]; file != nil && editorDocumentKey(file.Path) == editorDocumentKey(path) {
		return file
	}
	return nil
}

func activateEditorGroup(state *workspaceEditorState, group int, interacting bool) {
	if state != nil && interacting && state.Groups[group] != nil && editorLayoutHasGroup(state.Layout, group) {
		state.ActiveGroup = group
		state.ChatOnly = false
	}
}

func (a *desktop) activateChatContent(state *workspaceEditorState, interacting bool) {
	if state == nil || !interacting {
		return
	}
	// Keep an editor read from taking focus back after the user chooses chat.
	for _, pane := range state.Groups {
		pane.selectionRevision++
	}
	if !state.ChatOnly {
		state.ChatOnly = true
		// In split view, moving focus must not remount either pane.
		a.touchUI("chat-focus")
	}
}

// An explicit conversation choice brings chat forward. Ordinary tab switches
// keep the layout the user left in each tab.
func (a *desktop) revealCurrentChat() {
	scope := editorScopeForTab(a.current())
	state := a.editorStates[scope.key()]
	if state == nil {
		return
	}
	hidden := !state.ChatOnly && !state.ChatVisible && a.hasEditorFiles(scope)
	a.activateChatContent(state, true)
	if hidden {
		a.hideFilePreview()
		a.refreshEditorLayout()
	}
}

// The retained window and file tree outlive both the pane layout and selection.
func (a *desktop) watchEditorSelection() {
	a.viewRevision("editor-layout").Get()
	a.viewRevision("active-file").Get()
	a.viewRevision("chat-focus").Get()
}

func editorLayoutHasGroup(node *editorLayoutNode, group int) bool {
	if node == nil {
		return false
	}
	if node.leaf() {
		return node.Group == group
	}
	return editorLayoutHasGroup(node.First, group) || editorLayoutHasGroup(node.Second, group)
}

func editorLayoutGroups(node *editorLayoutNode, groups *[]int) {
	if node == nil {
		return
	}
	if node.leaf() {
		*groups = append(*groups, node.Group)
		return
	}
	editorLayoutGroups(node.First, groups)
	editorLayoutGroups(node.Second, groups)
}

func layoutGroupIDs(node *editorLayoutNode) []int {
	groups := make([]int, 0, 4)
	editorLayoutGroups(node, &groups)
	return groups
}

func replaceEditorLayoutLeaf(node **editorLayoutNode, group int, replacement *editorLayoutNode) bool {
	if *node == nil {
		return false
	}
	if (*node).leaf() {
		if (*node).Group != group {
			return false
		}
		*node = replacement
		return true
	}
	return replaceEditorLayoutLeaf(&(*node).First, group, replacement) || replaceEditorLayoutLeaf(&(*node).Second, group, replacement)
}

func editorGroupContainsDocument(group *editorGroupState, path string) bool {
	if group == nil || path == "" {
		return false
	}
	for _, tab := range group.Tabs {
		if editorDocumentKey(tab) == editorDocumentKey(path) {
			return true
		}
	}
	return false
}

func (a *desktop) editorGroupContaining(scope editorScope, path string) int {
	state := a.editorStates[scope.key()]
	if state == nil || path == "" {
		return -1
	}
	if editorGroupContainsDocument(state.Groups[state.ActiveGroup], path) && editorLayoutHasGroup(state.Layout, state.ActiveGroup) {
		return state.ActiveGroup
	}
	for _, group := range layoutGroupIDs(state.Layout) {
		if editorGroupContainsDocument(state.Groups[group], path) {
			return group
		}
	}
	return -1
}

func (a *desktop) workspacePreviewFileAllowed(scope editorScope, file *workspaceFile, group int) bool {
	state := a.editorStates[scope.key()]
	if state == nil || file == nil || state.Groups[group] == nil ||
		!editorLayoutHasGroup(state.Layout, group) || editorDocumentKey(state.Groups[group].Active) != editorDocumentKey(file.Path) {
		return false
	}
	if state.PreviewGroupSet {
		return state.PreviewGroup == group && editorDocumentKey(state.PreviewFile) == editorDocumentKey(file.Path)
	}
	return state.ActiveGroup == group
}

func (a *desktop) workspaceMediaPreviewVisible(file *workspaceFile) bool {
	t := a.current()
	if t == nil || file == nil || !a.explorer || a.page != "chat" || a.mainWindowHidden || a.win != nil && a.win.IsMinimized() {
		return false
	}
	state := a.editorStates[editorScopeForTab(t).key()]
	if state == nil {
		return false
	}
	group := a.editorGroupContaining(editorScopeForTab(t), file.Path)
	if state.PreviewGroupSet && editorDocumentKey(state.PreviewFile) == editorDocumentKey(file.Path) {
		group = state.PreviewGroup
	}
	if a.editorDocument(editorScopeForTab(t), file.Path) != file || !a.workspacePreviewFileAllowed(editorScopeForTab(t), file, group) {
		return false
	}
	return a.workspacePreview.mountedFor(a.workspaceFilePreviewKey(file)) != nil
}

func (a *desktop) reconcileWorkspacePreviewGroup(scope editorScope) {
	state := a.editorStates[scope.key()]
	if state == nil || !state.PreviewGroupSet {
		return
	}
	if state.Groups[state.PreviewGroup] != nil && editorLayoutHasGroup(state.Layout, state.PreviewGroup) &&
		editorGroupContainsDocument(state.Groups[state.PreviewGroup], state.PreviewFile) {
		return
	}
	if group := a.editorGroupContaining(scope, state.PreviewFile); group >= 0 {
		state.PreviewGroup = group
		return
	}
	state.PreviewGroupSet, state.PreviewFile = false, ""
}

func (a *desktop) editorGroupIndex(scope editorScope) int {
	state := a.editorStates[scope.key()]
	if state != nil && state.Groups[state.ActiveGroup] != nil && editorLayoutHasGroup(state.Layout, state.ActiveGroup) {
		return state.ActiveGroup
	}
	if state != nil {
		if group := firstEditorLayoutGroup(state.Layout); group >= 0 {
			return group
		}
	}
	return 0
}

func editorTabInsertionIndex(paths []string, positions []tabPosition, draggedID string, pointerX, hysteresis float32) int {
	if len(paths) < 2 || len(paths) != len(positions) || draggedID == "" {
		return -1
	}
	from := -1
	for i, path := range paths {
		if editorDocumentKey(path) == draggedID {
			from = i
			break
		}
	}
	if from < 0 {
		return -1
	}
	current, destination := from, 0
	leftBarrier, rightBarrier := float32(-1<<30), float32(1<<30)
	virtualIndex, virtualX := 0, positions[0].x
	for i, path := range paths {
		if editorDocumentKey(path) == draggedID {
			continue
		}
		mid := virtualX + positions[i].width/2
		if virtualIndex == current-1 {
			leftBarrier = mid
		}
		if virtualIndex == current {
			rightBarrier = mid
		}
		if pointerX >= mid {
			destination++
		}
		virtualX += positions[i].width
		virtualIndex++
	}
	if destination > current && pointerX < rightBarrier+hysteresis {
		destination = current
	} else if destination < current && pointerX > leftBarrier-hysteresis {
		destination = current
	}
	return destination
}

func editorTabDropTarget(paths []string, draggedID string, destination int) string {
	from := -1
	for i, path := range paths {
		if editorDocumentKey(path) == draggedID {
			from = i
			break
		}
	}
	if from < 0 || destination < 0 || destination >= len(paths) {
		return ""
	}
	if destination == from {
		return draggedID
	}
	if destination < from {
		return editorDocumentKey(paths[destination])
	}
	if destination+1 < len(paths) {
		return editorDocumentKey(paths[destination+1])
	}
	return tabDropAtEnd
}

func moveEditorTabToIndex(paths *[]string, draggedID string, destination int) bool {
	tabs := *paths
	from := -1
	for i, path := range tabs {
		if editorDocumentKey(path) == draggedID {
			from = i
			break
		}
	}
	if from < 0 || destination < 0 || destination >= len(tabs) || from == destination {
		return false
	}
	dragged := tabs[from]
	if from < destination {
		copy(tabs[from:destination], tabs[from+1:destination+1])
	} else {
		copy(tabs[destination+1:from+1], tabs[destination:from])
	}
	tabs[destination] = dragged
	return true
}

func (a *desktop) addEditorDocumentToGroup(scope editorScope, path string, group int) bool {
	state := a.editorState(scope)
	if state.Groups[group] == nil || !editorLayoutHasGroup(state.Layout, group) {
		group = a.editorGroupIndex(scope)
	}
	file := a.editorDocument(scope, path)
	if file == nil || state.Groups[group] == nil {
		return false
	}
	pane := state.Groups[group]
	for _, existing := range pane.Tabs {
		if editorDocumentKey(existing) == editorDocumentKey(path) {
			return true
		}
	}
	pane.Tabs = append(pane.Tabs, file.Path)
	return true
}

func (a *desktop) prepareWorkspacePreviewSelection(scope editorScope, file *workspaceFile, group int) {
	state := a.editorState(scope)
	if fileNeedsWebView(file) {
		a.workspacePreview.suspendMountedExcept(scope.key(), file.Path)
		state.PreviewGroup, state.PreviewFile, state.PreviewGroupSet = group, file.Path, true
		return
	}
	if !state.PreviewGroupSet || state.PreviewGroup != group {
		if !state.PreviewGroupSet {
			a.workspacePreview.suspendMounted(scope.key(), "")
		}
		return
	}
	preview := a.editorDocument(scope, state.PreviewFile)
	if preview != nil && workspaceFileKindForPath(preview.Path).hasMediaPlayer() {
		a.pauseWorkspaceMediaPreview(scope, preview)
		return
	}
	a.workspacePreview.suspendMounted(scope.key(), "")
	state.PreviewGroupSet, state.PreviewFile = false, ""
}

// editorGroupRegion is the view region of one editor pane, so a document switch
// rebuilds that pane and leaves the other panes' previews mounted.
func editorGroupRegion(scope editorScope, group int) string {
	return fmt.Sprintf("editor-group-%s-%d", scope.key(), group)
}

func (a *desktop) dropEditorGroupRegion(scope editorScope, group int) {
	delete(a.viewRevisions, editorGroupRegion(scope, group))
}

// Keep parsed documents only in visible panes. A tab can also become visible
// indirectly when another tab closes or the pane layout changes.
func (a *desktop) retainDocumentPreviews(scope editorScope) {
	state := a.editorStates[scope.key()]
	// A delayed read in a sibling pane can still finish after a switch.
	if tab := a.current(); state == nil || !a.explorer || tab != nil && !scope.owns(tab) {
		return
	}
	shown := make(map[string]int, len(state.Groups))
	for _, group := range layoutGroupIDs(state.Layout) {
		if pane := state.Groups[group]; pane != nil && pane.Active != "" {
			shown[editorDocumentKey(pane.Active)] = group
		}
	}
	for key, file := range a.editorDocuments(scope) {
		if !workspaceFileKindForPath(file.Path).isOfficeDocument() {
			continue
		}
		group, visible := shown[key]
		if !visible {
			clearOfficePreview(file)
			a.cancelEditorFileLoad(scope, file.Path)
		} else if a.core != nil && file.PreviewHTML == "" && file.PreviewError == "" && a.editorFileLoads[editorFileLoadKey(scope, file.Path)] == nil {
			a.loadWorkspaceFile(scope, file.Path, file, group, workspaceFileLoadOptions{})
		}
	}
}

// Restore the existing tab without selecting a pane from a background completion.
func (a *desktop) publishDocumentPreview(scope editorScope, file, loaded *workspaceFile, err error) {
	state := a.editorStates[scope.key()]
	if state == nil {
		return
	}
	groups := layoutGroupIDs(state.Layout)
	visible := false
	for _, group := range groups {
		if pane := state.Groups[group]; pane != nil && a.editorDocument(scope, pane.Active) == file {
			visible = true
			break
		}
	}
	if !visible {
		releaseWorkspaceFileValue(loaded)
		return
	}
	a.workspacePreview.invalidateOffice(scope.key(), file.Path)
	file.loadFailed = err != nil
	if err != nil {
		file.PreviewHTML, file.PreviewError = "", err.Error()
	} else {
		file.PreviewHTML, file.PreviewError = loaded.PreviewHTML, ""
	}
	for _, group := range groups {
		if pane := state.Groups[group]; pane != nil && a.editorDocument(scope, pane.Active) == file {
			a.touchUI(editorGroupRegion(scope, group))
		}
	}
}

func (a *desktop) selectEditorDocument(scope editorScope, path string, group int, add bool) {
	state := a.editorState(scope)
	if state.Groups[group] == nil || !editorLayoutHasGroup(state.Layout, group) {
		group = a.editorGroupIndex(scope)
	}
	if state.Groups[group] == nil {
		return
	}
	pane := state.Groups[group]
	pane.selectionRevision++
	// Pressing inside the editor it already shows must not rebuild the area:
	// the rebuild would replace the tab strip under the pointer mid-gesture.
	wasHidden := state.ChatOnly && !state.ChatVisible && a.hasEditorFiles(scope)
	groupChanged := state.ActiveGroup != group || state.ChatOnly
	documentChanged := editorDocumentKey(pane.Active) != editorDocumentKey(path)
	previewBefore := [3]any{state.PreviewGroupSet, state.PreviewGroup, state.PreviewFile}
	state.ActiveGroup = group
	state.ActiveGroupPinned = false
	state.ChatOnly = false
	refresh := func() {
		// The preview may move between panes, which changes what the other panes
		// may show; that repaints the whole area. A document switch inside one
		// pane only rebuilds that pane.
		if !a.isCurrentEditorScope(scope) {
			return
		}
		previewMoved := previewBefore != [3]any{state.PreviewGroupSet, state.PreviewGroup, state.PreviewFile}
		if groupChanged || previewMoved || !a.hasEditorFiles(scope) {
			a.touchUI("active-file")
			if wasHidden || !a.hasEditorFiles(scope) {
				a.refreshEditorLayout()
			}
			return
		}
		if documentChanged {
			a.touchUI(editorGroupRegion(scope, group))
		}
	}
	if path == "" {
		a.prepareWorkspacePreviewSelection(scope, nil, group)
		state.Groups[group].Active = ""
		delete(a.workspaceFiles, scope.key())
		a.retainDocumentPreviews(scope)
		refresh()
		return
	}
	file := a.editorDocument(scope, path)
	if file == nil || add && !a.addEditorDocumentToGroup(scope, path, group) {
		return
	}
	state.Groups[group].Active = file.Path
	a.prepareWorkspacePreviewSelection(scope, file, group)
	a.retainDocumentPreviews(scope)
	refresh()
	key := scope.key()
	if a.workspaceFiles == nil {
		a.workspaceFiles = make(map[string]*workspaceFile)
	}
	a.workspaceFiles[key] = file
}

func (a *desktop) openLoadedEditorDocument(scope editorScope, path string, group int, intent *editorOpenIntent) {
	if !a.editorOpenPaneExists(scope, intent) {
		return
	}
	state := a.editorState(scope)
	if a.isCurrentEditorScope(scope) && !a.hasEditorFiles(scope) {
		defer a.refreshEditorLayout()
	}
	if state.Groups[group] == nil || !editorLayoutHasGroup(state.Layout, group) {
		group = a.editorGroupIndex(scope)
	}
	pane := state.Groups[group]
	if intent.stale(pane) {
		// Finish the requested open in the background without changing the
		// selection or preview chosen since the read started.
		if a.addEditorDocumentToGroup(scope, path, group) {
			if pane.Active == "" {
				pane.Active = path
			}
			a.touchUI(editorGroupRegion(scope, group))
		}
		return
	}
	if state.ActiveGroup != group {
		if a.addEditorDocumentToGroup(scope, path, group) {
			if file := a.editorDocument(scope, path); file != nil {
				pane.selectionRevision++
				// The user left this pane while its read was pending. Don't
				// displace a visible preview in another pane on completion.
				owner := a.editorDocument(scope, state.PreviewFile)
				keepPreview := state.PreviewGroupSet && state.PreviewGroup != group &&
					owner != nil && owner.PreviewError == "" && a.workspacePreviewFileAllowed(scope, owner, state.PreviewGroup)
				if !keepPreview {
					a.prepareWorkspacePreviewSelection(scope, file, group)
				}
				state.Groups[group].Active = file.Path
				a.retainDocumentPreviews(scope)
				a.touchUI(editorGroupRegion(scope, group))
			}
		}
		return
	}
	a.selectEditorDocument(scope, path, group, true)
}

func (a *desktop) focusEditorGroup(scope editorScope, group int) {
	state := a.editorState(scope)
	if state.Groups[group] == nil || !editorLayoutHasGroup(state.Layout, group) {
		return
	}
	if path := state.Groups[group].Active; path != "" {
		a.selectEditorDocument(scope, path, group, false)
	} else {
		a.selectEditorDocument(scope, "", group, false)
	}
}

func removeEditorLayoutLeaf(node **editorLayoutNode, group int) bool {
	if *node == nil || (*node).leaf() {
		return false
	}
	if (*node).First.leaf() && (*node).First.Group == group {
		*node = (*node).Second
		return true
	}
	if (*node).Second.leaf() && (*node).Second.Group == group {
		*node = (*node).First
		return true
	}
	return removeEditorLayoutLeaf(&(*node).First, group) || removeEditorLayoutLeaf(&(*node).Second, group)
}

func firstEditorLayoutGroup(node *editorLayoutNode) int {
	if node == nil {
		return -1
	}
	if node.leaf() {
		return node.Group
	}
	if group := firstEditorLayoutGroup(node.First); group >= 0 {
		return group
	}
	return firstEditorLayoutGroup(node.Second)
}

// groupWithActiveFile keeps the preferred pane when possible; otherwise it
// chooses the first pane with a document in layout (rather than map) order.
func (s *workspaceEditorState) groupWithActiveFile(preferred int) int {
	if pane := s.Groups[preferred]; pane != nil && pane.Active != "" {
		return preferred
	}
	for _, group := range layoutGroupIDs(s.Layout) {
		if pane := s.Groups[group]; pane != nil && pane.Active != "" {
			return group
		}
	}
	return preferred
}

// refreshEditorLayout rebuilds the shell that decides between chat and editors.
func (a *desktop) refreshEditorLayout() { a.touchUI("editor-layout") }

func (a *desktop) toggleChatEditorLayout(scope editorScope) {
	state := a.editorState(scope)
	state.ChatVisible = !state.ChatVisible
	a.refreshEditorLayout()
}

func (a *desktop) cycleExplorerLayout(scope editorScope) {
	state := a.editorState(scope)
	if state.ChatOnly {
		state.ChatOnly = false
		state.ChatVisible = true
		a.refreshEditorLayout()
		return
	}
	a.toggleChatEditorLayout(scope)
}

func (a *desktop) showEditorOnly(scope editorScope) {
	state := a.editorState(scope)
	state.ChatOnly = false
	state.ChatVisible = false
	a.refreshEditorLayout()
}

func nextEditorLayoutID(state *workspaceEditorState) uint64 {
	id := state.NextLayoutID
	if id == 0 {
		id = 1
	}
	state.NextLayoutID = id + 1
	return id
}

func newEditorSplitNode(state *workspaceEditorState, direction editorSplitDirection, target, added int) *editorLayoutNode {
	node := &editorLayoutNode{ID: nextEditorLayoutID(state), Direction: direction, SplitSize: 480}
	targetLeaf, addedLeaf := &editorLayoutNode{Group: target}, &editorLayoutNode{Group: added}
	if direction == splitLeft || direction == splitUp {
		node.First, node.Second = addedLeaf, targetLeaf
	} else {
		node.First, node.Second = targetLeaf, addedLeaf
	}
	return node
}

func editorDockDirection(x, y, width, height float32) (editorSplitDirection, bool) {
	if width <= 0 || height <= 0 {
		return 0, false
	}
	edges := []struct {
		distance  float32
		direction editorSplitDirection
	}{
		{x / width, splitLeft},
		{(width - x) / width, splitRight},
		{y / height, splitUp},
		{(height - y) / height, splitDown},
	}
	nearest := edges[0]
	for _, edge := range edges[1:] {
		if edge.distance < nearest.distance {
			nearest = edge
		}
	}
	return nearest.direction, nearest.distance <= 0.25
}

func addEditorGroup(state *workspaceEditorState) int {
	group := state.NextGroup
	for state.Groups[group] != nil {
		group++
	}
	state.NextGroup = group + 1
	state.Groups[group] = &editorGroupState{}
	return group
}

func (a *desktop) splitEditorGroup(scope editorScope, direction editorSplitDirection) {
	state := a.editorState(scope)
	active := a.editorGroupIndex(scope)
	newGroup := addEditorGroup(state)
	node := newEditorSplitNode(state, direction, active, newGroup)
	if !replaceEditorLayoutLeaf(&state.Layout, active, node) {
		delete(state.Groups, newGroup)
		return
	}
	state.Split = true
	state.ActiveGroup = newGroup
	a.touchUI("active-file")
}

func (a *desktop) dockEditorTabToEdge(scope editorScope, source int, path string, direction editorSplitDirection) {
	state := a.editorState(scope)
	pane := state.Groups[source]
	file := a.editorDocument(scope, path)
	if pane == nil || file == nil || !editorLayoutHasGroup(state.Layout, source) {
		return
	}
	found := false
	for _, tab := range pane.Tabs {
		if editorDocumentKey(tab) == editorDocumentKey(path) {
			found = true
			break
		}
	}
	if !found {
		return
	}
	if len(pane.Tabs) == 1 {
		a.dockEditorGroupToEdge(scope, source, direction)
		return
	}
	filtered := pane.Tabs[:0]
	for _, tab := range pane.Tabs {
		if editorDocumentKey(tab) != editorDocumentKey(path) {
			filtered = append(filtered, tab)
		}
	}
	pane.Tabs = filtered
	if editorDocumentKey(pane.Active) == editorDocumentKey(path) {
		pane.Active = pane.Tabs[0]
	}
	newGroup := addEditorGroup(state)
	target := &editorGroupState{Tabs: []string{file.Path}, Active: file.Path}
	moveMarkdownFind(pane, target, file.Path, false)
	state.Groups[newGroup] = target
	node := &editorLayoutNode{ID: nextEditorLayoutID(state), Direction: direction, SplitSize: 480}
	fileLeaf := &editorLayoutNode{Group: newGroup}
	if direction == splitLeft || direction == splitUp {
		node.First, node.Second = fileLeaf, state.Layout
	} else {
		node.First, node.Second = state.Layout, fileLeaf
	}
	state.Layout = node
	a.touchUI("active-file")
	state.ActiveGroup = newGroup
	state.ChatOnly = false
	state.Split = true
	a.selectEditorDocument(scope, file.Path, newGroup, false)
	state.ActiveGroupPinned = true
}

func (a *desktop) mergeEditorTabIntoGroup(scope editorScope, source, target int, path string) {
	state := a.editorState(scope)
	sourcePane, targetPane := state.Groups[source], state.Groups[target]
	file := a.editorDocument(scope, path)
	if source == target || sourcePane == nil || targetPane == nil || file == nil ||
		!editorLayoutHasGroup(state.Layout, source) || !editorLayoutHasGroup(state.Layout, target) {
		return
	}
	found, alreadyOpen := false, false
	for _, tab := range sourcePane.Tabs {
		found = found || editorDocumentKey(tab) == editorDocumentKey(path)
	}
	for _, tab := range targetPane.Tabs {
		alreadyOpen = alreadyOpen || editorDocumentKey(tab) == editorDocumentKey(path)
	}
	if !found {
		return
	}
	if !alreadyOpen {
		targetPane.Tabs = append(targetPane.Tabs, file.Path)
	}
	filtered := sourcePane.Tabs[:0]
	for _, tab := range sourcePane.Tabs {
		if editorDocumentKey(tab) != editorDocumentKey(path) {
			filtered = append(filtered, tab)
		}
	}
	sourcePane.Tabs = filtered
	moveMarkdownFind(sourcePane, targetPane, path, alreadyOpen)
	if editorDocumentKey(sourcePane.Active) == editorDocumentKey(path) {
		sourcePane.Active = ""
		if len(sourcePane.Tabs) > 0 {
			sourcePane.Active = sourcePane.Tabs[0]
		}
	}
	targetPane.Active = file.Path
	if len(sourcePane.Tabs) == 0 && removeEditorLayoutLeaf(&state.Layout, source) {
		a.dropEditorGroupRegion(scope, source)
		delete(state.Groups, source)
	}
	state.ActiveGroup = target
	state.ChatOnly = false
	state.Split = len(state.Groups) > 1
	a.selectEditorDocument(scope, file.Path, target, false)
	state.ActiveGroupPinned = true
	a.touchUI("active-file")
}

func (a *desktop) dockEditorGroupToEdge(scope editorScope, source int, direction editorSplitDirection) {
	state := a.editorState(scope)
	if state.Groups[source] == nil || !editorLayoutHasGroup(state.Layout, source) {
		return
	}
	groups := layoutGroupIDs(state.Layout)
	if len(groups) == 1 {
		newGroup := addEditorGroup(state)
		node := newEditorSplitNode(state, direction, newGroup, source)
		if !replaceEditorLayoutLeaf(&state.Layout, source, node) {
			delete(state.Groups, newGroup)
			return
		}
	} else {
		if !removeEditorLayoutLeaf(&state.Layout, source) || state.Layout == nil {
			return
		}
		node := &editorLayoutNode{ID: nextEditorLayoutID(state), Direction: direction, SplitSize: 480}
		sourceLeaf := &editorLayoutNode{Group: source}
		if direction == splitLeft || direction == splitUp {
			node.First, node.Second = sourceLeaf, state.Layout
		} else {
			node.First, node.Second = state.Layout, sourceLeaf
		}
		state.Layout = node
	}
	state.ActiveGroup = source
	state.ChatOnly = false
	state.Split = len(state.Groups) > 1
	a.selectEditorDocument(scope, state.Groups[source].Active, source, false)
	state.ActiveGroupPinned = true
	a.touchUI("active-file")
}

func (a *desktop) closeEditorGroup(scope editorScope, group int) {
	state := a.editorState(scope)
	closed := state.Groups[group]
	if closed == nil || !editorLayoutHasGroup(state.Layout, group) {
		return
	}
	paths := append([]string(nil), closed.Tabs...)
	dirty := make([]*workspaceFile, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, path := range paths {
		key := editorDocumentKey(path)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		if a.documentInOtherGroup(scope, path, group) {
			continue
		}
		file := a.editorDocument(scope, path)
		if file == nil {
			continue
		}
		if file.Saving.Peek() {
			a.notify(locales.Text("文件正在保存，请稍后关闭"))
			return
		}
		if file.Editor != nil && file.Editor.Buffer != nil && file.Editor.Buffer.Modified() {
			dirty = append(dirty, file)
		}
	}
	var confirmNext func(int)
	confirmNext = func(index int) {
		if state.Groups[group] != closed || !editorLayoutHasGroup(state.Layout, group) || !sameEditorGroupTabs(closed, paths) {
			return
		}
		for index < len(dirty) {
			file := dirty[index]
			if !a.workspaceFileCurrent(scope, file) {
				return
			}
			if file.Saving.Peek() {
				a.notify(locales.Text("文件正在保存，请稍后关闭"))
				return
			}
			if file.Editor != nil && file.Editor.Buffer != nil && file.Editor.Buffer.Modified() {
				a.confirmDiscardFile(scope, file, func() { confirmNext(index + 1) })
				return
			}
			index++
		}
		a.closeEditorGroupNow(scope, group, closed, paths)
	}
	confirmNext(0)
}

func sameEditorGroupTabs(group *editorGroupState, paths []string) bool {
	if group == nil || len(group.Tabs) != len(paths) {
		return false
	}
	for i, path := range paths {
		if editorDocumentKey(group.Tabs[i]) != editorDocumentKey(path) {
			return false
		}
	}
	return true
}

func (a *desktop) closeEditorGroupNow(scope editorScope, group int, closed *editorGroupState, paths []string) {
	state := a.editorStates[scope.key()]
	if state == nil || state.Groups[group] != closed ||
		!editorLayoutHasGroup(state.Layout, group) || !sameEditorGroupTabs(closed, paths) {
		return
	}
	for _, path := range paths {
		if a.documentInOtherGroup(scope, path, group) {
			continue
		}
		if file := a.editorDocument(scope, path); file != nil && file.Saving.Peek() {
			a.notify(locales.Text("文件正在保存，请稍后关闭"))
			return
		}
	}
	a.dropEditorGroupRegion(scope, group)
	for key, load := range a.editorFileLoads {
		if load.scope.key() == scope.key() && load.pane == closed {
			delete(a.editorFileLoads, key)
			load.cancel()
		}
	}
	if len(state.Groups) == 1 {
		delete(state.Groups, group)
		state.Split = false
		newGroup := addEditorGroup(state)
		state.Layout = &editorLayoutNode{Group: newGroup}
		state.ActiveGroup = newGroup
		state.ActiveGroupPinned = false
		state.PaneDrag = editorPaneDrag{}
		state.ChatVisible = false
		for _, path := range paths {
			if file := a.editorDocument(scope, path); file != nil {
				a.releaseWorkspaceDocument(scope, file)
			}
		}
		a.selectEditorDocument(scope, "", newGroup, false)
		state.ChatOnly = true
		a.refreshEditorLayout()
		return
	}
	wasActive := state.ActiveGroup == group
	if !removeEditorLayoutLeaf(&state.Layout, group) {
		return
	}
	delete(state.Groups, group)
	for _, path := range paths {
		if !a.documentInOtherGroup(scope, path, group) {
			if file := a.editorDocument(scope, path); file != nil {
				a.releaseWorkspaceDocument(scope, file)
			}
		}
	}
	a.reconcileWorkspacePreviewGroup(scope)
	state.Split = len(state.Groups) > 1
	activeGroup := state.ActiveGroup
	if wasActive || state.Groups[activeGroup] == nil || !editorLayoutHasGroup(state.Layout, activeGroup) {
		activeGroup = firstEditorLayoutGroup(state.Layout)
	}
	activeGroup = state.groupWithActiveFile(activeGroup)
	state.ActiveGroup = activeGroup
	state.ActiveGroupPinned = false
	a.selectEditorDocument(scope, state.Groups[activeGroup].Active, activeGroup, false)
	a.touchUI("active-file")
}

func (a *desktop) closeEditorTab(scope editorScope, path string, group int) {
	file := a.editorDocument(scope, path)
	if file == nil {
		return
	}
	close := func() {
		state := a.editorState(scope)
		g := state.Groups[group]
		if g == nil || !editorLayoutHasGroup(state.Layout, group) {
			return
		}
		filtered := g.Tabs[:0]
		for _, tab := range g.Tabs {
			if editorDocumentKey(tab) != editorDocumentKey(path) {
				filtered = append(filtered, tab)
			}
		}
		g.Tabs = filtered
		delete(g.markdownFind, editorDocumentKey(path))
		if editorDocumentKey(g.Active) == editorDocumentKey(path) {
			g.Active = ""
			if len(g.Tabs) > 0 {
				g.Active = g.Tabs[0]
			}
		}
		if !a.documentInOtherGroup(scope, path, group) {
			a.releaseWorkspaceDocument(scope, file)
		}
		a.reconcileWorkspacePreviewGroup(scope)
		if len(g.Tabs) == 0 {
			a.closeEditorGroup(scope, group)
			return
		}
		if state.ActiveGroup == group {
			state.ActiveGroup = state.groupWithActiveFile(group)
		}
		a.selectEditorDocument(scope, state.Groups[state.ActiveGroup].Active, state.ActiveGroup, false)
		a.retainDocumentPreviews(scope)
		a.touchUI("active-file")
	}
	a.closeEditorReference(scope, file, !a.documentInOtherGroup(scope, path, group), close)
}

func (a *desktop) closeEditorDocumentEverywhere(scope editorScope, file *workspaceFile) {
	if file == nil {
		return
	}
	a.closeEditorReference(scope, file, true, func() {
		tab := a.current()
		mounted := scope.owns(tab) && a.editorGroupContaining(scope, file.Path) >= 0
		a.releaseWorkspaceDocument(scope, file)
		state := a.editorStates[scope.key()]
		if state == nil {
			return
		}
		if state.Groups[state.ActiveGroup] == nil || !editorLayoutHasGroup(state.Layout, state.ActiveGroup) {
			state.ActiveGroup = firstEditorLayoutGroup(state.Layout)
		}
		if state.ActiveGroup >= 0 {
			state.ActiveGroup = state.groupWithActiveFile(state.ActiveGroup)
		}
		// Keep chat in front when a tree action removed a hidden tab.
		if state.ChatOnly && !state.ChatVisible {
			return
		}
		current := state.Groups[state.ActiveGroup].Active
		a.selectEditorDocument(scope, current, state.ActiveGroup, false)
		// releaseWorkspaceDocument already selected the remaining tab, so
		// selectEditorDocument cannot detect the change to the mounted strip.
		if mounted && a.hasEditorFiles(scope) {
			a.touchUI("active-file")
		}
	})
}

// Removing a pane's reference may leave the same buffer (and its edits) open
// elsewhere. Ask before discarding an edit only when that buffer will be lost.
func (a *desktop) closeEditorReference(scope editorScope, file *workspaceFile, lastReference bool, close func()) {
	if file.Saving.Peek() {
		a.notify(locales.Text("文件正在保存，请稍后关闭"))
		return
	}
	if lastReference && file.Editor != nil && file.Editor.Buffer != nil && file.Editor.Buffer.Modified() {
		a.confirmDiscardFile(scope, file, close)
		return
	}
	close()
}

func (a *desktop) documentInOtherGroup(scope editorScope, path string, group int) bool {
	state := a.editorStates[scope.key()]
	if state == nil {
		return false
	}
	for index, pane := range state.Groups {
		if index != group && editorGroupContainsDocument(pane, path) {
			return true
		}
	}
	return false
}

func (a *desktop) hasEditorFiles(scope editorScope) bool {
	state := a.editorStates[scope.key()]
	if state == nil {
		return a.workspaceFiles[scope.key()] != nil
	}
	return state.groupWithActiveFile(-1) >= 0
}

func (a *desktop) allWorkspaceFiles() []*workspaceFile {
	seen := make(map[*workspaceFile]struct{})
	files := make([]*workspaceFile, 0, len(a.workspaceFiles))
	add := func(file *workspaceFile) {
		if file == nil {
			return
		}
		if _, ok := seen[file]; ok {
			return
		}
		seen[file] = struct{}{}
		files = append(files, file)
	}
	for _, file := range a.workspaceFiles {
		add(file)
	}
	for _, docs := range a.editorDocumentsByTab {
		for _, file := range docs {
			add(file)
		}
	}
	return files
}
