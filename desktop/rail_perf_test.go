package desktop

import (
	backend "ally-dev/internal/app"
	"fmt"
	"slices"
	"testing"
)

func BenchmarkWorkspaceSessionEntriesAcrossWorkspaces(b *testing.B) {
	for _, tc := range []struct{ workspaces, sessions int }{{1, 100}, {10, 1000}, {100, 5000}} {
		b.Run(fmt.Sprintf("%d/%d", tc.workspaces, tc.sessions), func(b *testing.B) {
			a := &desktop{}
			roots := make([]string, tc.workspaces)
			for i := range roots {
				roots[i] = fmt.Sprintf("/work/project-%03d", i)
			}
			a.sessions = make([]backend.SessionIndexEntry, tc.sessions)
			for i := range a.sessions {
				a.sessions[i] = backend.SessionIndexEntry{ID: fmt.Sprintf("session-%05d", i), Workspace: roots[i%len(roots)], UpdatedAt: int64(i)}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for n := 0; n < b.N; n++ {
				a.sessRev++
				total := 0
				for _, root := range roots {
					total += len(a.workspaceSessionEntries(root))
				}
				if total != tc.sessions {
					b.Fatalf("wrong session count: %d", total)
				}
			}
		})
	}
}

func TestWorkspaceSessionIndexPreservesIdentityOrderAndRevision(t *testing.T) {
	a := &desktop{sessions: []backend.SessionIndexEntry{
		{ID: "tie-first", Workspace: "project", UpdatedAt: 5},
		{ID: "empty", Workspace: "", UpdatedAt: 9},
		{ID: "dot", Workspace: ".", UpdatedAt: 8},
		{ID: "tie-second", Workspace: "./project", UpdatedAt: 5},
		{ID: "newest", Workspace: "project", UpdatedAt: 7},
		{ID: "case", Workspace: "PROJECT", UpdatedAt: 6},
	}}
	assertIDs := func(root string, want ...string) {
		t.Helper()
		var got []string
		for _, entry := range a.workspaceSessionEntries(root) {
			got = append(got, entry.ID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("workspace %q: %v, want %v", root, got, want)
		}
	}
	if sameWorkspace("PROJECT", "project") {
		assertIDs("project", "newest", "case", "tie-first", "tie-second")
	} else {
		assertIDs("project", "newest", "tie-first", "tie-second")
		assertIDs("PROJECT", "case")
	}
	assertIDs(".", "dot")
	assertIDs("", "empty", "dot", "newest", "case", "tie-first", "tie-second")
	a.sessions[0].UpdatedAt = 10
	a.sessRev++
	if sameWorkspace("PROJECT", "project") {
		assertIDs("project", "tie-first", "newest", "case", "tie-second")
	} else {
		assertIDs("project", "tie-first", "newest", "tie-second")
	}
	assertIDs("", "tie-first", "empty", "dot", "newest", "case", "tie-second")
}
