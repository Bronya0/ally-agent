// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

type memoryHit struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Excerpt string `json:"excerpt"`
	Offset  int    `json:"offset,omitempty"`
}

func (s *sessionDatabase) existingWorkspace(workspace string) *workspaceDatabase {
	if strings.TrimSpace(workspace) == "" {
		return nil
	}
	key := sessionWorkspaceKey(workspace)
	s.mu.RLock()
	w := s.workspaces[key]
	s.mu.RUnlock()
	s.warmPool(w)
	return w
}

// Both modes address the same visible text. Explore records expose only their
// indexed fields, never the underlying tool arguments or output.
const memoryText = `CASE WHEN m.kind='assistant' THEN m.body
 ELSE trim(m.purpose || char(10) || m.resources || char(10) || m.receipt, char(10)) END`

func memoryExcerpt(text, term string) (string, int) {
	folded := strings.ToLower(text)
	start := 0
	if at := strings.Index(folded, strings.ToLower(term)); at >= 0 {
		start = max(0, utf8.RuneCountInString(folded[:at])-15)
	}
	// Avoid copying an entire long reply into a rune slice for one excerpt.
	tail := text
	for range start {
		_, n := utf8.DecodeRuneInString(tail)
		tail = tail[n:]
	}
	return truncateRunes(tail, 80), start
}

func (s *sessionDatabase) search(ctx context.Context, workspace string, keywords ...string) ([]memoryHit, error) {
	if len(keywords) == 0 || len(keywords) > 6 {
		return nil, codedToolError("E_BAD_ARGS", errors.New("provide 1–6 keywords"))
	}
	var phrases, conditions []string
	var args []any
	var anchor string
	total := 0
	for _, word := range keywords {
		word = strings.TrimSpace(word)
		n := utf8.RuneCountInString(word)
		total += n
		if n == 0 || total > 120 || strings.ContainsRune(word, 0) {
			return nil, codedToolError("E_BAD_ARGS", errors.New("keywords must be nonempty and total at most 120 characters"))
		}
		if n > utf8.RuneCountInString(anchor) {
			anchor = word
		}
		if n >= 3 {
			phrases = append(phrases, `"`+strings.ReplaceAll(word, `"`, `""`)+`"`)
		} else {
			// FTS5 trigram cannot match one- or two-character terms.
			conditions = append(conditions, "instr(lower("+memoryText+"),lower(?))>0")
			args = append(args, word)
		}
	}
	w := s.existingWorkspace(workspace)
	out := make([]memoryHit, 0, 5)
	if w == nil {
		return out, nil
	}
	query := `SELECT m.uid,m.kind,` + memoryText + ` FROM memory_source m JOIN sessions s ON s.id=m.session_id `
	order := "s.updated_at DESC,m.id DESC"
	if len(phrases) > 0 {
		query += "JOIN memory_fts ON memory_fts.rowid=m.id "
		conditions = append(conditions, "memory_fts MATCH ?")
		args = append(args, strings.Join(phrases, " AND "))
		order = "bm25(memory_fts)," + order
	}
	rows, err := w.db.QueryContext(ctx, query+"WHERE "+strings.Join(conditions, " AND ")+" ORDER BY "+order+" LIMIT 5", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var h memoryHit
		var text string
		if err = rows.Scan(&h.ID, &h.Kind, &text); err != nil {
			return nil, err
		}
		h.Excerpt, h.Offset = memoryExcerpt(text, anchor)
		out = append(out, h)
	}
	return out, rows.Err()
}

type memoryPage struct {
	Content    string `json:"content"`
	NextOffset *int   `json:"nextOffset,omitempty"`
}

func (s *sessionDatabase) readMemory(ctx context.Context, workspace, id string, offset int) (memoryPage, error) {
	var page memoryPage
	if offset < 0 || utf8.RuneCountInString(id) > 128 {
		return page, codedToolError("E_BAD_ARGS", errors.New("invalid memory id or offset"))
	}
	w := s.existingWorkspace(workspace)
	if w == nil {
		return page, sql.ErrNoRows
	}
	// One record per page. SQLite substr and the continuation both count
	// Unicode characters. Fetch one extra character to detect the last page.
	const size = 1000
	err := w.db.QueryRowContext(ctx, `SELECT substr(`+memoryText+`,?+1,?) FROM memory_source m
 JOIN sessions s ON s.id=m.session_id WHERE m.uid=?`, offset, size+1, id).Scan(&page.Content)
	if err != nil {
		return page, err
	}
	if page.Content == "" && offset > 0 {
		return page, codedToolError("E_BAD_ARGS", errors.New("offset exceeds memory content"))
	}
	if utf8.RuneCountInString(page.Content) > size {
		_, n := utf8.DecodeLastRuneInString(page.Content)
		page.Content = page.Content[:len(page.Content)-n]
		next := offset + size
		page.NextOffset = &next
	}
	return page, nil
}

func execMemory(a *App, call toolCall) (any, []string, error) {
	var req struct {
		Keywords []string `json:"keywords"`
		ID       string   `json:"id"`
		Offset   int      `json:"offset"`
	}
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	req.ID = strings.TrimSpace(req.ID)
	search := len(req.Keywords) > 0
	if search == (req.ID != "") || search && req.Offset != 0 {
		return nil, warnings, codedToolError("E_BAD_ARGS", errors.New("provide keywords or id with optional offset"))
	}
	if a.sessionDB == nil {
		return nil, warnings, errors.New("session database not available")
	}
	ctx, cancel := context.WithTimeout(call.ctx, 3*time.Second)
	defer cancel()
	if search {
		hits, err := a.sessionDB.search(ctx, call.cfg.Workspace, req.Keywords...)
		return map[string]any{"hits": hits}, warnings, err
	}
	page, err := a.sessionDB.readMemory(ctx, call.cfg.Workspace, req.ID, req.Offset)
	if errors.Is(err, sql.ErrNoRows) {
		err = errors.New("memory not found in current workspace")
	}
	return page, warnings, err
}
