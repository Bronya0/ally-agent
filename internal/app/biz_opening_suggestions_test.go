// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func saveOpeningFixture(t *testing.T, a *App, root, id string, created int64, rows ...map[string]any) {
	t.Helper()
	s := SessionSnapshot{ID: id, Title: "renamed", Workspace: root, CreatedAt: created, UpdatedAt: 1000 - created, Messages: rows}
	if err := a.SaveSession(s); err != nil {
		t.Fatal(err)
	}
}

func openingUser(text string) map[string]any {
	return map[string]any{"role": "user", "content": text, "attachments": nil}
}

func TestWorkspaceOpeningSuggestionsRanking(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	root := a.config.Workspace
	for i, text := range []string{
		"git  pull", "  git  pull  ", "git  pull", "你好", "你好",
		"查看改动", "查看改动", "A", "A", "B", "B", "only once",
	} {
		created := int64(i + 1)
		if text == "A" || text == "B" {
			created = 10
		}
		saveOpeningFixture(t, a, root, string(rune('a'+i)), created,
			map[string]any{"role": "system", "content": "context"},
			openingUser(text), openingUser("common follow-up"))
	}
	got := a.WorkspaceOpeningSuggestions(t.Context(), root+string(os.PathSeparator)+".")
	if want := []string{"git  pull", "A", "B"}; !slices.Equal(got, want) {
		t.Fatalf("ranking = %q, want %q", got, want)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := a.WorkspaceOpeningSuggestions(ctx, root); len(got) != 0 {
		t.Fatalf("canceled query: %q", got)
	}
}

func TestWorkspaceOpeningSuggestionsRequireExactFirstUserText(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	root := a.config.Workspace
	for _, id := range []string{"1", "2"} {
		saveOpeningFixture(t, a, root, "attachment"+id, 1, map[string]any{
			"role": "user", "content": "see file", "attachments": []any{map[string]any{"name": "demo.png"}},
		}, openingUser("later"))
		saveOpeningFixture(t, a, root, "empty"+id, 1, openingUser("  "), openingUser("later"))
		saveOpeningFixture(t, a, root, "summary"+id, 1, map[string]any{
			"role": "assistant", "content": "summary", "transcriptSummary": true,
		}, openingUser("post compact"))
		saveOpeningFixture(t, a, root, "context"+id, 1, map[string]any{
			"role": "user", "name": requestContextMessageName, "content": "preload",
		})
		saveOpeningFixture(t, a, root, "api"+id, 1, openingUser("automated"))
		if err := a.saveAPIRun("api"+id, apiRunRecord{}); err != nil {
			t.Fatal(err)
		}
		saveOpeningFixture(t, a, root, "multiline"+id, 1, openingUser("two\nlines"))
		saveOpeningFixture(t, a, root, "notice"+id, 1, openingUser(turnNoticePrefix+"run-status] note"))
		saveOpeningFixture(t, a, root, "long"+id, 1, openingUser(strings.Repeat("字", openingPromptRunes+1)))
	}
	if got := a.WorkspaceOpeningSuggestions(t.Context(), root); len(got) != 0 {
		t.Fatalf("unexpected replayable text: %q", got)
	}
}

func TestWorkspaceOpeningSuggestionsExcludeScheduledSessions(t *testing.T) {
	root := t.TempDir()
	entry := SessionIndexEntry{ID: "ordinary", Workspace: root, HasSnapshot: true, FirstPrompt: "inspect"}
	if !eligibleOpeningSession(&entry, root) {
		t.Fatal("an ordinary session with this prompt should be eligible")
	}
	// Check the index filter in memory: a colon cannot be part of a
	// snapshot filename on Windows.
	entry.ID = "scheduled:1"
	if eligibleOpeningSession(&entry, root) {
		t.Fatal("scheduled sessions must not contribute opening suggestions")
	}
}

func TestWorkspaceOpeningSuggestionsDoNotMergeSimilarCommands(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	root := a.config.Workspace
	for i, text := range []string{"git  pull", "git pull", "switch A", "switch a"} {
		saveOpeningFixture(t, a, root, string(rune('a'+i)), 1, openingUser(text), openingUser(text))
	}
	if got := a.WorkspaceOpeningSuggestions(t.Context(), root); len(got) != 0 {
		t.Fatalf("unexpected replayable text: %q", got)
	}
}

func TestWorkspaceOpeningSuggestionsIsolationAndSnapshotIdentity(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	root := a.config.Workspace
	other := filepath.Join(filepath.Dir(root), "other", filepath.Base(root))
	caseVariant := filepath.Join(filepath.Dir(root), "Workspace")
	for id, path := range map[string]string{"a": root, "b": other, "c": caseVariant} {
		saveOpeningFixture(t, a, path, id, 1, openingUser("one per workspace"))
	}
	for _, id := range []string{"1", "2"} {
		saveOpeningFixture(t, a, other, "other"+id, 1, openingUser("other only"))
		saveOpeningFixture(t, a, root, "valid"+id, 1, openingUser("valid"), openingUser(strings.Repeat("x", openingSnapshotBytes+1)))
		saveOpeningFixture(t, a, root, "wrong"+id, 1, openingUser("changed"))
	}
	for _, path := range []string{"", ".", caseVariant} {
		if got := a.WorkspaceOpeningSuggestions(t.Context(), path); len(got) != 0 {
			t.Fatalf("%q leaked suggestions: %q", path, got)
		}
	}
	if got := a.WorkspaceOpeningSuggestions(t.Context(), other); !slices.Equal(got, []string{"other only"}) {
		t.Fatalf("other workspace suggestions: %q", got)
	}
	for _, tc := range []struct{ id, workspace, content string }{
		{"different", root, "changed"}, {"wrong1", other, "changed"}, {"wrong1", root, "different"},
	} {
		s := SessionSnapshot{ID: tc.id, Workspace: tc.workspace, Messages: []map[string]any{openingUser(tc.content)}}
		data, err := marshalSessionSnapshot(s, maxSessionSnapshotJSONBytes)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeCompressedJSONAtomic(a.sessionSnapshotPath("wrong1"), data); err != nil {
			t.Fatal(err)
		}
		if got := a.WorkspaceOpeningSuggestions(t.Context(), root); !slices.Equal(got, []string{"valid"}) {
			t.Fatalf("accepted stale snapshot %+v: %q", tc, got)
		}
	}
	if err := os.Remove(a.sessionSnapshotPath("valid1")); err != nil {
		t.Fatal(err)
	}
	if got := a.WorkspaceOpeningSuggestions(t.Context(), root); len(got) != 0 {
		t.Fatalf("retained stale suggestions: %q", got)
	}
}

func TestWorkspaceOpeningSuggestionsBoundedRead(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	root := a.config.Workspace
	for _, id := range []string{"1", "2"} {
		saveOpeningFixture(t, a, root, id, 1, map[string]any{
			"role": "system", "content": strings.Repeat("x", openingSnapshotBytes+1),
		}, openingUser("beyond header budget"))
	}
	if got := a.WorkspaceOpeningSuggestions(t.Context(), root); len(got) != 0 {
		t.Fatalf("read beyond the snapshot prefix: %q", got)
	}
}

func TestWorkspaceOpeningSuggestionsFromLongUnifiedSessions(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	root := a.config.Workspace
	const prompt = "review  changes"
	for i, id := range []string{"long-unified-one", "long-unified-two"} {
		// Both saved views exceed the suggestion read cap, although their first
		// visible user row is short. Include a small system row as in old snapshots.
		long := strings.Repeat(id+" ", openingSnapshotBytes/len(id)+1)
		if err := a.saveHistory(id, []openai.ChatCompletionMessage{
			{Role: "user", Content: prompt},
			{Role: "assistant", Content: long},
		}); err != nil {
			t.Fatal(err)
		}
		saveOpeningFixture(t, a, root, id, int64(i+1),
			map[string]any{"role": "system", "content": "context"},
			openingUser(prompt), map[string]any{"role": "assistant", "content": long},
			openingUser(strings.Repeat("x", openingSnapshotBytes+1)))
	}
	if got := a.WorkspaceOpeningSuggestions(t.Context(), root); !slices.Equal(got, []string{prompt}) {
		t.Fatalf("long canonical sessions lost the exact opening suggestion: %q", got)
	}
}
