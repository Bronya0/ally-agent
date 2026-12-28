package desktop

import (
	"testing"

	"github.com/egoist/mygo/ui/editor"
)

func TestReselectOpenFileKeepsOtherPendingLoad(t *testing.T) {
	root := t.TempDir()
	file := &workspaceFile{Path: "current.go", Editor: &editor.State{Buffer: editor.NewBuffer("package current")}}
	a := &desktop{tabs: []*conversation{{Workspace: root}}, workspaceFiles: map[string]*workspaceFile{workspaceKey(root): file}}
	pending, ctx := a.beginEditorFileLoad(editorScopeForTab(a.current()), "other.go")
	a.openFile("current.go", workspaceFileLoadOptions{})
	if ctx.Err() != nil || !a.finishEditorFileLoad(pending) || a.activeFile() != file {
		t.Fatal("opening an existing document cancelled another file's pending load")
	}
}

func TestInitialEditorAssistRejectsStaleResults(t *testing.T) {
	root := t.TempDir()
	buffer := editor.NewBuffer("package first")
	file := &workspaceFile{Path: "first.go", Editor: &editor.State{Buffer: buffer}}
	a := &desktop{workspaceFiles: map[string]*workspaceFile{workspaceKey(root): file}}
	index := buildEditorAssistIndex(file.Path, buffer.String(), buffer.Version())
	a.installEditorAssist(editorScope{root: root}, file, buffer, index)
	if file.Assist != index {
		t.Fatal("current index was not installed")
	}
	buffer.Set("package changed")
	newer := buildEditorAssistIndex(file.Path, buffer.String(), buffer.Version())
	file.Assist = newer
	a.installEditorAssist(editorScope{root: root}, file, buffer, index)
	if file.Assist != newer {
		t.Fatal("older initial index replaced a newer one")
	}
	file.Assist = nil
	a.installEditorAssist(editorScope{root: root}, file, buffer, index)
	if file.Assist != index {
		t.Fatal("initial completions disappeared after editing during indexing")
	}
	file.Assist = nil
	replacement := &workspaceFile{Path: "second.go", Editor: &editor.State{Buffer: editor.NewBuffer("package second")}}
	a.workspaceFiles[workspaceKey(root)] = replacement
	a.installEditorAssist(editorScope{root: root}, file, buffer, buildEditorAssistIndex(file.Path, buffer.String(), buffer.Version()))
	if file.Assist != nil || replacement.Assist != nil {
		t.Fatal("index for a closed file was installed")
	}
}
