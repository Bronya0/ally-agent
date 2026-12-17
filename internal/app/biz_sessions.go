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
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"ally-dev/internal/tools/pathutil"

	openai "github.com/sashabaranov/go-openai"
)

const (
	// maxSessionIndexEntries bounds how many entries sessions/index.json
	// keeps. Index writes never fail on volume; the oldest entries (lowest
	// UpdatedAt) are evicted instead. Evicted snapshots and histories stay
	// on disk and are rediscovered by ListSessions(), so eviction costs at
	// most repeated re-discovery work, never conversation data.
	maxSessionIndexEntries = 2000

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
}

// ListSessionIndex is the startup fast path: no directory scans or snapshot
// decompression. Runtime maintenance repairs orphaned/legacy records later.
func (a *App) ListSessionIndex() ([]SessionIndexEntry, error) {
	if err := a.ensureInitialized(); err != nil {
		return nil, err
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	return a.readSessionIndexLocked()
}

// ListSessions retains the explicit recovery path for API/manual callers.
func (a *App) ListSessions() ([]SessionIndexEntry, error) {
	return a.repairSessionIndex(context.Background())
}

func (a *App) repairSessionIndex(ctx context.Context) ([]SessionIndexEntry, error) {
	if err := a.ensureInitialized(); err != nil {
		return nil, err
	}
	if a.sessionsDir == "" {
		return []SessionIndexEntry{}, nil
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		a.sessionMu.Lock()
		entries, err := a.readSessionIndexLocked()
		revision := a.sessionIndexRevision
		a.sessionMu.Unlock()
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
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	if revision != a.sessionIndexRevision {
		return false, nil
	}
	if changed {
		return true, a.writeSessionIndexLocked(entries)
	}
	return true, nil
}

// All expensive discovery/decompression runs without sessionMu. The commit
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
				entries[index].HasSnapshot = true
				changed = true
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
			snapshot, snapshotErr := readCompressedSessionSnapshot(a.sessionSnapshotPath(entry.ID))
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

// Host-generated inputs have a user role only on the model wire. Keep
// transcript recovery and user-turn deletion on the same visible ordinals.
func isTranscriptContext(m openai.ChatCompletionMessage) bool {
	if isRequestPrefixMessage(m) || isImageInjectionMessage(&m) {
		return true
	}
	// ESC is retained for the next model request, not as a user question.
	// Match the two shipped notices exactly; users may discuss the XML tag.
	const legacyCancel = "<ally-cancelled>\n上一条提问已被用户取消\n</ally-cancelled>"
	if m.Role == openai.ChatMessageRoleUser && (m.Content == cancelledTurnMarker().Content || m.Content == legacyCancel) {
		return true
	}
	id, _, ok := parseTurnNotice(m)
	return ok && (id == "run-status" || id == extraRootsTurnNotice.id)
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

	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()

	if path := a.sessionSnapshotPath(sessionID); path != "" {
		if snapshot, err := readCompressedSessionSnapshot(path); err == nil {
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
	if len(history) == 0 {
		if entries, indexErr := a.readSessionIndexLocked(); indexErr == nil {
			for _, entry := range entries {
				if entry.ID != sessionID {
					continue
				}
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
	if entries, indexErr := a.readSessionIndexLocked(); indexErr == nil {
		for _, entry := range entries {
			if entry.ID != sessionID {
				continue
			}
			snapshot.Title = entry.Title
			snapshot.Workspace = entry.Workspace
			snapshot.ExtraRoots = cloneStringSlice(entry.ExtraRoots)
			if entry.CreatedAt > 0 {
				snapshot.CreatedAt = entry.CreatedAt
			}
			if entry.UpdatedAt > 0 {
				snapshot.UpdatedAt = entry.UpdatedAt
			}
			if entry.ContextTokens > 0 {
				snapshot.ContextTokens = entry.ContextTokens
			}
			break
		}
	}
	snapshot = normalizeSessionSnapshot(snapshot, sessionID)
	snapshot.HasSnapshot = true
	if err := a.saveSessionLocked(snapshot); err != nil {
		snapshot.HasSnapshot = false
	}
	return snapshot, nil
}

// syncSessionIndexFromHistory refreshes the snapshot and index without a UI writer.
func (a *App) syncSessionIndexFromHistory(sessionID string) error {
	snapshot, err := a.LoadSession(sessionID)
	if err != nil {
		return err
	}
	history := a.loadSessionHistoryCopy(sessionID)
	snapshot.Messages = mergeSessionHistoryMessages(snapshot.Messages, legacySessionSnapshot(sessionID, history).Messages)
	snapshot.ContextTokens = estimateTokensFromMessages(history)
	snapshot.UpdatedAt = time.Now().UnixMilli()
	return a.SaveSession(snapshot)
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
	snapshot.HasSnapshot = true
	if snapshot.ID == "" {
		return errors.New("session id is required")
	}
	if a.sessionsDir == "" {
		return errors.New("session storage is not initialized")
	}

	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	return a.saveSessionLocked(snapshot)
}

// saveSessionLocked persists a normalized snapshot while sessionMu is held.
func (a *App) saveSessionLocked(snapshot SessionSnapshot) error {
	snapshot = a.sessionSnapshotForStorage(snapshot)
	encoded, err := marshalSessionSnapshot(snapshot, maxSessionSnapshotJSONBytes)
	if err != nil {
		return err
	}

	if err := writeCompressedJSONAtomic(a.sessionSnapshotPath(snapshot.ID), encoded); err != nil {
		return err
	}
	return a.upsertSessionIndexLocked(sessionIndexEntryFromSnapshot(snapshot))
}

// Keep all snapshot writes within the bounds of the snapshot reader.
func marshalSessionSnapshot(snapshot SessionSnapshot, maxBytes int) ([]byte, error) {
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	if len(encoded) > maxBytes {
		return nil, fmt.Errorf("session snapshot exceeds %d bytes", maxBytes)
	}
	return encoded, nil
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
			if entries[i].ID == entry.ID && len(entries) <= maxSessionIndexEntries && reflect.DeepEqual(entries[i], entry) {
				// A changed snapshot still invalidates any pending background repair.
				a.sessionIndexRevision++
				cache.revision = a.sessionIndexRevision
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
	title = strings.Join(strings.Fields(title), " ")
	if sessionID == "" {
		return errors.New("session id is required")
	}
	if title == "" {
		return errors.New("session title is required")
	}
	title = normalizeSessionIndexTitle(title)
	if a.sessionsDir == "" {
		return errors.New("session storage is not initialized")
	}
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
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
	path := a.sessionSnapshotPath(sessionID)
	var oldSnapshot, newSnapshot []byte
	hasSnapshot := false
	if oldSnapshot, err = os.ReadFile(path); err == nil {
		hasSnapshot = true
		snapshot, readErr := readCompressedSessionSnapshot(path)
		if readErr != nil {
			return readErr
		}
		snapshot.Title = title
		newSnapshot, err = marshalSessionSnapshot(snapshot, maxSessionSnapshotJSONBytes)
		if err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	indexPath := a.sessionIndexPath()
	oldIndex, indexErr := os.ReadFile(indexPath)
	hasIndex := indexErr == nil
	if indexErr != nil && !errors.Is(indexErr, os.ErrNotExist) {
		return indexErr
	}
	return commitSessionRename(path, newSnapshot, oldSnapshot, hasSnapshot, indexPath, oldIndex, hasIndex, func() error {
		return a.writeSessionIndexLocked(entries)
	})
}

func commitSessionRename(snapshotPath string, newSnapshot, oldSnapshot []byte, hasSnapshot bool, indexPath string, oldIndex []byte, hasIndex bool, writeIndex func() error) error {
	if hasSnapshot {
		if err := writeCompressedJSONAtomic(snapshotPath, newSnapshot); err != nil {
			return err
		}
	}
	if err := writeIndex(); err != nil {
		rollbackSessionRenameFiles(snapshotPath, oldSnapshot, hasSnapshot, indexPath, oldIndex, hasIndex)
		return fmt.Errorf("save renamed session index: %w", err)
	}
	return nil
}

func rollbackSessionRenameFiles(snapshotPath string, oldSnapshot []byte, hasSnapshot bool, indexPath string, oldIndex []byte, hasIndex bool) {
	if hasSnapshot {
		_ = writeAtomicBytes(snapshotPath, oldSnapshot, 0o600)
	}
	if hasIndex {
		_ = writeAtomicBytes(indexPath, oldIndex, 0o600)
	} else {
		_ = os.Remove(indexPath)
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

	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	return a.upsertSessionIndexLocked(entry)
}

func (a *App) deleteSessionRecords(sessionID string) error {
	// Skipped handoff records are logged after sessionMu is released: the error
	// logger takes a.mu, and nothing holding a.mu takes sessionMu. The logging
	// defer is registered first, so it runs after the unlock defer.
	var unreadable []string
	defer func() {
		for _, path := range unreadable {
			a.logAppError("skip unreadable workspace handoff", "path", path)
		}
	}()

	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()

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
	a.sessionIndexRevision++
	if path := a.sessionSnapshotPath(sessionID); path != "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	entries, err := a.readSessionIndexLocked()
	if err != nil {
		return err
	}
	filtered := entries[:0]
	for _, entry := range entries {
		if entry.ID != sessionID {
			filtered = append(filtered, entry)
		}
	}
	return a.writeSessionIndexLocked(filtered)
}

func (a *App) sessionSnapshotPath(sessionID string) string {
	if a.sessionsDir == "" {
		return ""
	}
	return filepath.Join(a.sessionsDir, url.PathEscape(strings.TrimSpace(sessionID))+".json.gz")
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
	return cloneSessionIndexEntries(cache.entries), nil
}

// sessionIndexCacheLocked returns the parsed index that matches the file on
// disk, re-reading it when the cached copy no longer does. It returns nil when
// there is no index file at all. sessionMu must be held, and the returned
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
	cache := &sessionIndexCache{
		path:     path,
		revision: a.sessionIndexRevision,
		size:     info.Size(),
		modTime:  info.ModTime(),
		entries:  entries,
	}
	a.sessionIndexCache = cache
	return cache, nil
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

func (a *App) writeSessionIndexLocked(entries []SessionIndexEntry) error {
	return a.writeNormalizedSessionIndexLocked(normalizeSessionIndexEntries(entries))
}

func (a *App) writeNormalizedSessionIndexLocked(entries []SessionIndexEntry) error {
	path := a.sessionIndexPath()
	if path == "" {
		return nil
	}
	entries = pruneSessionIndexEntries(entries)
	if err := writeSessionIndexFile(path, entries); err != nil {
		return err
	}
	a.sessionIndexRevision++
	// The normalized list just written is exactly what a re-read would produce,
	// so the next read does not have to parse the file again. The caller provided
	// a fresh slice, so the cache owns it.
	if info, err := os.Stat(path); err == nil {
		a.sessionIndexCache = &sessionIndexCache{
			path:     path,
			revision: a.sessionIndexRevision,
			size:     info.Size(),
			modTime:  info.ModTime(),
			entries:  entries,
		}
	} else {
		a.sessionIndexCache = nil
	}
	return nil
}

// sessionIndexEncoder reuses one buffer and encoder for index writes.
// MarshalIndent allocates the compact bytes and then a second indented copy,
// and the index is rewritten for every session save.
type sessionIndexEncoder struct {
	buf *bytes.Buffer
	enc *json.Encoder
}

var sessionIndexEncoderPool = sync.Pool{New: func() any {
	buf := new(bytes.Buffer)
	enc := json.NewEncoder(buf)
	enc.SetIndent("", "  ")
	return &sessionIndexEncoder{buf: buf, enc: enc}
}}

// writeSessionIndexFile writes the indented index atomically. The pooled
// buffer is only released after the file is written, so no other goroutine can
// reuse it while the bytes are still in flight.
func writeSessionIndexFile(path string, entries []SessionIndexEntry) error {
	encoder := sessionIndexEncoderPool.Get().(*sessionIndexEncoder)
	defer sessionIndexEncoderPool.Put(encoder)
	encoder.buf.Reset()
	if err := encoder.enc.Encode(entries); err != nil {
		return err
	}
	// Encoder appends a trailing newline that MarshalIndent does not write.
	return writeAtomicBytes(path, bytes.TrimSuffix(encoder.buf.Bytes(), []byte{'\n'}), 0o600)
}

func normalizeSessionIndexEntries(entries []SessionIndexEntry) []SessionIndexEntry {
	byID := make(map[string]SessionIndexEntry, len(entries))
	for _, entry := range entries {
		entry = normalizeSessionIndexEntry(entry)
		if entry.ID == "" {
			continue
		}
		previous, exists := byID[entry.ID]
		if !exists || entry.UpdatedAt >= previous.UpdatedAt {
			byID[entry.ID] = entry
		}
	}
	result := make([]SessionIndexEntry, 0, len(byID))
	for _, entry := range byID {
		result = append(result, entry)
	}
	sort.SliceStable(result, func(i, j int) bool {
		return sessionIndexBefore(result[i], result[j])
	})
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
	now := time.Now().UnixMilli()
	if entry.CreatedAt <= 0 {
		entry.CreatedAt = now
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
	preview = strings.Join(strings.Fields(preview), " ")
	runes := []rune(preview)
	if len(runes) > maxSessionIndexFirstPromptChars {
		return string(runes[:maxSessionIndexFirstPromptChars-1]) + "\u2026"
	}
	return preview
}

func normalizeSessionIndexTitle(title string) string {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return "Session"
	}
	runes := []rune(title)
	if len(runes) > maxSessionIndexTitleChars {
		return string(runes[:maxSessionIndexTitleChars-1]) + "…"
	}
	return title
}

func normalizeSessionSnapshot(snapshot SessionSnapshot, fallbackID string) SessionSnapshot {
	snapshot.ID = strings.TrimSpace(snapshot.ID)
	if snapshot.ID == "" {
		snapshot.ID = strings.TrimSpace(fallbackID)
	}
	if snapshot.FirstPrompt == "" {
		_, snapshot.FirstPrompt, _ = summarizeSessionMessages(snapshot.Messages)
	}
	entry := normalizeSessionIndexEntry(SessionIndexEntry{
		ID:          snapshot.ID,
		Title:       snapshot.Title,
		FirstPrompt: snapshot.FirstPrompt,
		Workspace:   snapshot.Workspace,
		ExtraRoots:  snapshot.ExtraRoots,
		CreatedAt:   snapshot.CreatedAt,
		UpdatedAt:   snapshot.UpdatedAt,
	})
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
	for _, entry := range entries {
		if entry.ID != replacement.ID {
			result = append(result, entry)
		}
	}
	pos := sort.Search(len(result), func(i int) bool { return sessionIndexBefore(replacement, result[i]) })
	result = append(result, SessionIndexEntry{})
	copy(result[pos+1:], result[pos:])
	result[pos] = replacement
	return result
}

// pruneSessionIndexEntries keeps the index volume-bounded by evicting the
// oldest entries (lowest UpdatedAt) once the count exceeds
// maxSessionIndexEntries. Only metadata rows are removed: the corresponding
// snapshot/history files stay on disk and ListSessions() re-derives entries
// for them on demand, so eviction is always recoverable.
func pruneSessionIndexEntries(entries []SessionIndexEntry) []SessionIndexEntry {
	if len(entries) <= maxSessionIndexEntries {
		return entries
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return sessionIndexBefore(entries[i], entries[j])
	})
	return entries[:maxSessionIndexEntries]
}

func sessionIndexEntryFromSnapshot(snapshot SessionSnapshot) SessionIndexEntry {
	messageCount, firstPrompt, _ := summarizeSessionMessages(snapshot.Messages)
	if firstPrompt == "" {
		firstPrompt = snapshot.FirstPrompt
	}
	return normalizeSessionIndexEntry(SessionIndexEntry{
		ID:            snapshot.ID,
		Title:         snapshot.Title,
		FirstPrompt:   firstPrompt,
		Workspace:     snapshot.Workspace,
		ExtraRoots:    snapshot.ExtraRoots,
		CreatedAt:     snapshot.CreatedAt,
		UpdatedAt:     snapshot.UpdatedAt,
		ContextTokens: snapshot.ContextTokens,
		MessageCount:  messageCount,
		HasSnapshot:   true,
	})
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
func historyTranscriptEntries(history []openai.ChatCompletionMessage) iter.Seq[fastCompactEntry] {
	return func(yield func(fastCompactEntry) bool) {
		for _, m := range history {
			if isTranscriptContext(m) {
				continue
			}
			if entries, ok := decodeFastCompactHistory(m); ok {
				for _, e := range entries {
					if isTranscriptContext(openai.ChatCompletionMessage{Role: e.Role, Content: e.Content}) {
						continue
					}
					if !yield(e) {
						return
					}
				}
				continue
			}
			if m.Role != openai.ChatMessageRoleUser && m.Role != openai.ChatMessageRoleAssistant {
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
	if a.sessionsDir == "" {
		return nil
	}
	entries, err := os.ReadDir(a.sessionsDir)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json.gz") {
			continue
		}
		encoded := strings.TrimSuffix(entry.Name(), ".json.gz")
		id, err := url.PathUnescape(encoded)
		if err == nil && strings.TrimSpace(id) != "" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

func (a *App) snapshotIndexEntry(sessionID string) SessionIndexEntry {
	if snapshot, err := readCompressedSessionSnapshot(a.sessionSnapshotPath(sessionID)); err == nil {
		entry := sessionIndexEntryFromSnapshot(snapshot)
		entry.ID = sessionID
		entry.HasSnapshot = true
		return entry
	}
	entry := SessionIndexEntry{ID: sessionID, Title: "Session", HasSnapshot: true}
	if stat, err := os.Stat(a.sessionSnapshotPath(sessionID)); err == nil {
		entry.CreatedAt = stat.ModTime().UnixMilli()
		entry.UpdatedAt = entry.CreatedAt
	}
	return normalizeSessionIndexEntry(entry)
}

func (a *App) diskHistorySessionIDs() []string {
	if a.historiesDir == "" {
		return nil
	}
	entries, err := os.ReadDir(a.historiesDir)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(entries))
	seen := map[string]struct{}{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		var encoded string
		switch {
		case strings.HasSuffix(name, ".json.gz"):
			encoded = strings.TrimSuffix(name, ".json.gz")
		case strings.HasSuffix(name, ".json"):
			encoded = strings.TrimSuffix(name, ".json")
		default:
			continue
		}
		id, err := url.PathUnescape(encoded)
		if err != nil || strings.TrimSpace(id) == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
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
	if stat, err := os.Stat(a.historyDiskPaths(sessionID)[0]); err == nil {
		entry.CreatedAt = stat.ModTime().UnixMilli()
		entry.UpdatedAt = stat.ModTime().UnixMilli()
	} else if stat, err := os.Stat(a.historyDiskPaths(sessionID)[1]); err == nil {
		entry.CreatedAt = stat.ModTime().UnixMilli()
		entry.UpdatedAt = stat.ModTime().UnixMilli()
	}
	return normalizeSessionIndexEntry(entry)
}

func legacySessionSnapshot(sessionID string, history []openai.ChatCompletionMessage) SessionSnapshot {
	messages := make([]map[string]any, 0, len(history))
	for entry := range historyTranscriptEntries(history) {
		switch entry.Role {
		case openai.ChatMessageRoleUser, openai.ChatMessageRoleAssistant:
			messages = append(messages, map[string]any{"role": entry.Role, "content": entry.Content, "done": true})
		case "tool_call":
			messages = append(messages, map[string]any{
				"role": "tool_call", "name": entry.Name, "toolCallId": entry.ToolCallID,
				"purpose": entry.Purpose, "status": entry.Status, "body": entry.Content,
				"result": map[string]any{"_text": entry.Content}, "fastCompacted": true,
			})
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

func readCompressedSessionSnapshot(path string) (SessionSnapshot, error) {
	file, err := os.Open(path)
	if err != nil {
		return SessionSnapshot{}, err
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		return SessionSnapshot{}, err
	}
	defer reader.Close()
	var data []byte
	if hint := gzipUncompressedSizeHint(file); hint > 0 {
		// 按 gzip 尾部记录的长度预留容量：io.ReadAll 从 512 字节起翻倍扩容，
		// 一份几 MB 的快照要重排好几次，垃圾量是最终大小的两三倍。
		buf := bytes.NewBuffer(make([]byte, 0, hint+1))
		if _, err := buf.ReadFrom(io.LimitReader(reader, maxSessionSnapshotJSONBytes+1)); err != nil {
			return SessionSnapshot{}, err
		}
		data = buf.Bytes()
	} else if data, err = io.ReadAll(io.LimitReader(reader, maxSessionSnapshotJSONBytes+1)); err != nil {
		return SessionSnapshot{}, err
	}
	if len(data) > maxSessionSnapshotJSONBytes {
		return SessionSnapshot{}, fmt.Errorf("session snapshot exceeds %d bytes", maxSessionSnapshotJSONBytes)
	}
	var snapshot SessionSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return SessionSnapshot{}, err
	}
	return snapshot, nil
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

// gzipWriterPool reuses the flate compressor behind a gzip.Writer. A fresh
// compressor carries about a megabyte of window and hash state, and both
// snapshot and history writes create one per save.
var gzipWriterPool = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

// acquireGzipWriter hands out a pooled writer bound to w. Release it with
// releaseGzipWriter, which drops the reference to w before the writer is reused.
func acquireGzipWriter(w io.Writer) *gzip.Writer {
	writer := gzipWriterPool.Get().(*gzip.Writer)
	writer.Reset(w)
	return writer
}

func releaseGzipWriter(writer *gzip.Writer) {
	writer.Reset(io.Discard)
	gzipWriterPool.Put(writer)
}

func writeCompressedJSONAtomic(path string, data []byte) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("session snapshot path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".session-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	writer := acquireGzipWriter(tmp)
	defer releaseGzipWriter(writer)
	if _, err := writer.Write(data); err != nil {
		_ = writer.Close()
		_ = tmp.Close()
		return err
	}
	if err := writer.Close(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := replaceSessionFile(tmpPath, path); err != nil {
		return err
	}
	committed = true
	return nil
}

func writeAtomicBytes(path string, data []byte, mode os.FileMode) error {
	return writeAtomicBytesWithSync(path, data, mode, false)
}

func writeAtomicBytesWithSync(path string, data []byte, mode os.FileMode, syncData bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".index-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if syncData {
		if err := tmp.Sync(); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := replaceSessionFile(tmpPath, path); err != nil {
		return err
	}
	committed = true
	return nil
}

func replaceSessionFile(source, destination string) error {
	return atomicReplaceFile(source, destination)
}

// ── Saved history persistence ─────────────────────────────────

func (a *App) historyDiskPaths(sessionID string) []string {
	safeName := url.PathEscape(sessionID)
	return []string{
		filepath.Join(a.historiesDir, safeName+".json.gz"),
		filepath.Join(a.historiesDir, safeName+".json"),
	}
}

func (a *App) saveHistory(sessionID string, messages []openai.ChatCompletionMessage) error {
	if sessionID == "" {
		return nil
	}
	// In-memory history keeps image MultiContent so subsequent runs in this
	// process still see the images (stable prefix, prompt cache survives).
	// The legacy disk profile remains text-only. A bounded, OS-protected
	// provider payload preserves Responses replay and reasoning in the same
	// file, while omitting raw read/search/list/command observations.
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

	if a.historiesDir == "" {
		return nil
	}
	disk := sanitizeHistoryMessagesForDisk(inMemory)
	return a.writeSessionHistory(sessionID, a.modelHistoryForStorage(sessionID, disk, inMemory))
}

func (a *App) publishHistoryLocked(sessionID string, history []openai.ChatCompletionMessage, task *historyTaskBoundary, breakdown ContextBreakdown) {
	state := a.historyCacheStateLocked(sessionID)
	state.task = task
	state.lastAccess = time.Now()
	state.revision++
	a.histories[sessionID] = cloneChatMessages(history)
	a.liveBreakdown[sessionID] = breakdown
}

func (a *App) writeSessionHistory(sessionID string, payload any) error {
	paths := a.historyDiskPaths(sessionID)
	if err := writeCompressedHistoryPayload(paths[0], payload); err != nil {
		log.Printf("saveHistory: failed to write %s: %v", paths[0], err)
		return err
	}
	if err := os.Remove(paths[1]); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("saveHistory: failed to remove legacy %s: %v", paths[1], err)
	}
	return nil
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

func writeCompressedHistoryPayload(diskPath string, payload any) error {
	tmp, err := os.CreateTemp(filepath.Dir(diskPath), ".history-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	zw := acquireGzipWriter(tmp)
	defer releaseGzipWriter(zw)
	encodeErr := json.NewEncoder(zw).Encode(payload)
	closeGzipErr := zw.Close()
	closeFileErr := tmp.Close()
	if encodeErr != nil {
		return encodeErr
	}
	if closeGzipErr != nil {
		return closeGzipErr
	}
	if closeFileErr != nil {
		return closeFileErr
	}
	if err := atomicReplaceFile(tmpPath, diskPath); err != nil {
		return err
	}
	committed = true
	return nil
}

// A per-session load ticket and revision. Release drops the ticket, so an
// older disk load cannot resurrect a released/deleted session.
type historyCacheState struct {
	lastAccess              time.Time
	microcompactNoticeAfter string // Latest tool call ID when cleanup was last offered.
	task                    *historyTaskBoundary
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
	if sessionID == "" {
		return nil, nil, 0
	}
	for {
		a.mu.Lock()
		// Never repopulate from a file between dropping a session and unlinking it.
		if a.sessionMutations[sessionID] {
			a.mu.Unlock()
			return nil, nil, 0
		}
		state := a.historyCacheStateLocked(sessionID)
		state.lastAccess = time.Now()
		if history, ok := a.histories[sessionID]; ok {
			snapshot := cloneChatMessages(history)
			revision := state.revision
			a.mu.Unlock()
			return snapshot, state, revision
		}
		if state.loading != nil {
			ready := state.loading
			a.mu.Unlock()
			<-ready
			a.mu.Lock()
			current := a.historyCacheStates[sessionID] == state
			a.mu.Unlock()
			if !current {
				return nil, nil, 0
			}
			continue
		}
		ready := make(chan struct{})
		state.loading = ready
		revision := state.revision
		a.mu.Unlock()

		history, restoreReplay := a.readHistoryFromDisk(sessionID)
		a.mu.Lock()
		current := a.historyCacheStates[sessionID] == state
		if current && state.revision == revision {
			if a.histories == nil {
				a.histories = map[string][]openai.ChatCompletionMessage{}
			}
			a.invalidateSessionContextLockLocked(sessionID)
			a.histories[sessionID] = history
			if restoreReplay != nil {
				restoreReplay()
			}
		}
		state.loading = nil
		close(ready)
		a.mu.Unlock()
		if !current {
			return nil, nil, 0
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
	if a.historiesDir == "" {
		return nil, nil
	}
	paths := a.historyDiskPaths(sessionID)
	var messages []openai.ChatCompletionMessage
	loaded := false
	var restoreReplay func()
	for index, diskPath := range paths {
		file, err := os.Open(diskPath)
		if err != nil {
			continue
		}
		var source io.Reader = file
		var zr *gzip.Reader
		if index == 0 {
			zr, err = gzip.NewReader(file)
			if err != nil {
				_ = file.Close()
				continue
			}
			source = zr
		}
		data, readErr := io.ReadAll(source)
		if zr != nil {
			_ = zr.Close()
		}
		_ = file.Close()
		data = bytesTrimUTF8BOM(data)
		if readErr != nil || json.Unmarshal(data, &messages) != nil {
			continue
		}
		messages, restoreReplay = a.modelHistoryFromStorage(sessionID, data, messages)
		loaded = true
		break
	}
	if !loaded {
		return nil, nil
	}
	return sanitizeHistoryMessages(messages), restoreReplay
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
	if _, compacting := a.compactingSessions[sessionID]; compacting {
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
	}); err != nil {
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
