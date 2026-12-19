package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func TestExplorerCopyFileClipboard(t *testing.T) {
	root := t.TempDir()
	a := &desktop{
		tabs:  []*conversation{{Workspace: root}},
		files: []backend.FileEntry{{Name: "folder", Path: "folder", Dir: true}},
		fileChildren: map[string][]backend.FileEntry{
			"folder": {{Name: "中文 file.txt", Path: "folder/中文 file.txt"}},
		},
	}
	a.reindexFileTree()
	tt := ui.NewTester(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() { a.fileTree() })
	}, 300, 500)
	tt.Frame()
	// The pointer rests on the row before the click, as it does for a user.
	if folder, ok := tt.Find("folder"); ok {
		tt.MoveTo(ui.Point{X: folder.X + folder.W/2, Y: folder.Y + folder.H/2})
		tt.Frame()
	}
	if err := tt.Click("folder"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyDown)
	tt.Key(ui.Cmd, ui.KeyC)
	want := filepath.Join(root, "folder", "中文 file.txt")
	assertFiles := func() {
		t.Helper()
		files, err := tt.ClipboardData().Files()
		if err != nil || len(files) != 1 || files[0] != want {
			t.Fatalf("native clipboard files = %v, %v; want %s", files, err, want)
		}
	}
	assertFiles()
	tt.SetClipboard("old text")
	if err := tt.RightClick("中文 file.txt"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("复制文件"); err != nil {
		t.Fatal(err)
	}
	assertFiles()
	if err := tt.RightClick("folder"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("复制文件夹"); err != nil {
		t.Fatal(err)
	}
	want = filepath.Join(root, "folder")
	assertFiles()
	tt.Key(0, ui.KeyLeft)
	tt.SetClipboard("old text")
	tt.Key(ui.Cmd, ui.KeyC)
	assertFiles()
}

func TestExplorerPasteFileDestinations(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("ALLY_DATA_DIR", home)
	core := backend.NewApp()
	if _, err := core.GetConfig(); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"blank-menu", "folder-menu", "blank-keyboard", "folder-keyboard"} {
		t.Run(action, func(t *testing.T) {
			root, external := t.TempDir(), t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "target"), 0700); err != nil {
				t.Fatal(err)
			}
			source := filepath.Join(external, "中文 file.txt")
			if err := os.WriteFile(source, []byte("clipboard payload"), 0600); err != nil {
				t.Fatal(err)
			}
			directory := filepath.Join(external, "incoming-folder")
			if err := os.Mkdir(directory, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(directory, "nested.txt"), []byte("child"), 0600); err != nil {
				t.Fatal(err)
			}
			a := &desktop{
				core: core, tabs: []*conversation{{Workspace: root}},
				files: []backend.FileEntry{{Name: "target", Path: "target", Dir: true}},
			}
			a.reindexFileTree()
			tt := ui.NewTester(func() {
				ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() { a.fileTree() })
			}, 300, 500)
			data, err := transfer.FileData(source, directory)
			if err != nil {
				t.Fatal(err)
			}
			tt.SetClipboardData(data)
			target := ""
			switch action {
			case "blank-menu":
				tt.RightClickAt(ui.Point{X: 100, Y: 400})
				if err := tt.Click("粘贴文件"); err != nil {
					t.Fatal(err)
				}
			case "folder-menu":
				target = "target"
				if err := tt.RightClick("target"); err != nil {
					t.Fatal(err)
				}
				if err := tt.Click("粘贴文件"); err != nil {
					t.Fatal(err)
				}
			case "blank-keyboard":
				tt.ClickAt(ui.Point{X: 100, Y: 400})
				tt.Key(ui.Cmd, ui.KeyV)
			case "folder-keyboard":
				target = "target"
				// The arrows move the tree's row onto the folder without reading it.
				tt.ClickAt(ui.Point{X: 100, Y: 400})
				tt.Key(0, ui.KeyDown)
				if a.fileChosenPath() != "target" {
					t.Fatal("the folder did not receive the keyboard")
				}
				tt.Key(ui.Cmd, ui.KeyV)
			}
			want := filepath.Join(root, target, filepath.Base(source))
			deadline := time.Now().Add(3 * time.Second)
			for {
				data, err := os.ReadFile(want)
				if err == nil && string(data) == "clipboard payload" {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("paste did not reach %s: %v", want, err)
				}
				time.Sleep(5 * time.Millisecond)
			}
			// Drain the serialized operation before inspecting its final effects.
			if _, err := core.CopyFilesIntoWorkspace(backend.CopyFilesIntoWorkspaceRequest{Workspace: root}); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(filepath.Join(root, target, filepath.Base(directory), "nested.txt")); err != nil || string(got) != "child" {
				t.Fatalf("pasted folder contents = %q, %v", got, err)
			}
		})
	}
}

func TestExplorerCutMoveFolder(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	for _, key := range []string{"ALLY_DATA_DIR", "HOME", "USERPROFILE"} {
		t.Setenv(key, home)
	}
	for _, name := range []string{"folder", "target/folder", "copyTarget"} {
		if err := os.MkdirAll(filepath.Join(root, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	old := "folder/note.txt"
	if err := os.WriteFile(filepath.Join(root, old), []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &desktop{core: backend.NewApp(), tabs: []*conversation{{Workspace: root}}, files: []backend.FileEntry{{Name: "folder", Path: "folder", Dir: true}, {Name: "copyTarget", Path: "copyTarget", Dir: true}, {Name: "target", Path: "target", Dir: true}}}
	if _, err := a.core.GetConfig(); err != nil {
		t.Fatal(err)
	}
	file := &workspaceFile{Path: old}
	a.editorDocuments(editorScope{root: root})[old] = file
	group := a.editorState(editorScope{root: root}).Groups[0]
	group.Active, group.Tabs = old, []string{old}
	a.reindexFileTree()
	tt := ui.NewTester(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() { a.fileTree() })
	}, 320, 500)
	t.Cleanup(tt.Close)
	tt.ClickAt(ui.Point{X: 100, Y: 400})
	tt.Key(0, ui.KeyDown)
	tt.Key(ui.Cmd, ui.KeyX)
	if a.filesF.Cut.Peek() == nil {
		t.Fatal("Ctrl+X did not start a cut")
	}
	tt.Key(0, ui.KeyEscape)
	if a.filesF.Cut.Peek() != nil {
		t.Fatal("Esc did not cancel the cut")
	}
	if _, err := tt.ClipboardData().Read(explorerCutFormat); err == nil {
		t.Fatal("Esc left the cut marker on the clipboard")
	}
	if files, err := tt.ClipboardData().Files(); err != nil || len(files) != 1 || files[0] != filepath.Join(root, "folder") {
		t.Fatalf("clipboard after Esc = %v, %v; want a plain copy of the folder", files, err)
	}
	stale, err := explorerCutClipboard(filepath.Join(root, "folder"), "stale-token")
	if err != nil {
		t.Fatal(err)
	}
	tt.SetClipboardData(stale)
	if err := tt.RightClick("copyTarget"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("粘贴文件"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(root, "copyTarget", "folder", "note.txt")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a stale cut marker did not paste as a normal copy")
		}
		tt.Frame()
		time.Sleep(time.Millisecond)
	}
	if _, err := tt.ClipboardData().Read(explorerCutFormat); err == nil {
		t.Fatal("pasting a stale cut marker left the marker on the clipboard")
	}
	if err := tt.RightClick("folder"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("剪切"); err != nil {
		t.Fatal(err)
	}
	if a.filesF.Cut.Peek() == nil {
		t.Fatal("menu did not start cut")
	}
	if err := tt.RightClick("target"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("粘贴文件"); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for a.filesF.Cut.Peek() != nil && time.Now().Before(deadline) {
		tt.Frame()
		time.Sleep(time.Millisecond)
	}
	next := "target/folder (2)/note.txt"
	if got, err := os.ReadFile(filepath.Join(root, next)); err != nil || string(got) != "original" {
		t.Fatalf("move = %q %v; state %+v", got, err, a.filesF.Cut.Peek())
	}
	if _, err := os.Stat(filepath.Join(root, old)); !os.IsNotExist(err) {
		t.Fatal("old file still exists")
	}
	if file.Path != next || group.Active != next || group.Tabs[0] != next || a.editorDocument(editorScope{root: root}, next) != file || a.editorDocument(editorScope{root: root}, old) != nil {
		t.Fatal("open buffer did not follow move")
	}
	if _, err := tt.ClipboardData().Read(explorerCutFormat); err == nil {
		t.Fatal("done move left the cut marker on the clipboard")
	}
	moved := filepath.Join(root, "target", "folder (2)")
	if files, err := tt.ClipboardData().Files(); err != nil || len(files) != 1 || files[0] != moved {
		t.Fatalf("clipboard after move = %v, %v; want a plain copy of %s", files, err, moved)
	}
}

func TestRelocateExplorerDocumentsRetitlesSVGPreview(t *testing.T) {
	root := t.TempDir()
	document, err := svgPreviewHTML("old.svg", `<svg xmlns="http://www.w3.org/2000/svg"></svg>`)
	if err != nil {
		t.Fatal(err)
	}
	old := "old.svg"
	file := &workspaceFile{Path: old, PreviewHTML: document}
	a := &desktop{tabs: []*conversation{{Workspace: root}}}
	a.editorDocuments(editorScope{root: root})[old] = file
	state := a.editorState(editorScope{root: root})
	state.Groups[0].Active = old
	state.Groups[0].Tabs = []string{old}
	a.relocateExplorerDocuments(root, old, "new.svg")
	if file.Path != "new.svg" {
		t.Fatalf("file path = %q, want new.svg", file.Path)
	}
	if !strings.Contains(file.PreviewHTML, "<title>new.svg</title>") || strings.Contains(file.PreviewHTML, "<title>old.svg</title>") {
		t.Fatalf("SVG preview title did not follow the move: %s", file.PreviewHTML)
	}
}

func TestMovedDocumentRetiresOnlyItsOldPreview(t *testing.T) {
	file := &workspaceFile{Path: "old/report.xlsx", PreviewHTML: "sheet", Editor: emptyFileEditor()}
	root, a, state := previewPaneFixture(t, file, markdownPaneFile("notes.md", "Notes"))
	a.tabs = []*conversation{{Workspace: root}}
	state.PreviewGroupSet, state.PreviewFile = true, file.Path
	old, other := &fakeWorkspacePreview{}, &fakeWorkspacePreview{}
	oldKey := workspacePreviewTestKey(root, file.Path)
	otherRoot := t.TempDir()
	otherKey := workspacePreviewTestKey(otherRoot, file.Path)
	a.workspacePreview.mounted = map[string]*mountedWorkspacePreview{
		workspaceKey(root):      {key: oldKey, surface: old},
		workspaceKey(otherRoot): {key: otherKey, surface: other},
	}
	t.Cleanup(a.releaseAllFilePreviews)
	a.relocateExplorerDocuments(root, "old", "next/old")
	if file.Path != "next/old/report.xlsx" || state.PreviewFile != file.Path || file.PreviewHTML != "sheet" {
		t.Fatal("the open sheet lost its tab or parsed preview when moved")
	}
	// Close before a new mount can replace the old surface.
	a.closeEditorTab(editorScope{root: root}, file.Path, 0)
	if old.destroys != 1 || a.workspacePreview.mountedFor(otherKey) != other {
		t.Fatal("closing the moved preview retained its old slot or retired a different workspace")
	}
}

func TestMoveRestartsVisibleOfficeLoad(t *testing.T) {
	t.Setenv("ALLY_DATA_DIR", t.TempDir())
	file := &workspaceFile{Path: "old/report.docx", Editor: emptyFileEditor()}
	root, a, state := previewPaneFixture(t, file, markdownPaneFile("notes.md", "Notes"))
	a.tabs = []*conversation{{Workspace: root}}
	a.core = backend.NewApp()
	if _, err := a.core.GetConfig(); err != nil {
		t.Fatal(err)
	}
	state.PreviewGroupSet, state.PreviewFile = true, file.Path
	original, ctx := a.beginEditorFileLoad(editorScope{root: root}, file.Path)
	a.relocateExplorerDocuments(root, "old", "next/old")
	pending := a.editorFileLoads[editorFileLoadKey(editorScope{root: root}, file.Path)]
	if ctx.Err() == nil || a.finishEditorFileLoad(original) || pending == nil || pending.ctx.Err() != nil {
		t.Fatal("the visible Word preview did not restart its pending read at the new path")
	}
	a.closeEditorTab(editorScope{root: root}, file.Path, 0)
	if pending.ctx.Err() == nil || a.finishEditorFileLoad(pending) {
		t.Fatal("closing the moved tab did not cancel its restarted read")
	}
}

func TestExplorerCreationUsesChosenDirectory(t *testing.T) {
	root := t.TempDir()
	a := &desktop{
		tabs: []*conversation{{Workspace: root}},
		files: []backend.FileEntry{
			{Name: "nested", Path: "nested", Dir: true},
			{Name: "plain.txt", Path: "plain.txt"},
		},
	}
	a.reindexFileTree()
	tt := ui.NewTester(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() { a.fileTree() })
	}, 360, 500)
	t.Cleanup(tt.Close)

	label := locales.Text("新建目录")
	check := func(want string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		if !a.filesF.NewOpen.Peek() || !a.filesF.NewDir || a.filesF.NewParent != want {
			t.Fatalf("create folder prompt targets %q, want %q", a.filesF.NewParent, want)
		}
		a.closeFilePrompt()
		tt.Frame()
	}
	tt.RightClickAt(ui.Point{X: 100, Y: 400})
	check("")
	if err := tt.RightClick("nested"); err != nil {
		t.Fatal(err)
	}
	check("nested")
	if err := tt.RightClick("plain.txt"); err != nil {
		t.Fatal(err)
	}
	if tt.HasExactText(label) {
		t.Fatal("file row incorrectly offers to create a subdirectory")
	}
}
