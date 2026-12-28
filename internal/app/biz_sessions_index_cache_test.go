// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSessionIndexCacheHandsOutCopies(t *testing.T) {
	t.Parallel()
	app := newIsolatedChatTestApp(t)
	if err := app.SaveSessionIndex(SessionIndexEntry{
		ID: "cached", Title: "cached", Workspace: "/w", ExtraRoots: []string{"/x"},
	}); err != nil {
		t.Fatal(err)
	}

	first, err := app.readSessionIndexLocked()
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 {
		t.Fatalf("index has %d entries, want 1", len(first))
	}
	// Callers edit what they read: rename, delete and repair all work on the
	// slice in place, and none of that may reach the cached copy.
	first[0].Title = "edited by caller"
	first[0].ExtraRoots[0] = "/edited-by-caller"
	first = append(first, SessionIndexEntry{ID: "injected"})

	second, err := app.readSessionIndexLocked()
	if err != nil {
		t.Fatal(err)
	}
	if len(second) != 1 {
		t.Fatalf("second read has %d entries, want 1", len(second))
	}
	if second[0].Title != "cached" || second[0].ExtraRoots[0] != "/x" {
		t.Fatalf("caller edit reached the cache: %+v", second[0])
	}
}

func TestSessionIndexFileMatchesCompactJSON(t *testing.T) {
	t.Parallel()
	app := newIsolatedChatTestApp(t)
	for _, entry := range []SessionIndexEntry{
		{ID: "one", Title: "one", Workspace: "/w1", CreatedAt: 10, UpdatedAt: 20},
		{ID: "two", Title: "two", Workspace: "/w2", CreatedAt: 30, UpdatedAt: 40},
	} {
		if err := app.SaveSessionIndex(entry); err != nil {
			t.Fatal(err)
		}
	}

	entries, err := app.readSessionIndexLocked()
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(app.sessionIndexPath())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("index file differs from compact JSON output:\n got %q\nwant %q", got, want)
	}
}

func TestSessionIndexRecoversAfterUnreadableFile(t *testing.T) {
	t.Parallel()
	app := newIsolatedChatTestApp(t)
	path := app.sessionIndexPath()
	if err := os.WriteFile(path, []byte("not json at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := app.readSessionIndexLocked()
	if err != nil {
		t.Fatalf("an unreadable index must degrade, not fail: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("unreadable index returned %d entries, want 0", len(entries))
	}

	// The degraded result must not be remembered: a healthy file written
	// afterwards has to reach the next read.
	if err := os.WriteFile(path, []byte(`[{"id":"back","title":"back","updatedAt":5}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err = app.readSessionIndexLocked()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].ID != "back" {
		t.Fatalf("index after recovery = %+v, want the healthy record", entries)
	}
}

func TestSaveSessionDraftKeepsUnchangedIndex(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	s := SessionSnapshot{ID: "draft", CreatedAt: 10, UpdatedAt: 20, ExtraRoots: []string{"/a"}}
	if err := a.SaveSession(s); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(a.sessionIndexPath())
	if err != nil {
		t.Fatal(err)
	}
	revision := a.sessionIndexRevision
	s.Draft = "updated"
	if err := a.SaveSession(s); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(a.sessionIndexPath())
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || a.sessionIndexRevision == revision {
		t.Fatal("unchanged index was replaced or stale repair was not invalidated")
	}
	record, err := readDiskSessionRecord(a.sessionSnapshotPath(s.ID))
	if err != nil {
		t.Fatal(err)
	}
	saved, err := record.presentation()
	if err != nil || saved.Draft != s.Draft {
		t.Fatalf("draft = %q, err = %v", saved.Draft, err)
	}
	s.ExtraRoots = []string{"/b"}
	if err := a.SaveSession(s); err != nil {
		t.Fatal(err)
	}
	entries, err := a.ListSessionIndex()
	if err != nil || len(entries) != 1 || len(entries[0].ExtraRoots) != 1 || entries[0].ExtraRoots[0] != "/b" {
		t.Fatalf("index = %+v, err = %v", entries, err)
	}
}

func TestSessionIndexReordersEditedEntry(t *testing.T) {
	a := newIsolatedChatTestApp(t)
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

func BenchmarkSessionIndexWrite(b *testing.B) {
	entries := make([]SessionIndexEntry, 2000)
	for i := range entries {
		entries[i] = SessionIndexEntry{ID: fmt.Sprintf("session-%d", i), Title: strings.Repeat("title", 15), Workspace: "D:/workspace/path", FirstPrompt: strings.Repeat("question ", 15), CreatedAt: 1000, UpdatedAt: int64(i + 1000)}
	}
	b.Run("PreviousIndented", func(b *testing.B) {
		path := filepath.Join(b.TempDir(), "index.json")
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetIndent("", "  ")
		b.ReportAllocs()
		for range b.N {
			buf.Reset()
			if err := enc.Encode(entries); err != nil {
				b.Fatal(err)
			}
			if err := writeAtomicBytes(path, bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}), 0600); err != nil {
				b.Fatal(err)
			}
		}
		if stat, err := os.Stat(path); err == nil {
			b.ReportMetric(float64(stat.Size()), "file-B")
		}
	})
	b.Run("Compact", func(b *testing.B) {
		path := filepath.Join(b.TempDir(), "index.json")
		b.ReportAllocs()
		for range b.N {
			if err := writeSessionIndexFile(path, entries); err != nil {
				b.Fatal(err)
			}
		}
		if stat, err := os.Stat(path); err == nil {
			b.ReportMetric(float64(stat.Size()), "file-B")
		}
	})
}
