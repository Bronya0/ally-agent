// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"strings"
	"testing"

	"ally-dev/internal/tools/edit"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"github.com/egoist/mygo/ui/editor"
)

func TestToolDiffKeepsHeaderLikeCodeAndDoesNotCountNewlineNote(t *testing.T) {
	source := strings.Join([]string{
		"--- a/query.sql", "+++ b/query.sql", "@@ -7,2 +7,2 @@",
		"--- comment", "+++counter", " context",
		"@@ -11 +11 @@", "-old", `\ No newline at end of file`, "+new",
	}, "\n")
	patch, ok := editPatch("query.sql", source)
	if !ok || len(patch.Hunks) != 2 {
		t.Fatalf("not a native patch: %+v", patch)
	}
	if !slices.Equal(patch.Hunks[0].Lines, []string{"--- comment", "+++counter", " context"}) ||
		!slices.Equal(patch.Hunks[1].Lines, []string{"-old", `\ No newline at end of file`, "+new"}) {
		t.Fatalf("unexpected hunk content: %+v", patch.Hunks)
	}
	state := nativePatchState(patch)
	if state.New.Language() == nil || state.Old.Language() == nil || state.Editable || state.EditableOriginal {
		t.Fatal("native patch must be highlighted and read-only")
	}
}

func TestToolDiffNativeRejectsIncompletePatch(t *testing.T) {
	patch, ok := editPatch("example.go", "@@ -1,1 +1,1 @@\n-package old\n+package main")
	if !ok || patch.NewName != "example.go" {
		t.Fatalf("missing native source path: %+v", patch)
	}
	state := nativePatchState(patch)
	if state.New.Language() != editor.LanguageFor("example.go") || state.New.Language() == nil {
		t.Fatal("Go syntax not selected")
	}
	for _, source := range []string{
		"@@ -1,99 +1,99 @@\n-old\n+new\n[diff truncated: omitted remaining diff output]",
		"@@ -1,99 +1,99 @@\n[span: 99 removed, 99 added; sampled]\n-old\n+new",
		"@@ -1,3 +1,3 @@\n-old\n+new\n … 100 unchanged lines …",
		"+legacy",
	} {
		if _, ok := editPatch("example.go", source); ok {
			t.Fatalf("misleading native patch for %q", source)
		}
	}
	// A real source line resembling the omission marker stays code.
	patch, ok = editPatch("example.go", "@@ -1,2 +1,2 @@\n … 20 unchanged lines …\n-old\n+new")
	if !ok || len(patch.Hunks) != 1 || len(patch.Hunks[0].Lines) != 3 {
		t.Fatalf("lost real context: %+v", patch)
	}
}

func TestSampledEditDiffUsesNativePreview(t *testing.T) {
	// Same size-based sampling branch as the multi-megabyte single-line
	// edit, with a much smaller test allocation.
	old := strings.Repeat("a", 300<<10)
	newText := strings.Repeat("b", 300<<10)
	source, removed, added := edit.GenerateEditDiffPreviewWithCounts(old, newText, 16<<10)
	patch, note, ok := sampledEditPatch("example.txt", source)
	if !ok || removed != 1 || added != 1 || strings.Contains(note, "−1 +1") || note == "" ||
		len(patch.Hunks) != 1 || len(patch.Hunks[0].Lines) != 2 || len(source) > 512 {
		t.Fatalf("sample must be bounded and report one changed line per side: %q, %d/%d", note, removed, added)
	}
	a := &desktop{}
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			a.diffBlock("sample", "example.txt", source, 0)
		})
	}, 900, 300)
	t.Cleanup(tt.Close)
	tt.Frame()
	if tt.HasText(note) || tt.HasText("@@") || tt.HasText("[span:") {
		t.Fatalf("sample should show only native diff rows, no persistent note or raw patch headers: %v", tt.Texts())
	}
	for i, role := range []ui.AccessRole{ui.RoleDeletion, ui.RoleInsertion} {
		if _, ok := tt.AccessByRole(role, patch.Hunks[0].Lines[i][1:]); !ok {
			t.Fatalf("sample line %d not presented by native diff", i)
		}
	}
}

func TestSampledEditDiffKeepsActualTotalsAndTruncation(t *testing.T) {
	const sample = "@@ -20,1200 +30,1300 @@\n[span: 1200 removed, 1300 added; the lines below sample both sides, they are not a line-by-line diff]\n-old\n+new"
	for _, source := range []string{sample, sample + "\n[diff truncated: omitted remaining diff output]"} {
		p, note, ok := sampledEditPatch("sample.txt", source)
		if !ok || !strings.Contains(note, "−1200 +1300") || len(p.Hunks) != 1 ||
			p.Hunks[0].OldLines != 1 || p.Hunks[0].NewLines != 1 ||
			!slices.Equal(p.Hunks[0].Lines, []string{"-old", "+new"}) {
			t.Fatalf("samples must keep real totals separately from displayed rows: %q %+v", note, p.Hunks)
		}
	}
	p, note, ok := sampledEditPatch("sample.txt", "@@ -1,99 +1,99 @@\n-old\n+new\n[diff truncated: omitted remaining diff output]")
	if !ok || note == "" || len(p.Hunks) != 1 || len(p.Hunks[0].Lines) != 2 || strings.Contains(note, "+99") {
		t.Fatalf("truncated preview invented counts: %q %+v", note, p.Hunks)
	}
}

func TestMalformedEditDiffShowsNoteOnly(t *testing.T) {
	a := &desktop{}
	tt := ui.NewTester(func() {
		a.diffBlock("malformed", "main.go", "@@ malformed @@\n+unparsed text", 0)
	}, 700, 300)
	t.Cleanup(tt.Close)
	if !tt.HasText(locales.Text("无法预览改动")) || tt.HasText("@@") || tt.HasText("+unparsed text") || tt.HasText("Edit diff") {
		t.Fatalf("unrecognized receipt must show a note without a raw renderer: %v", tt.Texts())
	}
}

func TestEditSummaryKeepsOneContextLineAndRealNumbers(t *testing.T) {
	patch, ok := editPatch("test.py", "@@ -248,7 +248,6 @@\n first\n second\n before\n-old a\n-old b\n+new\n after\n last")
	if !ok {
		t.Fatal("invalid test patch")
	}
	summary := projectEditDiff(patch, false)
	lines := summary.lines
	if summary.hiddenChanges {
		t.Fatal("only unchanged context was hidden")
	}
	n := len(lines)
	if n != 5 {
		t.Fatalf("got %d summary lines", n)
	}
	for i, want := range []editSummaryLine{{" before", 250}, {"-old a", 251}, {"-old b", 252}, {"+new", 251}, {" after", 252}} {
		if lines[i] != want {
			t.Fatalf("row %d: %+v, want %+v", i, lines[i], want)
		}
	}
	if full := projectEditDiff(patch, true).lines; len(full) != 8 || full[0].line != " first" || !slices.Equal(full[2:7], lines) || full[7].line != " last" || full[7].number != 253 {
		t.Fatal("summary altered full patch")
	}
}

func TestEditDiffPreviewAtRowLimit(t *testing.T) {
	patch := editor.FilePatch{Hunks: []editor.PatchHunk{{
		OldStart: 998, NewStart: 998,
		Lines: []string{" before", "-a", "-b", "-c", "-d", "+new", " after"},
	}}}
	compact := projectEditDiff(patch, false)
	if len(compact.lines) != 6 || compact.hiddenChanges || compact.maxNumber != 1002 || compact.lines[5].number != 999 {
		t.Fatalf("only context omitted, widest number belongs to a deletion: %+v", compact)
	}
	patch.Hunks = append(patch.Hunks, editor.PatchHunk{OldStart: 10003, NewStart: 10000, Lines: []string{" next", "-old", `\ No newline at end of file`, "+new"}})
	more := projectEditDiff(patch, false)
	if !more.hiddenChanges || more.maxNumber != compact.maxNumber || !slices.Equal(more.lines, compact.lines) {
		t.Fatalf("later change must enable expansion without affecting visible rows: %+v", more)
	}
	full := projectEditDiff(patch, true)
	want := []editSummaryLine{{" after", 1000}, {" next", 10000}, {"-old", 10004}, {"+new", 10001}}
	if full.hiddenChanges || full.maxNumber != 10004 || len(full.lines) != 10 || !slices.Equal(full.lines[6:], want) {
		t.Fatalf("expanded preview: %+v", full)
	}
}
