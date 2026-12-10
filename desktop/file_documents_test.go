package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/internal/documentpreview"
	"ally-dev/locales"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestClosingDocumentPreviewReleasesDocument(t *testing.T) {
	root := t.TempDir()
	document := &documentpreview.Document{Paragraphs: []documentpreview.Paragraph{{Text: "正文"}}}
	file := &workspaceFile{Path: "report.docx", Document: document}
	a := &desktop{prefs: defaultPrefs(), tabs: []*conversation{{Workspace: root}}, workspaceFiles: map[string]*workspaceFile{workspaceKey(root): file}}
	a.releaseWorkspaceFile(root)
	if a.activeFile() != nil || file.Document != nil || file.PreviewPath != "" || file.PreviewHTML != "" {
		t.Fatal("closing preview retained document data")
	}
}

func TestMissingFileLoadPreservesCurrentEditorAndPreview(t *testing.T) {
	for _, path := range []string{"missing.txt", "missing.md", "missing.html", "missing.png", "missing.svg", "missing.pdf", "missing.docx"} {
		for _, retain := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/retain=%t", path, retain), func(t *testing.T) {
				root := t.TempDir()
				conv := &conversation{Workspace: root}
				a := &desktop{tabs: []*conversation{conv}, workspaceFiles: map[string]*workspaceFile{}}
				var old *workspaceFile
				if retain {
					buffer := editor.NewBuffer("original")
					buffer.Set("unsaved content")
					old = &workspaceFile{Path: "current.txt", Editor: &editor.State{Buffer: buffer}, PreviewPath: "current.png"}
					a.workspaceFiles[workspaceKey(root)] = old
				}
				_, err := os.Stat(filepath.Join(root, path))
				if err == nil {
					t.Fatal("test target unexpectedly exists")
				}
				a.handleFileLoadError(root, path, workspaceFileKindForPath(path), fmt.Errorf("load: %w", err))
				if a.activeFile() != old || !retain && len(a.workspaceFiles) != 0 {
					t.Fatal("missing file replaced the current editor or created an empty one")
				}
				if retain && (old.PreviewPath != "current.png" || old.Editor.Buffer.String() != "unsaved content" || !old.Editor.Buffer.Modified()) {
					t.Fatal("missing file load cleared existing preview or unsaved contents")
				}
				if len(a.notifications) != 1 || a.notifications[0].toast.Type != "error" {
					t.Fatal("missing file did not produce a user-visible failure")
				}
			})
		}
	}
}

func TestClosingActiveFileClearsPlaybackIntent(t *testing.T) {
	root := t.TempDir()
	file := &workspaceFile{Path: "one.mp4"}
	a := &desktop{tabs: []*conversation{{Workspace: root}}, workspaceFiles: map[string]*workspaceFile{workspaceKey(root): file}}
	a.media.mode = mediaModeRandom
	a.workspaceMedia().playing, a.workspaceMedia().autoplay = true, true
	a.releaseWorkspaceFile(root)
	if len(a.mediaPlayback) != 0 || a.media.mode != mediaModeRandom {
		t.Fatal("closing a file retained play intent or erased the app's mode selection")
	}
}

func TestClosingWorkspaceCancelsPendingPreviewAndProperties(t *testing.T) {
	root := t.TempDir()
	a := &desktop{}
	ctx, _ := a.workspacePreview.beginLoad(root, "pending.txt")
	a.releaseWorkspaceFile(root)
	if ctx.Err() == nil || a.workspacePreview.pending != nil {
		t.Fatal("pending preview can reappear after closing workspace")
	}
	infoCtx, infoCancel := context.WithCancel(context.Background())
	a.filesF.InfoCancel = infoCancel
	a.filesF.InfoOpen.Set(true)
	a.closeFileInfo()
	if infoCtx.Err() == nil || a.filesF.InfoOpen.Peek() {
		t.Fatal("property request survived closing dialog")
	}
}

func TestFileInfoDialogPublishesCurrentRead(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"metadata", nil, "73 B"},
		{"read error", errors.New("archive disappeared"), "archive disappeared"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const generation = 2
			const path = "archive.zip"
			root := t.TempDir()
			a := &desktop{ready: true, page: "chat", explorer: true, prefs: defaultPrefs(), tabs: []*conversation{{Workspace: root}}}
			a.filesF = fileUI{InfoOpen: openedSurface(), InfoBusy: true, InfoGeneration: generation, InfoPath: path, InfoWorkspace: root}
			var post func(func())
			tt := ui.NewTester(func() {
				post = ui.Current().Post
				a.view()
			}, 1000, 620)
			t.Cleanup(tt.Close)
			loading := locales.Text("正在读取文件信息…")
			if !tt.HasText(loading) {
				t.Fatal("opening properties did not show that the read was in progress")
			}
			// Deliver results the same way the worker does, through the UI queue.
			post(func() { a.finishFileInfo(generation-1, false, backend.WorkspaceFileInfo{Size: 999}, nil) })
			tt.Frame()
			if !tt.HasText(loading) || !a.filesF.InfoBusy {
				t.Fatal("a stale completion replaced the active request")
			}
			result := backend.WorkspaceFileInfo{Path: path, Absolute: filepath.Join(root, path), Extension: ".zip", Size: 73}
			post(func() { a.finishFileInfo(generation, false, result, tc.err) })
			tt.Frame()
			if tt.HasText(loading) || !tt.HasText(tc.want) {
				t.Fatalf("properties did not show %q after the read: %v", tc.want, tt.Texts())
			}
			if err := tt.Click(locales.Text("关闭属性")); err != nil {
				t.Fatal(err)
			}
			if a.filesF.InfoOpen.Peek() {
				t.Fatal("properties could not be closed after the result arrived")
			}
		})
	}
}
