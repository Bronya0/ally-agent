// SPDX-License-Identifier: GPL-3.0-only
package git

import (
	"fmt"
	"strings"
	"testing"
)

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

func TestSplitUnifiedDiffKeepsChangesWithoutHunks(t *testing.T) {
	const binary = "diff --git a/new photo.bin b/new photo.bin\nindex daa8f61..10f50c4 100644\nBinary files a/new photo.bin and b/new photo.bin differ\n"
	const mode = "diff --git a/tool b/tool\nold mode 100644\nnew mode 100755\n"
	const empty = "diff --git \"a/\\346\\265\\213\\350\\257\\225\" \"b/\\346\\265\\213\\350\\257\\225\"\nnew file mode 100644\nindex 0000000..e69de29\n"
	const spaces = "diff --git a/name  b/name \n--- a/name \t\n+++ b/name \t\n@@ -1 +1 @@\n-old\n+new\n"
	got := SplitUnifiedDiffByPath(binary + mode + empty + spaces)
	if len(got) != 4 || !LooksLikeBinaryDiff(got["new photo.bin"]) || got["tool"] == "" || got["测试"] == "" || got["name "] == "" {
		t.Fatalf("wrong paths or missing metadata: %q", got)
	}
}

func TestParseStatusZDoesNotReturnPartialRecord(t *testing.T) {
	buf := NewLimitedBuffer(len("?? first.txt\x00?? second"))
	_, _ = buf.Write([]byte("?? first.txt\x00?? second.txt\x00"))
	if got := ParseStatusZ(buf.String()); len(got) != 1 || got[0].Path != "first.txt" {
		t.Fatalf("incomplete status record returned as a path: %+v", got)
	}
}

func TestSplitUnifiedDiffKeepsSeparateCombinedConflictSections(t *testing.T) {
	const combined = "diff --cc \"conflict\\tname.txt\"\nindex ab,cd..00\n--- a/conflict\n+++ b/conflict\n@@@ -1,2 -1,2 +1,2 @@@\n- old\n++new\n  common\n"
	const regular = "diff --git a/normal.txt b/normal.txt\n--- a/normal.txt\n+++ b/normal.txt\n@@ -1 +1 @@\n-before\n+after"
	got := SplitUnifiedDiffByPath(combined + regular)
	if len(got) != 2 || got["conflict\tname.txt"] == "" || got["normal.txt"] != regular {
		t.Fatalf("wrong combined and ordinary sections: %q", got)
	}
	if added, removed := CountUnifiedDiffStats(combined); added != 1 || removed != 1 {
		t.Fatalf("combined stats = +%d -%d, want +1 -1", added, removed)
	}
}

func TestUntrackedDiffDistinguishesFinalNewline(t *testing.T) {
	for _, tc := range []struct {
		text string
		rows int
		body string
	}{
		{"", 0, ""},
		{"\n", 1, "+\n"},
		{"a\n\n", 2, "+a\n+\n"},
		{"a\nb\n", 2, "+a\n+b\n"},
		{"a\nb", 2, "+a\n+b\n\\ No newline at end of file\n"},
	} {
		diff, truncated, _, _ := SynthesizeUntrackedDiff("file", tc.text, nil, false, 1024)
		added, deleted := CountUnifiedDiffStats(diff)
		if truncated || added != tc.rows || deleted != 0 || !strings.HasSuffix(diff, fmt.Sprintf("@@ -0,0 +1,%d @@\n%s", tc.rows, tc.body)) {
			t.Errorf("incorrect diff for %q: %q", tc.text, diff)
		}
	}
}

func TestUntrackedDiffPreservesLiteralFilenames(t *testing.T) {
	for _, name := range []string{"notes\tfinal.txt", "目录/line\nbreak.txt", "notes\"draft\".txt"} {
		diff, clipped, _, _ := SynthesizeUntrackedLinkDiff(name, "target", nil, 1024)
		sections := SplitUnifiedDiffByPath(diff)
		if clipped || len(sections) != 1 || sections[name] == "" {
			t.Errorf("literal filename %q failed to round trip in %q", name, diff)
		}
	}
}

func TestUntrackedDiffIncludesMetadataInLimit(t *testing.T) {
	const content = "一\n二\n三"
	full, _, _, _ := SynthesizeUntrackedDiff("文件", content, nil, false, 1024)
	for _, limit := range []int{0, 20, len(full) - 1, len(full)} {
		got, clipped, _, _ := SynthesizeUntrackedDiff("文件", content, nil, false, limit)
		if len(got) > limit || clipped != (limit < len(full)) || !strings.HasPrefix(full, strings.TrimSuffix(got, "[diff truncated]\n")) {
			t.Errorf("limit %d: got %q, clipped=%v", limit, got, clipped)
		}
	}
	diff, clipped, binary, _ := SynthesizeUntrackedDiff("pic.png", "", fmt.Errorf("binary"), true, 12)
	if len(diff) > 12 || !clipped || !binary {
		t.Errorf("binary placeholder exceeded budget or lost file type: %q", diff)
	}
}
