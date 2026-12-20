// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"
	"time"

	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestFileToolbarControlsClearBothSeparators(t *testing.T) {
	for _, tc := range []struct {
		name     string
		controls []string
	}{
		{"photo.jpg", []string{"播放", "上一个", "下一个", "画质增强：关"}},
		{"audio.mp3", []string{"播放", "上一个", "下一个"}},
		{"video.mp4", []string{"播放", "上一个", "下一个"}},
		{"notes.md", []string{"目录", "搜索", "编辑源码"}},
		{"code.go", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			a := &desktop{prefs: defaultPrefs(), tabs: []*conversation{{Workspace: root}}, page: "chat"}
			file := &workspaceFile{Path: tc.name, Editor: &editor.State{Buffer: editor.NewBuffer("# Heading\n\nText.")}}
			media := workspaceFileKindForPath(tc.name).hasMediaPlayer()
			a.media.ensureMode()
			if media {
				file.PreviewError = "Fixture avoids opening a native player"
			}
			file.MarkupPreview = tc.name == "notes.md"
			controls := append([]string{"刷新", "保存", "系统打开", "关闭编辑器"}, tc.controls...)
			tt := ui.NewTester(func() {
				ui.Current().SetTheme(a.theme())
				ui.Current().DisableAnimations()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					// The active panel's toolbar is flush against the tab-strip divider.
					ui.Row().Style(s.Height(editorTabStripHeight), s.NoShrink(true), s.BorderColor(s.Palette.Accent), s.BorderWidth(0, 0, 1, 0))
					a.fileEditor(file, editorScope{root: root}, 0)
				})
			}, 810, 410)
			t.Cleanup(tt.Close)
			for _, scale := range []float32{1, 1.25, 1.5, 2} {
				tt.SetScale(scale)
				for _, name := range controls {
					info, ok := tt.AccessNamed(locales.Text(name))
					if !ok {
						t.Errorf("missing toolbar control %q", name)
						continue
					}
					assertFileToolbarInset(t, name, scale, info.Bounds)
				}
				if media {
					// SelectField's trigger is an accessible pop-up button; its full paint box
					// matters here, not the bounds of the small text inside it.
					info, ok := tt.AccessByRole(ui.RolePopUpButton, locales.Text(mediaModeNone))
					if !ok {
						t.Fatal("missing loop mode selector")
					}
					assertFileToolbarInset(t, "loop mode", scale, info.Bounds)
				}
			}
		})
	}
}

func assertFileToolbarInset(t *testing.T, name string, scale float32, b ui.Rect) {
	t.Helper()
	top, bottom := float32(editorTabStripHeight), float32(editorTabStripHeight+fileEditorToolbarHeight)
	if b.W <= 0 || b.H <= 0 || b.Y-top < 2 || bottom-b.Y-b.H < 2 {
		t.Errorf("%s at scale %.2f: bounds %+v leave no clearance between lines %v and %v", name, scale, b, top, bottom)
	}
}

func TestNarrowFileToolbarScrollsActionsAndKeepsCloseReachable(t *testing.T) {
	root := t.TempDir()
	scope := editorScope{root: root}
	photo := &workspaceFile{Path: "photo.jpg", Editor: emptyFileEditor(), PreviewError: "Fixture avoids opening a native player"}
	notes := &workspaceFile{Path: "notes.txt", Editor: emptyFileEditor()}
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{
			0: {Tabs: []string{photo.Path}, Active: photo.Path},
			1: {Tabs: []string{notes.Path}, Active: notes.Path},
		},
		Layout: &editorLayoutNode{Direction: splitRight, SplitSize: 360, First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}},
	}
	a := &desktop{
		ready: true, prefs: defaultPrefs(), page: "chat", explorer: true, tabs: []*conversation{{Workspace: root}},
		editorStates: map[string]*workspaceEditorState{scope.key(): state},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{scope.key(): {
			editorDocumentKey(photo.Path): photo, editorDocumentKey(notes.Path): notes,
		}},
	}
	a.media.ensureMode()
	tt := ui.NewTester(a.view, 1200, 650)
	t.Cleanup(tt.Close)
	left := state.GroupBounds[0]()
	action := func(name string) (ui.Rect, bool) {
		for _, el := range tt.AccessAll() {
			b := el.Bounds
			if el.Name == locales.Text(name) && !el.Offscreen && b.W > 0 && b.X >= left.X && b.X+b.W <= left.X+left.W {
				return b, true
			}
		}
		return ui.Rect{}, false
	}
	closeBefore, ok := action("关闭编辑器")
	if !ok {
		t.Fatal("can't close the narrow image editor without scrolling")
	}
	if _, ok := action("系统打开"); ok {
		t.Fatal("fixture doesn't overflow its narrow toolbar")
	}
	loopMode, ok := action(mediaModeNone)
	if !ok {
		t.Fatal("can't reach the start of the image toolbar")
	}
	tt.Scroll(loopMode.Center(), 0, 2000)
	tt.Advance(time.Second)
	if _, ok := action("系统打开"); !ok {
		t.Fatal("scrolling the toolbar did not reveal System Open")
	}
	if closeAfter, ok := action("关闭编辑器"); !ok || closeBefore != closeAfter {
		t.Fatal("Close moved or disappeared while scrolling the file actions")
	}
	enhance, ok := action("画质增强：关")
	if !ok {
		t.Fatal("image enhancement action not visible in the scrolled toolbar")
	}
	tt.ClickAt(enhance.Center())
	if !a.media.enhance.Peek() {
		t.Fatal("image enhancement action could not be clicked after scrolling")
	}
	tt.ClickAt(closeBefore.Center())
	if a.editorDocument(scope, photo.Path) != nil || a.editorDocument(scope, notes.Path) != notes {
		t.Fatal("closing the narrow pane didn't close exactly its own file")
	}
}
