// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"strings"
	"testing"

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

func TestToolDiffNativeAndRawFallback(t *testing.T) {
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
