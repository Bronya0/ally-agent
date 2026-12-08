package uikit

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestContentAdaptersRenderAndEdit(t *testing.T) {
	state := &editor.State{Buffer: editor.NewBuffer("first")}
	tt := chineseTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {

			Markdown("**说明**", nil)

			CodeEditor(state).Label("代码").Style(s.Height(120), s.Width(s.Fill))
		})
	}, 400, 250)
	if !tt.HasText("说明") {
		t.Fatal("markdown content missing")
	}
	if err := tt.Click("代码"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("updated")
	if got := state.Buffer.String(); got != "updated" {
		t.Fatalf("editor text = %q", got)
	}
}
