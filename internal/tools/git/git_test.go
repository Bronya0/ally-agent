// SPDX-License-Identifier: GPL-3.0-only
package git

import "testing"

func TestStatusZPreservesPathWhitespaceAndConsumesRenameSource(t *testing.T) {
	entries := ParseStatusZ(" M  starts-with-space\x00 R renamed.txt\x00old.txt\x00?? new.txt\x00")
	if len(entries) != 3 || entries[0].Path != " starts-with-space" || entries[1].Path != "new.txt" ||
		entries[2].Path != "renamed.txt" || entries[2].Status != "renamed" {
		t.Fatalf("unexpected porcelain paths: %+v", entries)
	}
}

func TestUnifiedDiffDistinguishesHeadersFromSourceLines(t *testing.T) {
	const removed = "diff --git a/b/keep.go b/b/keep.go\n--- a/b/keep.go\n+++ /dev/null\n@@ -1 +0,0 @@\n--- old comment\n"
	const added = "diff --git a/added.go b/added.go\n--- a/added.go\n+++ b/added.go\n@@ -1 +1,2 @@\n+++i\n+GIT binary patch in a string\n"
	const renamed = "diff --git a/old name b/new name\nsimilarity index 100%\nrename from old name\nrename to new name"
	diffs := SplitUnifiedDiffByPath(removed + added + renamed)
	if len(diffs) != 3 || diffs["b/keep.go"] == "" || diffs["new name"] == "" {
		t.Fatalf("incorrect file sections: %+v", diffs)
	}
	if plus, minus := CountUnifiedDiffStats(removed + added); plus != 2 || minus != 1 {
		t.Fatalf("diff counted %d/%d lines", plus, minus)
	}
	if LooksLikeBinaryDiff(added) || !LooksLikeBinaryDiff("diff --git a/logo b/logo\nBinary files a/logo and b/logo differ\n") {
		t.Fatal("binary marker was confused with source text")
	}
}
