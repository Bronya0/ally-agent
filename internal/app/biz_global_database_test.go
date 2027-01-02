// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

func writeGlobalFixture(t *testing.T, root, name string, value any) {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(p, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestGlobalDatabaseMigrationAndRestart(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ALLY_DATA_DIR", root)
	a := NewApp()
	ws := t.TempDir()
	writeGlobalFixture(t, root, "config.json", map[string]any{"workspace": ws, "sessionRetention": 321})
	writeGlobalFixture(t, root, "api.json", apiSettings{Enabled: true, Port: 47821, Token: "fixture-only"})
	writeGlobalFixture(t, root, "mcp.json", map[string]any{"mcpServers": map[string]any{"custom": map[string]any{"command": "example", "futureField": "preserve"}}})
	writeGlobalFixture(t, root, "ssh_clusters.json", sshClusterStore{Version: 2})
	writeGlobalFixture(t, root, "native-ui.json", map[string]any{"appearance": "dark"})
	tasks := []ScheduledTask{{ID: "a", Name: "first"}, {ID: "b", Name: "second"}}
	writeGlobalFixture(t, root, "scheduled_tasks.json", tasks)
	now := time.Now()
	state := heartbeatFile{Minutes: 10, Rows: []heartbeatSeries{{Key: "model-a", Samples: []int64{now.Unix() - 20, -now.Unix() + 10, now.Unix() - 10}, Millis: 20}, {Key: "model-b"}}}
	writeGlobalFixture(t, root, "heartbeat.json", state)
	day := statsDateKey(now.UnixMilli())
	usage := statsRecord{Ts: now.UnixMilli(), Model: "m", Workspace: ws, Requests: 1, InputTokens: 10}
	writeGlobalFixture(t, root, "stats/"+day+".json", []statsRecord{usage, usage})
	if err := a.acquireRuntimeLock(); err != nil {
		t.Fatal(err)
	}
	defer a.runtime.lock.Unlock()
	if err := a.initializeGlobalDatabase(); err != nil {
		t.Fatal(err)
	}
	defer a.closeGlobalDatabase()
	if err := a.ensureInitialized(); err != nil {
		t.Fatal(err)
	}
	if err := a.initializeSessionDatabase(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer a.sessionDB.close()
	if a.config.Workspace != ws {
		t.Fatal("config not loaded")
	}
	got, err := loadApiSettings()
	if err != nil || got.Token != "fixture-only" {
		t.Fatal(err)
	}
	raw, err := ReadGlobalDocument(filepath.Join(root, "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = a.SaveMcpConfig(string(raw)); err != nil {
		t.Fatal(err)
	}
	newRaw, err := a.GetMcpConfig()
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err = json.Unmarshal([]byte(newRaw), &doc); err != nil {
		t.Fatal(err)
	}
	if !sameDatabaseJSON(doc, map[string]any{"mcpServers": map[string]any{"custom": map[string]any{"command": "example", "futureField": "preserve"}}}) {
		t.Fatal("MCP roundtrip lost data")
	}
	if _, err = ReadGlobalDocument(filepath.Join(root, "native-ui.json")); err != nil {
		t.Fatal(err)
	}
	if err = WriteGlobalDocument(filepath.Join(root, "native-ui.json"), []byte(`{"appearance":"light"}`)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"config.json", "native-ui.json", "api.json", "mcp.json", "ssh_clusters.json", "scheduled_tasks.json", "heartbeat.json", "stats/" + day + ".json"} {
		if _, err = os.Stat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("old global source survived", name, err)
		}
	}
	if err = globalTransaction(a.globalDB, func(tx *sqliteWriteTx) error { return replaceGlobalTasks(tx, tasks[1:]) }); err != nil {
		t.Fatal(err)
	}
	state.Rows = []heartbeatSeries{{Key: "model-b"}, {Key: "model-a", Samples: []int64{now.Unix()}, Millis: 30}}
	if err = globalTransaction(a.globalDB, func(tx *sqliteWriteTx) error { return replaceGlobalHeartbeat(tx, state) }); err != nil {
		t.Fatal(err)
	}
	if err = globalTransaction(a.globalDB, func(tx *sqliteWriteTx) error { return replaceGlobalStatsDay(tx, day, []statsRecord{usage}) }); err != nil {
		t.Fatal(err)
	}
	if err = a.closeGlobalDatabase(); err != nil {
		t.Fatal(err)
	}
	// Old backups must never overwrite committed or deleted state on restart.
	if err = a.initializeGlobalDatabase(); err != nil {
		t.Fatal(err)
	}
	raw, err = ReadGlobalDocument(filepath.Join(root, "native-ui.json"))
	if err != nil || string(raw) != `{"appearance":"light"}` {
		t.Fatal("stale legacy setting", err)
	}
	saved, err := readGlobalTasks(a.globalDB)
	if err != nil || len(saved) != 1 || saved[0].ID != "b" {
		t.Fatal(saved, err)
	}
	restored, err := readGlobalHeartbeat(a.globalDB)
	if err != nil || len(restored.Rows) != 2 || restored.Rows[0].Key != "model-b" || !slices.Equal(restored.Rows[1].Samples, state.Rows[1].Samples) {
		t.Fatal(restored, err)
	}
	records, err := readGlobalStatsDay(a.globalDB, day)
	if err != nil || !slices.Equal(records, []statsRecord{usage}) {
		t.Fatal(len(records), err)
	}
	if err = globalTransaction(a.globalDB, func(tx *sqliteWriteTx) error { return replaceGlobalHeartbeat(tx, heartbeatFile{Minutes: 10}) }); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = a.globalDB.QueryRow("SELECT count(*) FROM heartbeat_samples").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

func TestGlobalDatabaseMigrationRollbackAndVersion(t *testing.T) {
	root := t.TempDir()
	writeGlobalFixture(t, root, "config.json", map[string]any{"language": "zh-CN"})
	bad := filepath.Join(root, "scheduled_tasks.json")
	if err := os.WriteFile(bad, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if db, err := openGlobalDatabase(root); err == nil {
		db.Close()
		t.Fatal("invalid migration accepted")
	}
	db, err := sql.Open("sqlite", globalDatabaseDSN(globalDatabasePath(root), true))
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err = db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	db.Close()
	writeGlobalFixture(t, root, "scheduled_tasks.json", []ScheduledTask{})
	db, err = openGlobalDatabase(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("PRAGMA user_version=999"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if db, err = openGlobalDatabase(root); err == nil {
		db.Close()
		t.Fatal("newer schema accepted")
	}
	if _, err = ReadGlobalDocument(filepath.Join(root, "config.json")); err == nil {
		t.Fatal("legacy fallback after migration")
	}
}

func TestGlobalDatabaseConcurrentModulesAndUsage(t *testing.T) {
	root := t.TempDir()
	db, err := openGlobalDatabase(root)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	day := statsDateKey(time.Now().UnixMilli())
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			key := fmt.Sprintf("module-%d", i)
			for j := range 20 {
				if err := writeGlobalSetting(db, key, []byte(fmt.Sprintf(`{"value":%d}`, j))); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		records := make([]statsRecord, 0, 100)
		for i := range 100 {
			records = append(records, statsRecord{Ts: time.Now().UnixMilli(), Model: "m", Requests: 1, InputTokens: i})
			if err := globalTransaction(db, func(tx *sqliteWriteTx) error { return replaceGlobalStatsDay(tx, day, records) }); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	wg.Wait()
	var check string
	var count int
	if err = db.QueryRow("PRAGMA integrity_check").Scan(&check); err != nil || check != "ok" {
		t.Fatal(check, err)
	}
	if err = db.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if err = db.QueryRow("SELECT count(*) FROM token_usage").Scan(&count); err != nil || count != 100 {
		t.Fatal(count, err)
	}
	if err = db.QueryRow("SELECT count(*) FROM settings WHERE json_extract(value,'$.value')=19").Scan(&count); err != nil || count != 12 {
		t.Fatal(count, err)
	}
}

func TestGlobalDatabaseRuntimeStatsFlush(t *testing.T) {
	db, err := openGlobalDatabase(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := newStatsRecorder(t.TempDir())
	s.globalDB = db
	now := time.Now()
	sample := statsRecord{Ts: now.UnixMilli(), Model: "m", Requests: 1}
	day := statsDateKey(sample.Ts)
	s.appendRecord(sample)
	s.flush()
	records, err := readGlobalStatsDay(db, day)
	if err != nil || len(records) != 1 {
		t.Fatal(records, err)
	}
	s2 := newStatsRecorder(t.TempDir())
	s2.globalDB = db
	if err = s2.loadGlobalStats(); err != nil {
		t.Fatal(err)
	}
	if len(s2.days[day]) != 1 {
		t.Fatal("lost usage after restart")
	}
	s2.mu.Lock()
	delete(s2.days, day)
	s2.dirtyDays[day] = true
	s2.mu.Unlock()
	s2.flush()
	records, err = readGlobalStatsDay(db, day)
	if err != nil || len(records) != 0 {
		t.Fatal(records, err)
	}
	if _, err = readGlobalSetting(db, "absent"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestGlobalStatsLazyStartupAndFirstSample(t *testing.T) {
	db, err := openGlobalDatabase(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sample := statsRecord{Ts: time.Now().UnixMilli(), Model: "prior", Requests: 1}
	day := statsDateKey(sample.Ts)
	if err = globalTransaction(db, func(tx *sqliteWriteTx) error { return replaceGlobalStatsDay(tx, day, []statsRecord{sample}) }); err != nil {
		t.Fatal(err)
	}
	recorder := func() *statsRecorder {
		s := newStatsRecorder(t.TempDir())
		s.globalDB = db
		s.start(t.Context())
		return s
	}
	stop := func(s *statsRecorder) {
		if err := s.stop(statsShutdownTimeout); err != nil {
			t.Fatal(err)
		}
	}
	idle := recorder()
	stop(idle)
	if len(idle.days) != 0 {
		t.Fatal("idle launch loaded usage history")
	}
	active := recorder()
	sample.Model = "current"
	active.record(sample)
	stop(active)
	rows, err := readGlobalStatsDay(db, day)
	if err != nil || len(rows) != 2 || rows[0].Model != "prior" || rows[1].Model != "current" {
		t.Fatalf("usage after first sample: %+v %v", rows, err)
	}
	queried := recorder()
	app := &App{stats: queried}
	app.GetTokenStats()
	app.GetTokenStats()
	stop(queried)
	if !slices.Equal(queried.days[day], rows) {
		t.Fatalf("dashboard history: %+v", queried.days)
	}
}
