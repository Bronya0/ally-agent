// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"iter"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"ally-dev/internal/tools/pathutil"

	openai "github.com/sashabaranov/go-openai"
)

const (
	maxSessionSnapshotJSONBytes = 16 * 1024 * 1024
	maxSessionIndexTitleChars   = 160
	// SessionIndexEntry.FirstPrompt is a short list preview, not
	// conversation content. Clamp it wherever an entry is normalized so a
	// giant first prompt cannot bloat the index across rewrites.
	maxSessionIndexFirstPromptChars = 160
)

// SessionIndexEntry is the small, frontend-facing metadata record stored in
// sessions/index.json. Conversation messages are intentionally kept in the
// per-session snapshot file and are loaded only when the user selects a
// session.
type SessionIndexEntry struct {
	ID            string   `json:"id"`
	Title         string   `json:"title"`
	FirstPrompt   string   `json:"firstPrompt,omitempty"`
	Workspace     string   `json:"workspace"`
	ExtraRoots    []string `json:"extraRoots,omitempty"`
	CreatedAt     int64    `json:"createdAt"`
	UpdatedAt     int64    `json:"updatedAt"`
	MessageCount  int      `json:"messageCount"`
	ContextTokens int      `json:"contextTokens,omitempty"`
	HasSnapshot   bool     `json:"hasSnapshot"`
}

// SessionSnapshot is the UI conversation snapshot stored in a local file.
// Messages use map values because the frontend attaches display-only fields
// to tool cards and generated media that are not part of the model history
// protocol.
type SessionSnapshot struct {
	ToolMode      string           `json:"toolMode,omitempty"`
	ToolOverrides map[string]bool  `json:"toolOverrides,omitempty"`
	Draft         string           `json:"draft,omitempty"`
	ID            string           `json:"id"`
	Title         string           `json:"title"`
	FirstPrompt   string           `json:"firstPrompt,omitempty"`
	Workspace     string           `json:"workspace"`
	ExtraRoots    []string         `json:"extraRoots,omitempty"`
	CreatedAt     int64            `json:"createdAt"`
	UpdatedAt     int64            `json:"updatedAt"`
	ContextTokens int              `json:"contextTokens,omitempty"`
	HasSnapshot   bool             `json:"hasSnapshot"`
	Messages      []map[string]any `json:"messages"`
	// Display-only child reports detached from the transcript by compaction.
	DetachedSubagents []map[string]any `json:"detachedSubagents,omitempty"`
}

// ListSessionIndex is the startup fast path: no directory scans or snapshot
// decompression. Runtime maintenance repairs orphaned/legacy records later.
func (a *App) ListSessionIndex() ([]SessionIndexEntry, error) {
	entries, _, err := a.SessionIndexSnapshot()
	return entries, err
}

// SessionIndexSnapshot includes a revision so concurrent desktop writers
// cannot publish an older list after a newer one.
func (a *App) SessionIndexSnapshot() ([]SessionIndexEntry, uint64, error) {
	if err := a.ensureInitialized(); err != nil {
		return nil, 0, err
	}
	if a.sessionDB != nil {
		entries, revision := a.sessionDB.list()
		return entries, revision, nil
	}
	a.sessionIndexMu.Lock()
	defer a.sessionIndexMu.Unlock()
	entries, err := a.readSessionIndexLocked()
	return entries, a.sessionIndexRevision, err
}

// ListSessions retains the explicit recovery path for API/manual callers.
func (a *App) ListSessions() ([]SessionIndexEntry, error) {
	return a.repairSessionIndex(context.Background())
}

func (a *App) repairSessionIndex(ctx context.Context) ([]SessionIndexEntry, error) {
	if err := a.ensureInitialized(); err != nil {
		return nil, err
	}
	if a.sessionDB != nil {
		return a.ListSessionIndex()
	}
	if a.sessionsDir == "" {
		return []SessionIndexEntry{}, nil
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		a.sessionIndexMu.Lock()
		entries, err := a.readSessionIndexLocked()
		revision := a.sessionIndexRevision
		a.sessionIndexMu.Unlock()
		if err != nil {
			return nil, err
		}
		entries, changed, err := a.reconcileSessionEntries(ctx, entries)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		committed, err := a.commitSessionIndexRepair(revision, entries, changed)
		if err != nil || committed {
			if err == nil && changed {
				a.emit("sessions:index-repaired", nil)
			}
			return entries, err
		}
		// A user edited/deleted a session during the disk scan. Re-read the latest
		// index rather than overwriting it with stale repair results.
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (a *App) commitSessionIndexRepair(revision uint64, entries []SessionIndexEntry, changed bool) (bool, error) {
	a.sessionIndexMu.Lock()
	defer a.sessionIndexMu.Unlock()
	if revision != a.sessionIndexRevision || a.sessionIndexPending != 0 {
		return false, nil
	}
	if changed {
		// Cache an independent copy of the complete normalized list.
		return true, a.writeNormalizedSessionIndexLocked(cloneSessionIndexEntries(entries))
	}
	return true, nil
}

// A fork, rename or deletion can change files before publishing its index
// transaction, and may roll them back on error. Reject repair scans spanning
// that window without holding the index mutex over record IO.
func (a *App) beginSessionIndexMutation() func() {
	a.sessionIndexMu.Lock()
	a.sessionIndexPending++
	a.bumpSessionIndexRevisionLocked()
	a.sessionIndexMu.Unlock()
	return func() {
		a.sessionIndexMu.Lock()
		a.sessionIndexPending--
		a.bumpSessionIndexRevisionLocked()
		a.sessionIndexMu.Unlock()
	}
}

func (a *App) bumpSessionIndexRevisionLocked() {
	a.sessionIndexRevision++
	if cache := a.sessionIndexCache; cache != nil && cache.revision == a.sessionIndexRevision-1 {
		cache.revision = a.sessionIndexRevision
	}
}

// All expensive discovery/decompression runs without sessionIndexMu. The commit
// checks its input revision before publishing, including concurrent deletions.
func (a *App) reconcileSessionEntries(ctx context.Context, entries []SessionIndexEntry) ([]SessionIndexEntry, bool, error) {
	changed := false
	known := make(map[string]struct{}, len(entries))
	entryIndexes := make(map[string]int, len(entries))
	for index, entry := range entries {
		known[entry.ID] = struct{}{}
		entryIndexes[entry.ID] = index
	}

	for _, sessionID := range a.diskSnapshotSessionIDs() {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if index, exists := entryIndexes[sessionID]; exists {
			if !entries[index].HasSnapshot {
				if record, err := a.readSessionRecord(sessionID); err == nil && record.Snapshot != nil {
					entries[index].HasSnapshot = true
					changed = true
				}
			}
			continue
		}
		entry := a.snapshotIndexEntry(sessionID)
		entries = append(entries, entry)
		known[sessionID] = struct{}{}
		entryIndexes[sessionID] = len(entries) - 1
		changed = true
	}

	for _, sessionID := range a.diskHistorySessionIDs() {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if _, exists := known[sessionID]; exists {
			continue
		}
		entry := a.legacySessionIndexEntry(sessionID)
		if entry.ID == "" {
			continue
		}
		entries = append(entries, entry)
		known[sessionID] = struct{}{}
		changed = true
	}

	// Backfill metadata created before firstPrompt was added. This runs only
	// while the field is missing and persists the result for later fast opens.
	for index := range entries {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		entry := &entries[index]
		if entry.FirstPrompt != "" {
			continue
		}
		if entry.HasSnapshot {
			snapshot, snapshotErr := a.readSessionSnapshot(entry.ID)
			if snapshotErr != nil {
				continue
			}
			enriched := sessionIndexEntryFromSnapshot(snapshot)
			if enriched.FirstPrompt != "" {
				entry.FirstPrompt = enriched.FirstPrompt
				changed = true
			}
			if entry.MessageCount <= 0 && enriched.MessageCount > 0 {
				entry.MessageCount = enriched.MessageCount
				changed = true
			}
			if entry.ContextTokens <= 0 && enriched.ContextTokens > 0 {
				entry.ContextTokens = enriched.ContextTokens
				changed = true
			}
			if entry.Workspace == "" && enriched.Workspace != "" {
				entry.Workspace = enriched.Workspace
				changed = true
			}
			continue
		}
		history, _ := a.readHistoryFromDisk(entry.ID)
		firstPrompt := firstPromptFromHistory(history)
		if firstPrompt == "" {
			continue
		}
		entry.FirstPrompt = firstPrompt
		if entry.ContextTokens <= 0 {
			entry.ContextTokens = estimateTokensFromMessages(history)
		}
		changed = true
	}

	return normalizeSessionIndexEntries(entries), changed, nil
}

// Keep host-generated notices out of the visible transcript so that
// transcript recovery and user-turn deletion use the same visible ordinals.
func isTranscriptContext(m openai.ChatCompletionMessage) bool {
	return m.Role == noticeRole || isRequestPrefixMessage(m) || isImageInjectionMessage(&m)
}

func isCancelledTurnMarker(m openai.ChatCompletionMessage) bool {
	return m.Role == noticeRole && m.Content == cancelledTurnMarker().Content
}

// LoadSession loads exactly one session snapshot from disk. Legacy model
// history files are converted to a minimal display snapshot on demand.
func (a *App) LoadSession(sessionID string) (SessionSnapshot, error) {
	if err := a.ensureInitialized(); err != nil {
		return SessionSnapshot{}, err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return SessionSnapshot{}, errors.New("session id is required")
	}

	defer a.sessionRecordsMu.lock(sessionID)()
	return a.loadSessionLocked(sessionID)
}

// LoadSessionPrompts returns the newest visible user inputs, in transcript
// order. Use the reduced disk projection for ordinary records and keep the
// existing recovery path for history-only records and odd field types.
func (a *App) LoadSessionPrompts(sessionID string, limit int) ([]string, error) {
	if err := a.ensureInitialized(); err != nil {
		return nil, err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, errors.New("session id is required")
	}
	limit = min(max(limit, 0), 200)
	if limit == 0 {
		return nil, nil
	}
	defer a.sessionRecordsMu.lock(sessionID)()
	if a.sessionDB != nil {
		return a.sessionDB.prompts(sessionID, limit)
	}
	if path := a.sessionSnapshotPath(sessionID); path != "" {
		prompts, err := readDiskSessionPrompts(path, limit)
		if errors.Is(err, os.ErrNotExist) {
			prompts, err = readDiskSessionPrompts(a.legacySessionSnapshotPath(sessionID), limit)
		}
		if err == nil {
			return prompts, nil
		}
	}
	// Compatibility: LoadSession has the complete historical recovery and
	// validation rules. Do not risk losing inputs from older records.
	snapshot, err := a.loadSessionLocked(sessionID)
	if err != nil {
		return nil, err
	}
	prompts := make([]string, 0, min(len(snapshot.Messages), limit))
	for i := len(snapshot.Messages) - 1; i >= 0 && len(prompts) < limit; i-- {
		row := snapshot.Messages[i]
		text, _ := row["content"].(string)
		if row["role"] == "user" && strings.TrimSpace(text) != "" {
			prompts = append(prompts, text)
		}
	}
	slices.Reverse(prompts)
	return prompts, nil
}

func (a *App) loadSessionLocked(sessionID string) (SessionSnapshot, error) {
	if path := a.sessionSnapshotPath(sessionID); path != "" {
		if snapshot, err := a.readSessionSnapshot(sessionID); err == nil {
			snapshot.HasSnapshot = true
			// Ordinary sessions keep the snapshot-only fast path. Model history
			// is needed for recovery only when this session has saved images.
			if _, imageErr := os.Stat(filepath.Join(a.imagesDir(), imageSessionKey(sessionID))); imageErr == nil {
				a.restoreGeneratedImageAttachments(&snapshot, a.loadSessionHistoryCopy(sessionID))
			}
			return normalizeSessionSnapshot(snapshot, sessionID), nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return SessionSnapshot{}, err
		}
	}

	history := a.loadSessionHistoryCopy(sessionID)
	// Recovery only needs one row, not the full index.
	entry, found, _ := a.sessionIndexEntry(sessionID)
	if len(history) == 0 {
		if found {
			return SessionSnapshot{
				ID:          entry.ID,
				Title:       entry.Title,
				Workspace:   entry.Workspace,
				ExtraRoots:  cloneStringSlice(entry.ExtraRoots),
				CreatedAt:   entry.CreatedAt,
				UpdatedAt:   entry.UpdatedAt,
				HasSnapshot: entry.HasSnapshot,
				Messages:    []map[string]any{},
			}, nil
		}
		// A failed lookup must not keep a negative history cache entry per ID.
		a.mu.Lock()
		if state := a.historyCacheStates[sessionID]; state != nil && state.revision == 0 && state.loading == nil && len(a.histories[sessionID]) == 0 && a.activeRunForSession(sessionID) == "" {
			delete(a.historyCacheStates, sessionID)
			delete(a.histories, sessionID)
		}
		a.mu.Unlock()
		return SessionSnapshot{}, os.ErrNotExist
	}
	snapshot := legacySessionSnapshot(sessionID, history)
	a.restoreGeneratedImageAttachments(&snapshot, history)
	if found {
		snapshot.Title = entry.Title
		snapshot.Workspace = entry.Workspace
		snapshot.ExtraRoots = entry.ExtraRoots // normalizeSessionSnapshot clones them below
		if entry.CreatedAt > 0 {
			snapshot.CreatedAt = entry.CreatedAt
		}
		if entry.UpdatedAt > 0 {
			snapshot.UpdatedAt = entry.UpdatedAt
		}
		if entry.ContextTokens > 0 {
			snapshot.ContextTokens = entry.ContextTokens
		}
	}
	snapshot = normalizeSessionSnapshot(snapshot, sessionID)
	// History-only legacy sessions are recovered on demand without turning
	// a load into a migration or changing who owns the next snapshot save.
	snapshot.HasSnapshot = false
	return snapshot, nil
}

// syncSessionIndexFromHistory refreshes the snapshot and index without a UI writer.
func (a *App) syncSessionIndexFromHistory(sessionID string) error {
	if err := a.ensureInitialized(); err != nil {
		return err
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return errors.New("session id is required")
	}
	// Keep the read and write together so a concurrent grant or revocation
	// cannot be undone by a history refresh with outdated session metadata.
	defer a.sessionRecordsMu.lock(sessionID)()
	snapshot, err := a.loadSessionLocked(sessionID)
	if err != nil {
		return err
	}
	history := a.loadSessionHistoryCopy(sessionID)
	snapshot.Messages = mergeSessionHistoryMessages(snapshot.Messages, legacySessionSnapshot(sessionID, history, a.reasoningStash.toolHistoryMetadata(openAIResponsesPromptCacheKey(sessionID))).Messages)
	snapshot.ContextTokens = estimateTokensFromMessages(history)
	snapshot.UpdatedAt = time.Now().UnixMilli()
	return a.saveSessionLocked(normalizeSessionSnapshot(snapshot, sessionID))
}

// mergeSessionHistoryMessages keeps the richer UI rows and appends history rows
// after the last shared conversational message. Tool rows and attachments stay
// attached to the original snapshot.
func mergeSessionHistoryMessages(existing, history []map[string]any) []map[string]any {
	if len(existing) == 0 {
		return history
	}
	// Identical questions and answers in consecutive turns must not make
	// the older snapshot appear up to date. Match its prefix in order first.
	matched := 0
	for _, row := range existing {
		// An interrupted turn can end at a tool, with no assistant row
		// after it to advance the prefix. Consume only that exact card.
		if row["role"] == "tool_call" && matched > 0 && matched < len(history) {
			next := history[matched]
			id, _ := row["toolCallId"].(string)
			if id != "" && next["role"] == "tool_call" && id == next["toolCallId"] && row["name"] == next["name"] {
				matched++
			}
		}
		if row["role"] != "assistant" && row["role"] != "user" {
			continue
		}
		for matched < len(history) && history[matched]["role"] == "tool_call" {
			matched++
		}
		if matched >= len(history) || row["role"] != history[matched]["role"] || !reflect.DeepEqual(row["content"], history[matched]["content"]) {
			matched = 0
			break
		}
		matched++
	}
	if matched > 0 {
		return append(existing, history[matched:]...)
	}
	for i := len(existing) - 1; i >= 0; i-- {
		role, _ := existing[i]["role"].(string)
		content, _ := existing[i]["content"].(string)
		if (role != "user" && role != "assistant") || content == "" {
			continue
		}
		for j := len(history) - 1; j >= 0; j-- {
			if history[j]["role"] == role && history[j]["content"] == content {
				return append(existing, history[j+1:]...)
			}
		}
	}
	return append(existing, history...)
}

// SaveSession writes one complete UI snapshot and updates the local index.
// The frontend calls this only after a completed turn or an explicit session
// metadata change; streaming state is never persisted here.
func (a *App) SaveSession(snapshot SessionSnapshot) error {
	if err := a.ensureInitialized(); err != nil {
		return err
	}
	snapshot = normalizeSessionSnapshot(snapshot, strings.TrimSpace(snapshot.ID))
	if snapshot.ID == "" {
		return errors.New("session id is required")
	}
	if a.sessionsDir == "" {
		return errors.New("session storage is not initialized")
	}

	defer a.sessionRecordsMu.lock(snapshot.ID)()
	return a.saveSessionLocked(snapshot)
}

// saveSessionLocked persists a normalized snapshot with its record lock held.
func (a *App) saveSessionLocked(snapshot SessionSnapshot) error {
	return a.writeSessionSnapshotLocked(snapshot)
}

// writeSessionSnapshotLocked preserves the stored conversation as-is for
// metadata-only changes.
func (a *App) writeSessionSnapshotLocked(snapshot SessionSnapshot) error {
	snapshot.HasSnapshot = true
	if a.sessionDB != nil {
		projection, err := a.sessionDB.readArchivedToolProjection(snapshot.ID)
		if err != nil {
			return err
		}
		record := diskSessionRecord{Version: sessionRecordVersion}
		entry := sessionIndexEntryFromSnapshot(snapshot)
		if err = setDatabasePresentation(&record, snapshot, projection); err != nil {
			return err
		}
		return a.sessionDB.save(snapshot.ID, snapshot.Workspace, &entry, &record, nil, databaseSaveOptions{parts: databasePresentation})
	}
	record, err := a.loadSessionRecordForSave(snapshot.ID)
	if err != nil {
		return err
	}
	if err := record.setPresentation(snapshot); err != nil {
		return err
	}
	if err := writeDiskSessionRecord(a.sessionSnapshotPath(snapshot.ID), record); err != nil {
		return err
	}
	return a.upsertSessionIndex(sessionIndexEntryFromSnapshot(snapshot))
}

type snapshotByteCount int64

func (n *snapshotByteCount) Write(p []byte) (int, error) {
	*n += snapshotByteCount(len(p))
	return len(p), nil
}

// Only the projected record is written. Check the logical snapshot with
// encoding/json's wire options without retaining a second full JSON payload.
func checkSessionSnapshotSize(snapshot SessionSnapshot, maxBytes int) error {
	var size snapshotByteCount
	if err := jsonv2.MarshalWrite(&size, &snapshot, json.DefaultOptionsV1()); err != nil {
		return err
	}
	if int64(size) > int64(maxBytes) {
		return fmt.Errorf("session snapshot exceeds %d bytes", maxBytes)
	}
	return nil
}

// The caller owns the record lock; the shared index is a separate transaction.
func (a *App) upsertSessionIndex(entry SessionIndexEntry) error {
	if a.sessionDB != nil {
		return a.sessionDB.save(entry.ID, entry.Workspace, &entry, nil, nil)
	}
	a.sessionIndexMu.Lock()
	defer a.sessionIndexMu.Unlock()
	return a.upsertSessionIndexLocked(entry)
}

func (a *App) sessionIndexEntry(id string) (SessionIndexEntry, bool, error) {
	if a.sessionDB != nil {
		r, ok := a.sessionDB.route(id)
		return r.entry, ok, nil
	}
	a.sessionIndexMu.Lock()
	defer a.sessionIndexMu.Unlock()
	entries, err := a.sessionIndexViewLocked()
	if err != nil {
		return SessionIndexEntry{}, false, err
	}
	for _, entry := range entries {
		if entry.ID == id {
			entry.ExtraRoots = cloneStringSlice(entry.ExtraRoots)
			return entry, true, nil
		}
	}
	return SessionIndexEntry{}, false, nil
}

// Both the cache and the incoming entry are normalized. Reuse the sorted rows
// without cloning every workspace's roots or rebuilding the deduplication map.
func (a *App) upsertSessionIndexLocked(entry SessionIndexEntry) error {
	cache, err := a.sessionIndexCacheLocked()
	if err != nil {
		return err
	}
	var entries []SessionIndexEntry
	if cache != nil {
		entries = cache.entries
		for i := range entries {
			if entries[i].ID == entry.ID && reflect.DeepEqual(entries[i], entry) {
				// A changed snapshot still invalidates any pending background repair.
				a.bumpSessionIndexRevisionLocked()
				return nil
			}
		}
	}
	// replaceSessionIndexEntry builds a fresh slice, leaving the cache untouched.
	return a.writeNormalizedSessionIndexLocked(replaceSessionIndexEntry(entries, entry))
}

// RenameSession updates both the compact index and any persisted snapshot so
// index repair cannot restore the previous title.
func (a *App) RenameSession(sessionID, title string) error {
	if err := a.ensureInitialized(); err != nil {
		return err
	}
	sessionID = strings.TrimSpace(sessionID)
	title = normalizeSessionIndexText(title, maxSessionIndexTitleChars)
	if sessionID == "" {
		return errors.New("session id is required")
	}
	if title == "" {
		return errors.New("session title is required")
	}
	if a.sessionsDir == "" {
		return errors.New("session storage is not initialized")
	}
	defer a.sessionRecordsMu.lock(sessionID)()
	if a.sessionDB != nil {
		entry, found, err := a.sessionIndexEntry(sessionID)
		if err != nil {
			return err
		}
		if !found {
			return os.ErrNotExist
		}
		entry.Title = title
		record, err := a.loadSessionRecordForSave(sessionID)
		if err != nil {
			return err
		}
		if snapshot, e := record.presentation(); e == nil {
			snapshot.Title = title
			if e = record.setPresentation(snapshot); e != nil {
				return e
			}
		}
		var ptr *diskSessionRecord
		if record.Snapshot != nil || len(record.History) != 0 {
			ptr = &record
		}
		return a.sessionDB.save(sessionID, entry.Workspace, &entry, ptr, nil)
	}
	defer a.beginSessionIndexMutation()()
	if _, found, err := a.sessionIndexEntry(sessionID); err != nil {
		return err
	} else if !found {
		return os.ErrNotExist
	}
	path := a.sessionSnapshotPath(sessionID)
	var newSnapshot []byte
	oldSnapshot, err := os.ReadFile(path)
	hasSnapshot := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	record, readErr := a.loadSessionRecordForSave(sessionID)
	if readErr != nil {
		return readErr
	}
	snapshot, readErr := record.presentation()
	if readErr == nil {
		snapshot.Title = title
		if err := record.setPresentation(snapshot); err != nil {
			return err
		}
		newSnapshot, err = marshalDiskSessionRecord(record)
		if err != nil {
			return err
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return readErr
	}
	return commitSessionRename(path, newSnapshot, oldSnapshot, hasSnapshot, func() error {
		return a.renameSessionIndex(sessionID, title)
	})
}

// Re-read the current index after record IO: other sessions may have changed.
func (a *App) renameSessionIndex(sessionID, title string) error {
	a.sessionIndexMu.Lock()
	defer a.sessionIndexMu.Unlock()
	entries, err := a.readSessionIndexLocked()
	if err != nil {
		return err
	}
	found := false
	for i := range entries {
		if entries[i].ID == sessionID {
			entries[i].Title = title
			found = true
			break
		}
	}
	if !found {
		return os.ErrNotExist
	}
	indexPath := a.sessionIndexPath()
	oldIndex, indexErr := os.ReadFile(indexPath)
	hasIndex := indexErr == nil
	if indexErr != nil && !errors.Is(indexErr, os.ErrNotExist) {
		return indexErr
	}
	if err := a.writeNormalizedSessionIndexLocked(entries); err != nil {
		restoreSessionFile(indexPath, oldIndex, hasIndex)
		return err
	}
	return nil
}

func commitSessionRename(snapshotPath string, newSnapshot, oldSnapshot []byte, hasSnapshot bool, writeIndex func() error) error {
	if len(newSnapshot) != 0 {
		if err := writeCompressedJSONAtomic(snapshotPath, newSnapshot); err != nil {
			return err
		}
	}
	if err := writeIndex(); err != nil {
		restoreSessionFile(snapshotPath, oldSnapshot, hasSnapshot)
		return fmt.Errorf("save renamed session index: %w", err)
	}
	return nil
}

func restoreSessionFile(path string, old []byte, existed bool) {
	if existed {
		_ = writeAtomicBytes(path, old, 0o600)
	} else {
		_ = os.Remove(path)
	}
}

// SaveSessionIndex updates only one small metadata record. It is used for
// workspace/title/mode changes without rewriting a large conversation file.
func (a *App) SaveSessionIndex(entry SessionIndexEntry) error {
	if err := a.ensureInitialized(); err != nil {
		return err
	}
	entry = normalizeSessionIndexEntry(entry)
	if entry.ID == "" {
		return errors.New("session id is required")
	}
	if a.sessionsDir == "" {
		return errors.New("session storage is not initialized")
	}

	defer a.sessionRecordsMu.lock(entry.ID)()
	return a.upsertSessionIndex(entry)
}

func (a *App) deleteSessionRecords(sessionID string) error {
	// Skipped handoff records are logged after storage locks are released: the error
	// logger takes a.mu, and nothing holding a.mu takes the storage locks. The logging
	// defer is registered first, so it runs after the unlock defer.
	var unreadable []string
	defer func() {
		for _, path := range unreadable {
			a.logAppError("skip unreadable workspace handoff", "path", path)
		}
	}()

	defer a.sessionRecordsMu.lock(sessionID)()
	defer a.beginSessionIndexMutation()()
	a.sessionHandoffMu.Lock()
	defer a.sessionHandoffMu.Unlock()

	// Clean up the derived copies before deleting their source history.
	if a.sessionsDir != "" {
		skipped, err := a.deleteSessionWorkspaceHandoffsLocked(sessionID)
		unreadable = skipped
		if err != nil {
			return err
		}
	}
	if a.historiesDir != "" {
		for _, path := range a.historyDiskPaths(sessionID) {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	if a.sessionsDir == "" {
		return nil
	}
	if err := os.Remove(a.apiRunPath(sessionID)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Keep the latest transcript if removing a retained legacy copy fails.
	// It also continues to mask that legacy snapshot on subsequent opens.
	for _, path := range []string{a.legacySessionSnapshotPath(sessionID), a.sessionSnapshotPath(sessionID)} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if a.sessionDB != nil {
		// Old files are read-only migration backups. Explicit deletion and
		// retention also remove that session's legacy index preview so a lost
		// marker cannot recreate metadata for a deleted conversation.
		if err := a.removeLegacyIndexEntry(sessionID); err != nil {
			return err
		}
		return a.sessionDB.deleteSession(sessionID)
	}
	a.sessionIndexMu.Lock()
	defer a.sessionIndexMu.Unlock()
	entries, err := a.readSessionIndexLocked()
	if err != nil {
		return err
	}
	entries = slices.DeleteFunc(entries, func(e SessionIndexEntry) bool { return e.ID == sessionID })
	return a.writeNormalizedSessionIndexLocked(entries)
}

func (a *App) sessionSnapshotPath(sessionID string) string {
	if a.sessionsDir == "" {
		return ""
	}
	return filepath.Join(a.sessionsDir, "records", url.PathEscape(strings.TrimSpace(sessionID))+".json.gz")
}

func (a *App) sessionIndexPath() string {
	if a.sessionsDir == "" {
		return ""
	}
	return filepath.Join(a.sessionsDir, "index.json")
}

// sessionIndexCache remembers the last parsed and normalized index.json. Every
// caller used to re-read, re-parse and re-normalize the whole file to touch one
// small record, and the footer polls it while a run is in flight. The key is
// what can change the answer: the revision this process writes plus the file's
// size and mod time, so a save from here or an edit on disk is picked up by the
// next read instead of after a TTL.
//
// The cached entries are read-only. Callers edit the slice they get back
// (rename, delete, repair), so reads always hand out a copy.
type sessionIndexCache struct {
	path      string
	revision  uint64
	size      int64
	modTime   time.Time
	entries   []SessionIndexEntry
	overrides map[string]sessionWorkspaceOverride // derived from entries on first use
	// unreadable is set when parsing failed and entries degraded to empty. Such
	// a result is never stored on the App, so the next read retries; the field
	// only lets the read path log what the footer poll must stay quiet about.
	unreadable error
}

func (a *App) readSessionIndexLocked() ([]SessionIndexEntry, error) {
	entries, err := a.sessionIndexViewLocked()
	if err != nil {
		return nil, err
	}
	return cloneSessionIndexEntries(entries), nil
}

// Read-only and valid only while sessionIndexMu is held.
func (a *App) sessionIndexViewLocked() ([]SessionIndexEntry, error) {
	cache, err := a.sessionIndexCacheLocked()
	if err != nil {
		return nil, err
	}
	if cache == nil {
		return []SessionIndexEntry{}, nil
	}
	if cache.unreadable != nil {
		log.Printf("session index %s unreadable (%v); rebuilding from disk", cache.path, cache.unreadable)
	}
	return cache.entries, nil
}

// sessionIndexCacheLocked returns the parsed index that matches the file on
// disk, re-reading it when the cached copy no longer does. It returns nil when
// there is no index file at all. sessionIndexMu must be held, and the returned
// cache with its entries is read-only.
func (a *App) sessionIndexCacheLocked() (*sessionIndexCache, error) {
	path := a.sessionIndexPath()
	if path == "" {
		return nil, nil
	}
	info, statErr := os.Stat(path)
	if statErr == nil {
		if cached := a.sessionIndexCache; cached != nil && cached.path == path &&
			cached.revision == a.sessionIndexRevision && cached.size == info.Size() &&
			cached.modTime.Equal(info.ModTime()) {
			return cached, nil
		}
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return &sessionIndexCache{path: path, entries: []SessionIndexEntry{}}, nil
	}
	var parsed []SessionIndexEntry
	if err := json.Unmarshal(bytesTrimUTF8BOM(data), &parsed); err != nil {
		// An unreadable index (truncated write, manual edit) must never fail
		// every session operation. Degrade to empty: ListSessions() rescans
		// snapshots and histories from disk and the next index write replaces
		// this file with a healthy one.
		return &sessionIndexCache{path: path, entries: []SessionIndexEntry{}, unreadable: err}, nil
	}
	entries := normalizeSessionIndexEntries(parsed)
	if statErr != nil {
		// Without a file fingerprint the result cannot be keyed; hand it out
		// once instead of caching a copy that could never be invalidated.
		return &sessionIndexCache{path: path, entries: entries}, nil
	}
	return a.cacheSessionIndexLocked(path, info, entries), nil
}

func (a *App) cacheSessionIndexLocked(path string, info os.FileInfo, entries []SessionIndexEntry) *sessionIndexCache {
	cache := &sessionIndexCache{
		path:     path,
		revision: a.sessionIndexRevision,
		size:     info.Size(),
		modTime:  info.ModTime(),
		entries:  entries,
	}
	a.sessionIndexCache = cache
	return cache
}

// cloneSessionIndexEntries copies the slice and the one mutable field inside
// each record, so a caller editing what it got back cannot reach the cache.
func cloneSessionIndexEntries(entries []SessionIndexEntry) []SessionIndexEntry {
	out := make([]SessionIndexEntry, len(entries))
	for i, entry := range entries {
		entry.ExtraRoots = cloneStringSlice(entry.ExtraRoots)
		out[i] = entry
	}
	return out
}

// sessionWorkspaceOverrides maps the cached index to per-session workspace
// overrides. Entries are already normalized, so duplicate records resolved
// before this point and one record per ID is all that is left.
func (c *sessionIndexCache) sessionWorkspaceOverrides() map[string]sessionWorkspaceOverride {
	if c.overrides == nil {
		overrides := make(map[string]sessionWorkspaceOverride, len(c.entries))
		for _, entry := range c.entries {
			overrides[entry.ID] = sessionWorkspaceOverride{
				workspace:  entry.Workspace,
				extraRoots: cloneStringSlice(entry.ExtraRoots),
			}
		}
		c.overrides = overrides
	}
	return c.overrides
}

func (a *App) writeNormalizedSessionIndexLocked(entries []SessionIndexEntry) error {
	path := a.sessionIndexPath()
	if path == "" {
		return nil
	}
	if err := writeSessionIndexFile(path, entries); err != nil {
		return err
	}
	a.sessionIndexRevision++
	// The normalized list just written is exactly what a re-read would produce,
	// so the next read does not have to parse the file again. The caller provided
	// a fresh slice, so the cache owns it.
	if info, err := os.Stat(path); err == nil {
		a.cacheSessionIndexLocked(path, info, entries)
	} else {
		a.sessionIndexCache = nil
	}
	return nil
}

// Reuse one encoding buffer for compact JSON. This eliminates the pretty
// printer's extra full-index serialization without changing the disk format
// or the existing atomic replacement semantics.
var sessionIndexBufferPool = sync.Pool{New: func() any { return new(bytes.Buffer) }}

func writeSessionIndexFile(path string, entries []SessionIndexEntry) error {
	buf := sessionIndexBufferPool.Get().(*bytes.Buffer)
	defer sessionIndexBufferPool.Put(buf)
	buf.Reset()
	if err := jsonv2.MarshalWrite(buf, &entries, json.DefaultOptionsV1()); err != nil {
		return err
	}
	return writeAtomicBytes(path, buf.Bytes(), 0o600)
}

func normalizeSessionIndexEntries(entries []SessionIndexEntry) []SessionIndexEntry {
	byID := make(map[string]int, len(entries))
	result := make([]SessionIndexEntry, 0, len(entries))
	for _, entry := range entries {
		entry = normalizeSessionIndexEntry(entry)
		if entry.ID == "" {
			continue
		}
		if pos, exists := byID[entry.ID]; exists {
			if entry.UpdatedAt >= result[pos].UpdatedAt {
				result[pos] = entry
			}
			continue
		}
		byID[entry.ID] = len(result)
		result = append(result, entry)
	}
	before := func(i, j int) bool { return sessionIndexBefore(result[i], result[j]) }
	if !sort.SliceIsSorted(result, before) {
		sort.SliceStable(result, before)
	}
	return result
}

func normalizeSessionIndexEntry(entry SessionIndexEntry) SessionIndexEntry {
	entry.ID = strings.TrimSpace(entry.ID)
	entry.Title = normalizeSessionIndexTitle(entry.Title)
	entry.FirstPrompt = normalizeSessionIndexPreview(entry.FirstPrompt)
	// A workspace is a filesystem identity, not a label. In particular,
	// "Project" and "Project " may be different existing directories.
	entry.Workspace = pathutil.NormalizeWorkspacePath(entry.Workspace)
	entry.ExtraRoots = cloneStringSlice(entry.ExtraRoots)
	if entry.CreatedAt <= 0 {
		entry.CreatedAt = time.Now().UnixMilli()
	}
	if entry.UpdatedAt <= 0 {
		entry.UpdatedAt = entry.CreatedAt
	}
	if entry.MessageCount < 0 {
		entry.MessageCount = 0
	}
	if entry.ContextTokens < 0 {
		entry.ContextTokens = 0
	}
	return entry
}

// normalizeSessionIndexPreview collapses whitespace and clamps an index
// preview (FirstPrompt) to its own budget. Unlike titles, an absent preview
// stays empty instead of falling back to a placeholder.
func normalizeSessionIndexPreview(preview string) string {
	return normalizeSessionIndexText(preview, maxSessionIndexFirstPromptChars)
}

func normalizeSessionIndexTitle(title string) string {
	if title = normalizeSessionIndexText(title, maxSessionIndexTitleChars); title != "" {
		return title
	}
	return "Session"
}

func normalizeSessionIndexText(value string, limit int) string {
	prefix, truncated := singleLinePrefix(value, limit)
	if !truncated {
		return prefix
	}
	// Titles count the ellipsis inside the budget. Preserve the previous
	// rune conversion for malformed input only when truncation occurs.
	_, size := utf8.DecodeLastRuneInString(prefix)
	prefix = prefix[:len(prefix)-size]
	if !utf8.ValidString(prefix) {
		prefix = string([]rune(prefix))
	}
	return prefix + "…"
}

func normalizeSessionSnapshot(snapshot SessionSnapshot, fallbackID string) SessionSnapshot {
	if snapshot.ToolMode != "" {
		snapshot.ToolMode = NormalizeToolMode(snapshot.ToolMode)
	}
	if snapshot.ToolOverrides != nil {
		snapshot.ToolOverrides = NormalizeToolOverrides(snapshot.ToolOverrides)
	}
	snapshot.ID = strings.TrimSpace(snapshot.ID)
	if snapshot.ID == "" {
		snapshot.ID = strings.TrimSpace(fallbackID)
	}
	if snapshot.FirstPrompt == "" {
		_, snapshot.FirstPrompt, _ = summarizeSessionMessages(snapshot.Messages)
	}
	entry := normalizeSessionIndexEntry(snapshot.indexMetadata())
	snapshot.ID = entry.ID
	snapshot.Title = entry.Title
	snapshot.FirstPrompt = entry.FirstPrompt
	snapshot.Workspace = entry.Workspace
	snapshot.ExtraRoots = entry.ExtraRoots
	snapshot.CreatedAt = entry.CreatedAt
	snapshot.UpdatedAt = entry.UpdatedAt
	if snapshot.Messages == nil {
		snapshot.Messages = []map[string]any{}
	}
	return snapshot
}

func sessionIndexBefore(a, b SessionIndexEntry) bool {
	if a.UpdatedAt != b.UpdatedAt {
		return a.UpdatedAt > b.UpdatedAt
	}
	return a.CreatedAt > b.CreatedAt
}

func replaceSessionIndexEntry(entries []SessionIndexEntry, replacement SessionIndexEntry) []SessionIndexEntry {
	result := make([]SessionIndexEntry, 0, len(entries)+1)
	pos := sort.Search(len(entries), func(i int) bool { return sessionIndexBefore(replacement, entries[i]) })
	// Copy contiguous ranges directly into their final slots, excluding the
	// old ID on either side of the insertion point. Never modify the cache.
	appendOthers := func(rows []SessionIndexEntry) {
		from := 0
		for i := range rows {
			if rows[i].ID == replacement.ID {
				result = append(result, rows[from:i]...)
				from = i + 1
			}
		}
		result = append(result, rows[from:]...)
	}
	appendOthers(entries[:pos])
	result = append(result, replacement)
	appendOthers(entries[pos:])
	return result
}

func (snapshot SessionSnapshot) indexMetadata() SessionIndexEntry {
	return SessionIndexEntry{
		ID:            snapshot.ID,
		Title:         snapshot.Title,
		FirstPrompt:   snapshot.FirstPrompt,
		Workspace:     snapshot.Workspace,
		ExtraRoots:    snapshot.ExtraRoots,
		CreatedAt:     snapshot.CreatedAt,
		UpdatedAt:     snapshot.UpdatedAt,
		ContextTokens: snapshot.ContextTokens,
	}
}

func sessionIndexEntryFromSnapshot(snapshot SessionSnapshot) SessionIndexEntry {
	entry := snapshot.indexMetadata()
	// A list preview prefers the current transcript. The snapshot itself
	// retains an explicit FirstPrompt even if messages have since changed.
	messageCount, firstPrompt, _ := summarizeSessionMessages(snapshot.Messages)
	entry.MessageCount = messageCount
	if firstPrompt != "" {
		entry.FirstPrompt = firstPrompt
	}
	entry.HasSnapshot = true
	return normalizeSessionIndexEntry(entry)
}

func summarizeSessionMessages(messages []map[string]any) (int, string, string) {
	count := 0
	firstPrompt := ""
	latestPrompt := ""
	for _, message := range messages {
		role := strings.TrimSpace(stringValue(message["role"]))
		if role != openai.ChatMessageRoleUser && role != openai.ChatMessageRoleAssistant {
			continue
		}
		count++
		if role != openai.ChatMessageRoleUser {
			continue
		}
		content := strings.TrimSpace(stringValue(message["content"]))
		if content == "" {
			if attachments, ok := message["attachments"].([]any); ok && len(attachments) > 0 {
				content = fmt.Sprintf("%d attachment(s)", len(attachments))
			}
		}
		if content == "" {
			continue
		}
		if firstPrompt == "" {
			firstPrompt = content
		}
		latestPrompt = content
	}
	return count, firstPrompt, latestPrompt
}

// Index recovery and snapshot recovery must see the same original speakers.
// Iterate lazily so backfilling a title doesn't build an entire UI snapshot.
func historyTranscriptEntries(history []openai.ChatCompletionMessage, keepInterrupts ...bool) iter.Seq[fastCompactEntry] {
	skip := func(m openai.ChatCompletionMessage) bool {
		return isTranscriptContext(m) && !(len(keepInterrupts) > 0 && keepInterrupts[0] && interruptedReplyOutcome(m) != "")
	}
	return func(yield func(fastCompactEntry) bool) {
		for _, m := range history {
			if skip(m) {
				continue
			}
			if entries, ok := decodeFastCompactHistory(m); ok {
				for _, e := range entries {
					if skip(openai.ChatCompletionMessage{Role: e.Role, Content: e.Content}) {
						continue
					}
					if !yield(e) {
						return
					}
				}
				continue
			}
			if m.Role != openai.ChatMessageRoleUser && m.Role != openai.ChatMessageRoleAssistant && interruptedReplyOutcome(m) == "" {
				continue
			}
			content := m.Content
			if content == "" && len(m.MultiContent) > 0 {
				content = textFromMultiContent(m.MultiContent)
			}
			if strings.TrimSpace(content) != "" && !yield(fastCompactEntry{Role: m.Role, Content: content}) {
				return
			}
		}
	}
}

func firstPromptFromHistory(history []openai.ChatCompletionMessage) string {
	for entry := range historyTranscriptEntries(history) {
		if entry.Role == openai.ChatMessageRoleUser && strings.TrimSpace(entry.Content) != "" {
			return strings.TrimSpace(entry.Content)
		}
	}
	return ""
}

func stringValue(value any) string {
	if value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	return fmt.Sprint(value)
}

func (a *App) diskSnapshotSessionIDs() []string {
	if a.sessionDB != nil {
		return a.sessionDB.recordIDs(false)
	}
	if a.sessionsDir == "" {
		return nil
	}
	ids := append(diskSessionIDs(filepath.Join(a.sessionsDir, "records"), ".json.gz"), diskSessionIDs(a.sessionsDir, ".json.gz")...)
	sort.Strings(ids)
	return slices.Compact(ids)
}

func (a *App) snapshotIndexEntry(sessionID string) SessionIndexEntry {
	if record, err := a.readSessionRecord(sessionID); err == nil {
		if snapshot, err := record.presentation(); err == nil {
			entry := sessionIndexEntryFromSnapshot(snapshot)
			entry.ID = sessionID
			entry.HasSnapshot = true
			return entry
		}
		return a.legacySessionIndexEntry(sessionID)
	}
	entry := SessionIndexEntry{ID: sessionID, Title: "Session", HasSnapshot: true}
	if stat, err := os.Stat(a.sessionSnapshotPath(sessionID)); err == nil {
		entry.CreatedAt = stat.ModTime().UnixMilli()
		entry.UpdatedAt = entry.CreatedAt
	}
	return normalizeSessionIndexEntry(entry)
}

func (a *App) diskHistorySessionIDs() []string {
	if a.sessionDB != nil {
		return a.sessionDB.recordIDs(true)
	}
	// An upgraded session can have both compressed and legacy history.
	return slices.Compact(diskSessionIDs(a.historiesDir, ".json.gz", ".json"))
}

func diskSessionIDs(dir string, suffixes ...string) []string {
	if dir == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		for _, suffix := range suffixes {
			encoded, ok := strings.CutSuffix(entry.Name(), suffix)
			if !ok {
				continue
			}
			if id, err := url.PathUnescape(encoded); err == nil && strings.TrimSpace(id) != "" {
				ids = append(ids, id)
			}
			break
		}
	}
	sort.Strings(ids)
	return ids
}

func (a *App) legacySessionIndexEntry(sessionID string) SessionIndexEntry {
	entry := SessionIndexEntry{ID: sessionID, Title: "Session"}
	history, _ := a.readHistoryFromDisk(sessionID)
	if len(history) > 0 {
		for message := range historyTranscriptEntries(history) {
			if message.Role != openai.ChatMessageRoleUser && message.Role != openai.ChatMessageRoleAssistant {
				continue
			}
			entry.MessageCount++
			if message.Role == openai.ChatMessageRoleUser && entry.FirstPrompt == "" {
				entry.FirstPrompt = strings.TrimSpace(message.Content)
			}
		}
		if entry.FirstPrompt != "" {
			entry.Title = entry.FirstPrompt
		}
		entry.ContextTokens = estimateTokensFromMessages(history)
	}
	if modified := a.sessionHistoryModTime(sessionID); !modified.IsZero() {
		entry.CreatedAt = modified.UnixMilli()
		entry.UpdatedAt = entry.CreatedAt
	}
	return normalizeSessionIndexEntry(entry)
}

func legacySessionSnapshot(sessionID string, history []openai.ChatCompletionMessage, metadata ...map[string]toolHistoryMetadata) SessionSnapshot {
	messages := make([]map[string]any, 0, len(history))
	for i, m := range history {
		for entry := range historyTranscriptEntries(history[i:i+1], true) {
			if outcome := interruptedReplyOutcome(openai.ChatCompletionMessage{Role: entry.Role, Content: entry.Content}); outcome != "" {
				for j := len(messages) - 1; j >= 0; j-- {
					if messages[j]["role"] == "user" {
						break
					}
					if messages[j]["role"] == "assistant" {
						messages[j]["done"] = false
						messages[j]["runOutcome"] = outcome
						break
					}
				}
				continue
			}
			if row := legacySessionMessageRow(entry); row != nil {
				messages = append(messages, row)
			}
		}
		// A phone/headless run has no native tool-card writer. Project its
		// completed declarations as ordinary cards with safe metadata, rather
		// than losing the exploration trail and its recall index.
		if len(metadata) == 0 || m.Role != openai.ChatMessageRoleAssistant || len(m.ToolCalls) == 0 {
			continue
		}
		results := make(map[string]toolHistoryMetadata, len(m.ToolCalls))
		for j := i + 1; j < len(history) && history[j].Role == openai.ChatMessageRoleTool; j++ {
			result := history[j]
			var meta toolHistoryMetadata
			if len(metadata[0]) > 0 {
				meta = metadata[0][toolStatusIdentity(result)]
			}
			results[result.ToolCallID] = meta
		}
		for _, call := range m.ToolCalls {
			meta, ok := results[call.ID]
			if !ok {
				continue
			}
			purpose := meta.Purpose
			if purpose == "" {
				purpose = toolHistoryPurpose(call, "")
			}
			status := meta.Status
			if status == "" {
				status = "unknown"
			}
			messages = append(messages, map[string]any{"role": "tool_call", "name": call.Function.Name,
				"toolCallId": call.ID, "args": call.Function.Arguments, "purpose": purpose,
				"status": status, "durationMs": meta.DurationMS})
		}
	}
	entry := SessionIndexEntry{ID: sessionID, Title: "Session"}
	count, firstPrompt, _ := summarizeSessionMessages(messages)
	entry.MessageCount = count
	if firstPrompt != "" {
		entry.Title = firstPrompt
		entry.FirstPrompt = firstPrompt
	}
	entry = normalizeSessionIndexEntry(entry)
	return SessionSnapshot{
		ID:            sessionID,
		Title:         entry.Title,
		FirstPrompt:   entry.FirstPrompt,
		CreatedAt:     entry.CreatedAt,
		UpdatedAt:     entry.UpdatedAt,
		ContextTokens: estimateTokensFromMessages(history),
		HasSnapshot:   false,
		Messages:      messages,
	}
}

func legacySessionMessageRow(entry fastCompactEntry) map[string]any {
	switch entry.Role {
	case openai.ChatMessageRoleUser, openai.ChatMessageRoleAssistant:
		return map[string]any{"role": entry.Role, "content": entry.Content, "done": true}
	case "tool_call":
		return map[string]any{
			"role": "tool_call", "name": entry.Name, "toolCallId": entry.ToolCallID,
			"purpose": entry.Purpose, "status": entry.Status, "body": entry.Content,
			"result": map[string]any{"_text": entry.Content}, "fastCompacted": true,
		}
	default:
		return nil
	}
}

// gzipUncompressedSizeHint reads the ISIZE trailer: the uncompressed length
// modulo 2^32. It only sizes a buffer, so the modulo wrap and a hand-written
// trailer cannot cause a wrong read, at worst a slower one.
func gzipUncompressedSizeHint(file *os.File) int {
	info, err := file.Stat()
	if err != nil || info.Size() < 4 {
		return 0
	}
	var trailer [4]byte
	if _, err := file.ReadAt(trailer[:], info.Size()-4); err != nil {
		return 0
	}
	hint := int(binary.LittleEndian.Uint32(trailer[:]))
	if hint <= 0 || hint > maxSessionSnapshotJSONBytes {
		return 0
	}
	return hint
}

func writeCompressedJSONAtomic(path string, data []byte) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("session snapshot path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeGzipFileAtomic(path, ".session-*.tmp", func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// ── Saved history persistence ─────────────────────────────────

func (a *App) saveHistory(sessionID string, messages []openai.ChatCompletionMessage) error {
	if sessionID == "" {
		return nil
	}
	// In-memory history keeps image MultiContent so subsequent runs in this
	// process still see the images (stable prefix, prompt cache survives).
	// The legacy disk profile remains text-only. A bounded, OS-protected
	// provider payload preserves Responses replay and reasoning in the same
	// file, while omitting raw read/command observations.
	// SSH passwords stay in the history verbatim (no redaction): the live history
	// is what the next request is built from, so masking a stored password here
	// would make the model re-send the mask for the next host instead of the real
	// credential.
	inMemory, origins := sanitizeHistoryMessagesWithOrigins(messages, historyProfileMemory)
	if countToolMessages(inMemory) < countToolMessages(messages) {
		// Dropped tool results change the request prefix the next run will send.
		a.invalidateSessionContextLock(sessionID)
	}
	// Resolve the session's provider measurement against the stored conversation
	// so a footer poll between runs reports the measured request size instead of
	// a fresh text estimate. No lock is held here: the anchor lookup takes a.mu.
	breakdown := computeLiveBreakdown(inMemory)
	a.finalizeSessionBreakdown(sessionID, &breakdown, inMemory)
	a.mu.Lock()
	var task *historyTaskBoundary
	if previous := a.historyCacheStateLocked(sessionID).task; previous != nil {
		boundary := *previous
		boundary.Start += leadingRequestPrefixCount(messages)
		task = projectHistoryTask(resolveHistoryTask(&boundary, messages), messages, inMemory, origins)
	}
	a.publishHistoryLocked(sessionID, inMemory, task, breakdown)
	a.mu.Unlock()

	if a.sessionsDir == "" {
		return nil
	}
	return a.writeSessionHistory(sessionID, a.modelHistoryForStorage(sessionID, inMemory))
}

func (a *App) publishHistoryLocked(sessionID string, history []openai.ChatCompletionMessage, task *historyTaskBoundary, breakdown ContextBreakdown) {
	state := a.historyCacheStateLocked(sessionID)
	state.task = task
	state.lastAccess = time.Now()
	state.revision++
	state.historyPresent = true
	a.histories[sessionID] = cloneChatMessages(history)
	a.liveBreakdown[sessionID] = breakdown
}

func (a *App) writeSessionHistory(sessionID string, payload any, cut ...TruncateSessionHistoryRequest) error {
	history, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	defer a.sessionRecordsMu.lock(sessionID)()
	if a.sessionDB != nil {
		return a.writeDatabaseHistory(sessionID, history, cut...)
	}
	record, err := a.loadSessionRecordForSave(sessionID)
	if err != nil {
		return err
	}
	snapshot, snapshotErr := record.presentation()
	record.History = history
	record.HistoryUpdatedAt = time.Now().UnixMilli()
	if snapshotErr == nil {
		if err = record.setPresentation(snapshot); err != nil {
			return err
		}
	} else if !errors.Is(snapshotErr, os.ErrNotExist) {
		return snapshotErr
	}
	record.Version = sessionRecordVersion
	return writeDiskSessionRecord(a.sessionSnapshotPath(sessionID), record)
}

// countToolMessages detects tool results removed by history repair, which
// requires a fresh request-prefix baseline.
func countToolMessages(messages []openai.ChatCompletionMessage) int {
	n := 0
	for i := range messages {
		if messages[i].Role == openai.ChatMessageRoleTool {
			n++
		}
	}
	return n
}

func (a *App) restoreSavedHistoryBreakdown(sessionID string) {
	if sessionID == "" {
		return
	}
	history, state, revision := a.sessionHistorySnapshot(sessionID)
	breakdown := computeLiveBreakdown(history)
	a.finalizeSessionBreakdown(sessionID, &breakdown, history)
	a.mu.Lock()
	defer a.mu.Unlock()
	if state == nil || a.historyCacheStates[sessionID] != state || state.revision != revision {
		return
	}
	if len(history) == 0 {
		delete(a.liveBreakdown, sessionID)
		return
	}
	if a.liveBreakdown == nil {
		a.liveBreakdown = map[string]ContextBreakdown{}
	}
	a.liveBreakdown[sessionID] = breakdown
}

// A per-session load ticket and revision. Release drops the ticket, so an
// older disk load cannot resurrect a released/deleted session.
type historyCacheState struct {
	historyPresent          bool // Published history or a successfully decoded disk checkpoint, even when empty.
	lastAccess              time.Time
	microcompactNoticeAfter string // Latest tool call ID when cleanup was last offered.
	task                    *historyTaskBoundary
	taskRunID               string // Live owner of task; persisted task provenance does not include it.
	revision                uint64
	loading                 chan struct{}
	breakdown               *ContextBreakdown
	breakdownRevision       uint64
}

// Caller holds a.mu.
func (a *App) historyCacheStateLocked(sessionID string) *historyCacheState {
	if a.historyCacheStates == nil {
		a.historyCacheStates = map[string]*historyCacheState{}
	}
	state := a.historyCacheStates[sessionID]
	if state == nil {
		state = &historyCacheState{}
		a.historyCacheStates[sessionID] = state
	}
	return state
}

func (a *App) sessionHistorySnapshot(sessionID string) ([]openai.ChatCompletionMessage, *historyCacheState, uint64) {
	messages, state, revision, _ := a.sessionHistorySnapshotWithPresence(sessionID)
	return messages, state, revision
}

func (a *App) sessionHistorySnapshotWithPresence(sessionID string) ([]openai.ChatCompletionMessage, *historyCacheState, uint64, bool) {
	if sessionID == "" {
		return nil, nil, 0, false
	}
	for {
		a.mu.Lock()
		// Never repopulate from a file between dropping a session and unlinking it.
		if a.sessionMutations[sessionID] {
			a.mu.Unlock()
			return nil, nil, 0, false
		}
		state := a.historyCacheStateLocked(sessionID)
		state.lastAccess = time.Now()
		if history, ok := a.histories[sessionID]; ok {
			snapshot := cloneChatMessages(history)
			revision, present := state.revision, state.historyPresent
			a.mu.Unlock()
			return snapshot, state, revision, present
		}
		if state.loading != nil {
			ready := state.loading
			a.mu.Unlock()
			<-ready
			a.mu.Lock()
			current := a.historyCacheStates[sessionID] == state
			a.mu.Unlock()
			if !current {
				return nil, nil, 0, false
			}
			continue
		}
		ready := make(chan struct{})
		state.loading = ready
		revision := state.revision
		a.mu.Unlock()

		history, restoreReplay, present := a.readHistoryFromDiskWithPresence(sessionID)
		a.mu.Lock()
		current := a.historyCacheStates[sessionID] == state
		if current && state.revision == revision {
			if a.histories == nil {
				a.histories = map[string][]openai.ChatCompletionMessage{}
			}
			a.invalidateSessionContextLockLocked(sessionID)
			a.histories[sessionID] = history
			state.historyPresent = present
			if restoreReplay != nil {
				restoreReplay()
			}
		}
		state.loading = nil
		close(ready)
		a.mu.Unlock()
		if !current {
			return nil, nil, 0, false
		}
	}
}

// Saved-history estimates are separate from the live run cache: a footer
// preview must not replace a running agent's authoritative message snapshot.
func (a *App) savedHistoryBreakdown(sessionID string) ContextBreakdown {
	a.mu.Lock()
	state := a.historyCacheStates[sessionID]
	if state != nil && state.breakdown != nil && state.breakdownRevision == state.revision {
		result := *state.breakdown
		a.mu.Unlock()
		return result
	}
	a.mu.Unlock()
	history, state, revision := a.sessionHistorySnapshot(sessionID)
	result := computeLiveBreakdown(history)
	a.finalizeSessionBreakdown(sessionID, &result, history)
	a.mu.Lock()
	if state != nil && a.historyCacheStates[sessionID] == state && state.revision == revision {
		state.breakdown = &result
		state.breakdownRevision = revision
	}
	a.mu.Unlock()
	return result
}

func (a *App) readHistoryFromDisk(sessionID string) ([]openai.ChatCompletionMessage, func()) {
	messages, restore, _ := a.readHistoryFromDiskWithPresence(sessionID)
	return messages, restore
}

func (a *App) readHistoryFromDiskWithPresence(sessionID string) ([]openai.ChatCompletionMessage, func(), bool) {
	var record diskSessionRecord
	var err error
	if a.sessionDB != nil {
		record, err = a.sessionDB.readRecord(sessionID, databaseModel)
	} else {
		record, err = readDiskSessionRecord(a.sessionSnapshotPath(sessionID))
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		// Do not replay a stale legacy history if the canonical file is damaged.
		return nil, nil, false
	}
	data := record.History
	if len(data) == 0 && a.sessionDB == nil {
		data, _ = a.readLegacySessionHistory(sessionID)
	}
	if len(data) == 0 {
		return nil, nil, false
	}
	var messages []openai.ChatCompletionMessage
	if json.Unmarshal(data, &messages) != nil {
		return nil, nil, false
	}
	messages, restoreReplay := a.modelHistoryFromStorage(sessionID, data, messages)
	return sanitizeHistoryMessages(messages), restoreReplay, true
}

// TruncateSessionHistoryRequest identifies which user turn to keep as the last
// one in the saved model history. The frontend sends the target user message's
// content along with its 0-based index among user turns.
type TruncateSessionHistoryRequest struct {
	SessionID        string `json:"sessionId"`
	UserMessageIndex int    `json:"userMessageIndex"`
	ExpectedContent  string `json:"expectedContent"`
	// A desktop summary may conceal a model-only prefix. Count the visible
	// suffix including the selected turn (1 = last); zero keeps legacy lookup.
	UserTurnsFromEnd int `json:"-"`
}

// TruncateSessionHistory cuts the saved model history (memory + disk) so the
// target user turn (inclusive) and everything after it are dropped. UI snapshot
// persistence is handled by the frontend via SaveSession; this method only
// rewrites the model-side history that buildMessages() feeds to the provider.
func (a *App) TruncateSessionHistory(req TruncateSessionHistoryRequest) (int, error) {
	if err := a.ensureInitialized(); err != nil {
		return 0, err
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		return 0, errors.New("session id is required")
	}
	if req.UserMessageIndex < 0 || req.UserTurnsFromEnd < 0 {
		return 0, errors.New("user message index must be non-negative")
	}

	// Reserve the entire rewrite so a concurrent run or compaction cannot
	// restore the deleted turns or publish an inconsistent result.
	a.mu.Lock()
	if _, compacting := a.compactingCancels[sessionID]; compacting {
		a.mu.Unlock()
		return 0, codedToolError("E_SESSION_COMPACTING", errors.New("session is compacting; retry the deletion after the compaction finishes"))
	}
	if a.activeRunForSession(sessionID) != "" || !a.beginSessionMutationLocked(sessionID, false) {
		a.mu.Unlock()
		return 0, errSessionBusy
	}
	a.mu.Unlock()
	defer a.endSessionMutation(sessionID)

	// Load and decompress without holding the App mutex.
	messages := a.loadSessionHistoryCopy(sessionID)
	if len(messages) == 0 {
		return 0, errors.New("session has no saved history")
	}

	// Prefer the selected occurrence when its text agrees. For shifted ordinals
	// (e.g. /init, /note), use the last exact match, then the last substring.
	expected := strings.TrimSpace(req.ExpectedContent)
	ordinal := req.UserMessageIndex
	if req.UserTurnsFromEnd > 0 {
		ordinal = -req.UserTurnsFromEnd
	}
	targetIndex, entryIndex := locateHistoryUser(messages, ordinal, expected)
	if targetIndex < 0 {
		if req.UserTurnsFromEnd > 0 {
			return 0, errors.New("session history no longer matches the selected question")
		}
		if expected != "" {
			return 0, fmt.Errorf("no user message contains expected content")
		}
		return 0, fmt.Errorf("user message index %d not found in history", req.UserMessageIndex)
	}

	// Keep everything strictly before the target user turn. No rewinding is
	// needed on top of that: the only way such a prefix can be protocol-invalid
	// is a trailing assistant message whose tool_calls were never answered, and
	// repairDanglingToolCalls is the single authority on that invariant (saved
	// and loaded histories already go through it). The old hand-written rewind
	// ("a tool message precedes the cut, so back up to the user turn that opened
	// that round") dropped that entire earlier round, and emptied the history
	// when the target was the second user turn — which happens whenever the user
	// message was queued while a run was working or the run was interrupted
	// between a tool result and the next user turn.
	truncated := cloneChatMessages(messages[:targetIndex])
	if entryIndex > 0 {
		entries, _ := decodeFastCompactHistory(messages[targetIndex])
		truncated = append(truncated, encodeFastCompactHistory(entries[:entryIndex]))
	}
	truncated = repairDanglingToolCalls(truncated)

	// Keep the current history and its replay state intact if writing fails.
	if err := a.saveRewrittenHistory(sessionID, truncated, a.historyTaskFor(sessionID, truncated), 0, func() {
		// Invalidate signed reasoning as before, but not execution outcomes
		// for the exact tool results the rewind retained on disk.
		scope := openAIResponsesPromptCacheKey(sessionID)
		a.reasoningStash.clearReasoningScope(scope)
		kept := make(map[string]string)
		for _, m := range truncated {
			if m.Role == openai.ChatMessageRoleTool {
				key := toolStatusIdentity(m)
				kept[key] = key
			}
		}
		a.reasoningStash.rewriteToolStatuses(scope, kept, false)
	}, req); err != nil {
		return 0, err
	}
	a.syncExistingAPIRun(sessionID, sessionRunOutcome{})
	a.mu.Lock()
	delete(a.sessionRunOutcomes, sessionID)
	a.mu.Unlock()
	return len(truncated), nil
}

// textFromMessage returns the model-facing text of a stored message, handling
// multi-content form used by attachment-bearing messages.
func textFromMessage(m openai.ChatCompletionMessage) string {
	if len(m.MultiContent) > 0 {
		return textFromMultiContent(m.MultiContent)
	}
	return m.Content
}
