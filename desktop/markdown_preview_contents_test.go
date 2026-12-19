// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestMarkdownPreviewContentsJumpsInsideNarrowPane(t *testing.T) {
	padding := strings.Repeat("Spacer text.\n\n", 44)
	source := "# **Install**\n\n" + padding + "```md\n# Example heading\n```\n\n" +
		"## Install\n\nSecond section body.\n\n" + padding
	file := &workspaceFile{Path: "example.md", MarkupPreview: true,
		Editor: &editor.State{Buffer: editor.NewBuffer(source)}}
	a := &desktop{prefs: defaultPrefs()}
	root := t.TempDir()
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.fileEditor(file, editorScope{root: root}, 0) })
	}, 330, 340)
	t.Cleanup(tt.Close)

	toc := locales.Text("目录")
	row := "\u00a0\u00a0Install"
	if tt.HasExactText(row) {
		t.Fatal("outline should be closed initially")
	}
	if err := tt.Click(toc); err != nil {
		t.Fatal(err)
	}
	if tt.HasExactText("Example heading") {
		t.Fatal("the contents included a title from a fenced code example")
	}
	if err := tt.Click(row); err != nil {
		t.Fatalf("can't select duplicate heading: %v", err)
	}
	tt.Advance(time.Second)
	bounds, visible := tt.Find("Second section body.")
	if !visible || bounds.Y < 0 || bounds.Y+bounds.H > 340 || a.fileMarkdownFind(editorScope{root: root}, 0, file).scroll.Y() <= 0 {
		t.Fatalf("the duplicate anchor did not scroll to its own section: bounds=%+v visible=%t scroll=%v", bounds, visible, a.fileMarkdownFind(editorScope{root: root}, 0, file).scroll.Y())
	}
	if tt.HasExactText(row) {
		t.Fatal("outline should close after selecting a heading")
	}
}

func TestMarkdownPreviewContentsOnlyShowsForRenderedHeadings(t *testing.T) {
	for _, tc := range []struct {
		name, path, source string
		preview, show      bool
	}{
		{"markdown", "notes.md", "# Heading", true, true},
		{"source", "notes.md", "# Heading", false, false},
		{"no headings", "notes.md", "Plain body", true, false},
		{"fenced only", "notes.md", "```md\n# Not a heading\n```", true, false},
		{"too large", "notes.md", "# Heading\n\n" + strings.Repeat("x", maxMarkdownPreviewBytes), true, false},
		{"other file", "notes.txt", "# Heading", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := &workspaceFile{Path: tc.path, MarkupPreview: tc.preview,
				Editor: &editor.State{Buffer: editor.NewBuffer(tc.source)}}
			a := &desktop{prefs: defaultPrefs()}
			root := t.TempDir()
			tt := ui.NewTester(func() {
				ui.Current().SetTheme(a.theme())
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.fileEditor(file, editorScope{root: root}, 0) })
			}, 520, 420)
			t.Cleanup(tt.Close)
			if got := tt.HasExactText(locales.Text("目录")); got != tc.show {
				t.Errorf("contents visibility = %t, want %t", got, tc.show)
			}
		})
	}
}

func TestMarkdownPreviewContentsKeepsLastHeadingInLargeOutline(t *testing.T) {
	var source strings.Builder
	for i := 1; i <= 82; i++ {
		fmt.Fprintf(&source, "# Section %02d\n\nBody of section %02d.\n\n", i, i)
	}
	file := &workspaceFile{Path: "long-outline.md", MarkupPreview: true,
		Editor: &editor.State{Buffer: editor.NewBuffer(source.String())}}
	a := &desktop{prefs: defaultPrefs()}
	root := t.TempDir()
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Current().DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.fileEditor(file, editorScope{root: root}, 0) })
	}, 520, 380)
	t.Cleanup(tt.Close)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	click(locales.Text("目录"))
	click("81–82")
	menuEntry, ok := tt.AccessByRole(ui.RoleMenuItem, "Section 82")
	if !ok {
		t.Fatal("the last heading could not be reached from its range")
	}
	tt.ClickAt(ui.Point{X: menuEntry.Bounds.X + menuEntry.Bounds.W/2, Y: menuEntry.Bounds.Y + menuEntry.Bounds.H/2})
	tt.Advance(time.Second)
	b, ok := tt.Find("Body of section 82.")
	if !ok || b.Y < 0 || b.Y+b.H > 380 || a.fileMarkdownFind(editorScope{root: root}, 0, file).scroll.Y() <= 0 {
		t.Fatalf("last heading did not scroll inside the pane: %+v, found=%t", b, ok)
	}
}
