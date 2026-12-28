package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	xhtml "golang.org/x/net/html"
)

func TestClosingDocumentPreviewReleasesDocument(t *testing.T) {
	root := t.TempDir()
	file := &workspaceFile{Path: "report.docx", PreviewHTML: "<p>正文</p>"}
	a := &desktop{prefs: defaultPrefs(), tabs: []*conversation{{Workspace: root}}, workspaceFiles: map[string]*workspaceFile{workspaceKey(root): file}}
	a.releaseWorkspaceFile(editorScope{root: root})
	if a.activeFile() != nil || file.PreviewPath != "" || file.PreviewHTML != "" {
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
				a.handleFileLoadError(editorScope{root: root}, path, workspaceFileKindForPath(path), fmt.Errorf("load: %w", err), 0, a.filesF.InfoGeneration, nil)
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

func TestBinaryFallbackFollowsPropertiesOwner(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	t.Setenv("ALLY_DATA_DIR", t.TempDir())
	const name = "data.dat"
	if err := os.WriteFile(filepath.Join(first, name), []byte{0, 1, 2, 3}, 0600); err != nil {
		t.Fatal(err)
	}
	core := backend.NewApp()
	_, err := core.ReadWorkspaceFileAt(backend.WorkspacePathRequest{Workspace: first, Path: name})
	if backend.WorkspaceFilePreviewNote(err) == "" {
		t.Fatalf("expected binary file fallback, got %v", err)
	}
	for _, action := range []string{"current", "switch", "newer", "dismissed"} {
		t.Run(action, func(t *testing.T) {
			a := &desktop{core: core, explorer: true, page: "chat", tabs: []*conversation{{Workspace: first}, {Workspace: second}}}
			load, _ := a.beginEditorFileLoad(editorScope{root: first}, name)
			generation := a.filesF.InfoGeneration
			defer a.closeFileInfo()
			switch action {
			case "switch":
				a.active = 1
				a.selectFileTree(second)
			case "newer", "dismissed":
				a.openFileInfo("kept.txt")
				if action == "dismissed" {
					a.closeFileInfo()
				}
			}
			if !a.finishEditorFileLoad(load) {
				t.Fatal("an independent document read was canceled")
			}
			a.handleFileLoadError(editorScope{root: first}, name, workspaceFileText, err, 0, generation, nil)
			wantOpen := action == "current" || action == "newer"
			if a.filesF.InfoOpen.Peek() != wantOpen || (action == "current") != (a.filesF.InfoPath == name) {
				t.Fatalf("unexpected fallback: path=%q open=%v", a.filesF.InfoPath, a.filesF.InfoOpen.Peek())
			}
		})
	}
}

func TestMediaLoadFailureOnlyClearsPendingAutoplay(t *testing.T) {
	for _, autoplay := range []bool{false, true} {
		t.Run(fmt.Sprintf("autoplay=%t", autoplay), func(t *testing.T) {
			root := t.TempDir()
			key := workspaceKey(root)
			state := &workspaceMediaState{playing: newViewValue(true), autoplay: autoplay}
			a := &desktop{mediaPlayback: map[string]*workspaceMediaState{key: state}}
			a.handleFileLoadError(editorScope{root: root}, "missing.mp4", workspaceFileKindForPath("missing.mp4"), os.ErrNotExist, 0, a.filesF.InfoGeneration, nil)
			if autoplay && (state.playing.Peek() || state.autoplay) {
				t.Fatal("failed playlist transition retained its automatic playback intent")
			}
			if !autoplay && !state.playing.Peek() {
				t.Fatal("unrelated failed media open cleared the current playback state")
			}
		})
	}
}

func TestClosingInactiveMediaPreviewClearsPlaybackIntent(t *testing.T) {
	root := t.TempDir()
	video := &workspaceFile{Path: "clip.mp4", PreviewPath: "clip.mp4", Editor: emptyFileEditor()}
	text := &workspaceFile{Path: "notes.go", Editor: emptyFileEditor()}
	key := workspaceKey(root)
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{
			0: {Tabs: []string{video.Path}, Active: video.Path},
			1: {Tabs: []string{text.Path}, Active: text.Path},
		},
		Layout:       &editorLayoutNode{Direction: splitRight, First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}},
		ActiveGroup:  1,
		PreviewGroup: 0, PreviewFile: video.Path, PreviewGroupSet: true,
	}
	a := &desktop{
		tabs:                 []*conversation{{Workspace: root}},
		workspaceFiles:       map[string]*workspaceFile{key: text},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{key: {editorDocumentKey(video.Path): video, editorDocumentKey(text.Path): text}},
		editorStates:         map[string]*workspaceEditorState{key: state},
		mediaPlayback:        map[string]*workspaceMediaState{key: {playing: newViewValue(true), autoplay: true}},
	}
	preview := &fakeWorkspacePreview{}
	previewKey := workspacePreviewTestKey(root, video.Path)
	if err := a.workspacePreview.mount(previewKey, true, func() (workspacePreviewSurface, error) {
		return preview, nil
	}, func(workspacePreviewSurface) error { return nil }); err != nil {
		t.Fatal(err)
	}

	a.releaseWorkspaceDocument(editorScope{root: root}, video)
	if _, ok := a.mediaPlayback[key]; ok || preview.destroys != 1 {
		t.Fatal("closing the inactive media owner retained playback state or its preview")
	}
}

func TestClosingInactiveImageDoesNotReleaseOtherPreview(t *testing.T) {
	root := t.TempDir()
	current := &workspaceFile{Path: "current.jpg", PreviewPath: "current.jpg", Editor: emptyFileEditor()}
	other := &workspaceFile{Path: "other.jpg", PreviewPath: "other.jpg", Editor: emptyFileEditor()}
	key := workspaceKey(root)
	state := &workspaceEditorState{
		Groups: map[int]*editorGroupState{
			0: {Tabs: []string{current.Path}, Active: current.Path},
			1: {Tabs: []string{other.Path}, Active: other.Path},
		},
		Layout:       &editorLayoutNode{Direction: splitRight, First: &editorLayoutNode{Group: 0}, Second: &editorLayoutNode{Group: 1}},
		ActiveGroup:  1,
		PreviewGroup: 0, PreviewFile: current.Path, PreviewGroupSet: true,
	}
	a := &desktop{
		tabs:                 []*conversation{{Workspace: root}},
		workspaceFiles:       map[string]*workspaceFile{key: other},
		editorDocumentsByTab: map[string]map[string]*workspaceFile{key: {editorDocumentKey(current.Path): current, editorDocumentKey(other.Path): other}},
		editorStates:         map[string]*workspaceEditorState{key: state},
		mediaPlayback:        map[string]*workspaceMediaState{key: {playing: newViewValue(true)}},
	}
	preview := &fakeWorkspacePreview{body: "current image"}
	previewKey := workspacePreviewTestKey(root, current.Path)
	if err := a.workspacePreview.mount(previewKey, true, func() (workspacePreviewSurface, error) {
		return preview, nil
	}, func(workspacePreviewSurface) error { return nil }); err != nil {
		t.Fatal(err)
	}

	a.releaseWorkspaceDocument(editorScope{root: root}, other)
	if a.workspacePreview.mountedFor(previewKey) != preview || preview.destroys != 0 || a.mediaPlayback[key] == nil || !a.mediaPlayback[key].playing.Peek() {
		t.Fatal("closing a non-owner image released the active preview or playback state")
	}
}

func TestClosingActiveFileClearsPlaybackIntent(t *testing.T) {
	root := t.TempDir()
	file := &workspaceFile{Path: "one.mp4"}
	a := &desktop{tabs: []*conversation{{Workspace: root}}, workspaceFiles: map[string]*workspaceFile{workspaceKey(root): file}}
	a.media.mode = mediaModeRandom
	a.workspaceMedia().playing.Set(true)
	a.workspaceMedia().autoplay = true
	a.releaseWorkspaceFile(editorScope{root: root})
	if len(a.mediaPlayback) != 0 || a.media.mode != mediaModeRandom {
		t.Fatal("closing a file retained play intent or erased the app's mode selection")
	}
}

func TestClosingWorkspaceCancelsPendingPreviewAndProperties(t *testing.T) {
	root := t.TempDir()
	a := &desktop{}
	pending, ctx := a.beginEditorFileLoad(editorScope{root: root}, "pending.txt")
	a.releaseWorkspaceFile(editorScope{root: root})
	if ctx.Err() == nil || a.editorFileLoads[pending.key] != nil || a.finishEditorFileLoad(pending) {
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

func TestHTMLPreviewLimitIncludesSerializedMarkup(t *testing.T) {
	doc, err := xhtml.Parse(strings.NewReader("<p>one &amp; two</p>"))
	if err != nil {
		t.Fatal(err)
	}
	out := limitedPreviewBuffer{limit: 16}
	if err := xhtml.Render(&out, doc); !errors.Is(err, errMarkupPreviewLimit) {
		t.Fatalf("expected markup and escaped characters to count against the budget, got %v", err)
	}
}

func TestScheduledPreviewUsesLatestPane(t *testing.T) {
	var life workspacePreviewLifecycle
	t.Cleanup(life.release)
	update := make(chan func(), 2)
	key := workspacePreviewTestKey(t.TempDir(), "sheet.xlsx")
	var complete int
	mount := func(group int) {
		life.schedule(func(fn func()) { update <- fn }, key, false,
			func() bool { return group == 2 },
			func() (workspacePreviewSurface, error) { return &fakeWorkspacePreview{}, nil },
			func(workspacePreviewSurface) error { return nil },
			func(error) { complete = group })
	}
	mount(1)
	mount(2)
	select {
	case fn := <-update:
		fn()
	case <-time.After(time.Second):
		t.Fatal("preview did not schedule")
	}
	if complete != 2 || life.mountedFor(key) == nil {
		t.Fatal("the original pane swallowed the new pane's scheduled preview")
	}
}
