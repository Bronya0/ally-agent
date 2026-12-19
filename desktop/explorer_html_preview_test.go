// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestExplorerHTMLOpensPreviewAndKeepsTheToolbarInSync(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "ALLY_DATA_DIR"} {
		t.Setenv(key, home)
	}
	core := backend.NewApp()
	if _, err := core.GetConfig(); err != nil {
		t.Fatal(err)
	}
	for _, ext := range []string{".html", ".htm"} {
		t.Run(ext, func(t *testing.T) {
			root := t.TempDir()
			document, other := "example"+ext, "other.txt"
			const source = "<html><body><p>Ally HTML preview marker</p></body></html>"
			for name, content := range map[string]string{document: source, other: "Another editor"} {
				if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
					t.Fatal(err)
				}
			}

			a := &desktop{
				core: core, ready: true, explorer: true, page: "chat", prefs: defaultPrefs(),
				tabs:     []*conversation{{ID: "chat", Workspace: root}},
				fileRoot: workspaceKey(root),
				files:    []backend.FileEntry{{Path: document, Name: document}, {Path: other, Name: other}},
			}
			a.reindexFileTree()
			tt := ui.NewTester(a.view, 1110, 620)
			t.Cleanup(tt.Close)
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			active := func(path string) *workspaceFile {
				t.Helper()
				deadline := time.Now().Add(3 * time.Second)
				for {
					tt.Frame()
					if file := a.activeFile(); file != nil && file.Path == path {
						return file
					}
					if time.Now().After(deadline) {
						t.Fatalf("tree click did not open %s: %v", path, tt.Texts())
					}
					time.Sleep(time.Millisecond)
				}
			}
			editLabel, previewLabel := locales.Text("编辑源码"), locales.Text("预览")

			click(document)
			file := active(document)
			if editorShown(file) || !a.workspacePreviewFileAllowed(editorScope{root: root}, file, 0) || !tt.HasExactText(editLabel) || tt.HasExactText(previewLabel) {
				t.Fatal("HTML tree open did not select preview mode and its Edit Source action")
			}
			html, err := workspaceFilePreviewHTML(file)
			if err != nil || !strings.Contains(html, "Ally HTML preview marker") {
				t.Fatalf("preview did not use the opened file's HTML: %v", err)
			}

			click(editLabel)
			tt.Frame()
			if !editorShown(file) || !tt.HasExactText(previewLabel) || tt.HasExactText(editLabel) || file.Editor.Buffer.String() != source {
				t.Fatal("Edit Source did not restore the original buffer and Preview action")
			}
			click(other)
			if text := active(other); !file.Editor.NoStickyScroll || !text.Editor.NoStickyScroll {
				t.Fatal("the MyGo upgrade must not enable sticky scope headers in source or text editors")
			}
			click(document)
			if active(document) != file || !editorShown(file) || !tt.HasExactText(previewLabel) {
				t.Fatal("reselecting open HTML overrode the user's source mode")
			}

			click(previewLabel)
			key := a.workspaceFilePreviewKey(file)
			surface, _ := queuedPreview(t, &fakePreviewBrowser{})
			a.workspacePreview.mounted = map[string]*mountedWorkspacePreview{workspaceKey(root): {key: key, surface: surface}}
			a.watchWorkspacePreviewFailure(surface, file, key)
			surface.failContent(surface.state.generation, errors.New("HTML renderer unavailable"), false)
			tt.Frame()
			if !tt.HasText("HTML renderer unavailable") || !tt.HasExactText(editLabel) {
				t.Fatal("a failed preview hid its error or Edit Source fallback")
			}
			click(editLabel)
			tt.Frame()
			if !editorShown(file) || !tt.HasExactText(previewLabel) || file.Editor.Buffer.String() != source {
				t.Fatal("leaving a failed preview did not return to the unmodified source")
			}
		})
	}
}
