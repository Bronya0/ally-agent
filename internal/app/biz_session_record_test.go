// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestCanonicalSessionLegacyReadAndLazyWrite(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const id, prompt = "legacy-migration", "unique ordinary user message that exceeds the short opening candidate limit"
	oldSnapshot := SessionSnapshot{
		ID: id, Title: "legacy title", Draft: "draft",
		Messages: []map[string]any{{"role": "user", "content": prompt}},
	}
	legacySnapshot := a.legacySessionSnapshotPath(id)
	data, err := json.Marshal(oldSnapshot)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeCompressedJSONAtomic(legacySnapshot, data); err != nil {
		t.Fatal(err)
	}
	legacyHistory := a.historyDiskPaths(id)[0]
	history := []openai.ChatCompletionMessage{{Role: "user", Content: prompt}}
	if err := writeCompressedHistoryPayload(legacyHistory, history); err != nil {
		t.Fatal(err)
	}
	oldUI, err := os.ReadFile(legacySnapshot)
	if err != nil {
		t.Fatal(err)
	}
	oldModel, err := os.ReadFile(legacyHistory)
	if err != nil {
		t.Fatal(err)
	}
	view, err := a.LoadSession(id)
	if err != nil || view.Draft != "draft" || view.Messages[0]["content"] != prompt ||
		!reflect.DeepEqual(a.loadSessionHistoryCopy(id), history) {
		t.Fatalf("old two-file session did not open: %+v (%v)", view, err)
	}
	if _, err := os.Stat(a.sessionSnapshotPath(id)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("opening old session created a canonical file: %v", err)
	}

	view.Draft = "edited draft"
	if err := a.SaveSession(view); err != nil {
		t.Fatal(err)
	}
	record, err := readDiskSessionRecord(a.sessionSnapshotPath(id))
	if err != nil || record.HasHistory || record.Snapshot == nil {
		t.Fatalf("UI-only save copied the legacy provider checkpoint: %+v (%v)", record, err)
	}
	if err := a.ReleaseSession(id); err != nil {
		t.Fatal(err)
	}
	if got := a.loadSessionHistoryCopy(id); !reflect.DeepEqual(got, history) {
		t.Fatalf("UI-only save cut off the fallback: %+v", got)
	}
	if err := a.saveHistory(id, history); err != nil {
		t.Fatal(err)
	}
	record, err = readDiskSessionRecord(a.sessionSnapshotPath(id))
	if err != nil || !record.HasHistory {
		t.Fatalf("model save did not join the UI record: %+v (%v)", record, err)
	}
	combined, err := json.Marshal(record)
	if err != nil || bytes.Count(combined, []byte(prompt)) != 1 {
		t.Fatalf("ordinary prompt should appear once in canonical storage: %s (%v)", combined, err)
	}
	if got, err := a.LoadSession(id); err != nil || got.Draft != view.Draft || got.Messages[0]["content"] != prompt {
		t.Fatalf("canonical record did not restore the UI: %+v (%v)", got, err)
	}
	for path, previous := range map[string][]byte{legacySnapshot: oldUI, legacyHistory: oldModel} {
		if current, err := os.ReadFile(path); err != nil || !bytes.Equal(previous, current) {
			t.Fatalf("legacy bytes changed after save: %v", err)
		}
	}
}

func TestCanonicalSessionSaveOrdersPreserveBothViews(t *testing.T) {
	a := newIsolatedChatTestApp(t)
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
	if _, err := marshalSessionSnapshot(projected, cap); err != nil {
		t.Fatalf("fixture must fit only in projected form: %v", err)
	}
	for _, history := range []json.RawMessage{payload, nil} {
		record := diskSessionRecord{History: history}
		if err := record.setPresentationWithLimit(snapshot, cap); err == nil || record.Snapshot != nil {
			t.Fatalf("oversized logical snapshot should be rejected before publishing; err=%v", err)
		}
	}
}

func TestDeleteMigratedSessionKeepsCanonicalWhenLegacyCannotBeRemoved(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	const id = "blocked-legacy-delete"
	if err := a.SaveSession(SessionSnapshot{ID: id, Draft: "latest draft"}); err != nil {
		t.Fatal(err)
	}
	path := a.sessionSnapshotPath(id)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	legacy := a.legacySessionSnapshotPath(id)
	if err := os.MkdirAll(legacy, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "occupied"), []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.deleteSessionRecords(id); err == nil {
		t.Fatal("expected legacy cleanup to fail")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("failed cleanup changed canonical record: %v", err)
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

func BenchmarkSessionPromptRead(b *testing.B) {
	var snapshot SessionSnapshot
	snapshot.ID = "prompt-bench"
	var history []openai.ChatCompletionMessage
	for i := range 100 {
		ask := fmt.Sprintf("prompt %d", i)
		answer := fmt.Sprintf("answer %d", i)
		output := strings.Repeat("tool output ", 2000)
		snapshot.Messages = append(snapshot.Messages, map[string]any{"role": "user", "content": ask}, map[string]any{"role": "tool_call", "args": "{}", "result": map[string]any{"ok": true, "summary": "done", "files": []any{map[string]any{"path": "a.go", "lineCount": 12}}}}, map[string]any{"role": "assistant", "content": answer})
		history = append(history, openai.ChatCompletionMessage{Role: "user", Content: ask}, openai.ChatCompletionMessage{Role: "tool", Content: output}, openai.ChatCompletionMessage{Role: "assistant", Content: answer})
	}
	payload, err := json.Marshal(history)
	if err != nil {
		b.Fatal(err)
	}
	projected := projectSessionSnapshotForStorage(snapshot, payload)
	path := filepath.Join(b.TempDir(), "record.json.gz")
	if err := writeDiskSessionRecord(path, diskSessionRecord{Version: sessionRecordVersion, Snapshot: &projected, History: payload}); err != nil {
		b.Fatal(err)
	}
	b.Run("FullSession", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			record, err := readDiskSessionRecord(path)
			if err != nil {
				b.Fatal(err)
			}
			got, err := record.presentation()
			if err != nil || len(got.Messages) != 300 {
				b.Fatal(err)
			}
		}
	})
	b.Run("PromptsOnly", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			got, err := readDiskSessionPrompts(path, 200)
			if err != nil || len(got) != 100 {
				b.Fatal(err)
			}
		}
	})
}
