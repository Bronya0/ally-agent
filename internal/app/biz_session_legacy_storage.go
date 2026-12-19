// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

// Legacy snapshot/history formats remain read-only. Ordinary saves migrate a
// session lazily; no startup scan rewrites or removes historical data.
func decodeLegacySessionSnapshot(data []byte) (diskSessionRecord, error) {
	if len(data) > maxSessionSnapshotJSONBytes {
		return diskSessionRecord{}, fmt.Errorf("session snapshot exceeds %d bytes", maxSessionSnapshotJSONBytes)
	}
	var snapshot SessionSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return diskSessionRecord{}, err
	}
	return diskSessionRecord{Snapshot: &snapshot}, nil
}

func (a *App) legacySessionSnapshotPath(id string) string {
	if a.sessionsDir == "" {
		return ""
	}
	return filepath.Join(a.sessionsDir, url.PathEscape(strings.TrimSpace(id))+".json.gz")
}

func (a *App) historyDiskPaths(sessionID string) []string {
	safeName := url.PathEscape(sessionID)
	return []string{
		filepath.Join(a.historiesDir, safeName+".json.gz"),
		filepath.Join(a.historiesDir, safeName+".json"),
	}
}

func (a *App) readLegacySessionHistory(id string) (json.RawMessage, int64) {
	if a.historiesDir == "" {
		return nil, 0
	}
	for i, path := range a.historyDiskPaths(id) {
		data, modified := readLegacyHistoryFile(path, i == 0)
		if len(data) == 0 {
			continue
		}
		var messages []openai.ChatCompletionMessage
		if json.Unmarshal(data, &messages) == nil {
			return data, modified
		}
	}
	return nil, 0
}

func readLegacyHistoryFile(path string, compressed bool) ([]byte, int64) {
	file, err := os.Open(path)
	if err != nil {
		return nil, 0
	}
	defer file.Close()
	var source io.Reader = file
	if compressed {
		reader, err := gzip.NewReader(file)
		if err != nil {
			return nil, 0
		}
		defer reader.Close()
		source = reader
	}
	data, err := io.ReadAll(source)
	if err != nil {
		return nil, 0
	}
	if stat, err := file.Stat(); err == nil {
		return bytesTrimUTF8BOM(data), stat.ModTime().UnixMilli()
	}
	return bytesTrimUTF8BOM(data), 0
}

func (a *App) legacySessionHistoryModTime(id string) int64 {
	if a.historiesDir == "" {
		return 0
	}
	for _, path := range a.historyDiskPaths(id) {
		if stat, err := os.Stat(path); err == nil {
			return stat.ModTime().UnixMilli()
		}
	}
	return 0
}

// Legacy writer is a fixture helper; live writes always target the canonical record.
func writeCompressedHistoryPayload(diskPath string, payload any) error {
	return writeGzipFileAtomic(diskPath, ".history-*.tmp", func(w io.Writer) error {
		return json.NewEncoder(w).Encode(payload)
	})
}

func (a *App) legacySessionHistoryExists(id string) (bool, error) {
	if a.historiesDir == "" {
		return false, nil
	}
	for _, path := range a.historyDiskPaths(id) {
		if _, err := os.Stat(path); err == nil {
			return true, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}
