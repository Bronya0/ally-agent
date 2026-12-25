// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"testing"

	backend "ally-dev/internal/app"

	"github.com/egoist/mygo/ui"
)

func TestGitCombinedDiffShowsResultLineNumbers(t *testing.T) {
	const hunk = "@@@ -3,2 -8,2 +11,2 @@@"
	diff := "diff --cc conflicting.txt\nindex aa,bb..00\n--- a/conflicting.txt\n+++ b/conflicting.txt\n" +
		hunk + "\n- discarded\n +side\n++shared"
	got := parseGitUnifiedDiff(diff)
	want := []gitDiffLine{
		{text: hunk, hunk: true},
		{text: "- discarded", markers: 2, changed: true},
		{text: " +side", number: 11, markers: 2, changed: true},
		{text: "++shared", number: 12, markers: 2, changed: true},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("combined diff lines = %+v, want %+v", got, want)
	}

	a := &desktop{prefs: defaultPrefs()}
	files := []backend.GitDiffFile{{Path: "conflicting.txt", Diff: diff}}
	tt := ui.NewTester(func() { a.gitDiffFile(files, gitDiffFileKey(files, 0)) }, 900, 620)
	t.Cleanup(tt.Close)
	if !tt.HasExactText("++") || !tt.HasExactText("shared") || tt.HasExactText("+shared") {
		t.Fatalf("combined markers did not stay separate from source: %v", tt.Texts())
	}
}

// Preserve the raw view whenever the native parser cannot represent the
// patch without dropping content.
func TestGitPatchState(t *testing.T) {
	add := "diff --git a/notes b/notes\nnew file mode 100644\n--- /dev/null\n+++ b/notes\n@@ -0,0 +1 @@\n+new text\n\\ No newline at end of file\n"
	state, meta := gitPatchState(backend.GitDiffFile{Path: "notes", Diff: add})
	if state == nil || meta != "new file mode 100644" || state.New.String() != "new text" || state.Editable || state.EditableOriginal {
		t.Fatalf("native added-file patch lost content, metadata or read-only behavior: %q", meta)
	}
	for _, file := range []backend.GitDiffFile{
		{Diff: add, Truncated: true},
		{Diff: add + add},
		{Diff: "@@@ -1 -1 +1 @@@\n++combined"},
		{Diff: "@@ -1,2 +1,2 @@\n-old\n+new"},
		{Diff: "@@ -1 +1 @@\n-old\n+new\nunexpected trailing text"},
		{Diff: "diff --git a/notes b/notes\nold mode 100644\nnew mode 100755"},
	} {
		if state, _ := gitPatchState(file); state != nil {
			t.Fatalf("native view cannot faithfully represent %q (truncated=%v)", file.Diff, file.Truncated)
		}
	}
}
