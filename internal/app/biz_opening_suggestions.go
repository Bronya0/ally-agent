// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"compress/gzip"
	"context"
	"encoding/json"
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
	f, err := os.Open(a.sessionSnapshotPath(e.ID))
	if err != nil {
		return ""
	}
	defer f.Close()
	r, err := gzip.NewReader(io.LimitReader(f, openingSnapshotBytes))
	if err != nil {
		return ""
	}
	defer r.Close()
	d := json.NewDecoder(io.LimitReader(r, openingSnapshotBytes))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return ""
	}
	// SessionSnapshot writes identity before messages. Fail closed for
	// unknown layouts, stale indexes, or a header larger than the budget.
	var id, root string
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return ""
		}
		switch key {
		case "id":
			err = d.Decode(&id)
		case "workspace":
			err = d.Decode(&root)
		case "messages":
			if id != e.ID || filepath.Clean(root) != workspace {
				return ""
			}
			return firstOpeningText(d, e.FirstPrompt)
		default:
			var skip json.RawMessage
			err = d.Decode(&skip)
		}
		if err != nil {
			return ""
		}
	}
	return ""
}

func firstOpeningText(d *json.Decoder, preview string) string {
	if tok, err := d.Token(); err != nil || tok != json.Delim('[') {
		return ""
	}
	for d.More() {
		var row struct {
			Role, Name, Content string
			Attachments         []json.RawMessage
			TranscriptSummary   bool
		}
		if d.Decode(&row) != nil || row.TranscriptSummary {
			return ""
		}
		if row.Role == "system" || row.Role == "notice" {
			continue
		}
		text := strings.TrimSpace(row.Content)
		if row.Role != "user" || row.Name == requestContextMessageName || len(row.Attachments) > 0 ||
			!eligibleOpeningText(text) || normalizeSessionIndexPreview(text) != preview {
			return ""
		}
		return text
	}
	return ""
}
