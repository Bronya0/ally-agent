// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"testing"
	"time"

	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// Test fixtures can create empty panes without simulating a tab drag.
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

func (a *desktop) showEditorOnly(scope editorScope) {
	state := a.editorState(scope)
	state.ChatOnly = false
	state.ChatVisible = false
	a.refreshEditorLayout()
}

func TestEditorGroupsKeepMultipleFileBuffers(t *testing.T) {
	root := t.TempDir()
	first := &workspaceFile{Path: "first.go", Editor: &editor.State{Buffer: editor.NewBuffer("package first")}}
	second := &workspaceFile{Path: "second.go", Editor: &editor.State{Buffer: editor.NewBuffer("package second")}}
	third := &workspaceFile{Path: "third.go", Editor: &editor.State{Buffer: editor.NewBuffer("package third")}}
	a := &desktop{
		tabs:                 []*conversation{{Workspace: root}},
		workspaceFiles:       map[string]*workspaceFile{workspaceKey(root): first},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {editorDocumentKey(first.Path): first, editorDocumentKey(second.Path): second, editorDocumentKey(third.Path): third}},
		editorStates: map[string]*workspaceEditorState{workspaceKey(root): {
			Groups: map[int]*editorGroupState{0: {Tabs: []string{first.Path, second.Path}, Active: first.Path}},
			Layout: &editorLayoutNode{Group: 0},
		}},
	}

	a.splitEditorGroup(editorScope{root: root}, splitRight)
	if !a.editorStates[workspaceKey(root)].Split || a.editorGroupIndex(editorScope{root: root}) != 1 || a.activeFile() != nil {
		t.Fatal("splitting did not create an empty, active second group")
	}
	a.selectEditorDocument(editorScope{root: root}, third.Path, 1, true)
	if a.activeFile() != third || len(a.editorStates[workspaceKey(root)].Groups[0].Tabs) != 2 {
		t.Fatal("opening into the second group changed the first group's tabs")
	}

	second.Editor.Buffer.Set("package second\n// retained edit")
	a.selectEditorDocument(editorScope{root: root}, second.Path, 0, false)
	a.openLoadedEditorDocument(editorScope{root: root}, third.Path, 1, nil)
	if a.editorGroupIndex(editorScope{root: root}) != 0 || a.activeFile() != second || !second.Editor.Buffer.Modified() || third.Editor.Buffer.String() != "package third" {
		t.Fatal("switching editor groups lost an independent file buffer")
	}
}

func TestSelectingOtherEditorGroupKeepsMediaPreview(t *testing.T) {
	root := t.TempDir()
	video := &workspaceFile{Path: "clip.mp4", PreviewPath: "clip.mp4", Editor: emptyFileEditor()}
	text := &workspaceFile{Path: "notes.go", Editor: &editor.State{Buffer: editor.NewBuffer("package notes")}}
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{
			0: {Tabs: []string{video.Path}, Active: video.Path},
			1: {Tabs: []string{text.Path}, Active: text.Path},
		},
		Layout:       &editorLayoutNode{Direction: splitRight, First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}},
		PreviewGroup: 0, PreviewFile: video.Path, PreviewGroupSet: true,
	}
	key := workspaceKey(root)
	a := &desktop{
		tabs:                 []*conversation{{Workspace: root}},
		workspaceFiles:       map[string]*workspaceFile{key: video},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{key: {editorDocumentKey(video.Path): video, editorDocumentKey(text.Path): text}},
		editorStates:         map[string]*workspaceEditorState{key: state},
		mediaPlayback:        map[string]*workspaceMediaState{key: {mode: mediaModeSequential, playing: newViewValue(true)}},
	}
	preview := &fakeWorkspacePreview{body: "playing"}
	previewKey := workspacePreviewTestKey(root, video.Path)
	if err := a.workspacePreview.mount(previewKey, true, func() (workspacePreviewSurface, error) {
		return preview, nil
	}, func(workspacePreviewSurface) error { return nil }); err != nil {
		t.Fatal(err)
	}

	a.selectEditorDocument(editorScope{root: root}, text.Path, 1, false)
	if state.ActiveGroup != 1 || a.activeFile() != text || !a.mediaPlayback[key].playing.Peek() {
		t.Fatal("selecting the other group did not activate its text file")
	}
	mounted := a.workspacePreview.mountedFor(previewKey)
	if mounted != preview || preview.resets != 0 || preview.destroys != 0 {
		t.Fatal("selecting text in another group stopped or replaced the mounted media preview")
	}
	if inactiveWebViewPreviewPlaceholder(video, a.workspacePreviewFileAllowed(editorScope{root: root}, video, 0)) {
		t.Fatal("mounted media in the other group was still hidden behind a placeholder")
	}
}

func TestSelectingOrdinaryFileInMediaGroupPausesButRetainsPreview(t *testing.T) {
	root := t.TempDir()
	video := &workspaceFile{Path: "clip.mp4", PreviewPath: "clip.mp4", Editor: emptyFileEditor()}
	text := &workspaceFile{Path: "notes.go", Editor: &editor.State{Buffer: editor.NewBuffer("package notes")}}
	other := &workspaceFile{Path: "other.go", Editor: &editor.State{Buffer: editor.NewBuffer("package other")}}
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{
			0: {Tabs: []string{video.Path, text.Path}, Active: video.Path},
			1: {Tabs: []string{other.Path}, Active: other.Path},
		},
		Layout:       &editorLayoutNode{Direction: splitRight, First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}},
		ActiveGroup:  1,
		PreviewGroup: 0, PreviewFile: video.Path, PreviewGroupSet: true,
	}
	key := workspaceKey(root)
	a := &desktop{
		tabs:                 []*conversation{{Workspace: root}},
		workspaceFiles:       map[string]*workspaceFile{key: other},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{key: {editorDocumentKey(video.Path): video, editorDocumentKey(text.Path): text, editorDocumentKey(other.Path): other}},
		editorStates:         map[string]*workspaceEditorState{key: state},
		mediaPlayback:        map[string]*workspaceMediaState{key: {mode: mediaModeSequential, playing: newViewValue(true), autoplay: true}},
	}
	preview := &fakeWorkspacePreview{body: "paused video frame"}
	previewKey := workspacePreviewTestKey(root, video.Path)
	if err := a.workspacePreview.mount(previewKey, true, func() (workspacePreviewSurface, error) {
		return preview, nil
	}, func(workspacePreviewSurface) error { return nil }); err != nil {
		t.Fatal(err)
	}

	a.selectEditorDocument(editorScope{root: root}, text.Path, 0, false)
	media := a.mediaPlayback[key]
	if state.ActiveGroup != 0 || a.activeFile() != text || media.playing.Peek() || media.autoplay {
		t.Fatal("switching to text in the media group did not activate it and clear playback intent")
	}
	if a.workspacePreview.mountedFor(previewKey) != preview || preview.resets != 0 || preview.destroys != 0 {
		t.Fatal("pausing media in the same group should retain the preview at its current position")
	}
}

func TestInactiveWebViewPreviewPlaceholderUsesPreviewOwner(t *testing.T) {
	video := &workspaceFile{Path: "clip.mp4", PreviewPath: "clip.mp4"}
	other := &workspaceFile{Path: "notes.go"}
	if !inactiveWebViewPreviewPlaceholder(video, false) {
		t.Fatal("an inactive file without a mounted preview should show the placeholder")
	}
	if inactiveWebViewPreviewPlaceholder(video, true) {
		t.Fatal("the owning inactive group should keep its preview visible")
	}
	if inactiveWebViewPreviewPlaceholder(other, true) {
		t.Fatal("the active editor should not show an inactive-preview placeholder")
	}
}

func TestEditorLayoutSupportsAllSplitDirections(t *testing.T) {
	for _, direction := range []editorSplitDirection{splitLeft, splitRight, splitUp, splitDown} {
		root := t.TempDir()
		a := &desktop{editorStates: map[string]*workspaceEditorState{workspaceKey(root): {
			Groups: map[int]*editorGroupState{0: {}},
			Layout: &editorLayoutNode{Group: 0},
		}}}
		a.splitEditorGroup(editorScope{root: root}, direction)
		node := a.editorStates[workspaceKey(root)].Layout
		if node.Direction != direction || len(layoutGroupIDs(node)) != 2 {
			t.Fatalf("direction %d did not form a two-leaf split", direction)
		}
		if direction == splitLeft || direction == splitUp {
			if node.First.Group != 1 || node.Second.Group != 0 {
				t.Fatalf("direction %d placed the new group on the wrong side", direction)
			}
		} else if node.First.Group != 0 || node.Second.Group != 1 {
			t.Fatalf("direction %d placed the new group on the wrong side", direction)
		}
	}
}

func TestEditorLayoutNodeIDsAreNotReusedAfterCollapse(t *testing.T) {
	root := t.TempDir()
	a := &desktop{editorStates: map[string]*workspaceEditorState{workspaceKey(root): {
		Groups: map[int]*editorGroupState{0: {}},
		Layout: &editorLayoutNode{Group: 0},
	}}}
	a.splitEditorGroup(editorScope{root: root}, splitRight)
	oldID := a.editorStates[workspaceKey(root)].Layout.ID
	if oldID == 0 {
		t.Fatal("new split node has no identity")
	}
	a.closeEditorGroup(editorScope{root: root}, 1)
	a.splitEditorGroup(editorScope{root: root}, splitRight)
	newID := a.editorStates[workspaceKey(root)].Layout.ID
	if newID == 0 || newID == oldID {
		t.Fatalf("recreated split reused node identity: old=%d new=%d", oldID, newID)
	}
}

func TestEditorDockDirectionUsesNearestPaneEdge(t *testing.T) {
	for _, tc := range []struct {
		x, y float32
		want editorSplitDirection
	}{
		{20, 200, splitLeft},
		{380, 200, splitRight},
		{200, 20, splitUp},
		{200, 380, splitDown},
	} {
		got, ok := editorDockDirection(tc.x, tc.y, 400, 400)
		if !ok || got != tc.want {
			t.Fatalf("position (%v,%v) => (%v,%v), want %v", tc.x, tc.y, got, ok, tc.want)
		}
	}
	if _, ok := editorDockDirection(200, 200, 400, 400); ok {
		t.Fatal("center of pane should not be a docking target")
	}
}

func TestEditorTabDragDocksAtFrameEdge(t *testing.T) {
	root := t.TempDir()
	first := &workspaceFile{Path: "first.go", Editor: &editor.State{Buffer: editor.NewBuffer("package first")}}
	second := &workspaceFile{Path: "second.go", Editor: &editor.State{Buffer: editor.NewBuffer("package second")}}
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{
			0: {Tabs: []string{first.Path}, Active: first.Path},
			1: {Tabs: []string{second.Path}, Active: second.Path},
		},
		Layout:    &editorLayoutNode{ID: 1, Direction: splitRight, First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}, SplitSize: 600},
		NextGroup: 2, NextLayoutID: 2, ActiveGroup: 0,
	}
	a := &desktop{
		workspaceFiles: map[string]*workspaceFile{workspaceKey(root): first},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {
			editorDocumentKey(first.Path): first, editorDocumentKey(second.Path): second,
		}},
		editorStates: map[string]*workspaceEditorState{workspaceKey(root): state},
	}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.editorLayoutView(editorScope{root: root}, state.Layout)
	}, 1200, 700)
	tester.Frame()
	tab, ok := tester.Find(first.Path)
	if !ok {
		t.Fatal("missing source file tab")
	}
	x, y := tab.X+tab.W/2, tab.Y+tab.H/2
	tester.Press(ui.Point{X: x, Y: y}, 0)
	tester.Advance(16 * time.Millisecond)
	tester.MoveTo(ui.Point{X: x, Y: y + 20})
	tester.Advance(16 * time.Millisecond)
	if !state.PaneDrag.Active {
		t.Fatal("dragging the file tab did not start docking")
	}
	tester.MoveTo(ui.Point{X: 4, Y: 350})
	tester.Advance(16 * time.Millisecond)
	if !state.PaneDrag.Drop || state.PaneDrag.Direction != splitLeft {
		t.Fatalf("drag did not select the editor frame's left edge: drop=%v direction=%d", state.PaneDrag.Drop, state.PaneDrag.Direction)
	}
	tester.Release(ui.Point{X: 4, Y: 350})
	tester.Advance(16 * time.Millisecond)
	if state.Layout.Direction != splitLeft || state.Layout.First.Group != 0 || state.Layout.Second.Group != 1 {
		t.Fatalf("release did not dock the file tab at the editor frame's left edge: %+v", state.Layout)
	}
}

func TestEditorTabDragCancelDoesNotDock(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target ui.Point
	}{
		{"merge", ui.Point{X: 900, Y: 350}},
		{"split", ui.Point{X: 600, Y: 696}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			left, right := markdownPaneFile("left.md", "LEFT"), markdownPaneFile("right.md", "RIGHT")
			root, a, state := previewPaneFixture(t, left, right)
			tester := ui.NewTester(func() {
				ui.Current().SetTheme(a.theme())
				ui.Current().DisableAnimations()
				a.editorLayoutView(editorScope{root: root}, state.Layout)
			}, 1200, 700)
			t.Cleanup(tester.Close)
			tester.Frame()
			source, layout := state.Groups[0], state.Layout
			tab := source.TabBounds[left.Path]()
			tester.Press(ui.Point{X: tab.X + tab.W/3, Y: tab.Y + tab.H/2}, 0)
			tester.MoveTo(tc.target)
			if state.PaneDrag.Merge != (tc.name == "merge") || state.PaneDrag.Drop != (tc.name == "split") {
				t.Fatalf("missing drag target: %+v", state.PaneDrag)
			}
			tester.SetFocused(false)
			if state.PaneDrag != (editorPaneDrag{}) || source.DragMode != 0 || source.strip.pressID != "" {
				t.Fatal("window blur left the drag pending")
			}
			if state.Layout != layout || len(state.Groups) != 2 || state.Groups[0].Active != left.Path || state.Groups[1].Active != right.Path {
				t.Fatal("window blur committed the drag")
			}
		})
	}
}

func TestSingleFileTabCanDockToEveryFrameEdge(t *testing.T) {
	for _, tc := range []struct {
		name      string
		x, y      float32
		direction editorSplitDirection
	}{
		{"left", 4, 350, splitLeft},
		{"right", 1196, 350, splitRight},
		{"up", 600, 4, splitUp},
		{"down", 600, 696, splitDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			file := &workspaceFile{Path: "file.go", Editor: &editor.State{Buffer: editor.NewBuffer("package file")}}
			state := &workspaceEditorState{
				Groups: map[int]*editorGroupState{0: {Tabs: []string{file.Path}, Active: file.Path}},
				Layout: &editorLayoutNode{Group: 0},
			}
			a := &desktop{
				workspaceFiles:       map[string]*workspaceFile{workspaceKey(root): file},
				editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {editorDocumentKey(file.Path): file}},
				editorStates:         map[string]*workspaceEditorState{workspaceKey(root): state},
			}
			tester := ui.NewTester(func() {
				c := ui.Current()
				c.SetTheme(a.theme())
				c.DisableAnimations()
				a.editorLayoutView(editorScope{root: root}, state.Layout)
			}, 1200, 700)
			tester.Frame()
			tab, ok := tester.Find(file.Path)
			if !ok {
				t.Fatal("missing file tab")
			}
			x, y := tab.X+tab.W/2, tab.Y+tab.H/2
			tester.Press(ui.Point{X: x, Y: y}, 0)
			tester.Advance(16 * time.Millisecond)
			if tc.direction == splitUp {
				tester.MoveTo(ui.Point{X: x, Y: y - 14})
			} else {
				tester.MoveTo(ui.Point{X: x, Y: y + 14})
			}
			tester.Advance(16 * time.Millisecond)
			tester.MoveTo(ui.Point{X: tc.x, Y: tc.y})
			tester.Advance(16 * time.Millisecond)
			if !state.PaneDrag.Drop || state.PaneDrag.Direction != tc.direction {
				t.Fatalf("edge drop chose drop=%v direction=%d, want direction=%d", state.PaneDrag.Drop, state.PaneDrag.Direction, tc.direction)
			}
			tester.Release(ui.Point{X: tc.x, Y: tc.y})
			tester.Advance(16 * time.Millisecond)
			if state.Layout.Direction != tc.direction || len(layoutGroupIDs(state.Layout)) != 2 {
				t.Fatalf("edge drop produced direction=%d layout=%+v", state.Layout.Direction, state.Layout)
			}
			if tc.direction == splitLeft || tc.direction == splitUp {
				if state.Layout.First.Group != 0 || state.Layout.Second.Group != 1 {
					t.Fatalf("dragged editor was not placed at %s: %+v", tc.name, state.Layout)
				}
			} else if state.Layout.First.Group != 1 || state.Layout.Second.Group != 0 {
				t.Fatalf("dragged editor was not placed at %s: %+v", tc.name, state.Layout)
			}
			if state.ActiveGroup != 0 {
				t.Fatalf("dragged editor group lost focus: active=%d", state.ActiveGroup)
			}
		})
	}
}

func TestDraggingTabIntoExistingGroupMergesIt(t *testing.T) {
	root := t.TempDir()
	move := &workspaceFile{Path: "move.go", Editor: &editor.State{Buffer: editor.NewBuffer("package move")}}
	keep := &workspaceFile{Path: "keep.go", Editor: &editor.State{Buffer: editor.NewBuffer("package keep")}}
	target := &workspaceFile{Path: "target.go", Editor: &editor.State{Buffer: editor.NewBuffer("package target")}}
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{
			0: {Tabs: []string{move.Path, keep.Path}, Active: move.Path},
			1: {Tabs: []string{target.Path}, Active: target.Path},
		},
		Layout:    &editorLayoutNode{ID: 1, Direction: splitRight, First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}, SplitSize: 600},
		NextGroup: 2, NextLayoutID: 2, ActiveGroup: 0, ChatVisible: true,
	}
	a := &desktop{
		workspaceFiles: map[string]*workspaceFile{workspaceKey(root): move},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {
			editorDocumentKey(move.Path): move, editorDocumentKey(keep.Path): keep, editorDocumentKey(target.Path): target,
		}},
		editorStates: map[string]*workspaceEditorState{workspaceKey(root): state},
	}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.editorLayoutView(editorScope{root: root}, state.Layout)
	}, 1200, 700)
	tester.Frame()
	tab, ok := tester.Find(move.Path)
	if !ok {
		t.Fatal("missing movable file tab")
	}
	x, y := tab.X+tab.W/2, tab.Y+tab.H/2
	tester.Press(ui.Point{X: x, Y: y}, 0)
	tester.Advance(16 * time.Millisecond)
	tester.MoveTo(ui.Point{X: x, Y: y + 20})
	tester.Advance(16 * time.Millisecond)
	tester.MoveTo(ui.Point{X: 900, Y: 350})
	tester.Advance(16 * time.Millisecond)
	if !state.PaneDrag.Merge || state.PaneDrag.Drop || state.PaneDrag.TargetGroup != 1 {
		t.Fatalf("drop over the right pane center was not marked for merge: %+v", state.PaneDrag)
	}
	tester.Release(ui.Point{X: 900, Y: 350})
	tester.Advance(16 * time.Millisecond)
	if len(state.Groups[0].Tabs) != 1 || state.Groups[0].Tabs[0] != keep.Path || state.Groups[0].Active != keep.Path {
		t.Fatalf("source group did not keep its other tab: %+v", state.Groups[0])
	}
	if len(state.Groups[1].Tabs) != 2 || state.Groups[1].Tabs[1] != move.Path || state.Groups[1].Active != move.Path {
		t.Fatalf("dragged tab did not merge into the target group: %+v", state.Groups[1])
	}
	if !state.ChatVisible || state.ActiveGroup != 1 {
		t.Fatalf("tab merge changed chat layout or focus: chatVisible=%v active=%d drag=%+v layout=%+v", state.ChatVisible, state.ActiveGroup, state.PaneDrag, state.Layout)
	}
}

func TestMergingLastTabRemovesEmptySourceGroup(t *testing.T) {
	root := t.TempDir()
	move := &workspaceFile{Path: "move.go", Editor: &editor.State{Buffer: editor.NewBuffer("package move")}}
	target := &workspaceFile{Path: "target.go", Editor: &editor.State{Buffer: editor.NewBuffer("package target")}}
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{
			0: {Tabs: []string{move.Path}, Active: move.Path},
			1: {Tabs: []string{target.Path}, Active: target.Path},
		},
		Layout:    &editorLayoutNode{ID: 1, Direction: splitRight, First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}},
		NextGroup: 2, NextLayoutID: 2, ActiveGroup: 0, ChatVisible: true,
	}
	a := &desktop{
		workspaceFiles: map[string]*workspaceFile{workspaceKey(root): move},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {
			editorDocumentKey(move.Path): move, editorDocumentKey(target.Path): target,
		}},
		editorStates: map[string]*workspaceEditorState{workspaceKey(root): state},
	}
	a.mergeEditorTabIntoGroup(editorScope{root: root}, 0, 1, move.Path)
	if len(state.Groups) != 1 || state.Groups[1].Active != move.Path || len(state.Groups[1].Tabs) != 2 || state.Layout.Group != 1 {
		t.Fatalf("merge left an empty group or lost the moved tab: groups=%+v layout=%+v", state.Groups, state.Layout)
	}
	if state.ActiveGroup != 1 || !state.ChatVisible || !state.ActiveGroupPinned {
		t.Fatalf("merge did not retain target focus and chat layout: active=%d chatVisible=%v pinned=%v", state.ActiveGroup, state.ChatVisible, state.ActiveGroupPinned)
	}
}

func TestDockingLeavesChatAndOtherEditorGroupInPlace(t *testing.T) {
	root := t.TempDir()
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{
			0: {Tabs: []string{"left.go"}, Active: "left.go"},
			1: {Tabs: []string{"right.go"}, Active: "right.go"},
		},
		Layout:    &editorLayoutNode{ID: 1, Direction: splitRight, First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}},
		NextGroup: 2, NextLayoutID: 2, ChatVisible: true, ActiveGroup: 1,
	}
	a := &desktop{editorStates: map[string]*workspaceEditorState{workspaceKey(root): state}}
	a.dockEditorGroupToEdge(editorScope{root: root}, 0, splitUp)
	if state.Layout.Direction != splitUp || state.Layout.First.Group != 0 || state.Layout.Second.Group != 1 {
		t.Fatalf("source group was not docked above target: %+v", state.Layout)
	}
	if state.ActiveGroup != 0 || !state.ChatVisible || state.ChatOnly {
		t.Fatalf("docking changed chat or editor selection unexpectedly: active=%d chatVisible=%v chatOnly=%v", state.ActiveGroup, state.ChatVisible, state.ChatOnly)
	}
	if len(state.Groups[0].Tabs) != 1 || state.Groups[0].Tabs[0] != "left.go" || len(state.Groups[1].Tabs) != 1 || state.Groups[1].Tabs[0] != "right.go" {
		t.Fatal("docking moved or lost editor tabs")
	}
}

func TestDockingOneTabLeavesOtherTabsInTheirOriginalGroup(t *testing.T) {
	root := t.TempDir()
	file := &workspaceFile{Path: "move.go", Editor: &editor.State{Buffer: editor.NewBuffer("package move")}}
	keep := &workspaceFile{Path: "keep.go", Editor: &editor.State{Buffer: editor.NewBuffer("package keep")}}
	other := &workspaceFile{Path: "other.go", Editor: &editor.State{Buffer: editor.NewBuffer("package other")}}
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{
			0: {Tabs: []string{file.Path, keep.Path}, Active: file.Path},
			1: {Tabs: []string{other.Path}, Active: other.Path},
		},
		Layout:    &editorLayoutNode{ID: 1, Direction: splitDown, First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}},
		NextGroup: 2, NextLayoutID: 2, ActiveGroup: 0, ChatVisible: true,
	}
	a := &desktop{
		workspaceFiles: map[string]*workspaceFile{workspaceKey(root): file},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {
			editorDocumentKey(file.Path): file, editorDocumentKey(keep.Path): keep, editorDocumentKey(other.Path): other,
		}},
		editorStates: map[string]*workspaceEditorState{workspaceKey(root): state},
	}
	a.dockEditorTabToEdge(editorScope{root: root}, 0, file.Path, splitRight)
	if state.Layout.Direction != splitRight || state.Layout.First.Direction != splitDown || state.Layout.Second.Group != 2 {
		t.Fatalf("file tab was not docked at the frame's right edge: %+v", state.Layout)
	}
	if len(state.Groups[0].Tabs) != 1 || state.Groups[0].Tabs[0] != keep.Path || state.Groups[0].Active != keep.Path {
		t.Fatalf("remaining source tabs were not preserved: %+v", state.Groups[0])
	}
	if state.Groups[2].Active != file.Path || len(state.Groups[2].Tabs) != 1 || state.ActiveGroup != 2 {
		t.Fatalf("dragged tab was not opened in its own active group: %+v active=%d", state.Groups[2], state.ActiveGroup)
	}
	if !state.ChatVisible {
		t.Fatal("docking a file tab changed the chat layout")
	}
}

func TestEditorLayoutSupportsNestedDirectionsAndLeafClosure(t *testing.T) {
	root := t.TempDir()
	a := &desktop{editorStates: map[string]*workspaceEditorState{workspaceKey(root): {
		Groups: map[int]*editorGroupState{0: {}},
		Layout: &editorLayoutNode{Group: 0},
	}}}
	state := a.editorStates[workspaceKey(root)]
	a.splitEditorGroup(editorScope{root: root}, splitRight)
	a.splitEditorGroup(editorScope{root: root}, splitDown)
	if state.Layout.Direction != splitRight || state.Layout.Second.Direction != splitDown || len(layoutGroupIDs(state.Layout)) != 3 {
		t.Fatal("directional split did not create a nested three-pane layout")
	}
	a.closeEditorGroup(editorScope{root: root}, 1)
	if len(state.Groups) != 2 || state.Layout.Second == nil || !state.Layout.Second.leaf() || state.Layout.Second.Group != 2 || state.ActiveGroup != 2 {
		t.Fatalf("closing a nested leaf left groups=%v active=%d layout=%+v", len(state.Groups), state.ActiveGroup, state.Layout)
	}
	a.closeEditorGroup(editorScope{root: root}, 2)
	if state.Split || len(state.Groups) != 1 || !state.Layout.leaf() || state.Layout.Group != 0 {
		t.Fatal("closing the remaining split did not restore the root leaf")
	}
}

func TestClosingGroupWithNoActiveFileReleasesItsFiles(t *testing.T) {
	root := t.TempDir()
	file := &workspaceFile{Path: "retained.txt", Editor: &editor.State{Buffer: editor.NewBuffer("content")}}
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{
			0: {},
			1: {Tabs: []string{file.Path}},
		},
		Layout:      &editorLayoutNode{Direction: splitRight, First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}},
		NextGroup:   2,
		ActiveGroup: 1,
		Split:       true,
	}
	a := &desktop{
		tabs:                 []*conversation{{Workspace: root}},
		editorStates:         map[string]*workspaceEditorState{workspaceKey(root): state},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {editorDocumentKey(file.Path): file}},
	}
	if file := a.editorDocument(editorScope{root: root}, "retained.txt"); file == nil {
		t.Fatal("test document was not registered")
	}
	a.closeEditorGroup(editorScope{root: root}, 1)
	if state.Groups[0].Active != "" || a.activeFile() != nil || a.editorDocument(editorScope{root: root}, file.Path) != nil || file.Editor != nil {
		t.Fatalf("closed group file was retained: activePath=%q activeFile=%p doc=%p editor=%p", state.Groups[0].Active, a.activeFile(), a.editorDocument(editorScope{root: root}, file.Path), file.Editor)
	}
}

func TestSingleEditorGroupCanCloseAllOpenFiles(t *testing.T) {
	root := t.TempDir()
	first := &workspaceFile{Path: "first.go", Editor: &editor.State{Buffer: editor.NewBuffer("package first")}}
	second := &workspaceFile{Path: "second.go", Editor: &editor.State{Buffer: editor.NewBuffer("package second")}}
	state := &workspaceEditorState{
		Groups:    map[int]*editorGroupState{0: {Tabs: []string{first.Path, second.Path}, Active: second.Path}},
		Layout:    &editorLayoutNode{Group: 0},
		NextGroup: 1,
	}
	a := &desktop{
		page:                 "chat",
		explorer:             true,
		prefs:                defaultPrefs(),
		tabs:                 []*conversation{{Workspace: root}},
		workspaceFiles:       map[string]*workspaceFile{workspaceKey(root): second},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {editorDocumentKey(first.Path): first, editorDocumentKey(second.Path): second}},
		editorStates:         map[string]*workspaceEditorState{workspaceKey(root): state},
	}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		a.editorLayoutView(editorScope{root: root}, state.Layout)
	}, 1200, 700)
	tester.Frame()
	if _, ok := tester.Find(locales.Text("关闭编辑器组")); !ok {
		t.Fatal("single editor group has no close action")
	}
	a.closeEditorGroup(editorScope{root: root}, 0)
	if len(state.Groups) != 1 || !state.Layout.leaf() || state.Layout.Group != 1 || len(state.Groups[1].Tabs) != 0 || state.Groups[1].Active != "" {
		t.Fatalf("closing the only group did not replace it with an empty default pane: %+v", state)
	}
	if state.ChatVisible || !state.ChatOnly {
		t.Fatalf("closing the only group did not return to the conversation: chatVisible=%v chatOnly=%v", state.ChatVisible, state.ChatOnly)
	}
	if a.editorDocument(editorScope{root: root}, first.Path) != nil || a.editorDocument(editorScope{root: root}, second.Path) != nil || first.Editor != nil || second.Editor != nil || a.activeFile() != nil {
		t.Fatal("closing the only group retained an open file")
	}
}

func TestClosingLastEditorTabAlsoClosesItsGroup(t *testing.T) {
	root := t.TempDir()
	file := &workspaceFile{Path: "last.go", Editor: &editor.State{Buffer: editor.NewBuffer("package last")}}
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{0: {Tabs: []string{file.Path}, Active: file.Path}},
		Layout: &editorLayoutNode{Group: 0}, NextGroup: 1,
	}
	a := &desktop{
		tabs:                 []*conversation{{Workspace: root}},
		workspaceFiles:       map[string]*workspaceFile{workspaceKey(root): file},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {editorDocumentKey(file.Path): file}},
		editorStates:         map[string]*workspaceEditorState{workspaceKey(root): state},
	}
	a.closeEditorTab(editorScope{root: root}, file.Path, 0)
	if len(state.Groups) != 1 || state.Layout.Group != 1 || state.Groups[1].Active != "" || len(state.Groups[1].Tabs) != 0 {
		t.Fatalf("closing the final file left the old editor group open: %+v", state)
	}
	if a.editorDocument(editorScope{root: root}, file.Path) != nil || file.Editor != nil || a.activeFile() != nil || !state.ChatOnly {
		t.Fatal("closing the final file did not release it and return to chat")
	}
}

func TestClosingInactiveEditorGroupPreservesActiveDocument(t *testing.T) {
	root := t.TempDir()
	active := &workspaceFile{Path: "active.txt", Editor: &editor.State{Buffer: editor.NewBuffer("active")}}
	inactive := &workspaceFile{Path: "inactive.txt", Editor: &editor.State{Buffer: editor.NewBuffer("inactive")}}
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{
			0: {Tabs: []string{active.Path}, Active: active.Path},
			1: {Tabs: []string{inactive.Path}, Active: inactive.Path},
		},
		Layout:      &editorLayoutNode{Direction: splitRight, First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}},
		ActiveGroup: 0,
		Split:       true,
	}
	a := &desktop{
		tabs:                 []*conversation{{Workspace: root}},
		workspaceFiles:       map[string]*workspaceFile{workspaceKey(root): active},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {editorDocumentKey(active.Path): active, editorDocumentKey(inactive.Path): inactive}},
		editorStates:         map[string]*workspaceEditorState{workspaceKey(root): state},
	}
	a.closeEditorGroup(editorScope{root: root}, 1)
	if state.ActiveGroup != 0 || state.Groups[0].Active != active.Path || a.activeFile() != active || a.editorDocument(editorScope{root: root}, inactive.Path) != nil {
		t.Fatalf("closing the inactive group changed the visible file or retained its file: group=%d path=%q active=%p inactive=%p", state.ActiveGroup, state.Groups[0].Active, a.activeFile(), a.editorDocument(editorScope{root: root}, inactive.Path))
	}
}

func TestClosingEditorGroupClosesItsFiles(t *testing.T) {
	root := t.TempDir()
	first := &workspaceFile{Path: "first.txt", Editor: &editor.State{Buffer: editor.NewBuffer("first")}}
	second := &workspaceFile{Path: "second.txt", Editor: &editor.State{Buffer: editor.NewBuffer("second")}}
	a := &desktop{
		tabs:                 []*conversation{{Workspace: root}},
		workspaceFiles:       map[string]*workspaceFile{workspaceKey(root): second},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {editorDocumentKey(first.Path): first, editorDocumentKey(second.Path): second}},
		editorStates: map[string]*workspaceEditorState{workspaceKey(root): {
			Groups: map[int]*editorGroupState{
				0: {Tabs: []string{first.Path}, Active: first.Path},
				1: {Tabs: []string{second.Path}, Active: second.Path},
			},
			Layout:      &editorLayoutNode{Direction: splitRight, First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}, SplitSize: 400},
			NextGroup:   2,
			ActiveGroup: 1,
			Split:       true,
		}},
	}

	a.closeEditorGroup(editorScope{root: root}, 1)
	state := a.editorStates[workspaceKey(root)]
	if state.Split || state.ActiveGroup != 0 || state.Groups[0].Active != first.Path || len(state.Groups[0].Tabs) != 1 || state.Groups[0].Tabs[0] != first.Path {
		t.Fatal("closing a group changed the remaining group's tabs")
	}
	if a.activeFile() != first || a.editorDocument(editorScope{root: root}, second.Path) != nil || second.Editor != nil || len(a.editorDocumentsByTab[workspaceKey(root)]) != 1 {
		t.Fatal("closing a group did not release its file while preserving the remaining one")
	}
}

func TestClosingGroupKeepsFilesStillOpenInAnotherGroup(t *testing.T) {
	root := t.TempDir()
	shared := &workspaceFile{Path: "shared.txt", Editor: &editor.State{Buffer: editor.NewBuffer("shared")}}
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{
			0: {Tabs: []string{shared.Path}, Active: shared.Path},
			1: {Tabs: []string{shared.Path}, Active: shared.Path},
		},
		Layout:      &editorLayoutNode{Direction: splitRight, First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}},
		ActiveGroup: 1,
	}
	a := &desktop{
		tabs:                 []*conversation{{Workspace: root}},
		workspaceFiles:       map[string]*workspaceFile{workspaceKey(root): shared},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {editorDocumentKey(shared.Path): shared}},
		editorStates:         map[string]*workspaceEditorState{workspaceKey(root): state},
	}
	a.closeEditorGroup(editorScope{root: root}, 1)
	if len(state.Groups) != 1 || state.Groups[0].Active != shared.Path || a.editorDocument(editorScope{root: root}, shared.Path) != shared || shared.Editor == nil {
		t.Fatal("closing one group released a document that remains open in another")
	}
}

func TestClosingOneEditorDocumentKeepsOtherTabs(t *testing.T) {
	root := t.TempDir()
	first := &workspaceFile{Path: "first.txt", Editor: &editor.State{Buffer: editor.NewBuffer("first")}}
	second := &workspaceFile{Path: "second.txt", Editor: &editor.State{Buffer: editor.NewBuffer("second")}}
	a := &desktop{
		tabs:                 []*conversation{{Workspace: root}},
		workspaceFiles:       map[string]*workspaceFile{workspaceKey(root): second},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {editorDocumentKey(first.Path): first, editorDocumentKey(second.Path): second}},
		editorStates: map[string]*workspaceEditorState{workspaceKey(root): {
			Groups: map[int]*editorGroupState{0: {Tabs: []string{first.Path, second.Path}, Active: first.Path}},
			Layout: &editorLayoutNode{Group: 0},
		}},
	}

	a.closeEditorTab(editorScope{root: root}, first.Path, 0)
	if a.editorDocument(editorScope{root: root}, first.Path) != nil || a.editorDocument(editorScope{root: root}, second.Path) != second {
		t.Fatal("closing one document released the wrong file")
	}
	if a.activeFile() != second || len(a.editorStates[workspaceKey(root)].Groups[0].Tabs) != 1 {
		t.Fatal("closing one document did not select the remaining tab")
	}
}

func TestTabStripTreatsReorderAsActiveDrag(t *testing.T) {
	strip := &tabStrip{reorderFrom: "file.txt"}
	if !strip.dragActive() {
		t.Fatal("a reorder drag was not recognized")
	}
	strip.reorderFrom = ""
	strip.panning = true
	if !strip.dragActive() {
		t.Fatal("a pan gesture was not recognized")
	}
	strip.panning = false
	if strip.dragActive() {
		t.Fatal("an idle strip was treated as dragging")
	}
}

func TestEditorTabCanMoveToEveryRelativePosition(t *testing.T) {
	original := []string{"a.txt", "b.txt", "c.txt", "d.txt"}
	positions := make([]tabPosition, len(original))
	x := float32(-180) // exercise a scrolled strip as well as its visible tabs
	for i, path := range original {
		positions[i] = tabPosition{id: editorDocumentKey(path), x: x, width: 100}
		x += 108
	}
	for from, path := range original {
		centers := make([]float32, 0, len(original)-1)
		virtualX := positions[0].x
		for i := range original {
			if i == from {
				continue
			}
			centers = append(centers, virtualX+positions[i].width/2)
			virtualX += positions[i].width
		}
		for destination := range original {
			var pointer float32
			switch {
			case destination == 0:
				pointer = centers[0] - 24
			case destination == len(original)-1:
				pointer = centers[len(centers)-1] + 24
			default:
				pointer = (centers[destination-1] + centers[destination]) / 2
			}
			got := editorTabInsertionIndex(original, positions, editorDocumentKey(path), pointer, tabReorderHysteresis)
			if got != destination {
				t.Fatalf("from=%d pointer=%v insertion=%d, want %d", from, pointer, got, destination)
			}
			moved := slices.Clone(original)
			changed := moveEditorTabToIndex(&moved, editorDocumentKey(path), got)
			if changed != (from != destination) || editorDocumentKey(moved[destination]) != editorDocumentKey(path) {
				t.Fatalf("from=%d destination=%d changed=%v order=%v", from, destination, changed, moved)
			}
		}
	}
	if got := editorTabDropTarget(original, editorDocumentKey("b.txt"), len(original)-1); got != tabDropAtEnd {
		t.Fatalf("end drop target=%q, want end marker", got)
	}
}

func TestEditorFileLoadsAreIndependentByPath(t *testing.T) {
	root := t.TempDir()
	a := &desktop{}
	first, firstCtx := a.beginEditorFileLoad(editorScope{root: root}, "first.txt")
	second, secondCtx := a.beginEditorFileLoad(editorScope{root: root}, "second.txt")
	if firstCtx.Err() != nil || secondCtx.Err() != nil || !a.finishEditorFileLoad(first) || !a.finishEditorFileLoad(second) {
		t.Fatal("opening a different path cancelled an in-flight file read")
	}
	old, oldCtx := a.beginEditorFileLoad(editorScope{root: root}, "same.txt")
	latest, latestCtx := a.beginEditorFileLoad(editorScope{root: root}, "same.txt")
	if oldCtx.Err() == nil || latestCtx.Err() != nil || a.finishEditorFileLoad(old) || !a.finishEditorFileLoad(latest) {
		t.Fatal("a repeated read did not cancel only its stale predecessor")
	}
	pending, pendingCtx := a.beginEditorFileLoad(editorScope{root: root}, "pending.txt")
	a.cancelEditorFileLoads(editorScope{root: root})
	if pendingCtx.Err() == nil || a.finishEditorFileLoad(pending) {
		t.Fatal("closing a workspace left an editor file read active")
	}
}

func TestEditorLayoutModesCanBeSelected(t *testing.T) {
	root := t.TempDir()
	a := &desktop{editorStates: map[string]*workspaceEditorState{workspaceKey(root): {
		Groups: map[int]*editorGroupState{0: {}},
		Layout: &editorLayoutNode{Group: 0},
	}}}
	state := a.editorState(editorScope{root: root})
	if state.ChatVisible || state.ChatOnly {
		t.Fatal("the editor should be full-width by default")
	}
	a.activateChatContent(state, true)
	a.toggleChatEditorLayout(editorScope{root: root})
	if !state.ChatOnly || !state.ChatVisible {
		t.Fatal("layout toggle did not enable side-by-side while preserving the selected session")
	}
	a.toggleChatEditorLayout(editorScope{root: root})
	if !state.ChatOnly || state.ChatVisible {
		t.Fatal("layout toggle did not return to single-pane session view")
	}
	a.selectEditorDocument(editorScope{root: root}, "", 0, false)
	if state.ChatOnly {
		t.Fatal("editing in a pane did not select file content as the single-pane target")
	}
	a.toggleChatEditorLayout(editorScope{root: root})
	if state.ChatOnly || !state.ChatVisible {
		t.Fatal("layout toggle did not enable side-by-side with the editor selected")
	}
	a.activateChatContent(state, true)
	a.toggleChatEditorLayout(editorScope{root: root})
	if !state.ChatOnly || state.ChatVisible {
		t.Fatal("layout toggle did not preserve the last selected session in single-pane mode")
	}
}

func TestExplorerLayoutButtonCyclesChatAndEditor(t *testing.T) {
	root := t.TempDir()
	state := &workspaceEditorState{
		Groups:   map[int]*editorGroupState{0: {}},
		Layout:   &editorLayoutNode{Group: 0},
		ChatOnly: true,
	}
	a := &desktop{editorStates: map[string]*workspaceEditorState{workspaceKey(root): state}}

	a.cycleExplorerLayout(editorScope{root: root})
	if state.ChatOnly || !state.ChatVisible {
		t.Fatal("layout button should restore the conversation beside the editor")
	}
	a.cycleExplorerLayout(editorScope{root: root})
	if state.ChatOnly || state.ChatVisible {
		t.Fatal("layout button should then switch to the editor alone")
	}
}

func TestShowingChatKeepsEditorTabsOpen(t *testing.T) {
	root := t.TempDir()
	file := &workspaceFile{Path: "kept.txt", Editor: &editor.State{Buffer: editor.NewBuffer("retained")}}
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{0: {Tabs: []string{file.Path}, Active: file.Path}},
		Layout: &editorLayoutNode{Group: 0},
	}
	a := &desktop{
		explorer:             true,
		workspaceFiles:       map[string]*workspaceFile{workspaceKey(root): file},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {editorDocumentKey(file.Path): file}},
		editorStates:         map[string]*workspaceEditorState{workspaceKey(root): state},
	}
	state.ChatOnly = true
	a.toggleChatEditorLayout(editorScope{root: root})
	if !state.ChatVisible || !a.explorer || a.editorDocument(editorScope{root: root}, file.Path) != file || len(state.Groups[0].Tabs) != 1 {
		t.Fatal("switching to side-by-side hid the file tree or closed an editor document")
	}
	a.showEditorOnly(editorScope{root: root})
	if !a.explorer || a.editorDocument(editorScope{root: root}, file.Path) != file || state.Groups[0].Active != file.Path {
		t.Fatal("returning to the editor did not preserve the open file and active tab")
	}
}

func TestOpeningFileFromChatOnlyReturnsToEditor(t *testing.T) {
	root := t.TempDir()
	file := &workspaceFile{Path: "reopen.txt", Editor: &editor.State{Buffer: editor.NewBuffer("content")}}
	state := &workspaceEditorState{
		Groups:   map[int]*editorGroupState{0: {Tabs: []string{file.Path}, Active: file.Path}},
		Layout:   &editorLayoutNode{Group: 0},
		ChatOnly: true,
	}
	a := &desktop{
		explorer:             true,
		tabs:                 []*conversation{{Workspace: root}},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {editorDocumentKey(file.Path): file}},
		editorStates:         map[string]*workspaceEditorState{workspaceKey(root): state},
	}
	a.openFile(file.Path, workspaceFileLoadOptions{})
	if state.ChatOnly || a.activeFile() != file {
		t.Fatalf("opening a file did not return to its editor: chatOnly=%v active=%p", state.ChatOnly, a.activeFile())
	}
}

func TestOpenedFileRendersWithoutChatByDefault(t *testing.T) {
	root := t.TempDir()
	conv := &conversation{ID: "editor-only-chat", Workspace: root, Messages: []map[string]any{{"role": "user", "content": "HIDDEN_CHAT_MARKER"}}}
	file := &workspaceFile{Path: "whole-file.txt", Editor: &editor.State{Buffer: editor.NewBuffer("WHOLE_FILE_MARKER")}}
	a := &desktop{
		page:                 "chat",
		explorer:             true,
		prefs:                defaultPrefs(),
		tabs:                 []*conversation{conv},
		workspaceFiles:       map[string]*workspaceFile{workspaceKey(root): file},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {editorDocumentKey(file.Path): file}},
		editorStates: map[string]*workspaceEditorState{workspaceKey(root): {
			Groups: map[int]*editorGroupState{0: {Tabs: []string{file.Path}, Active: file.Path}},
			Layout: &editorLayoutNode{Group: 0},
		}},
	}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		a.chatPage(1200)
	}, 1500, 850)
	tester.Frame()
	if !tester.HasText("whole-file.txt") || tester.HasText("HIDDEN_CHAT_MARKER") {
		t.Fatalf("file-only mode should show the editor tab and hide chat: file=%v chat=%v", tester.HasText("whole-file.txt"), tester.HasText("HIDDEN_CHAT_MARKER"))
	}
}

func TestChatOnlyModeRendersChatWithFileTreeStillOpen(t *testing.T) {
	root := t.TempDir()
	conv := &conversation{ID: "chat-only", Workspace: root, Messages: []map[string]any{{"role": "user", "content": "CHAT_ONLY_MARKER"}}}
	file := &workspaceFile{Path: "hidden-editor.txt", Editor: &editor.State{Buffer: editor.NewBuffer("EDITOR_ONLY_MARKER")}}
	a := &desktop{
		page:                 "chat",
		explorer:             true,
		prefs:                defaultPrefs(),
		tabs:                 []*conversation{conv},
		workspaceFiles:       map[string]*workspaceFile{workspaceKey(root): file},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {editorDocumentKey(file.Path): file}},
		editorStates: map[string]*workspaceEditorState{workspaceKey(root): {
			Groups:   map[int]*editorGroupState{0: {Tabs: []string{file.Path}, Active: file.Path}},
			Layout:   &editorLayoutNode{Group: 0},
			ChatOnly: true,
		}},
	}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		a.chatPage(1200)
	}, 1500, 850)
	tester.Frame()
	if !tester.HasText("CHAT_ONLY_MARKER") || !a.explorer || a.editorDocument(editorScope{root: root}, file.Path) != file {
		t.Fatalf("chat-only mode should keep the file tree and open document: chat=%v explorer=%v file=%v", tester.HasText("CHAT_ONLY_MARKER"), a.explorer, a.editorDocument(editorScope{root: root}, file.Path) == file)
	}
}

func TestEditorTabDragCanTransitionFromReorderToDock(t *testing.T) {
	if got := editorTabDragMode(0, -20, 0); got != 1 {
		t.Fatalf("horizontal drag mode = %d, want reorder", got)
	}
	if got := editorTabDragMode(1, -100, 12); got != 2 {
		t.Fatalf("horizontal drag followed by vertical movement mode = %d, want dock", got)
	}
	if got := editorTabDragMode(0, 0, 11); got != 2 {
		t.Fatalf("vertical drag mode = %d, want dock", got)
	}
}

func TestClickingEditorTabSwitchesActiveDocument(t *testing.T) {
	root := t.TempDir()
	first := &workspaceFile{Path: "first.md", Editor: emptyFileEditor()}
	second := &workspaceFile{Path: "second.md", Editor: emptyFileEditor()}
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{0: {Tabs: []string{first.Path, second.Path}, Active: first.Path}},
		Layout: &editorLayoutNode{Group: 0},
	}
	a := &desktop{
		page:                 "chat",
		explorer:             true,
		prefs:                defaultPrefs(),
		tabs:                 []*conversation{{Workspace: root}},
		workspaceFiles:       map[string]*workspaceFile{workspaceKey(root): first},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {editorDocumentKey(first.Path): first, editorDocumentKey(second.Path): second}},
		editorStates:         map[string]*workspaceEditorState{workspaceKey(root): state},
	}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		a.chatPage(1200)
	}, 1500, 850)
	defer tester.Close()
	tester.Frame()
	if err := tester.Click("second.md"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if state.Groups[0].Active != second.Path {
		t.Fatalf("click left active tab %q; want %q", state.Groups[0].Active, second.Path)
	}
}

func TestClickingTabInInactiveEditorGroupSwitchesFileImmediately(t *testing.T) {
	root := t.TempDir()
	left := &workspaceFile{Path: "left.md", Editor: emptyFileEditor()}
	current := &workspaceFile{Path: "current.mp4", PreviewPath: "current.mp4", Editor: emptyFileEditor()}
	target := &workspaceFile{Path: "target.md", Editor: emptyFileEditor()}
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{
			0: {Tabs: []string{left.Path}, Active: left.Path},
			1: {Tabs: []string{current.Path, target.Path}, Active: current.Path},
		},
		Layout: &editorLayoutNode{Direction: splitRight, First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}},
	}
	a := &desktop{
		page:           "chat",
		explorer:       true,
		prefs:          defaultPrefs(),
		tabs:           []*conversation{{Workspace: root}},
		workspaceFiles: map[string]*workspaceFile{workspaceKey(root): left},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {
			editorDocumentKey(left.Path): left, editorDocumentKey(current.Path): current, editorDocumentKey(target.Path): target,
		}},
		editorStates: map[string]*workspaceEditorState{workspaceKey(root): state},
	}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		a.chatPage(1200)
	}, 1500, 850)
	defer tester.Close()
	tester.Frame()
	if err := tester.Click("target.md"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if state.ActiveGroup != 1 || state.Groups[1].Active != target.Path {
		t.Fatalf("click on inactive group's tab left selection at group %d / %q", state.ActiveGroup, state.Groups[1].Active)
	}
}

func TestChatAndOpenedFileRenderTogether(t *testing.T) {
	root := t.TempDir()
	conv := &conversation{ID: "split-chat", Workspace: root, Messages: []map[string]any{{"role": "user", "content": "CHAT_SPLIT_MARKER"}}}
	file := &workspaceFile{Path: "editor.txt", Editor: &editor.State{Buffer: editor.NewBuffer("EDITOR_SPLIT_MARKER")}}
	a := &desktop{
		page:                 "chat",
		explorer:             true,
		prefs:                defaultPrefs(),
		tabs:                 []*conversation{conv},
		workspaceFiles:       map[string]*workspaceFile{workspaceKey(root): file},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{workspaceKey(root): {editorDocumentKey(file.Path): file}},
		editorStates: map[string]*workspaceEditorState{workspaceKey(root): {
			Groups:      map[int]*editorGroupState{0: {Tabs: []string{file.Path}, Active: file.Path}},
			Layout:      &editorLayoutNode{Group: 0},
			ChatVisible: true,
		}},
	}
	a.splitEditorGroup(editorScope{root: root}, splitRight)
	a.splitEditorGroup(editorScope{root: root}, splitDown)
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		a.chatPage(1200)
	}, 1500, 850)
	tester.Frame()
	chatVisible := tester.HasText("CHAT_SPLIT_MARKER")
	fileVisible := tester.HasText("editor.txt")
	if !chatVisible || !fileVisible {
		t.Fatalf("chat and opened file were not both visible: chat=%v file=%v", chatVisible, fileVisible)
	}
}

func TestExplorerRemovalRebuildsRetainedEditorTabs(t *testing.T) {
	root := t.TempDir()
	removed := &workspaceFile{Path: "removed.txt", Editor: emptyFileEditor()}
	kept := &workspaceFile{Path: "kept.txt", Editor: emptyFileEditor()}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), explorer: true,
		tabs:           []*conversation{{ID: "chat", Workspace: root}},
		workspaceFiles: map[string]*workspaceFile{workspaceKey(root): kept}}
	a.editorState(editorScope{root: root})
	a.installWorkspaceFile(editorScope{root: root}, removed, nil, 0, nil)
	tt := ui.NewTester(a.view, 1100, 560)
	t.Cleanup(tt.Close)
	tt.Frame()
	if !tt.HasText(removed.Path) || !tt.HasText(kept.Path) {
		t.Fatal("both tabs must be visible before removing one")
	}
	a.explorerPathChanged(root, removed.Path)
	tt.Frame()
	if a.activeFile() != kept || tt.HasText(removed.Path) || !tt.HasText(kept.Path) {
		t.Fatal("removed file remains mounted in front of the surviving editor")
	}
}

func TestLateEditorOpenKeepsNewerSamePaneSelection(t *testing.T) {
	root := t.TempDir()
	a := &desktop{tabs: []*conversation{{Workspace: root}}}
	current := &workspaceFile{Path: "current.txt", Editor: emptyFileEditor()}
	selected := &workspaceFile{Path: "selected.txt", Editor: emptyFileEditor()}
	a.installWorkspaceFile(editorScope{root: root}, selected, nil, 0, nil)
	a.installWorkspaceFile(editorScope{root: root}, current, nil, 0, nil)

	// The first read is pending while the user returns to an existing tab.
	pending := a.beginEditorOpen(editorScope{root: root}, 0)
	a.selectEditorDocument(editorScope{root: root}, selected.Path, 0, false)
	loaded := &workspaceFile{Path: "slow.txt", Editor: emptyFileEditor()}
	a.installWorkspaceFile(editorScope{root: root}, loaded, nil, 0, pending)

	pane := a.editorState(editorScope{root: root}).Groups[0]
	if a.activeFile() != selected || !slices.Contains(pane.Tabs, loaded.Path) {
		t.Fatalf("late open selected %q (want %q) or did not keep its tab: %v", pane.Active, selected.Path, pane.Tabs)
	}
}

func TestLatestEditorOpenStillSelectsAndKeepsEarlierTab(t *testing.T) {
	root := t.TempDir()
	a := &desktop{tabs: []*conversation{{Workspace: root}}}
	first := a.beginEditorOpen(editorScope{root: root}, 0)
	second := a.beginEditorOpen(editorScope{root: root}, 0)
	for _, load := range []struct {
		name   string
		intent *editorOpenIntent
	}{{"newer.txt", second}, {"older.txt", first}} {
		a.installWorkspaceFile(editorScope{root: root}, &workspaceFile{Path: load.name, Editor: emptyFileEditor()}, nil, 0, load.intent)
	}
	pane := a.editorState(editorScope{root: root}).Groups[0]
	if pane.Active != "newer.txt" || !slices.Contains(pane.Tabs, "older.txt") {
		t.Fatalf("selection = %q, tabs = %v; want newer.txt selected and both tabs retained", pane.Active, pane.Tabs)
	}
}

func TestClosingOneCopyOfADirtyEditorTabKeepsTheEdit(t *testing.T) {
	file := &workspaceFile{Path: "shared.txt", Editor: &editor.State{Buffer: editor.NewBuffer("original")}}
	file.Editor.Buffer.Set("unsaved edit")
	root, a, state := previewPaneFixture(t, file, file)
	a.tabs = []*conversation{{Workspace: root}}

	a.closeEditorTab(editorScope{root: root}, file.Path, 0)
	if len(state.Groups) != 1 || a.activeFile() != file || file.discardPending || file.Editor == nil ||
		!file.Editor.Buffer.Modified() || file.Editor.Buffer.String() != "unsaved edit" {
		t.Fatal("closing one copy asked to discard or lost the edit in the remaining pane")
	}
}
