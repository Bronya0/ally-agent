// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestEditorCompletionReplacesOnlyMatchingSuffix(t *testing.T) {
	const source = "package demo\n// Lookup用户 returns a name.\nfunc Lookup用户() {}\nfunc Load() {}\nfunc main() { Lo用户() }"
	for _, name := range []string{"Lookup用户", "Load"} {
		t.Run(name, func(t *testing.T) {
			scope := editorScope{root: t.TempDir()}
			st := &editor.State{Buffer: editor.NewBuffer(source)}
			file := &workspaceFile{Path: "main.go", Editor: st, Assist: buildEditorAssistIndex("main.go", source, st.Buffer.Version())}
			a := &desktop{workspaceFiles: map[string]*workspaceFile{scope.key(): file}}
			a.configureEditorAssist(scope, file)
			var menu *editor.CompletionMenu
			st.RenderCompletions = func(panel ui.Element, m *editor.CompletionMenu) {
				menu = m
				editor.DefaultCompletions(panel, m)
			}
			tt := ui.NewTester(func() { editor.View(st).AutoFocus() }, 800, 400)
			t.Cleanup(tt.Close)
			tt.Frame()
			pos := strings.LastIndex(source, "Lo") + len("Lo")
			st.Select(pos, pos)
			st.Run(editor.ShowCompletions)
			tt.Frame()
			if menu == nil {
				t.Fatal("no editor completion menu")
			}
			for i, item := range menu.Items() {
				if item.Label != name {
					continue
				}
				if item.Kind != editor.CompletionFunction || item.Detail == "" || name == "Lookup用户" && item.Documentation == "" {
					t.Fatalf("local scan discarded symbol metadata: %+v", item)
				}
				menu.Choose(i)
				tt.Frame()
				want := strings.Replace(source, "Lo用户()", name+"()", 1)
				if name == "Load" {
					want = strings.Replace(source, "Lo用户()", "Load用户()", 1)
				}
				if got := st.Buffer.String(); got != want {
					t.Fatalf("accepted %q: got %q, want %q", name, got, want)
				}
				st.Run(editor.Undo)
				if st.Buffer.String() != source {
					t.Fatal("completion did not undo in a single edit")
				}
				return
			}
			t.Fatalf("missing completion %q", name)
		})
	}
}
