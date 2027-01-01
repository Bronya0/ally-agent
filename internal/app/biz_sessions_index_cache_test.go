// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSaveSessionDraftKeepsUnchangedIndex(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	snap := SessionSnapshot{ID: "draft", Workspace: a.config.Workspace, CreatedAt: 10, UpdatedAt: 20, ExtraRoots: []string{"/a"}}
	if err := a.SaveSession(snap); err != nil {
		t.Fatal(err)
	}
	before, err := a.ListSessionIndex()
	if err != nil || len(before) != 1 {
		t.Fatal(err)
	}
	snap.Draft = "updated"
	if err := a.SaveSession(snap); err != nil {
		t.Fatal(err)
	}
	after, err := a.ListSessionIndex()
	if err != nil || len(after) != 1 || after[0].ID != before[0].ID || after[0].UpdatedAt != before[0].UpdatedAt {
		t.Fatal(after, err)
	}
	saved, err := a.LoadSession(snap.ID)
	if err != nil || saved.Draft != snap.Draft {
		t.Fatal(saved.Draft, err)
	}
	snap.ExtraRoots = []string{"/b"}
	if err := a.SaveSession(snap); err != nil {
		t.Fatal(err)
	}
	rows, err := a.ListSessionIndex()
	if err != nil || len(rows) != 1 || !slices.Equal(rows[0].ExtraRoots, snap.ExtraRoots) {
		t.Fatal(rows, err)
	}
}

func TestSessionIndexReordersEditedEntry(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	for _, entry := range []SessionIndexEntry{{ID: "a", CreatedAt: 1, UpdatedAt: 4}, {ID: "b", CreatedAt: 2, UpdatedAt: 3}, {ID: "c", CreatedAt: 3, UpdatedAt: 5}, {ID: "b", CreatedAt: 2, UpdatedAt: 4}} {
		if err := a.SaveSessionIndex(entry); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := a.ListSessionIndex()
	if err != nil || len(rows) != 3 || rows[0].ID != "c" || rows[1].ID != "b" || rows[2].ID != "a" {
		t.Fatalf("updated index = %+v, err = %v", rows, err)
	}
}

func TestSessionListAndSnapshotKeepDifferentPromptSources(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	const glyph = "\u754c"
	snapshot := SessionSnapshot{
		ID: "prompt-priority", Title: strings.Repeat(glyph, maxSessionIndexTitleChars+4),
		FirstPrompt: "  saved\tpreview  ", CreatedAt: 1000, ContextTokens: 12,
		Messages: []map[string]any{{"role": "user", "content": "actual\nquestion"}},
	}
	if err := a.SaveSession(snapshot); err != nil {
		t.Fatal(err)
	}
	got, err := a.LoadSession(snapshot.ID)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := a.ListSessionIndex()
	if err != nil || len(entries) != 1 {
		t.Fatalf("session list: %+v, %v", entries, err)
	}
	wantTitle := strings.Repeat(glyph, maxSessionIndexTitleChars-1) + "\u2026"
	if got.FirstPrompt != "saved preview" || entries[0].FirstPrompt != "actual question" ||
		got.Title != wantTitle || entries[0].Title != wantTitle ||
		got.CreatedAt != 1000 || entries[0].UpdatedAt != 1000 || entries[0].ContextTokens != 12 {
		t.Fatalf("snapshot: %+v, index: %+v", got, entries[0])
	}
}

func TestSessionDiskIDScanSeparatesSnapshotsAndLegacyHistory(t *testing.T) {
	a := &App{sessionsDir: t.TempDir(), historiesDir: t.TempDir()}
	for dir, names := range map[string][]string{
		a.sessionsDir:  {"b.json.gz", "a%20draft.json.gz", "ignored.json"},
		a.historiesDir: {"b.json.gz", "b.json", "a%20draft.json", "%20.json.gz", "broken%XX.json"},
	} {
		for _, name := range names {
			if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		// A directory that looks like a snapshot is not a record.
		if err := os.Mkdir(filepath.Join(dir, "nested.json.gz"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"a draft", "b"}
	if got := a.diskSnapshotSessionIDs(); !slices.Equal(got, want) {
		t.Fatalf("snapshot IDs: %q, want %q", got, want)
	}
	if got := a.diskHistorySessionIDs(); !slices.Equal(got, want) {
		t.Fatalf("history IDs: %q, want %q", got, want)
	}
}

func TestSessionWorkspaceOverrideFollowsIndexWrites(t *testing.T) {
	t.Parallel()
	app := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, app)
	if err := app.SaveSessionIndex(SessionIndexEntry{ID: "s1", Title: "one", Workspace: "/first"}); err != nil {
		t.Fatal(err)
	}
	if override, ok := app.lookupSessionWorkspaceOverride("s1"); !ok || override.workspace != "/first" {
		t.Fatalf("first lookup = %+v, %v; want /first", override, ok)
	}

	// A footer poll right after a save must already see the new workspace: the
	// cache is keyed by what changed the index, not by how long ago it read.
	if err := app.SaveSessionIndex(SessionIndexEntry{ID: "s1", Title: "one", Workspace: "/second", ExtraRoots: []string{"/extra"}}); err != nil {
		t.Fatal(err)
	}
	override, ok := app.lookupSessionWorkspaceOverride("s1")
	if !ok || override.workspace != "/second" || len(override.extraRoots) != 1 || override.extraRoots[0] != "/extra" {
		t.Fatalf("lookup after save = %+v, %v; want /second with /extra", override, ok)
	}
	if _, ok := app.lookupSessionWorkspaceOverride("missing"); ok {
		t.Fatal("an unknown session resolved to an override")
	}
}
