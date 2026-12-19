// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	openingSuggestionLimit = 3
	openingPromptRunes     = 48
	openingSnapshotBytes   = 16 << 10
	openingSnapshotSamples = 6
)

// WorkspaceOpeningSuggestions is a background-only, read-only query. The
// session index is already bounded and deduplicated by session ID. Its previews
// collapse whitespace and can skip an empty first turn: never send a preview.
// Verify the leading user row of shortlisted snapshots, not entire transcripts.
func (a *App) WorkspaceOpeningSuggestions(ctx context.Context, workspace string) []string {
	if ctx.Err() != nil || !filepath.IsAbs(workspace) {
		return nil
	}
	workspace = filepath.Clean(workspace)
	entries, err := a.ListSessionIndex()
	if err != nil || ctx.Err() != nil {
		return nil
	}

	// Primary workspace only. In particular, /A and /a can be different
	// workspaces on a case-sensitive volume even on macOS.
	byPreview := make(map[string][]*SessionIndexEntry)
	for i := range entries {
		e := &entries[i]
		if eligibleOpeningSession(e, workspace) {
			byPreview[e.FirstPrompt] = append(byPreview[e.FirstPrompt], e)
		}
	}
	var groups [][]*SessionIndexEntry
	for _, group := range byPreview {
		if len(group) < 2 {
			continue
		}
		// Reopening or renaming an old conversation is not a new opening.
		sort.Slice(group, func(i, j int) bool {
			if group[i].CreatedAt != group[j].CreatedAt {
				return group[i].CreatedAt > group[j].CreatedAt
			}
			return group[i].ID < group[j].ID
		})
		groups = append(groups, group)
	}
	sort.Slice(groups, func(i, j int) bool {
		x, y := groups[i], groups[j]
		if len(x) != len(y) {
			return len(x) > len(y)
		}
		if x[0].CreatedAt != y[0].CreatedAt {
			return x[0].CreatedAt > y[0].CreatedAt
		}
		return x[0].FirstPrompt < y[0].FirstPrompt
	})

	var result []string
	for _, group := range groups[:min(len(groups), 2*openingSuggestionLimit)] {
		seen := make(map[string]bool)
		for _, e := range group[:min(len(group), openingSnapshotSamples)] {
			if ctx.Err() != nil {
				return nil
			}
			text := a.snapshotOpeningText(e, workspace)
			if text == "" {
				continue
			}
			// Require the exact text, including case and internal spaces,
			// in two distinct sessions, not just two equal list previews.
			if seen[text] {
				result = append(result, text)
				break
			}
			seen[text] = true
		}
		if len(result) == openingSuggestionLimit {
			break
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return result
}

func eligibleOpeningSession(e *SessionIndexEntry, workspace string) bool {
	return e.HasSnapshot && filepath.Clean(e.Workspace) == workspace &&
		!strings.HasPrefix(e.ID, "scheduled:") && eligibleOpeningText(e.FirstPrompt)
}

func eligibleOpeningText(text string) bool {
	return text != "" && utf8.RuneCountInString(text) <= openingPromptRunes &&
		!strings.HasPrefix(text, turnNoticePrefix) && !strings.HasPrefix(text, "<prompt-block") &&
		strings.IndexFunc(text, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func (a *App) snapshotOpeningText(e *SessionIndexEntry, workspace string) string {
	// API runs project model history into the same snapshot format. They may
	// be automated, and the projection can lose the original attachments.
	if _, err := os.Stat(a.apiRunPath(e.ID)); !os.IsNotExist(err) {
		return ""
	}
	path := a.sessionSnapshotPath(e.ID)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		path = a.legacySessionSnapshotPath(e.ID)
	}
	text, hasRef := boundedOpeningText(path, e, workspace, false)
	if hasRef {
		// Only a referenced opening row needs the model text table. Keep
		// the same fixed read cap; ordinary rows recover without this pass.
		text, _ = boundedOpeningText(path, e, workspace, true)
	}
	return text
}

func boundedOpeningText(path string, e *SessionIndexEntry, workspace string, hydrate bool) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	r, err := gzip.NewReader(io.LimitReader(f, openingSnapshotBytes))
	if err != nil {
		return "", false
	}
	defer r.Close()
	d := json.NewDecoder(io.LimitReader(r, openingSnapshotBytes))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return "", false
	}
	return openingSnapshotTextFields(d, e, workspace, hydrate)
}

func openingSnapshotTextFields(d *json.Decoder, e *SessionIndexEntry, workspace string, hydrate bool) (string, bool) {
	var id, root string
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return "", false
		}
		switch key {
		case "storageVersion":
			var version int
			if d.Decode(&version) != nil || version != sessionRecordVersion {
				return "", false
			}
			if hydrate {
				return canonicalOpeningText(d, e, workspace), false
			}
		case "snapshot":
			if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
				return "", false
			}
			return openingSnapshotTextFields(d, e, workspace, false)
		case "id":
			err = d.Decode(&id)
		case "workspace":
			err = d.Decode(&root)
		case "messages":
			if id != e.ID || filepath.Clean(root) != workspace {
				return "", false
			}
			return openingTextRow(d, e.FirstPrompt)
		default:
			var skip json.RawMessage
			err = d.Decode(&skip)
		}
		if err != nil {
			return "", false
		}
	}
	return "", false
}

func canonicalOpeningText(d *json.Decoder, entry *SessionIndexEntry, workspace string) string {
	// The same decoder limits both legacy and canonical reads. Never inflate
	// a large container just to offer an opening suggestion.
	var record diskSessionRecord
	record.Version = sessionRecordVersion
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return ""
		}
		switch key {
		case "snapshot":
			err = d.Decode(&record.Snapshot)
		case "history":
			err = d.Decode(&record.History)
		default:
			var skip json.RawMessage
			err = d.Decode(&skip)
		}
		if err != nil {
			return ""
		}
	}
	if token, err := d.Token(); err != nil || token != json.Delim('}') {
		return ""
	}
	snapshot, err := record.presentation()
	if err != nil || snapshot.ID != entry.ID || filepath.Clean(snapshot.Workspace) != workspace {
		return ""
	}
	messages, err := json.Marshal(snapshot.Messages)
	if err != nil {
		return ""
	}
	text, _ := openingTextRow(json.NewDecoder(bytes.NewReader(messages)), entry.FirstPrompt)
	return text
}

func openingTextRow(d *json.Decoder, preview string) (string, bool) {
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return "", false
	}
	for d.More() {
		var row struct {
			Role, Name, Content string
			Attachments         []json.RawMessage
			TranscriptSummary   bool
			HistoryRef          int `json:"_allyHistoryTextV1"`
		}
		if d.Decode(&row) != nil || row.TranscriptSummary {
			return "", false
		}
		if row.Role == "system" || row.Role == "notice" {
			continue
		}
		if row.Role != "user" || row.Name == requestContextMessageName || len(row.Attachments) > 0 {
			return "", false
		}
		text := strings.TrimSpace(row.Content)
		if row.HistoryRef > 0 && text == "" {
			return "", true
		}
		if !eligibleOpeningText(text) || normalizeSessionIndexPreview(text) != preview {
			return "", false
		}
		return text, false
	}
	return "", false
}
