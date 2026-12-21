package desktop

import (
	backend "ally-dev/internal/app"
	"fmt"
	"testing"
)

func BenchmarkBuildGitTreeWideDirs(b *testing.B) {
	for _, count := range []int{100, 1000, 5000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			files := make([]backend.GitDiffFile, count*2)
			for i := 0; i < count; i++ {
				files[i*2] = backend.GitDiffFile{Path: fmt.Sprintf("pkg/dir-%05d/a.go", i), Status: "modified"}
				files[i*2+1] = backend.GitDiffFile{Path: fmt.Sprintf("pkg/dir-%05d/b.go", i), Status: "added"}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				_ = buildGitTree(files)
			}
		})
	}
}

func TestGitTreeDirectoryPrefixIndexPreservesDistinctParents(t *testing.T) {
	files := []backend.GitDiffFile{
		{Path: "a/shared/file.go", Status: "added"},
		{Path: "a/shared/other.go", Status: "added"},
		{Path: "aa/shared/file.go", Status: "deleted"},
		{Path: "b/shared/file.go", Status: "modified"},
	}
	tree := buildGitTree(files)
	if len(tree) != 3 {
		t.Fatalf("unexpected root count %d", len(tree))
	}
	want := []struct {
		path, status string
		children     int
	}{
		{"dir:a/shared", "A", 2}, {"dir:aa/shared", "D", 1}, {"dir:b/shared", "M", 1},
	}
	for i, root := range tree {
		if len(root.children) != 1 {
			t.Fatalf("unexpected %s children: %d", root.path, len(root.children))
		}
		sub := root.children[0]
		if sub.path != want[i].path || sub.status != want[i].status || len(sub.children) != want[i].children {
			t.Fatalf("unexpected subtree %+v", sub)
		}
		for _, leaf := range sub.children {
			if leaf.path != gitDiffFileKey(files, leaf.index) {
				t.Fatalf("leaf identity lost: %+v", leaf)
			}
		}
	}
}
