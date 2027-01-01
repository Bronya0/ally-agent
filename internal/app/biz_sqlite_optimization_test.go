// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestSQLiteRollingWindowPreservesSequences(t *testing.T) {
	root := t.TempDir()
	db, err := openGlobalDatabase(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	day := statsDateKey(time.Now().UnixMilli())
	base := statsRecord{Ts: time.Now().UnixMilli(), Model: "m", Requests: 1}
	records := make([]statsRecord, 1000)
	for i := range records {
		records[i] = base
		records[i].InputTokens = i
	}
	if err = globalTransaction(db, func(tx *sqliteWriteTx) error { return replaceGlobalStatsDay(tx, day, records) }); err != nil {
		t.Fatal(err)
	}
	records = append(slices.Clone(records[1:]), base)
	if err = globalTransaction(db, func(tx *sqliteWriteTx) error { return replaceGlobalStatsDay(tx, day, records) }); err != nil {
		t.Fatal(err)
	}
	var minSeq, maxSeq, total int
	if err = db.QueryRow("SELECT min(seq),max(seq),count(*) FROM token_usage").Scan(&minSeq, &maxSeq, &total); err != nil || minSeq != 1 || maxSeq != 1000 || total != 1000 {
		t.Fatal(minSeq, maxSeq, total, err)
	}
	got, err := readGlobalStatsDay(db, day)
	if err != nil || !slices.Equal(got, records) {
		t.Fatal("rolling usage changed records", err)
	}
	state := heartbeatFile{Minutes: 10, Rows: []heartbeatSeries{{Key: "a", Samples: []int64{1, -2, 3}}, {Key: "b", Samples: []int64{4, 5}}}}
	if err = globalTransaction(db, func(tx *sqliteWriteTx) error { return replaceGlobalHeartbeat(tx, state) }); err != nil {
		t.Fatal(err)
	}
	state.Rows[0].Samples = []int64{-2, 3, 6}
	state.Rows[0], state.Rows[1] = state.Rows[1], state.Rows[0]
	if err = globalTransaction(db, func(tx *sqliteWriteTx) error { return replaceGlobalHeartbeat(tx, state) }); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow("SELECT min(seq),max(seq) FROM heartbeat_samples WHERE model_key='a'").Scan(&minSeq, &maxSeq); err != nil || minSeq != 1 || maxSeq != 3 {
		t.Fatal(minSeq, maxSeq, err)
	}
	restored, err := readGlobalHeartbeat(db)
	if err != nil || !sameDatabaseJSON(state, restored) {
		t.Fatal("heartbeat identity lost", err)
	}
}

func TestSQLiteWindowDiffRepeatedAndReplacement(t *testing.T) {
	cases := []struct {
		old, want   []int
		start, keep int
	}{
		{[]int{1, 2, 3}, []int{2, 3, 4}, 1, 2},
		{[]int{1, 1, 2, 1}, []int{1, 2, 1, 3}, 1, 3},
		{[]int{2, 2}, []int{2, 2, 2}, 0, 2},
		{[]int{1, 2, 3}, []int{1, 4}, 0, 1},
		{[]int{1, 2}, nil, 0, 0},
		{[]int{1, 2}, []int{3}, 0, 0},
	}
	for _, c := range cases {
		start, keep := retainedWindow(c.old, c.want)
		if start != c.start || keep != c.keep {
			t.Fatalf("%v -> %v: %d,%d", c.old, c.want, start, keep)
		}
	}
}

func TestSQLiteV1ToV2SchemaAndIdleBudget(t *testing.T) {
	root := t.TempDir()
	ws := t.TempDir()
	path := filepath.Join(root, storedWorkspaceKey(sessionWorkspacePath(ws)), "sessions.db")
	w, err := openWorkspaceDatabase(path, sessionWorkspacePath(ws), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.db.Exec("DROP INDEX runs_session; DROP INDEX records_recall; DROP INDEX records_model_archive; PRAGMA user_version=1"); err != nil {
		t.Fatal(err)
	}
	if _, err = w.db.Exec("INSERT INTO sessions(id,workspace,title,first_prompt,created_at,updated_at,message_count,context_tokens,extra_roots) VALUES('fixture','','hello','',0,0,0,0,'[]')"); err != nil {
		t.Fatal(err)
	}
	if _, err = w.db.Exec("INSERT INTO runs(session_id,run_id,is_current,request_key_hash,request_digest) VALUES('fixture','r',0,'key','digest')"); err != nil {
		t.Fatal(err)
	}
	w.db.Close()
	s, err := openSessionDatabase(root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	r, ok := s.route("fixture")
	if !ok || r.entry.Title != "hello" {
		t.Fatal("v1 data missing")
	}
	var version, count int
	if err = r.workspace.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 2 {
		t.Fatal(version, err)
	}
	if err = r.workspace.db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name IN ('runs_session','records_recall','records_model_archive')").Scan(&count); err != nil || count != 3 {
		t.Fatal(count, err)
	}
	if got, err := s.readRun("fixture"); err != nil || len(got.Receipts) != 1 {
		t.Fatal(got, err)
	}
	for i := range maxWarmWorkspacePools + 4 {
		w, err := s.workspace(filepath.Join(root, fmt.Sprintf("workspace-%d", i)))
		if err != nil {
			t.Fatal(err)
		}
		if w.db.Stats().MaxOpenConnections != 3 {
			t.Fatal("bad pool cap")
		}
	}
	if len(s.warm) != maxWarmWorkspacePools {
		t.Fatal("unbounded warm pools")
	}
	if r.workspace.db.Stats().Idle != 0 {
		t.Fatal("evicted workspace retains idle connection")
	}
	global := t.TempDir()
	db, err := openGlobalDatabase(global)
	if err != nil {
		t.Fatal(err)
	}
	if err = writeGlobalSetting(db, "config", []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("PRAGMA user_version=1"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = openGlobalDatabase(global)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 2 {
		t.Fatal(version, err)
	}
	if raw, err := readGlobalSetting(db, "config"); err != nil || string(raw) != `{"a":1}` {
		t.Fatal(err)
	}
}

func TestSQLiteExistingV1ShowsUpgrade(t *testing.T) {
	root := t.TempDir()
	a := newAppState(root)
	db, err := openGlobalDatabase(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("PRAGMA user_version=1"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err = os.MkdirAll(filepath.Join(root, "workspaces"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "workspaces", "migration-v1.complete"), []byte("verified\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if !a.NativeDataUpgradePending() {
		t.Fatal("version upgrade was hidden")
	}
	if err = a.acquireRuntimeLock(); err != nil {
		t.Fatal(err)
	}
	if err = a.PrepareNativeDataUpgrade(t.Context()); err != nil {
		t.Fatal(err)
	}
	if a.NativeDataUpgradePending() {
		t.Fatal("upgrade repeated")
	}
	if err = a.ShutdownNative(); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteProjectionAppendAndChangedRow(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	initTestSessionDatabase(t, a)
	snapshot := SessionSnapshot{ID: "append", Workspace: a.config.Workspace, Messages: []map[string]any{{"role": "assistant", "content": "stable first"}}}
	if err := a.SaveSession(snapshot); err != nil {
		t.Fatal(err)
	}
	r, _ := a.sessionDB.route(snapshot.ID)
	if !r.projections.ui.known || r.projections.ui.count != 1 {
		t.Fatal("missing prefix state")
	}
	var uid string
	if err := r.workspace.db.QueryRow("SELECT uid FROM records WHERE session_id=? AND projection='ui' AND seq=0", snapshot.ID).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	snapshot.Messages = append(snapshot.Messages, map[string]any{"role": "assistant", "content": "second"})
	if err := a.SaveSession(snapshot); err != nil {
		t.Fatal(err)
	}
	var after string
	if err := r.workspace.db.QueryRow("SELECT uid FROM records WHERE session_id=? AND projection='ui' AND seq=0", snapshot.ID).Scan(&after); err != nil || uid != after {
		t.Fatal("append touched prior row", err)
	}
	snapshot.Messages[0] = map[string]any{"role": "assistant", "content": "changed first"}
	if err := a.SaveSession(snapshot); err != nil {
		t.Fatal(err)
	}
	if err := r.workspace.db.QueryRow("SELECT uid FROM records WHERE session_id=? AND projection='ui' AND seq=0", snapshot.ID).Scan(&after); err != nil || uid == after {
		t.Fatal("changed row was not replaced", err)
	}
	if hits, err := a.sessionDB.search(t.Context(), snapshot.Workspace, "stable first"); err != nil || len(hits) != 0 {
		t.Fatal("stale FTS posting", hits, err)
	}
	if hits, err := a.sessionDB.search(t.Context(), snapshot.Workspace, "changed first"); err != nil || len(hits) != 1 {
		t.Fatal("missing FTS posting", hits, err)
	}
	var count int
	if err := r.workspace.db.QueryRow("SELECT count(*) FROM texts WHERE session_id=? AND body='stable first'", snapshot.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal("orphan text", count, err)
	}
	if err := sqliteIntegrity(t.Context(), r.workspace.db, true); err != nil {
		t.Fatal(err)
	}
}

// Keep an explicit compile-time assertion for transaction-bound SQL.
var _ globalRecordTx = (*sql.Tx)(nil)

func TestSQLiteStartupClearsOnlyObsoleteMoveCopies(t *testing.T) {
	root := t.TempDir()
	store, err := openSessionDatabase(root)
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"first", "second"} {
		w, err := store.workspace(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.db.Exec("INSERT INTO sessions(id,workspace,title,first_prompt,created_at,updated_at,message_count,context_tokens,extra_roots,epoch) VALUES('moved',?,?, '',0,0,0,0,'[]',?)", w.path, name, i+1); err != nil {
			t.Fatal(err)
		}
	}
	if err = store.close(); err != nil {
		t.Fatal(err)
	}
	store, err = openSessionDatabase(root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	route, ok := store.route("moved")
	if !ok || route.epoch != 2 || route.entry.Title != "second" || len(store.stale) != 0 {
		t.Fatalf("incorrect move recovery: %+v", route)
	}
	for _, w := range store.workspaces {
		var count int
		want := 0
		if w == route.workspace {
			want = 1
		}
		if err := w.db.QueryRow("SELECT count(*) FROM sessions").Scan(&count); err != nil || count != want || w.db.Stats().Idle != 0 {
			t.Fatalf("incorrect stale-copy cleanup: count=%d want=%d idle=%d err=%v", count, want, w.db.Stats().Idle, err)
		}
	}
}
