// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestSQLiteMigratesSeparateLegacyUIAndHistory(t *testing.T) {
	a := newMigrationLayoutTestApp(t)
	const id, prompt = "legacy-migration", "unique ordinary user message that exceeds the short opening candidate limit"
	snap := SessionSnapshot{ID: id, Workspace: a.config.Workspace, Title: "legacy title", Draft: "draft", Messages: []map[string]any{{"role": "user", "content": prompt}}}
	legacySnapshot := a.legacySessionSnapshotPath(id)
	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeCompressedJSONAtomic(legacySnapshot, data); err != nil {
		t.Fatal(err)
	}
	legacyHistory := a.historyDiskPaths(id)[0]
	history := []openai.ChatCompletionMessage{{Role: "user", Content: prompt}, {Role: "assistant", Content: "answer"}}
	if err := writeCompressedHistoryPayload(legacyHistory, history); err != nil {
		t.Fatal(err)
	}
	initTestSessionDatabase(t, a)
	view, err := a.LoadSession(id)
	if err != nil || view.Draft != snap.Draft || view.Title != snap.Title || len(view.Messages) != 1 || view.Messages[0]["content"] != prompt || !reflect.DeepEqual(a.loadSessionHistoryCopy(id), history) {
		t.Fatal("legacy UI/model lost", err)
	}
	for _, path := range []string{legacySnapshot, legacyHistory} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("source survived", path, err)
		}
	}
}

func TestSessionDatabaseSaveOrdersPreserveBothViews(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	const id, text = "both-views", "current user input"
	for i := 0; i < 4; i++ {
		snapshot := SessionSnapshot{
			ID: id, Title: "new title", Draft: "draft survives",
			Messages: []map[string]any{{"role": "user", "content": text}},
		}
		history := []openai.ChatCompletionMessage{{Role: "user", Content: text}}
		done := make(chan error, 2)
		go func() { done <- a.SaveSession(snapshot) }()
		go func() { done <- a.saveHistory(id, history) }()
		for range 2 {
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		}
		if err := a.ReleaseSession(id); err != nil {
			t.Fatal(err)
		}
		view, err := a.LoadSession(id)
		if err != nil || view.Draft != snapshot.Draft || view.Title != snapshot.Title ||
			len(view.Messages) != 1 || view.Messages[0]["content"] != text {
			t.Fatalf("lost the UI save: %+v (%v)", view, err)
		}
		if got := a.loadSessionHistoryCopy(id); !reflect.DeepEqual(got, history) {
			t.Fatalf("lost the model checkpoint: %+v", got)
		}
	}
}

func TestCanonicalSessionSnapshotLimitIsIndependentOfHistoryRefs(t *testing.T) {
	text := strings.Repeat("ordinary long history ", 80)
	payload, err := json.Marshal([]openai.ChatCompletionMessage{{Role: "user", Content: text}})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := SessionSnapshot{ID: "limit", Messages: []map[string]any{{"role": "user", "content": text}}}
	const cap = 1024
	projected := projectSessionSnapshotForStorage(snapshot, payload)
	if err := checkSessionSnapshotSize(projected, cap); err != nil {
		t.Fatalf("fixture must fit only in projected form: %v", err)
	}
	for _, history := range []json.RawMessage{payload, nil} {
		record := diskSessionRecord{History: history}
		if err := record.setPresentationWithLimit(snapshot, cap); err == nil || record.Snapshot != nil {
			t.Fatalf("oversized logical snapshot should be rejected before publishing; err=%v", err)
		}
	}
}

func TestLoadSessionPromptsMatchesVisibleInputs(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const id = "visible-inputs"
	prompt := "actual question"
	history, err := json.Marshal([]openai.ChatCompletionMessage{
		{Role: "user", Content: buildAttachmentTextContext(prompt, []AttachmentInput{{Name: "example.txt", Type: "text/plain", Kind: "file"}})},
		{Role: "assistant", Content: "First reply"},
		encodeFastCompactHistory([]fastCompactEntry{{Role: "user", Content: "Earlier question"}}),
	})
	if err != nil {
		t.Fatal(err)
	}
	snapshot := SessionSnapshot{ID: id, Messages: []map[string]any{
		{"role": "user", "content": prompt},
		{"role": "assistant", "content": "First reply"},
		{"role": "user", "content": "Earlier question"},
		{"role": "tool_call", "result": map[string]any{"output": "large response"}},
		{"role": "user", "content": "  \n"},
		{"role": "user", "content": "Not yet admitted"},
	}}
	projected := projectSessionSnapshotForStorage(snapshot, history)
	if projected.Messages[0][sessionHistoryTextRef] == nil || projected.Messages[2][sessionHistoryTextRef] == nil {
		t.Fatalf("fixture must exercise history refs: %+v", projected.Messages)
	}
	// Verify canonical references, including attachment-text and compacted
	// history, not just snapshots where all text happens to be inline.
	if err := writeDiskSessionRecord(a.sessionSnapshotPath(id), diskSessionRecord{Version: sessionRecordVersion, Snapshot: &projected, History: history}); err != nil {
		t.Fatal(err)
	}
	want := []string{prompt, "Earlier question", "Not yet admitted"}
	if got, err := a.LoadSessionPrompts(id, 200); err != nil || !slices.Equal(got, want) {
		t.Fatalf("canonical prompts %q; %v", got, err)
	}
	if got, err := a.LoadSessionPrompts(id, 2); err != nil || !slices.Equal(got, want[1:]) {
		t.Fatalf("bounded prompts %q; %v", got, err)
	}
	snapshot.ID = "legacy-prompts"
	data, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := a.legacySessionSnapshotPath(snapshot.ID)
	if err := writeCompressedJSONAtomic(legacyPath, data); err != nil {
		t.Fatal(err)
	}
	if got, err := readDiskSessionPrompts(legacyPath, 200); err != nil || !slices.Equal(got, want) {
		t.Fatalf("projected legacy prompts %q; %v", got, err)
	}
	if got, err := a.LoadSessionPrompts(snapshot.ID, 200); err != nil || !slices.Equal(got, want) {
		t.Fatalf("legacy prompts %q; %v", got, err)
	}
	if _, err := os.Stat(a.sessionSnapshotPath(snapshot.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("input recall migrated a legacy record")
	}
}

// Compare against full LoadSession for malformed legacy fields and canonical
// refs. Odd historical field types fall back instead of losing visible inputs.
func TestLoadSessionPromptsCompatibility(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const id = "compat-input"
	for _, fixture := range []string{
		`{"storageVersion":1,"snapshot":{"messages":[{"Role":"user","content":"not visible"},{"role":"user","Content":"not visible"},{"role":"user","content":"valid"}]}}`,
		`{"storageVersion":1,"snapshot":{"messages":[{"role":"user","_allyHistoryTextV1":1.5,"content":"fallback"},{"role":"user","content":["not text"]},{"role":"user","content":"valid"}]},"history":[{"role":"user","content":"ignored reference"}]}`,
		`{"storageVersion":1,"snapshot":{"messages":[{"role":"user","_allyHistoryTextV1":2,"content":"fallback"},{"role":"user","_allyHistoryTextV1":99,"content":"retained"},{"role":"user","_allyHistoryTextV1":1}]},"history":[{"role":"user","content":"valid"},{"role":"assistant","content":"not user"}]}`,
		`{"storageVersion":1,"snapshot":{},"history":[{"role":"user","content":"not visible without snapshot row"}]}`,
	} {
		if err := writeCompressedJSONAtomic(a.sessionSnapshotPath(id), []byte(fixture)); err != nil {
			t.Fatal(err)
		}
		full, err := a.LoadSession(id)
		if err != nil {
			t.Fatal(err)
		}
		var want []string
		for _, row := range full.Messages {
			if text, ok := row["content"].(string); ok && row["role"] == "user" && strings.TrimSpace(text) != "" {
				want = append(want, text)
			}
		}
		got, err := a.LoadSessionPrompts(id, 200)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("compat prompts got %q, want %q, err=%v", got, want, err)
		}
	}
}

func TestLoadSessionPromptsHistoryOnlyFallback(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const id = "history-only-input"
	if err := a.saveHistory(id, []openai.ChatCompletionMessage{{Role: "user", Content: "real user question"}, {Role: "assistant", Content: "answer"}}); err != nil {
		t.Fatal(err)
	}
	got, err := a.LoadSessionPrompts(id, 2)
	if err != nil || !slices.Equal(got, []string{"real user question"}) {
		t.Fatalf("history-only prompts %q; %v", got, err)
	}
}
