// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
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
