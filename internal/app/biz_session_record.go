// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	sessionRecordVersion = 1
	// The presentation snapshot keeps its old individual limit. Model-only
	// data had no explicit limit; cap the combined decoded container well
	// above ordinary histories and reject oversized writes without truncation.
	maxSessionRecordJSONBytes = 128 << 20
)

// One atomically replaced record per session. History is the original model
// checkpoint format, not a UI transcript; absent and valid empty differ.
type diskSessionRecord struct {
	Version          int              `json:"storageVersion"`
	HasHistory       bool             `json:"hasHistory"`
	HistoryUpdatedAt int64            `json:"historyUpdatedAt"`
	Snapshot         *SessionSnapshot `json:"snapshot,omitempty"`
	History          json.RawMessage  `json:"history,omitempty"`
}

// readDiskSessionHeader reads only the fixed, leading metadata. Untagged
// legacy snapshots return version zero without decoding transcript rows.
func readDiskSessionHeader(path string) (diskSessionRecord, error) {
	if path == "" {
		return diskSessionRecord{}, os.ErrNotExist
	}
	file, err := os.Open(path)
	if err != nil {
		return diskSessionRecord{}, err
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		return diskSessionRecord{}, err
	}
	defer reader.Close()
	d := json.NewDecoder(io.LimitReader(reader, 4<<10))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return diskSessionRecord{}, errors.New("invalid session record header")
	}
	if !d.More() {
		return diskSessionRecord{}, nil
	}
	key, err := d.Token()
	if err != nil || key != "storageVersion" {
		return diskSessionRecord{}, err
	}
	var record diskSessionRecord
	if err := d.Decode(&record.Version); err != nil {
		return diskSessionRecord{}, err
	}
	if record.Version != sessionRecordVersion {
		return diskSessionRecord{}, fmt.Errorf("unsupported session record version %d", record.Version)
	}
	if err := readSessionHeaderField(d, "hasHistory", &record.HasHistory); err != nil {
		return diskSessionRecord{}, err
	}
	if err := readSessionHeaderField(d, "historyUpdatedAt", &record.HistoryUpdatedAt); err != nil {
		return diskSessionRecord{}, err
	}
	return record, nil
}

func readSessionHeaderField(d *json.Decoder, name string, value any) error {
	key, err := d.Token()
	if err != nil {
		return err
	}
	if key != name {
		return fmt.Errorf("missing session record field %s", name)
	}
	return d.Decode(value)
}

func readDiskSessionJSON(path string) ([]byte, error) {
	if path == "" {
		return nil, os.ErrNotExist
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	var data []byte
	if hint := gzipUncompressedSizeHint(file); hint > 0 {
		buf := bytes.NewBuffer(make([]byte, 0, hint+1))
		if _, err := buf.ReadFrom(io.LimitReader(reader, maxSessionRecordJSONBytes+1)); err != nil {
			return nil, err
		}
		data = buf.Bytes()
	} else if data, err = io.ReadAll(io.LimitReader(reader, maxSessionRecordJSONBytes+1)); err != nil {
		return nil, err
	}
	if len(data) > maxSessionRecordJSONBytes {
		return nil, fmt.Errorf("session record exceeds %d bytes", maxSessionRecordJSONBytes)
	}
	return data, nil
}

func readDiskSessionRecord(path string) (diskSessionRecord, error) {
	data, err := readDiskSessionJSON(path)
	if err != nil {
		return diskSessionRecord{}, err
	}
	return decodeDiskSessionRecord(data)
}

// Input recall needs only visible user prompts, not tool receipts, detached
// subagents, image restoration, or a complete presentation snapshot.
// Version 1 shares user/assistant texts with the provider history, so restore
// references using the same text table as the full presentation loader.
type sessionPromptRow struct {
	Role    string `json:"role,case:strict"`
	Content string `json:"content,case:strict"`
	Ref     int    `json:"_allyHistoryTextV1,case:strict"`
}

type sessionPromptSnapshot struct {
	Messages []sessionPromptRow `json:"messages"`
}

func readDiskSessionPrompts(path string, limit int) ([]string, error) {
	data, err := readDiskSessionJSON(path)
	if err != nil {
		return nil, err
	}
	// Use the existing size-hinted, bounded inflate buffer. Decode only the
	// prompt fields; never build transcript maps or restore media.

	var record struct {
		Version               *int                   `json:"storageVersion"`
		Snapshot              *sessionPromptSnapshot `json:"snapshot"`
		History               json.RawMessage        `json:"history"`
		sessionPromptSnapshot                        // untagged legacy snapshot
	}
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, err
	}
	rows := record.Messages
	if record.Version != nil {
		if *record.Version != sessionRecordVersion {
			return nil, fmt.Errorf("unsupported session record version %d", *record.Version)
		}
		if record.Snapshot == nil {
			return nil, errors.New("session record is missing snapshot")
		}
		rows = record.Snapshot.Messages
	} else if len(data) > maxSessionSnapshotJSONBytes {
		return nil, fmt.Errorf("session snapshot exceeds %d bytes", maxSessionSnapshotJSONBytes)
	}
	var texts []sessionSharedText
	loadedTexts := false
	prompts := make([]string, 0, min(len(rows), limit))
	for i := len(rows) - 1; i >= 0 && len(prompts) < limit; i-- {
		row := rows[i]
		if row.Role != "user" {
			continue
		}
		content := row.Content
		if record.Version != nil && row.Ref > 0 {
			if !loadedTexts {
				texts = sessionSharedTexts(record.History)
				loadedTexts = true
			}
			if row.Ref <= len(texts) && texts[row.Ref-1].role == row.Role {
				content = texts[row.Ref-1].text
			}
		}
		if strings.TrimSpace(content) != "" {
			prompts = append(prompts, content)
		}
	}
	slices.Reverse(prompts)
	return prompts, nil
}

func decodeDiskSessionRecord(data []byte) (diskSessionRecord, error) {
	var marker struct {
		Version *int `json:"storageVersion"`
	}
	if err := json.Unmarshal(data, &marker); err != nil {
		return diskSessionRecord{}, err
	}
	if marker.Version == nil {
		return decodeLegacySessionSnapshot(data)
	}
	if *marker.Version != sessionRecordVersion {
		return diskSessionRecord{}, fmt.Errorf("unsupported session record version %d", *marker.Version)
	}
	var record diskSessionRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return diskSessionRecord{}, err
	}
	if record.Snapshot == nil && len(record.History) == 0 {
		return diskSessionRecord{}, errors.New("session record is missing snapshot and history")
	}
	return record, nil
}

func (record diskSessionRecord) presentation() (SessionSnapshot, error) {
	if record.Snapshot == nil {
		return SessionSnapshot{}, os.ErrNotExist
	}
	if record.Version == 0 {
		return *record.Snapshot, nil
	}
	return restoreSessionSnapshotFromStorage(*record.Snapshot, record.History), nil
}

func (a *App) readSessionRecord(id string) (diskSessionRecord, error) {
	if a.sessionDB != nil {
		return a.sessionDB.readRecord(id)
	}
	record, err := readDiskSessionRecord(a.sessionSnapshotPath(id))
	if !errors.Is(err, os.ErrNotExist) {
		return record, err
	}
	return readDiskSessionRecord(a.legacySessionSnapshotPath(id))
}

func (a *App) readSessionSnapshot(id string) (SessionSnapshot, error) {
	var record diskSessionRecord
	var err error
	if a.sessionDB != nil {
		record, err = a.sessionDB.readRecord(id, databasePresentation)
	} else {
		record, err = a.readSessionRecord(id)
	}
	if err != nil {
		return SessionSnapshot{}, err
	}
	return record.presentation()
}

// Caller holds the session record lock. Never copy the old provider payload into a
// presentation-only save: old histories may use obsolete projection rules.
// They stay readable until a normal model checkpoint supplies new data.
func (a *App) loadSessionRecordForSave(id string) (diskSessionRecord, error) {
	record, err := a.readSessionRecord(id)
	if errors.Is(err, os.ErrNotExist) {
		return diskSessionRecord{}, nil
	}
	return record, err
}

func (record *diskSessionRecord) setPresentation(snapshot SessionSnapshot) error {
	return record.setPresentationWithLimit(snapshot, maxSessionSnapshotJSONBytes)
}

func (record *diskSessionRecord) setPresentationWithLimit(snapshot SessionSnapshot, maxBytes int) error {
	history := sessionHistoryMessages(record.History)
	texts := sessionSharedTextsFromMessages(history)
	projected := projectSessionSnapshotWithTexts(projectArchivedToolRows(snapshot, history), texts)
	// An allowed UI snapshot must still fit after compaction replaces or
	// removes model history. Cap logical rows, not just their current refs.
	// Validate after stale tool bodies have been discarded by projection.
	logical := restoreSessionSnapshotWithTexts(projected, func() []sessionSharedText { return texts })
	if err := checkSessionSnapshotSize(logical, maxBytes); err != nil {
		return err
	}
	record.Version = sessionRecordVersion
	record.Snapshot = &projected
	return nil
}

func marshalDiskSessionRecord(record diskSessionRecord) ([]byte, error) {
	record.HasHistory = len(record.History) != 0
	data, err := json.Marshal(record)
	if err == nil && len(data) > maxSessionRecordJSONBytes {
		return nil, fmt.Errorf("session record exceeds %d bytes", maxSessionRecordJSONBytes)
	}
	return data, err
}

func writeDiskSessionRecord(path string, record diskSessionRecord) error {
	data, err := marshalDiskSessionRecord(record)
	if err != nil {
		return err
	}
	return writeCompressedJSONAtomic(path, data)
}

func (a *App) sessionHistoryModTime(id string) time.Time {
	if a.sessionDB != nil {
		return a.sessionDB.historyModTime(id)
	}
	record, err := readDiskSessionHeader(a.sessionSnapshotPath(id))
	if err == nil && record.HasHistory {
		if record.HistoryUpdatedAt > 0 {
			return time.UnixMilli(record.HistoryUpdatedAt)
		}
		return time.Time{}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return time.Time{}
	}
	if ms := a.legacySessionHistoryModTime(id); ms > 0 {
		return time.UnixMilli(ms)
	}
	return time.Time{}
}

// Errors conservatively count as possible history for draft/handoff guards.
func (a *App) storedSessionHistoryExists(id string) (bool, error) {
	if a.sessionDB != nil {
		r, ok := a.sessionDB.route(id)
		return ok && r.hasHistory, nil
	}
	record, err := readDiskSessionHeader(a.sessionSnapshotPath(id))
	if err == nil && record.HasHistory {
		return true, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	return a.legacySessionHistoryExists(id)
}
