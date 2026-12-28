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

func TestEditPreviewPrefixPreservesHunksAndCounts(t *testing.T) {
	p, ok := editPatch("main.go", "@@ -10,2 +10,2 @@\n-old\n\\ No newline at end of file\n+new\n context\n@@ -200,1 +200,1 @@\n-last-old\n+last-new")
	if !ok {
		t.Fatal("fixture patch invalid")
	}
	small := previewPatch(p, 1)
	if len(small.Hunks) != 1 || small.Hunks[0].OldStart != 10 || small.Hunks[0].OldLines != 1 || small.Hunks[0].NewStart != 9 || small.Hunks[0].NewLines != 0 || !slices.Equal(small.Hunks[0].Lines, []string{"-old", `\ No newline at end of file`}) {
		t.Fatalf("incorrect first prefix: %+v", small.Hunks)
	}
	more := previewPatch(p, 4)
	if len(more.Hunks) != 2 || more.Hunks[1].OldStart != 200 || more.Hunks[1].OldLines != 1 || more.Hunks[1].NewLines != 0 {
		t.Fatalf("incorrect cross-hunk prefix: %+v", more.Hunks)
	}
	full := previewPatch(p, patchPreviewRows(p))
	if len(full.Hunks) != 2 || !slices.Equal(full.Hunks[1].Lines, p.Hunks[1].Lines) || p.Hunks[0].OldLines != 2 || p.Hunks[0].NewLines != 2 || len(p.Hunks[0].Lines) != 4 {
		t.Fatal("preview mutated the source patch")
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
		patchPreviewRows(patch) != 2 || len(source) > 512 {
		t.Fatalf("sample must be bounded and report one changed line per side: %q, %d/%d", note, removed, added)
	}
	a := &desktop{}
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			a.diffBlock("sample", "example.txt", source)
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
	if !ok || note == "" || patchPreviewRows(p) != 2 || strings.Contains(note, "+99") {
		t.Fatalf("truncated preview invented counts: %q %+v", note, p.Hunks)
	}
}

func TestMalformedEditDiffShowsNoteOnly(t *testing.T) {
	a := &desktop{}
	tt := ui.NewTester(func() {
		a.diffBlock("malformed", "main.go", "@@ malformed @@\n+unparsed text")
	}, 700, 300)
	t.Cleanup(tt.Close)
	if !tt.HasText(locales.Text("无法预览改动")) || tt.HasText("@@") || tt.HasText("+unparsed text") || tt.HasText("Edit diff") {
		t.Fatalf("unrecognized receipt must show a note without a raw renderer: %v", tt.Texts())
	}
}
