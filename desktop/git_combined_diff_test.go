// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"testing"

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

	tt := ui.NewTester(func() { gitUnifiedDiff(diff) }, 900, 620)
	t.Cleanup(tt.Close)
	if !tt.HasExactText("++") || !tt.HasExactText("shared") || tt.HasExactText("+shared") {
		t.Fatalf("combined markers did not stay separate from source: %v", tt.Texts())
	}
}
