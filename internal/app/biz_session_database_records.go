// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	openai "github.com/sashabaranov/go-openai"
)

type databaseRecord struct {
	parts          databaseParts
	snapshot       any // SQL NULL means no persisted presentation
	ui, model      []databaseRow
	hasHistory     bool
	updatedAt      int64
	state          string
	replay         []byte
	compactSummary bool
}
type databaseRow struct {
	uid, kind, payload, body    string
	hasBody, recall             bool
	purpose, resources, receipt string
	digest                      [32]byte
	payloadVersion              int
}

func prepareDatabaseRecord(record diskSessionRecord, parts databaseParts) (*databaseRecord, error) {
	p := &databaseRecord{parts: parts, hasHistory: len(record.History) != 0, updatedAt: record.HistoryUpdatedAt, state: "{}"}
	var history []json.RawMessage
	if parts&databaseModel != 0 && p.hasHistory {
		if err := json.Unmarshal(record.History, &history); err != nil {
			return nil, err
		}
	}
	if len(history) != 0 {
		var first map[string]json.RawMessage
		if err := json.Unmarshal(history[0], &first); err != nil {
			return nil, err
		}
		state := map[string]json.RawMessage{}
		changed := false
		for _, key := range []string{protectedModelStateField, "ally_tool_status_v1", "ally_tool_metadata_v1", "ally_task_v1"} {
			if v, ok := first[key]; ok {
				if key == protectedModelStateField && json.Unmarshal(v, &p.replay) == nil && len(p.replay) > 0 {
					// Store the existing OS-sealed bytes as binary, never decrypt.
				} else {
					state[key] = v
				}
				delete(first, key)
				changed = true
			}
		}
		if changed {
			b, e := json.Marshal(state)
			if e != nil {
				return nil, e
			}
			p.state = string(b)
			history[0], e = json.Marshal(first)
			if e != nil {
				return nil, e
			}
		}
	}
	for _, raw := range history {
		row, err := makeDatabaseRow(raw, false)
		if err != nil {
			return nil, err
		}
		p.model = append(p.model, row)
	}
	if parts&databasePresentation == 0 {
		return p, nil
	}
	var presentation []map[string]any
	if record.Snapshot != nil {
		snapshot, err := record.presentation()
		if err != nil {
			return nil, err
		}
		presentation = snapshot.Messages
		snapshot.Messages = nil
		env, err := json.Marshal(snapshot)
		if err != nil {
			return nil, err
		}
		p.snapshot = string(env)
	} else if p.hasHistory {
		// History-only records use the same bounded synthetic presentation as
		// the existing session loader. It is indexed but not marked as a UI snapshot.
		var messages []openai.ChatCompletionMessage
		if err := json.Unmarshal(record.History, &messages); err != nil {
			return nil, err
		}
		presentation = legacySessionSnapshot("", messages).Messages
	}
	if len(presentation) > 0 {
		p.compactSummary = presentation[0]["transcriptSummary"] == true
	}
	for _, obj := range presentation {
		row, err := makeDatabaseUIRow(obj)
		if err != nil {
			return nil, err
		}
		p.ui = append(p.ui, row)
	}
	return p, nil
}

func makeDatabaseRow(raw json.RawMessage, visible bool) (databaseRow, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return databaseRow{}, err
	}
	if obj == nil {
		return databaseRow{}, errors.New("invalid null conversation record")
	}
	var row databaseRow
	_ = json.Unmarshal(obj["role"], &row.kind)
	if row.kind == "" {
		row.kind = "unknown"
	}
	if content, ok := obj["content"]; ok {
		if len(content) > 0 && content[0] == '"' && json.Unmarshal(content, &row.body) == nil {
			row.hasBody = true
			delete(obj, "content")
		}
	}
	if visible {
		var summary bool
		_ = json.Unmarshal(obj["transcriptSummary"], &summary)
		if summary {
			row.kind = "summary"
		}
		row.recall = row.kind == "assistant" && row.hasBody && strings.TrimSpace(row.body) != "" && !summary
		if row.kind == "tool_call" {
			setExploreRecall(&row, obj)
		}
	}
	payload, err := json.Marshal(obj)
	if err != nil {
		return row, err
	}
	row.payload = string(payload)
	row.fingerprint()
	return row, nil
}

func (row *databaseRow) fingerprint() {
	// Hash the semantic row, including the recall projection. Positions are
	// occurrence identities, not content hashes, so repeated replies stay distinct.
	h := sha256.New()
	var prefix [32]byte
	flags := strconv.FormatBool(row.hasBody) + " " + strconv.FormatBool(row.recall)
	for _, v := range []string{row.kind, row.payload, row.body, row.purpose, row.resources, row.receipt, flags} {
		_, _ = h.Write(append(strconv.AppendInt(prefix[:0], int64(len(v)), 10), ':'))
		_, _ = h.Write([]byte(v))
	}
	copy(row.digest[:], h.Sum(nil))
}
func makeDatabaseUIRow(obj map[string]any) (databaseRow, error) {
	if obj == nil {
		return databaseRow{}, errors.New("invalid null conversation record")
	}
	row := databaseRow{kind: stringValue(obj["role"])}
	if row.kind == "" {
		row.kind = "unknown"
	}
	if body, ok := obj["content"].(string); ok {
		row.body, row.hasBody = body, true
		obj = maps.Clone(obj)
		delete(obj, "content")
	}
	if obj["transcriptSummary"] == true {
		row.kind = "summary"
	}
	row.recall = row.kind == "assistant" && row.hasBody && strings.TrimSpace(row.body) != ""
	payload, err := json.Marshal(obj)
	if err != nil {
		return row, err
	}
	row.payload = string(payload)
	if row.kind == "tool_call" {
		var fields map[string]json.RawMessage
		if err = json.Unmarshal(payload, &fields); err != nil {
			return row, err
		}
		setExploreRecall(&row, fields)
	}
	row.fingerprint()
	return row, nil
}

func setExploreRecall(row *databaseRow, obj map[string]json.RawMessage) {
	var name string
	_ = json.Unmarshal(obj["name"], &name)
	if name == "" {
		_ = json.Unmarshal(obj["toolName"], &name)
	}
	switch normalizeToolName(name) {
	case "command", "read", "remote_read", "remote_run_command", "run_code", "grep", "list_files":
	default:
		return
	}
	_ = json.Unmarshal(obj["purpose"], &row.purpose)
	var args map[string]json.RawMessage
	var rawArgs string
	if json.Unmarshal(obj["args"], &rawArgs) == nil {
		_ = json.Unmarshal([]byte(rawArgs), &args)
	} else {
		_ = json.Unmarshal(obj["args"], &args)
	}
	if row.purpose == "" {
		_ = json.Unmarshal(args["purpose"], &row.purpose)
	}
	// Only structured paths, never shell commands, full arguments or stdout.
	var paths []string
	addPaths := func(fields map[string]json.RawMessage) {
		for _, key := range []string{"path", "file", "file_path", "cwd"} {
			var path string
			if json.Unmarshal(fields[key], &path) == nil && path != "" {
				paths = append(paths, path)
			}
		}
		for _, key := range []string{"paths", "files"} {
			var values []json.RawMessage
			if json.Unmarshal(fields[key], &values) != nil {
				continue
			}
			for _, v := range values {
				var path string
				if json.Unmarshal(v, &path) != nil {
					var item struct{ Path string }
					_ = json.Unmarshal(v, &item)
					path = item.Path
				}
				if path != "" {
					paths = append(paths, path)
				}
				if len(paths) >= 16 {
					break
				}
			}
		}
	}
	addPaths(args)
	var result map[string]json.RawMessage
	_ = json.Unmarshal(obj["result"], &result)
	addPaths(result)
	var alias string
	if strings.HasPrefix(normalizeToolName(name), "remote_") && json.Unmarshal(args["alias"], &alias) == nil && alias != "" {
		paths = append(paths, "SSH "+alias)
	}
	seen := map[string]bool{}
	unique := paths[:0]
	for _, path := range paths {
		if !seen[path] {
			unique = append(unique, path)
			seen[path] = true
		}
		if len(unique) >= 16 {
			break
		}
	}
	paths = unique
	var status string
	_ = json.Unmarshal(obj["status"], &status)
	row.purpose = utf8Prefix(strings.TrimSpace(row.purpose), 1024)
	row.resources = utf8Prefix(strings.Join(paths, "\n"), 2048)
	// Only a model-authored micro-compaction conclusion, not archived raw
	// tool excerpts or arbitrary result JSON, is a searchable receipt.
	var conclusion string
	_ = json.Unmarshal(obj["trimmedReason"], &conclusion)
	row.receipt = status
	for _, key := range []string{"exitCode", "count", "hits", "errorCode"} {
		if raw := result[key]; len(raw) > 0 {
			var scalar any
			if json.Unmarshal(raw, &scalar) == nil {
				switch scalar.(type) {
				case float64, bool, string:
					row.receipt += " " + key + "=" + utf8Prefix(fmt.Sprint(scalar), 80)
				}
			}
		}
	}
	if conclusion != "" {
		row.receipt += " " + utf8Prefix(conclusion, 768)
	}

	row.recall = row.purpose != "" || row.resources != "" || conclusion != ""

}

// A committed projection prefix is just a length and digest, not a cached
// transcript. The common append-only path never rescans existing SQLite rows.
type databaseProjectionState struct {
	known  bool
	count  int
	digest [32]byte
}
type databaseProjectionStates struct{ model, ui databaseProjectionState }

func projectionDigest(rows []databaseRow) [32]byte {
	h := sha256.New()
	for _, row := range rows {
		_, _ = h.Write(row.digest[:])
	}
	var digest [32]byte
	copy(digest[:], h.Sum(nil))
	return digest
}

func (p *databaseRecord) write(tx *sqliteWriteTx, id string, states *databaseProjectionStates) error {
	changed := map[int64]struct{}{}
	if p.parts&databaseModel != 0 {
		if p.hasHistory {
			if _, err := tx.Exec(`INSERT INTO contexts(session_id,scope,updated_at,state_json,replay_state) VALUES(?,'main',?,?,?)
 ON CONFLICT(session_id,scope) DO UPDATE SET revision=revision+1,updated_at=excluded.updated_at,state_json=excluded.state_json,replay_state=excluded.replay_state`, id, p.updatedAt, p.state, p.replay); err != nil {
				return err
			}
		} else if _, err := tx.Exec("DELETE FROM contexts WHERE session_id=? AND scope='main'", id); err != nil {
			return err
		}
		if err := writeDatabaseRows(tx, id, "model", p.model, &states.model, changed); err != nil {
			return err
		}
	}
	if p.parts&databasePresentation != 0 {
		if _, err := tx.Exec("UPDATE sessions SET snapshot_json=? WHERE id=? AND snapshot_json IS NOT ?", p.snapshot, id, p.snapshot); err != nil {
			return err
		}
		if p.compactSummary && len(p.ui) > 0 {
			var oldKind string
			var oldBody sql.NullString
			err := tx.QueryRow("SELECT r.kind,t.body FROM records r LEFT JOIN texts t ON t.id=r.text_id WHERE r.session_id=? AND r.scope='main' AND r.projection='ui' AND r.seq=0", id).Scan(&oldKind, &oldBody)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil && (oldKind != "summary" || oldBody.String != p.ui[0].body) {
				var offset int
				if err = tx.QueryRow("SELECT coalesce(max(seq),-1)+1 FROM records WHERE session_id=? AND scope='main' AND projection='archive'", id).Scan(&offset); err != nil {
					return err
				}
				if _, err = tx.Exec("UPDATE records SET projection='archive',seq=seq+? WHERE session_id=? AND scope='main' AND projection='ui'", offset, id); err != nil {
					return err
				}
				states.ui = databaseProjectionState{known: true, digest: projectionDigest(nil)}
			}
		}
		if err := writeDatabaseRows(tx, id, "ui", p.ui, &states.ui, changed); err != nil {
			return err
		}
	}
	// Ordinary append touches only the added/changed text IDs. Search-index
	// reconciliation and orphan collection no longer rescan all history.
	ids := make([]int64, 0, len(changed))
	for id := range changed {
		ids = append(ids, id)
	}
	for len(ids) > 0 {
		n := min(128, len(ids))
		batch := ids[:n]
		ids = ids[n:]
		if err := reconcileModelRecall(tx, id, batch); err != nil {
			return err
		}
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		args := []any{id}
		for _, tid := range batch {
			args = append(args, tid)
		}
		if _, err := tx.Exec(`DELETE FROM texts WHERE session_id=? AND id IN (`+placeholders+`) AND NOT EXISTS
 (SELECT 1 FROM records WHERE records.session_id=texts.session_id AND records.text_id=texts.id)`, args...); err != nil {
			return err
		}
	}
	return nil
}

func writeDatabaseRows(tx *sqliteWriteTx, id, projection string, wanted []databaseRow, state *databaseProjectionState, changed map[int64]struct{}) error {
	next := databaseProjectionState{known: true, count: len(wanted), digest: projectionDigest(wanted)}
	var writer *databaseRowWriter
	defer func() {
		if writer != nil {
			writer.close()
		}
	}()
	insert := func(i int, row databaseRow) error {
		if writer == nil {
			var err error
			writer, err = newDatabaseRowWriter(tx)
			if err != nil {
				return err
			}
		}
		return writer.insert(id, "main", projection, i, row, changed)
	}
	if state.known && state.count <= len(wanted) && state.digest == projectionDigest(wanted[:state.count]) {
		for i := state.count; i < len(wanted); i++ {
			if err := insert(i, wanted[i]); err != nil {
				return err
			}
		}
		*state = next
		return nil
	}
	type stored struct {
		id     int64
		digest []byte
		text   sql.NullInt64
	}
	rows, err := tx.Query("SELECT id,seq,fingerprint,text_id FROM records WHERE session_id=? AND scope='main' AND projection=? ORDER BY seq", id, projection)
	if err != nil {
		return err
	}
	existing := map[int]stored{}
	for rows.Next() {
		var seq int
		var r stored
		if err = rows.Scan(&r.id, &seq, &r.digest, &r.text); err != nil {
			break
		}
		existing[seq] = r
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return err
	}
	var del *sql.Stmt
	defer func() {
		if del != nil {
			_ = del.Close()
		}
	}()
	remove := func(old stored) error {
		if del == nil {
			var e error
			del, e = tx.Prepare("DELETE FROM records WHERE id=?")
			if e != nil {
				return e
			}
		}
		if _, e := del.ExecContext(tx.ctx, old.id); e != nil {
			return e
		}
		if old.text.Valid {
			changed[old.text.Int64] = struct{}{}
		}
		return nil
	}
	for i, row := range wanted {
		if old, ok := existing[i]; ok {
			delete(existing, i)
			if bytes.Equal(old.digest, row.digest[:]) {
				continue
			}
			if err = remove(old); err != nil {
				return err
			}
		}
		if err = insert(i, row); err != nil {
			return err
		}
	}
	for _, old := range existing {
		if err = remove(old); err != nil {
			return err
		}
	}
	*state = next
	return nil
}

// The desktop supplies the selected visible user occurrence. Refuse a stale
// selection rather than deleting a different question with identical text.
func databaseSnapshotCut(snapshot SessionSnapshot, request TruncateSessionHistoryRequest) (int, error) {
	var users []int
	for i, row := range snapshot.Messages {
		if row["role"] == "user" {
			users = append(users, i)
		}
	}
	ordinal := request.UserMessageIndex
	if request.UserTurnsFromEnd > 0 {
		ordinal = len(users) - request.UserTurnsFromEnd
	}
	if ordinal < 0 || ordinal >= len(users) {
		return 0, errors.New("stored transcript no longer matches selected question")
	}
	index := users[ordinal]
	expected := strings.TrimSpace(request.ExpectedContent)
	if expected != "" && strings.TrimSpace(stringValue(snapshot.Messages[index]["content"])) != expected {
		return 0, errors.New("stored transcript no longer matches selected question")
	}
	return index, nil
}

// Prepare the repeated statements once per batch/transaction. New text uses
// RETURNING, duplicate text is verified against its existing body.
type databaseRowWriter struct {
	tx                                                             *sqliteWriteTx
	textInsert, textLookup, recordInsert, contextInsert, ftsInsert *sql.Stmt
}

func newDatabaseRowWriter(tx *sqliteWriteTx) (*databaseRowWriter, error) {
	w := &databaseRowWriter{tx: tx}
	statements := []struct {
		dst   **sql.Stmt
		query string
	}{
		{&w.textInsert, "INSERT INTO texts(session_id,digest,body) VALUES(?,?,?) ON CONFLICT(session_id,digest) DO NOTHING RETURNING id"},
		{&w.textLookup, "SELECT id,body FROM texts WHERE session_id=? AND digest=?"},
		{&w.recordInsert, `INSERT INTO records(uid,session_id,scope,projection,seq,kind,text_id,payload,payload_version,fingerprint,recall,purpose,resources,receipt) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`},
		{&w.contextInsert, "INSERT INTO context_items VALUES(?,?,?,?)"},
		{&w.ftsInsert, "INSERT INTO memory_fts(rowid,body,purpose,resources,receipt) VALUES(?,?,?,?,?)"},
	}
	for _, s := range statements {
		stmt, err := tx.Prepare(s.query)
		if err != nil {
			w.close()
			return nil, err
		}
		*s.dst = stmt
	}
	return w, nil
}
func (w *databaseRowWriter) close() {
	for _, stmt := range []*sql.Stmt{w.textInsert, w.textLookup, w.recordInsert, w.contextInsert, w.ftsInsert} {
		if stmt != nil {
			_ = stmt.Close()
		}
	}
}
func (w *databaseRowWriter) insert(id, scope, projection string, i int, row databaseRow, changed map[int64]struct{}) error {
	ctx := w.tx.ctx
	var textID any
	if row.hasBody {
		digest := sha256.Sum256([]byte(row.body))
		var tid int64
		err := w.textInsert.QueryRowContext(ctx, id, digest[:], row.body).Scan(&tid)
		if errors.Is(err, sql.ErrNoRows) {
			var actual string
			if err = w.textLookup.QueryRowContext(ctx, id, digest[:]).Scan(&tid, &actual); err != nil {
				return err
			}
			if actual != row.body {
				return errors.New("session text digest collision")
			}
		} else if err != nil {
			return err
		}
		textID = tid
		if changed != nil {
			changed[tid] = struct{}{}
		}
	}
	uid := row.uid
	if uid == "" {
		uid = uuid.NewString()
	}
	version := row.payloadVersion
	if version == 0 {
		version = 1
	}
	result, err := w.recordInsert.ExecContext(ctx, uid, id, scope, projection, i, row.kind, textID, row.payload, version, row.digest[:], row.recall, row.purpose, row.resources, row.receipt)
	if err != nil {
		return err
	}
	rid, err := result.LastInsertId()
	if err != nil {
		return err
	}
	if projection == "model" {
		if _, err = w.contextInsert.ExecContext(ctx, id, scope, i, rid); err != nil {
			return err
		}
	}
	if row.recall {
		body := ""
		if row.kind == "assistant" {
			body = row.body
		}
		if _, err = w.ftsInsert.ExecContext(ctx, rid, body, row.purpose, row.resources, row.receipt); err != nil {
			return err
		}
	}
	return nil
}

type movedDatabaseRow struct {
	scope, projection string
	seq               int
	row               databaseRow
}

func (w *workspaceDatabase) moveRows(id string) ([]movedDatabaseRow, error) {
	rows, err := w.db.Query(`SELECT r.scope,r.projection,r.seq,r.uid,r.kind,r.payload,r.payload_version,t.body,r.fingerprint,r.recall,r.purpose,r.resources,r.receipt
	FROM records r LEFT JOIN texts t ON t.id=r.text_id WHERE r.session_id=? ORDER BY r.scope,r.projection,r.seq`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []movedDatabaseRow
	for rows.Next() {
		var r movedDatabaseRow
		var body sql.NullString
		var digest []byte
		if err = rows.Scan(&r.scope, &r.projection, &r.seq, &r.row.uid, &r.row.kind, &r.row.payload, &r.row.payloadVersion, &body, &digest, &r.row.recall, &r.row.purpose, &r.row.resources, &r.row.receipt); err != nil {
			return nil, err
		}
		r.row.hasBody = body.Valid
		r.row.body = body.String
		if len(digest) != len(r.row.digest) {
			return nil, errors.New("invalid stored row fingerprint")
		}
		copy(r.row.digest[:], digest)
		out = append(out, r)
	}
	return out, rows.Err()
}

// SQL text sharing does not need legacy ordinal references. Keep exactly the
// existing display receipt projection and logical size boundary.
// UI checkpoint projection requires only compacted receipts and tool IDs;
// raw model replies, reasoning and tool output are never read for this purpose.
func (s *sessionDatabase) readArchivedToolProjection(id string) (archivedToolProjection, error) {
	r, ok := s.route(id)
	if !ok || !r.hasHistory {
		return archivedToolProjection{}, nil
	}
	s.warmPool(r.workspace)
	ctx, cancel := context.WithTimeout(context.Background(), sqliteReadTimeout)
	defer cancel()
	rows, err := r.workspace.db.QueryContext(ctx, `SELECT r.kind,coalesce(json_extract(r.payload,'$.tool_call_id'),''),
 CASE WHEN r.kind='user' THEN coalesce(t.body,'') ELSE '' END
 FROM records r LEFT JOIN texts t ON t.id=r.text_id
 WHERE r.session_id=? AND r.scope='main' AND r.projection='model'
 AND (r.kind='tool' OR (r.kind='user' AND json_extract(r.payload,'$.name')='ally-archive'))
 AND EXISTS(SELECT 1 FROM records a WHERE a.session_id=? AND a.scope='main' AND a.projection='model' AND a.kind='user' AND json_extract(a.payload,'$.name')='ally-archive')
 ORDER BY r.seq`, id, id)
	if err != nil {
		return archivedToolProjection{}, err
	}
	defer rows.Close()
	var messages []openai.ChatCompletionMessage
	for rows.Next() {
		var m openai.ChatCompletionMessage
		if err = rows.Scan(&m.Role, &m.ToolCallID, &m.Content); err != nil {
			return archivedToolProjection{}, err
		}
		if m.Role == "user" {
			m.Name = archiveName
		}
		messages = append(messages, m)
	}
	if err = rows.Err(); err != nil {
		return archivedToolProjection{}, err
	}
	return collectArchivedToolProjection(messages), nil
}

func setDatabasePresentation(record *diskSessionRecord, snapshot SessionSnapshot, projection archivedToolProjection) error {
	snapshot = applyArchivedToolProjection(snapshot, projection)
	snapshot = projectSessionSnapshotWithTexts(snapshot, nil)
	if err := checkSessionSnapshotSize(snapshot, maxSessionSnapshotJSONBytes); err != nil {
		return err
	}
	record.Version = sessionRecordVersion
	record.Snapshot = &snapshot
	return nil
}

func (a *App) writeDatabaseHistory(id string, history json.RawMessage, cut ...TruncateSessionHistoryRequest) error {
	r := diskSessionRecord{Version: sessionRecordVersion, History: history, HistoryUpdatedAt: time.Now().UnixMilli()}
	var projection archivedToolProjection
	// JSON is emitted by json.Marshal; absence of the ASCII archive marker
	// guarantees there are no compacted tool receipts to project.
	if bytes.Contains(history, []byte(archiveName)) {
		projection = collectArchivedToolProjection(sessionHistoryMessages(history))
	}
	digest := projection.digest()
	opt := databaseSaveOptions{parts: databaseModel, archiveKnown: true, archiveDigest: digest}
	prior, exists := a.sessionDB.route(id)
	if len(cut) == 0 && exists && prior.entry.HasSnapshot && (len(projection.Edits) == 0 || prior.archiveKnown && prior.archiveDigest == digest) {
		return a.sessionDB.save(id, a.databaseWorkspace(id), nil, &r, nil, opt)
	}
	old, err := a.sessionDB.readRecord(id, databasePresentation)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	opt.parts = databaseAll
	var entry *SessionIndexEntry
	if old.Snapshot != nil {
		snapshot := *old.Snapshot
		if len(cut) > 0 {
			index, err := databaseSnapshotCut(snapshot, cut[0])
			if err != nil {
				return err
			}
			snapshot.Messages = snapshot.Messages[:index]
			snapshot.ContextTokens = estimateTokensFromMessages(sessionHistoryMessages(history))
			snapshot.UpdatedAt = time.Now().UnixMilli()
			e := sessionIndexEntryFromSnapshot(snapshot)
			entry = &e
			if err = setDatabasePresentation(&r, snapshot, projection); err != nil {
				return err
			}
		} else {
			projected := applyArchivedToolProjection(snapshot, projection)
			if reflect.DeepEqual(projected.Messages, snapshot.Messages) {
				opt.parts = databaseModel
			} else if err = setDatabasePresentation(&r, projected, projection); err != nil {
				return err
			}
		}
	}
	return a.sessionDB.save(id, a.databaseWorkspace(id), entry, &r, nil, opt)
}

// The durable model checkpoint may be ahead of the asynchronously saved UI.
// Index real assistant text missing from both visible and compacted archive
// records, then drop only the duplicate posting once the UI catches up.
func reconcileModelRecall(tx *sqliteWriteTx, id string, textIDs []int64) error {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(textIDs)), ",")
	args := []any{id}
	for _, tid := range textIDs {
		args = append(args, tid)
	}
	rows, err := tx.Query(`SELECT r.id,t.body,r.recall FROM records r JOIN texts t ON t.id=r.text_id
	WHERE r.session_id=? AND r.text_id IN (`+placeholders+`) AND r.scope='main' AND r.projection='model' AND r.kind='assistant' AND t.body<>'' AND r.recall != (
	NOT EXISTS(SELECT 1 FROM records u WHERE u.session_id=r.session_id AND u.text_id=r.text_id
	AND u.projection IN ('ui','archive') AND u.kind='assistant' AND u.recall=1))`, args...)
	if err != nil {
		return err
	}
	type change struct {
		id     int64
		body   string
		recall bool
	}
	var changes []change
	for rows.Next() {
		var c change
		if err = rows.Scan(&c.id, &c.body, &c.recall); err != nil {
			break
		}
		changes = append(changes, c)
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, c := range changes {
		if c.recall {
			_, err = tx.Exec("DELETE FROM memory_fts WHERE rowid=?", c.id)
		} else {
			_, err = tx.Exec("INSERT INTO memory_fts(rowid,body,purpose,resources,receipt) VALUES(?,?,'','','')", c.id, c.body)
		}
		if err != nil {
			return err
		}
		if _, err = tx.Exec("UPDATE records SET recall=? WHERE id=?", !c.recall, c.id); err != nil {
			return err
		}
	}
	return nil
}
