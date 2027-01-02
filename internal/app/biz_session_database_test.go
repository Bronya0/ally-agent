// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

func initTestSessionDatabase(t *testing.T, a *App) {
	t.Helper()
	if err := a.initializeSessionDatabase(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.sessionDB.close() })
}

func newMigrationLayoutTestApp(t *testing.T) *App {
	t.Helper()
	a := newIsolatedChatTestApp(t)
	a.sessionsDir = filepath.Join(a.AppDataDir(), "sessions")
	a.historiesDir = filepath.Join(a.AppDataDir(), "histories")
	for _, dir := range []string{a.sessionsDir, a.historiesDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return a
}

func TestSessionDatabaseMigrationAndRecall(t *testing.T) {
	a := newMigrationLayoutTestApp(t)
	ws := a.config.Workspace
	id := "legacy"
	snapshot := SessionSnapshot{ID: id, Workspace: ws, Title: "旧会话", Draft: "draft", Messages: []map[string]any{
		{"role": "user", "content": "USER_ONLY_SECRET"},
		{"role": "assistant", "content": "已经确认中文分锁，max_tokens 正常。"},
		{"role": "tool_call", "name": "command", "purpose": "核查协议实现", "args": `{"command":"RAW_COMMAND_SECRET","path":"internal/biz_prompt.go"}`, "result": map[string]any{"stdout": "RAW_STDOUT_SECRET"}, "status": "success"},
	}}
	history := []openai.ChatCompletionMessage{{Role: "user", Content: "USER_ONLY_SECRET"}, {Role: "assistant", Content: "已经确认中文分锁，max_tokens 正常。"}}
	if err := a.saveHistory(id, history); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveSession(snapshot); err != nil {
		t.Fatal(err)
	}
	run := apiRunRecord{Outcome: sessionRunOutcome{RunID: "run-a", Status: "done", Reply: "done"}, Receipts: []apiRunReceipt{{Key: "key", Digest: "digest", RunID: "run-a"}}}
	if err := a.saveAPIRun(id, run); err != nil {
		t.Fatal(err)
	}
	path := a.sessionSnapshotPath(id)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	indexBefore, err := os.ReadFile(a.sessionIndexPath())
	if err != nil {
		t.Fatal(err)
	}
	initTestSessionDatabase(t, a)
	store := a.sessionDB
	view, err := a.LoadSession(id)
	if err != nil || view.Draft != "draft" || len(view.Messages) != 3 {
		t.Fatalf("migration lost view: %v %+v", err, view)
	}
	h, _ := a.readHistoryFromDisk(id)
	if len(h) != 2 || h[1].Content != history[1].Content {
		t.Fatalf("migration lost history: %+v", h)
	}
	if got, err := a.readAPIRun(id); err != nil || !sameDatabaseJSON(got, run) {
		t.Fatalf("migration lost run: %+v %v", got, err)
	}
	for _, q := range []string{"分锁", "中文分锁", "max_tokens", "biz_prompt.go", "核查协议"} {
		hits, err := store.search(t.Context(), ws, q)
		if err != nil || len(hits) != 1 {
			t.Fatalf("%q hits=%+v err=%v", q, hits, err)
		}
		if result, err := store.readMemory(t.Context(), ws, hits[0].ID, 0); err != nil || !strings.Contains(result.Content, q) {
			t.Fatalf("read %q: %+v %v", q, result, err)
		}
	}
	for _, q := range []string{"USER_ONLY_SECRET", "RAW_STDOUT_SECRET", "RAW_COMMAND_SECRET"} {
		if hits, err := store.search(t.Context(), ws, q); err != nil || len(hits) != 0 {
			t.Fatalf("indexed excluded text %q: %+v %v", q, hits, err)
		}
	}
	if hits, err := store.search(t.Context(), t.TempDir(), "max_tokens"); err != nil || len(hits) != 0 {
		t.Fatal("cross-workspace recall", hits, err)
	}
	view.Title = "new"
	if err = a.SaveSession(view); err != nil {
		t.Fatal(err)
	}
	for _, old := range []string{path, a.sessionIndexPath(), a.apiRunPath(id)} {
		if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("source survived migration", old, err)
		}
	}
	r, ok := store.route(id)
	if !ok {
		t.Fatal("missing route")
	}
	var bodies, refs int
	if err = r.workspace.db.QueryRow("SELECT count(*) FROM texts WHERE session_id=? AND body=?", id, history[1].Content).Scan(&bodies); err != nil || bodies != 1 {
		t.Fatalf("duplicate shared body: %d %v", bodies, err)
	}
	if err = r.workspace.db.QueryRow("SELECT count(*) FROM records WHERE session_id=? AND text_id IN(SELECT id FROM texts WHERE session_id=? AND body=?)", id, id, history[1].Content).Scan(&refs); err != nil || refs != 2 {
		t.Fatalf("expected separate occurrences sharing text: %d %v", refs, err)
	}
	// Reopen without rerunning migration. A deleted legacy file must never
	// resurrect or replace the database's newer content.
	if err = store.close(); err != nil {
		t.Fatal(err)
	}
	a.sessionDB = nil
	// Restore stale copies to simulate a previous interrupted cleanup/lost marker.
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(a.sessionIndexPath(), indexBefore, 0600); err != nil {
		t.Fatal(err)
	}
	// Simulate a lost marker, even after a live update. The per-session
	// verified stamp prevents reimport from overwriting newer content.
	if err = os.Remove(filepath.Join(a.AppDataDir(), "workspaces", "migration-v1.complete")); err != nil {
		t.Fatal(err)
	}
	if err = a.initializeSessionDatabase(t.Context()); err != nil {
		t.Fatal(err)
	}
	if view, err = a.LoadSession(id); err != nil || view.Title != "new" {
		t.Fatalf("reopen: %+v %v", view, err)
	}
	if err = a.DeleteSession(id); err != nil {
		t.Fatal(err)
	}
	if hits, err := a.sessionDB.search(t.Context(), ws, "max_tokens"); err != nil || len(hits) != 0 {
		t.Fatalf("deleted recall: %+v %v", hits, err)
	}
	if _, err = a.LoadSession(id); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted record survived: %v", err)
	}
	if _, err = os.Stat(a.sessionIndexPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("deleted legacy preview retained", err)
	}
}

func TestSessionDatabaseMetadataOnly(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	const id = "metadata"
	view := SessionSnapshot{ID: id, Workspace: a.config.Workspace, Title: "old", Draft: "keep", Messages: []map[string]any{{"role": "user", "content": "question"}}}
	if err := a.SaveSession(view); err != nil {
		t.Fatal(err)
	}
	if err := a.saveHistory(id, []openai.ChatCompletionMessage{{Role: "user", Content: "question"}}); err != nil {
		t.Fatal(err)
	}
	route, _ := a.sessionDB.route(id)
	revision := func() int {
		var n int
		if err := route.workspace.db.QueryRow("SELECT revision FROM contexts WHERE session_id=? AND scope='main'", id).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := revision()
	if err := a.RenameSession(id, "new"); err != nil {
		t.Fatal(err)
	}
	if after := revision(); after != before {
		t.Errorf("rename changed context revision: %d -> %d", before, after)
	}
	entry, _, _ := a.sessionIndexEntry(id)
	if entry.Title != "new" {
		t.Fatal(entry)
	}
	entry.Workspace = t.TempDir()
	if err := a.SaveSessionIndex(entry); err != nil {
		t.Fatal(err)
	}
	got, err := a.LoadSession(id)
	if err != nil || got.Workspace != entry.Workspace || got.Title != "new" || got.Draft != "keep" || len(got.Messages) != 1 || got.Messages[0]["content"] != "question" {
		t.Fatalf("moved snapshot: %+v %v", got, err)
	}
}

func TestSessionDatabaseCompactionMoveAndTruncate(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	ws := a.config.Workspace
	id := "archive"
	snapshot := SessionSnapshot{ID: id, Workspace: ws, Title: "archive", Messages: []map[string]any{{"role": "user", "content": "q1"}, {"role": "assistant", "content": "长期发现 persist evidence"}}}
	if err := a.SaveSession(snapshot); err != nil {
		t.Fatal(err)
	}
	hits, err := a.sessionDB.search(t.Context(), ws, "persist evidence")
	if err != nil || len(hits) != 1 {
		t.Fatal(hits, err)
	}
	uid := hits[0].ID
	snapshot.Messages = []map[string]any{{"role": "assistant", "content": "summary", "transcriptSummary": true}, {"role": "user", "content": "q2"}, {"role": "assistant", "content": "删除后的结果 remove tail"}}
	if err = a.SaveSession(snapshot); err != nil {
		t.Fatal(err)
	}
	if hits, err = a.sessionDB.search(t.Context(), ws, "persist evidence"); err != nil || len(hits) != 1 || hits[0].ID != uid {
		t.Fatalf("lost archive: %+v %v", hits, err)
	}
	history := []openai.ChatCompletionMessage{{Role: "user", Name: summaryName, Content: "summary"}, {Role: "user", Content: "q2"}, {Role: "assistant", Content: "删除后的结果 remove tail"}}
	if err = a.saveHistory(id, history); err != nil {
		t.Fatal(err)
	}
	// Move to a new physical primary workspace, retaining archive IDs.
	next := t.TempDir()
	snapshot.Workspace = next
	if err = a.SaveSession(snapshot); err != nil {
		t.Fatal(err)
	}
	if hits, err = a.sessionDB.search(t.Context(), ws, "persist evidence"); err != nil || len(hits) != 0 {
		t.Fatal("old workspace retained moved recall", hits, err)
	}
	if hits, err = a.sessionDB.search(t.Context(), next, "persist evidence"); err != nil || len(hits) != 1 || hits[0].ID != uid {
		t.Fatal("move lost archive", hits, err)
	}
	if _, err = a.TruncateSessionHistory(TruncateSessionHistoryRequest{SessionID: id, UserMessageIndex: 0, UserTurnsFromEnd: 1, ExpectedContent: "q2"}); err != nil {
		t.Fatal(err)
	}
	if hits, err = a.sessionDB.search(t.Context(), next, "remove tail"); err != nil || len(hits) != 0 {
		t.Fatal("truncate left deleted recall", hits, err)
	}
	if hits, err = a.sessionDB.search(t.Context(), next, "persist evidence"); err != nil || len(hits) != 1 {
		t.Fatal("truncate removed older archive", hits, err)
	}
	view, err := a.LoadSession(id)
	if err != nil || len(view.Messages) != 1 {
		t.Fatalf("truncate snapshot: %+v %v", view, err)
	}
}

func TestSessionDatabaseConcurrentWorkspaces(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	workspaces := []string{a.config.Workspace, t.TempDir(), t.TempDir(), t.TempDir()}
	const count = 32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range count {
		id, ws := fmt.Sprintf("session-%d", i), workspaces[i%len(workspaces)]
		// Establish routing, as the UI does before starting a model run.
		if err := a.SaveSessionIndex(SessionIndexEntry{ID: id, Workspace: ws}); err != nil {
			t.Fatal(err)
		}
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			if err := a.SaveSession(SessionSnapshot{ID: id, Workspace: ws, Title: id, Draft: "unsent", Messages: []map[string]any{{"role": "assistant", "content": "ui " + id}}}); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			if err := a.saveHistory(id, []openai.ChatCompletionMessage{{Role: "assistant", Content: "model " + id}}); err != nil {
				t.Error(err)
			}
		}()
	}
	close(start)
	wg.Wait()
	entries, err := a.ListSessionIndex()
	if err != nil || len(entries) != count {
		t.Fatal(len(entries), err)
	}
	for _, entry := range entries {
		got, err := a.LoadSession(entry.ID)
		if err != nil || len(got.Messages) != 1 || got.Messages[0]["content"] != "ui "+entry.ID || got.Title != entry.ID || got.Draft != "unsent" {
			t.Errorf("lost UI %s: %v %v", entry.ID, got, err)
		}
		history, _ := a.readHistoryFromDisk(entry.ID)
		if len(history) != 1 || history[0].Content != "model "+entry.ID {
			t.Errorf("lost model history %s: %v", entry.ID, history)
		}
	}
	for _, w := range a.sessionDB.workspaces {
		if err := sqliteIntegrity(t.Context(), w.db, true); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSessionDatabaseMigrationHistoryOnlyAndRetry(t *testing.T) {
	a := newMigrationLayoutTestApp(t)
	id := "history-only"
	legacy := a.historyDiskPaths(id)[1]
	raw := []byte(`[{"role":"user","content":"q"},{"role":"assistant","content":"历史线索"}]`)
	if err := os.WriteFile(legacy, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveSessionIndex(SessionIndexEntry{ID: id, Workspace: a.config.Workspace}); err != nil {
		t.Fatal(err)
	}
	initTestSessionDatabase(t, a)
	view, err := a.LoadSession(id)
	if err != nil || view.HasSnapshot || len(view.Messages) != 2 {
		t.Fatal(view, err)
	}
	r, err := a.sessionDB.readRecord(id)
	if err != nil || !sameDatabaseJSON(r.History, json.RawMessage(raw)) {
		t.Fatal(r, err)
	}
	if _, err = os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("migration retained source", err)
	}
	if _, err = os.Stat(filepath.Join(a.AppDataDir(), "workspaces", "migration-v1.complete")); err != nil {
		t.Fatal(err)
	}
	// A failed import must not publish the cutover marker.
	b := newMigrationLayoutTestApp(t)
	if err = os.MkdirAll(filepath.Dir(b.sessionSnapshotPath("broken")), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(b.sessionSnapshotPath("broken"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = b.initializeSessionDatabase(context.Background()); err == nil {
		t.Fatal("corrupt source silently imported")
	}
	if _, err = os.Stat(filepath.Join(b.AppDataDir(), "workspaces", "migration-v1.complete")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed import marked complete", err)
	}
	if raw, err := os.ReadFile(b.sessionSnapshotPath("broken")); err != nil || string(raw) != "broken" {
		t.Fatal("migration failure removed source", err)
	}
}

func TestSessionDatabaseMigrationBatchVerification(t *testing.T) {
	a := newMigrationLayoutTestApp(t)
	var batch []migrationSession
	for _, id := range []string{"first", "second"} {
		snapshot := SessionSnapshot{ID: id, Workspace: a.config.Workspace, Title: id, Messages: []map[string]any{{"role": "assistant", "content": id}}}
		if err := a.SaveSession(snapshot); err != nil {
			t.Fatal(err)
		}
		item, err := a.loadMigrationSession(sessionIndexEntryFromSnapshot(snapshot))
		if err != nil {
			t.Fatal(err)
		}
		batch = append(batch, item)
	}
	root := filepath.Join(a.AppDataDir(), "workspaces")
	store, err := openSessionDatabase(root)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.importFreshSessions(batch); err != nil {
		_ = store.close()
		t.Fatal(err)
	}
	// Simulate mismatch in the second readback: even the first session
	// must not be stamped verified until the entire committed batch matches.
	original := batch[1].record.Snapshot.Title
	batch[1].record.Snapshot.Title = "mismatch"
	if err = verifyMigrationBatch(store, batch); err == nil {
		t.Fatal("mismatched readback was accepted")
	}
	for _, item := range batch {
		route, ok := store.route(item.entry.ID)
		if !ok || route.verified {
			t.Fatal("unverified row lost or stamped", item.entry.ID)
		}
	}
	batch[1].record.Snapshot.Title = original
	if err = store.close(); err != nil {
		t.Fatal(err)
	}
	// Actual startup retries the unverified imports from untouched legacy.
	initTestSessionDatabase(t, a)
	if !a.sessionDB.allImportsVerified() {
		t.Fatal("retry left unverified sessions")
	}
	for _, item := range batch {
		got, err := a.sessionDB.readRecord(item.entry.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err = verifyMigratedSession(item.record, got); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(a.sessionSnapshotPath(item.entry.ID)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("verified source survived retry", err)
		}
	}
}

// A database remains readable after all runtime handles are closed.
func TestSessionDatabaseEngineVersion(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	w, err := a.sessionDB.workspace(a.config.Workspace)
	if err != nil {
		t.Fatal(err)
	}
	var version string
	if err = w.db.QueryRow("SELECT sqlite_version()").Scan(&version); err != nil {
		t.Fatal(err)
	}
	t.Log("SQLite engine", version)
	// Verify FTS and WAL are enabled through the actual linked driver.
	var mode string
	if err = w.db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		t.Fatal(mode, err)
	}
}

func TestSessionDatabaseActualRecallTool(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	ws := a.config.Workspace
	if err := a.SaveSession(SessionSnapshot{ID: "source", Title: "USER_TITLE_SECRET", Workspace: ws, Messages: []map[string]any{
		{"role": "user", "content": "USER_MESSAGE_SECRET"},
		{"role": "assistant", "content": `包含 "引号" 的历史发现，具体结论 tested-protocol`},
		{"role": "assistant", "content": "历史发现 tested-protocol 不含短词"},
		{"role": "assistant", "content": "引号 tested-protocol 不含另一个长词"},
	}}); err != nil {
		t.Fatal(err)
	}
	result := a.executeTool(t.Context(), a.config, "current", "memory", []byte(`{"keywords":["引号","历史发现","tested-protocol"],"purpose":"回查历史"}`))
	if !result.OK {
		t.Fatal(result.Error)
	}
	raw, _ := json.Marshal(result.Data)
	var data struct{ Hits []memoryHit }
	if err := json.Unmarshal(raw, &data); err != nil || len(data.Hits) != 1 {
		t.Fatal(string(raw), err)
	}
	if bytes.Contains(raw, []byte("USER_TITLE_SECRET")) || bytes.Contains(raw, []byte("USER_MESSAGE_SECRET")) {
		t.Fatal("recall exposed excluded user text")
	}
	readArgs, _ := json.Marshal(map[string]string{"id": data.Hits[0].ID, "purpose": "读取结论"})
	read := a.executeTool(t.Context(), a.config, "current", "memory", readArgs)
	if !read.OK {
		t.Fatal(read.Error)
	}
	raw, _ = json.Marshal(read.Data)
	if !bytes.Contains(raw, []byte("tested-protocol")) || bytes.Contains(raw, []byte("USER_TITLE_SECRET")) || bytes.Contains(raw, []byte("不含")) {
		t.Fatal("recall result wrong")
	}
	other := a.config
	other.Workspace = t.TempDir()
	if cross := a.executeTool(t.Context(), other, "current", "memory", readArgs); cross.OK {
		t.Fatal("cross-workspace recall allowed")
	}
	for _, args := range []string{`{}`, `{"keywords":[" "]}`, `{"keywords":["词"],"id":"other"}`, `{"keywords":["词"],"offset":1}`, `{"id":"bad","offset":-1}`} {
		if got := a.executeTool(t.Context(), a.config, "current", "memory", []byte(args)); got.OK || got.ErrorCode != "E_BAD_ARGS" {
			t.Fatalf("invalid memory arguments accepted: %s", args)
		}
	}
	for q, want := range map[string]int{`"引号"`: 1, "引号": 2, "不存在": 0, "%_": 0} {
		hits, err := a.sessionDB.search(t.Context(), ws, q)
		if err != nil {
			t.Fatal(q, err)
		}
		if len(hits) != want {
			t.Fatal(q, hits)
		}
	}
}

func TestSessionDatabaseResumeUnverifiedImport(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	id := "resume"
	ws := a.config.Workspace
	if err := a.SaveSession(SessionSnapshot{ID: id, Workspace: ws, Messages: []map[string]any{{"role": "assistant", "content": "verified original"}}}); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(a.AppDataDir(), "workspaces")
	store, err := openSessionDatabase(root)
	if err != nil {
		t.Fatal(err)
	}
	stale := diskSessionRecord{Version: sessionRecordVersion, Snapshot: &SessionSnapshot{ID: id, Workspace: ws, Messages: []map[string]any{{"role": "assistant", "content": "unverified"}}}}
	entry := sessionIndexEntryFromSnapshot(*stale.Snapshot)
	if err = store.save(id, ws, &entry, &stale, nil, databaseSaveOptions{parts: databaseAll, importing: true}); err != nil {
		t.Fatal(err)
	}
	if err = store.close(); err != nil {
		t.Fatal(err)
	}
	initTestSessionDatabase(t, a)
	snapshot, err := a.LoadSession(id)
	if err != nil || snapshot.Messages[0]["content"] != "verified original" {
		t.Fatal("unverified import not retried", snapshot, err)
	}
}

func TestSessionDatabaseRecallSearchBudget(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	snapshot := SessionSnapshot{ID: "matches", Workspace: a.config.Workspace}
	for i := range 7 {
		text := fmt.Sprintf("%d 关键短语 %s", i, strings.Repeat("长正文", 500))
		snapshot.Messages = append(snapshot.Messages, map[string]any{"role": "assistant", "content": text})
	}
	if err := a.SaveSession(snapshot); err != nil {
		t.Fatal(err)
	}
	hits, err := a.sessionDB.search(t.Context(), snapshot.Workspace, "关键", "短语")
	if err != nil || len(hits) != 5 {
		t.Fatalf("hits=%d err=%v", len(hits), err)
	}
	for _, hit := range hits {
		if !strings.Contains(hit.Excerpt, "关键短语") || estimateTokensFromText(hit.Excerpt) > 81 {
			t.Fatalf("unexpected excerpt: %q", hit.Excerpt)
		}
	}
}

func TestSessionDatabaseRecallPagination(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	ws := a.config.Workspace
	message := strings.Repeat("历史内容🌏", 1600) + "长文本中的唯一命中" + strings.Repeat("后续正文", 1600)
	if err := a.SaveSession(SessionSnapshot{ID: "long", Workspace: ws, Messages: []map[string]any{{"role": "assistant", "content": message}}}); err != nil {
		t.Fatal(err)
	}
	hits, err := a.sessionDB.search(t.Context(), ws, "唯一命中")
	if err != nil || len(hits) != 1 || hits[0].Offset < 3000 {
		t.Fatal(hits, err)
	}
	result, err := a.sessionDB.readMemory(t.Context(), ws, hits[0].ID, hits[0].Offset)
	if err != nil || !strings.Contains(result.Content, "唯一命中") || result.NextOffset == nil {
		t.Fatal("hit page missing", err)
	}
	var restored strings.Builder
	for offset := 0; ; {
		args, _ := json.Marshal(map[string]any{"id": hits[0].ID, "offset": offset, "purpose": "读取历史结论"})
		read := a.executeTool(t.Context(), a.config, "current", "memory", args)
		part, ok := read.Data.(memoryPage)
		if !read.OK || !ok || estimateTokensFromText(part.Content) > 1000 {
			t.Fatalf("invalid page: %s, %d bytes", read.Error, len(part.Content))
		}
		restored.WriteString(part.Content)
		if part.NextOffset == nil {
			break
		}
		if *part.NextOffset <= offset {
			t.Fatal("non-progressing page")
		}
		offset = *part.NextOffset
	}
	if restored.String() != message {
		t.Fatal("paged recall lost content")
	}
}

func TestSessionDatabaseRecallCheckpointAheadOfUI(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	ws := a.config.Workspace
	id := "ahead"
	snapshot := SessionSnapshot{ID: id, Workspace: ws, Messages: []map[string]any{{"role": "user", "content": "question"}}}
	if err := a.SaveSession(snapshot); err != nil {
		t.Fatal(err)
	}
	if err := a.saveHistory(id, []openai.ChatCompletionMessage{{Role: "user", Content: "question"}, {Role: "assistant", Content: "model finished before desktop save"}}); err != nil {
		t.Fatal(err)
	}
	hits, err := a.sessionDB.search(t.Context(), ws, "model finished")
	if err != nil || len(hits) != 1 {
		t.Fatal("durable model reply not indexed", hits, err)
	}
	snapshot.Messages = append(snapshot.Messages, map[string]any{"role": "assistant", "content": "model finished before desktop save"})
	if err = a.SaveSession(snapshot); err != nil {
		t.Fatal(err)
	}
	hits, err = a.sessionDB.search(t.Context(), ws, "model finished")
	if err != nil || len(hits) != 1 {
		t.Fatal("UI catch-up duplicated recall", hits, err)
	}
	if err = a.DeleteSession(id); err != nil {
		t.Fatal(err)
	}
	hits, err = a.sessionDB.search(t.Context(), ws, "model finished")
	if err != nil || len(hits) != 0 {
		t.Fatal("deleted checkpoint recall remained", hits, err)
	}
}

func TestSessionDatabaseRejectsNewerSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.db")
	workspace := t.TempDir()
	w, err := openWorkspaceDatabase(path, workspace, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec("PRAGMA user_version=999"); err != nil {
		t.Fatal(err)
	}
	if err := w.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openWorkspaceDatabase(path, workspace, false)
	if err == nil {
		_ = reopened.db.Close()
		t.Fatal("newer schema accepted")
	}
	if !strings.Contains(err.Error(), "unsupported Ally database identity/version") {
		t.Fatal(err)
	}
}

func TestSessionRecordLocksIsolateIndependentSessions(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	for _, id := range []string{"blocked", "independent"} {
		if err := a.SaveSession(SessionSnapshot{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	unlock := a.sessionRecordsMu.lock("blocked")
	defer func() {
		if unlock != nil {
			unlock()
		}
	}()
	blocked, independent := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := a.LoadSession("blocked")
		blocked <- err
	}()
	go func() {
		if err := a.SaveSession(SessionSnapshot{ID: "independent", Title: "updated"}); err != nil {
			independent <- err
			return
		}
		_, err := a.ListSessionIndex()
		independent <- err
	}()
	select {
	case err := <-independent:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("independent session and index waited for an unrelated record lock")
	}
	select {
	case err := <-blocked:
		t.Fatalf("same-session load bypassed lock: %v", err)
	default:
	}
	unlock()
	unlock = nil
	select {
	case err := <-blocked:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("record waiter did not resume")
	}
	a.sessionRecordsMu.mu.Lock()
	defer a.sessionRecordsMu.mu.Unlock()
	if len(a.sessionRecordsMu.entries) != 0 {
		t.Fatal("unused session locks were retained")
	}
}

func TestSessionDatabaseAPIExploreRecall(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	id, ws := "api-explore", a.config.Workspace
	if err := a.SaveSession(SessionSnapshot{ID: id, Workspace: ws}); err != nil {
		t.Fatal(err)
	}
	history := []openai.ChatCompletionMessage{
		{Role: "user", Content: "question"},
		{Role: "assistant", ToolCalls: []openai.ToolCall{{ID: "call_read", Type: openai.ToolTypeFunction, Function: openai.FunctionCall{
			Name: "read", Arguments: `{"purpose":"检查配置入口","files":[{"path":"config-entry.go"}]}`,
		}}}},
		{Role: "tool", ToolCallID: "call_read", Content: "PRIVATE_RAW_OUTPUT"},
		{Role: "assistant", Content: "配置已核对"},
	}
	if err := a.saveHistory(id, history); err != nil {
		t.Fatal(err)
	}
	if err := a.syncSessionIndexFromHistory(id); err != nil {
		t.Fatal(err)
	}
	if hits, err := a.sessionDB.search(t.Context(), ws, "检查配置入口", "config-entry.go"); err != nil || len(hits) != 1 {
		t.Fatalf("cross-field match: %v %v", hits, err)
	}
	for _, query := range []string{"检查配置入口", "config-entry.go"} {
		hits, err := a.sessionDB.search(t.Context(), ws, query)
		if err != nil || len(hits) != 1 || hits[0].Kind != "tool_call" {
			t.Fatalf("missing API Explore recall for %q: %v %v", query, hits, err)
		}
	}
	if hits, err := a.sessionDB.search(t.Context(), ws, "PRIVATE_RAW_OUTPUT"); err != nil || len(hits) != 0 {
		t.Fatalf("raw tool output indexed: %v %v", hits, err)
	}
	view, err := a.LoadSession(id)
	if err != nil || len(view.Messages) != 3 || view.Messages[1]["toolCallId"] != "call_read" {
		t.Fatalf("missing recovered tool card: %+v %v", view.Messages, err)
	}
}
