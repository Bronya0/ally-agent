package desktop

import (
	"strings"
	"testing"

	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// The preview text is cached per buffer revision: an edit must show, and an
// unchanged buffer must not be copied again.
func TestMarkdownPreviewSourceFollowsTheBuffer(t *testing.T) {
	file := &workspaceFile{Path: "notes.md", Editor: &editor.State{Buffer: editor.NewBuffer("# one")}}
	if got := markdownPreviewSource(file); got != "# one" {
		t.Fatalf("first read = %q", got)
	}
	file.Editor.Buffer.Set("# two")
	if got := markdownPreviewSource(file); got != "# two" {
		t.Fatalf("after an edit = %q, want the new text", got)
	}
	if first, second := markdownPreviewSource(file), markdownPreviewSource(file); first != second {
		t.Fatalf("reads differ: %q and %q", first, second)
	}
}

// Reading position survives a rebuild: switching documents and coming back must
// not jump to the top of a long Markdown preview.
func TestMarkdownPreviewKeepsItsReadingPosition(t *testing.T) {
	file := &workspaceFile{Path: "long.md", MarkupPreview: true,
		Editor: &editor.State{Buffer: editor.NewBuffer(strings.Repeat("# heading\n\nbody text\n\n", 200))}}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), explorer: true}
	render := func() *ui.Tester {
		return ui.NewTester(func() {
			c := ui.Current()
			c.SetTheme(a.theme())
			c.DisableAnimations()
			a.markdownFilePreviewView(file, "pane-0-long")
		}, 800, 600)
	}
	first := render()
	body, ok := first.Find(locales.Text("heading"))
	if !ok {
		body, ok = first.Find("heading")
	}
	if !ok {
		t.Fatal("markdown body not found")
	}
	first.Scroll(ui.Point{X: body.X + body.W/2, Y: body.Y + body.H/2}, 0, 1200)
	first.Frame()
	if file.PreviewScroll == nil || file.PreviewScroll.Y() <= 0 {
		t.Fatalf("the preview did not scroll: %v", file.PreviewScroll)
	}
	y := file.PreviewScroll.Y()
	first.Close()

	second := render() // a rebuild of the pane, as a document switch makes
	defer second.Close()
	second.Frame()
	if got := file.PreviewScroll.Y(); got != y {
		t.Fatalf("reading position %v lost on rebuild, now %v", y, got)
	}
}
