// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestSessionStorageWritersKeepWireShapesAndPriorData(t *testing.T) {
	root := filepath.Join(t.TempDir(), "storage")
	history := filepath.Join(root, "history.json.gz")
	payload := map[string]string{"text": "hello"}
	if err := writeCompressedHistoryPayload(history, payload); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("history must not create missing storage: %v", err)
	}
	snapshot := filepath.Join(root, "snapshot.json.gz")
	const json = "{\"text\":\"hello\"}"
	if err := writeCompressedJSONAtomic(snapshot, []byte(json)); err != nil {
		t.Fatal(err)
	}
	if err := writeCompressedHistoryPayload(history, payload); err != nil {
		t.Fatal(err)
	}
	if err := writeCompressedHistoryPayload(history, func() {}); err == nil {
		t.Fatal("invalid payload was accepted")
	}
	for path, want := range map[string]string{snapshot: json, history: json + "\n"} {
		if got := readStorageGzip(t, path); got != want {
			t.Fatalf("%s: got %q, want %q", filepath.Base(path), got, want)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 2 {
		t.Fatalf("failed write left temporary files: %v, %v", entries, err)
	}
}

func readStorageGzip(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
