package desktop

import (
	backend "ally-dev/internal/app"
	"fmt"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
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

// A mounted rail receives successive saves and run-state changes, including
// identical index refreshes. Count new UI nodes as well as allocations.
func BenchmarkRailStableUpdates(b *testing.B) {
	for _, kind := range []string{"identical", "metadata", "busy"} {
		b.Run(kind, func(b *testing.B) {
			a := &desktop{prefs: defaultPrefs()}
			a.prefs.RailGroupOpen = map[string]bool{}
			for i := 0; i < 12; i++ {
				root := fmt.Sprintf("project-%02d", i)
				a.prefs.RecentWorkspaces = append(a.prefs.RecentWorkspaces, root)
				a.prefs.RailGroupOpen[workspaceKey(root)] = true
				for j := 0; j < 5; j++ {
					id := fmt.Sprintf("session-%02d-%02d", i, j)
					a.sessions = append(a.sessions, backend.SessionIndexEntry{ID: id, Workspace: root, Title: id, UpdatedAt: int64(1000 - len(a.sessions))})
				}
			}
			conv := &conversation{ID: a.sessions[0].ID, Workspace: a.sessions[0].Workspace}
			a.tabs = []*conversation{conv}
			tt := ui.NewTester(func() { a.railWorkspaces() }, 350, 950)
			b.Cleanup(tt.Close)
			before := tt.Stats().Made
			b.ReportAllocs()
			b.ResetTimer()
			for n := 0; n < b.N; n++ {
				switch kind {
				case "identical":
					a.setSessionIndex(slices.Clone(a.sessions))
				case "metadata":
					next := slices.Clone(a.sessions)
					next[0].UpdatedAt++
					next[0].MessageCount++
					a.setSessionIndex(next)
				case "busy":
					a.setConversationBusy(conv, !conv.Busy)
				}
				tt.Frame()
			}
			b.StopTimer()
			b.ReportMetric(float64(tt.Stats().Made-before)/float64(b.N), "newnodes/op")
		})
	}
}

func TestRailStableUpdatesKeepMountedRowsAndBusyActions(t *testing.T) {
	conv := &conversation{ID: "first", Workspace: "project"}
	a := &desktop{prefs: defaultPrefs(), tabs: []*conversation{conv}}
	a.prefs.RecentWorkspaces = []string{conv.Workspace}
	a.sessions = []backend.SessionIndexEntry{
		{ID: conv.ID, Workspace: conv.Workspace, Title: "first", UpdatedAt: 2},
		{ID: "older", Workspace: conv.Workspace, Title: "older", UpdatedAt: 1},
	}
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		a.railWorkspaces()
	}, 260, 400)
	t.Cleanup(tt.Close)
	if err := tt.Hover("first"); err != nil {
		t.Fatal(err)
	}
	assertActionDisabled(t, tt, "重命名会话", false)
	assertActionDisabled(t, tt, "删除会话", false)
	rev, made := a.sessRev, tt.Stats().Made
	a.setSessionIndex(slices.Clone(a.sessions))
	tt.Frame()
	if a.sessRev != rev || tt.Stats().Made != made {
		t.Fatal("identical index should not invalidate the mounted rail")
	}
	next := slices.Clone(a.sessions)
	next[0].UpdatedAt++
	next[0].MessageCount = 3
	a.setSessionIndex(next)
	tt.Frame()
	if a.sessRev == rev || a.sessions[0].MessageCount != 3 || tt.Stats().Made != made {
		t.Fatal("metadata-only update must reach the index without recreating rows")
	}
	a.setConversationBusy(conv, true)
	tt.Frame()
	assertActionDisabled(t, tt, "重命名会话", true)
	assertActionDisabled(t, tt, "删除会话", true)
	if n := tt.Stats().Made - made; n > 2 {
		t.Fatalf("busy transition made %d nodes; only the status marker should mount", n)
	}
	a.setConversationBusy(conv, false)
	tt.Frame()
	assertActionDisabled(t, tt, "重命名会话", false)
	assertActionDisabled(t, tt, "删除会话", false)
	next = slices.Clone(a.sessions)
	next[0].Title = "renamed"
	a.setSessionIndex(next)
	tt.Frame()
	if !tt.HasExactText("renamed") || tt.HasExactText("first") {
		t.Fatal("changed title did not rebuild the rail")
	}
	// A future unsorted caller may change the per-workspace display order
	// without changing the order of the index's IDs.
	next = slices.Clone(a.sessions)
	next[1].UpdatedAt = next[0].UpdatedAt + 1
	a.setSessionIndex(next)
	tt.Frame()
	older, ok := tt.Find("older")
	renamed, found := tt.Find("renamed")
	if !ok || !found || older.Y >= renamed.Y {
		t.Fatal("changed timestamp order was not reflected")
	}
}
