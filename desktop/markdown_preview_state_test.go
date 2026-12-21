package desktop

import (
	"fmt"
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
	position := ui.NewScrollState()
	render := func() *ui.Tester {
		return ui.NewTester(func() {
			c := ui.Current()
			c.SetTheme(a.theme())
			c.DisableAnimations()
			a.markdownFilePreviewView(file, "pane-0-long", position)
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
	if position.Y() <= 0 {
		t.Fatalf("the preview did not scroll: %v", position)
	}
	y := position.Y()
	first.Close()

	second := render() // a rebuild of the pane, as a document switch makes
	defer second.Close()
	second.Frame()
	if got := position.Y(); got != y {
		t.Fatalf("reading position %v lost on rebuild, now %v", y, got)
	}
}

func TestFirstMarkdownOpenUsesPreviewAndToolbarTracksMode(t *testing.T) {
	root := t.TempDir()
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), explorer: true,
		tabs: []*conversation{{ID: "notes", Workspace: root}}}
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	file := &workspaceFile{Path: "notes.MARKDOWN", Editor: &editor.State{Buffer: editor.NewBuffer("# First view heading")}}
	a.installWorkspaceFile(editorScope{root: root}, file, nil, 0, nil)
	tt.Frame()

	if a.activeFile() != file || editorShown(file) || !tt.HasExactText("First view heading") {
		t.Fatalf("the loaded Markdown should open rendered: %v", tt.Texts())
	}
	if err := tt.Click(locales.Text("编辑源码")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !editorShown(file) || tt.HasExactText(locales.Text("编辑源码")) || tt.HasExactText(locales.Text("目录")) {
		t.Fatal("the source editor and markup toolbar did not switch together")
	}

	reloaded := &workspaceFile{Path: file.Path, Editor: &editor.State{Buffer: editor.NewBuffer("# Reloaded heading")}}
	a.installWorkspaceFile(editorScope{root: root}, reloaded, file, 0, nil)
	tt.Frame()
	if !editorShown(reloaded) {
		t.Fatal("refresh reset the user's selected source mode")
	}
	if err := tt.Click(locales.Text("预览")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if editorShown(reloaded) || !tt.HasExactText("Reloaded heading") || !tt.HasExactText(locales.Text("编辑源码")) {
		t.Fatalf("the refreshed buffer and preview toolbar did not switch together: %v", tt.Texts())
	}
	if err := tt.Click(locales.Text("目录")); err != nil {
		t.Fatal(err)
	}
	if _, ok := tt.AccessByRole(ui.RoleMenuItem, "Reloaded heading"); !ok {
		t.Fatal("contents did not follow the replaced file buffer")
	}
	if _, ok := tt.AccessByRole(ui.RoleMenuItem, "First view heading"); ok {
		t.Fatal("contents retained headings from the previous file buffer")
	}
	tt.Key(0, ui.KeyEscape)

	html := &workspaceFile{Path: "example.html", Editor: &editor.State{Buffer: editor.NewBuffer("<p>example</p>")}}
	a.installWorkspaceFile(editorScope{root: root}, html, nil, 0, nil)
	tt.Frame()
	if a.activeFile() != html || !editorShown(html) {
		t.Fatal("the Markdown default changed HTML source mode")
	}
}

func TestMarkdownPreviewSizeBoundary(t *testing.T) {
	const limit = 512 << 10
	const heading = "Markdown preview limit test"
	const prefix = "# " + heading + "\n\n<!--\n"
	const suffix = "\n-->\n"
	for _, tc := range []struct {
		name string
		size int
		show bool
	}{
		{"at the limit", limit, true},
		{"one byte over", limit + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Use an invisible Markdown comment for padding, so only the
			// exact byte boundary changes, not the amount of visible layout.
			source := prefix + strings.Repeat("x", tc.size-len(prefix)-len(suffix)) + suffix
			file := &workspaceFile{Path: "limit.md", MarkupPreview: true,
				Editor: &editor.State{Buffer: editor.NewBuffer(source)}}
			a := &desktop{prefs: defaultPrefs()}
			tt := ui.NewTester(func() {
				ui.Current().SetTheme(a.theme())
				a.workspaceFilePreviewView(file, editorScope{}, 0)
			}, 800, 600)
			t.Cleanup(tt.Close)
			warning := fmt.Sprintf(locales.Text("Markdown 预览超过 %d KiB 限制，可用“系统打开”查看全文。"), limit>>10)
			if got := tt.HasText(heading); got != tc.show {
				t.Errorf("%d-byte preview rendered heading = %v, want %v", tc.size, got, tc.show)
			}
			if got := tt.HasText(warning); got == tc.show {
				t.Errorf("%d-byte preview showed the 512 KiB limit warning = %v, want %v", tc.size, got, !tc.show)
			}
		})
	}
}

func BenchmarkOversizeMarkdownPreview(b *testing.B) {
	file := &workspaceFile{Path: "big.md", MarkupPreview: true, Editor: &editor.State{Buffer: editor.NewBuffer(strings.Repeat("line\n", (2<<20)/5))}}
	a := &desktop{prefs: defaultPrefs()}
	position := ui.NewScrollState()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		// Mount a new rejected preview. The buffer represents an already-open
		// editor; cost of loading the file itself is deliberately excluded.
		file.mdSourceBuffer = nil
		file.mdSourceText = ""
		tt := ui.NewTester(func() { a.markdownFilePreviewView(file, "big", position) }, 800, 600)
		tt.Close()
	}
}

func TestOversizeMarkdownPreviewDropsStaleSourceWithoutCopying(t *testing.T) {
	file := &workspaceFile{Path: "oversize.md", MarkupPreview: true, Editor: &editor.State{Buffer: editor.NewBuffer("# Old")}}
	if markdownPreviewSource(file) == "" {
		t.Fatal("initial source absent")
	}
	file.Editor.Buffer.Set(strings.Repeat("x", maxMarkdownPreviewBytes+1))
	a := &desktop{prefs: defaultPrefs()}
	tt := ui.NewTester(func() {
		if a.markdownFilePreviewView(file, "oversize", ui.NewScrollState()) != nil {
			t.Error("oversize file mounted a Markdown renderer")
		}
	}, 800, 600)
	t.Cleanup(tt.Close)
	if file.mdSourceBuffer != nil || file.mdSourceText != "" || file.mdSourceVersion != 0 {
		t.Fatal("rejected file retained a materialized Markdown source")
	}
	if !tt.HasText(fmt.Sprintf(locales.Text("Markdown 预览超过 %d KiB 限制，可用“系统打开”查看全文。"), maxMarkdownPreviewBytes>>10)) {
		t.Fatal("missing preview limit warning")
	}
	file.Editor.Buffer.Set("# Small again")
	if got := markdownPreviewSource(file); got != "# Small again" {
		t.Fatalf("shrunken buffer did not restore preview source: %q", got)
	}
}
