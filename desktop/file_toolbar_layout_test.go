// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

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
