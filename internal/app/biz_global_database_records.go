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
	"strings"
	"time"
)

type globalQuerier interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

func globalTransaction(db *sql.DB, run func(*sqliteWriteTx) error) error {
	return sqliteWrite(db, "global transaction", run)
}

func readGlobalTasks(db globalQuerier) ([]ScheduledTask, error) {
	rows, err := db.Query("SELECT value FROM scheduled_tasks ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	tasks := make([]ScheduledTask, 0)
	for rows.Next() {
		var value string
		var task ScheduledTask
		if err = rows.Scan(&value); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(value), &task); err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}
	return tasks, rows.Err()
}

func replaceGlobalTasks(tx globalRecordTx, tasks []ScheduledTask) error {
	old, err := readGlobalTasks(tx)
	if err != nil {
		return err
	}
	ids := make(map[string]bool, len(tasks))
	for _, task := range tasks {
		if task.ID == "" || ids[task.ID] {
			return errors.New("empty or duplicate scheduled task ID")
		}
		ids[task.ID] = true
		value, e := json.Marshal(task)
		if e != nil {
			return e
		}
		if _, e = tx.Exec(`INSERT INTO scheduled_tasks(id,value) VALUES(?,?)
 ON CONFLICT(id) DO UPDATE SET value=excluded.value WHERE scheduled_tasks.value<>excluded.value`, task.ID, string(value)); e != nil {
			return e
		}
	}
	for _, task := range old {
		if !ids[task.ID] {
			if _, err = tx.Exec("DELETE FROM scheduled_tasks WHERE id=?", task.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func readGlobalHeartbeat(db globalQuerier, sequences ...map[string][]int64) (heartbeatFile, error) {
	var state heartbeatFile
	err := db.QueryRow("SELECT minutes FROM heartbeat_config WHERE singleton=1").Scan(&state.Minutes)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	rows, err := db.Query(`SELECT m.model_key,m.latency_ms,s.seq,s.sampled_at,s.available FROM heartbeat_models m
 LEFT JOIN heartbeat_samples s ON s.model_key=m.model_key ORDER BY m.position,s.seq`)
	if err != nil {
		return state, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		var ms int
		var seq, at, ok sql.NullInt64
		if err = rows.Scan(&key, &ms, &seq, &at, &ok); err != nil {
			return state, err
		}
		if len(state.Rows) == 0 || state.Rows[len(state.Rows)-1].Key != key {
			state.Rows = append(state.Rows, heartbeatSeries{Key: key, Millis: ms})
		}
		if at.Valid {
			sample := at.Int64
			if ok.Int64 == 0 {
				sample = -sample
			}
			last := &state.Rows[len(state.Rows)-1]
			last.Samples = append(last.Samples, sample)
			if len(sequences) > 0 {
				sequences[0][key] = append(sequences[0][key], seq.Int64)
			}
		}
	}
	return state, rows.Err()
}

func replaceGlobalHeartbeat(tx globalRecordTx, state heartbeatFile) error {
	sequences := map[string][]int64{}
	old, err := readGlobalHeartbeat(tx, sequences)
	if err != nil {
		return err
	}
	if !slices.Contains(HeartbeatIntervals(), state.Minutes) {
		return errors.New("invalid heartbeat interval")
	}
	if _, err = tx.Exec(`INSERT INTO heartbeat_config(singleton,minutes) VALUES(1,?)
 ON CONFLICT(singleton) DO UPDATE SET minutes=excluded.minutes WHERE minutes<>excluded.minutes`, state.Minutes); err != nil {
		return err
	}
	oldByKey := make(map[string]heartbeatSeries, len(old.Rows))
	for _, row := range old.Rows {
		oldByKey[row.Key] = row
	}
	keys := map[string]bool{}
	reordered := len(old.Rows) != len(state.Rows)
	for i, row := range state.Rows {
		if row.Key == "" || keys[row.Key] {
			return errors.New("empty or duplicate heartbeat model key")
		}
		keys[row.Key] = true
		if i >= len(old.Rows) || old.Rows[i].Key != row.Key {
			reordered = true
		}
	}
	if reordered {
		// Move old positions out of the new range, keeping model identities
		// and their entire sample series intact.
		for _, row := range old.Rows {
			if !keys[row.Key] {
				if _, err = tx.Exec("DELETE FROM heartbeat_models WHERE model_key=?", row.Key); err != nil {
					return err
				}
			}
		}
		// Existing positions are unique dense ordinal values by construction.
		if _, err = tx.Exec("UPDATE heartbeat_models SET position=position+?", len(old.Rows)+len(state.Rows)); err != nil {
			return err
		}
	}
	stmt, err := tx.Prepare("INSERT INTO heartbeat_samples VALUES(?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, row := range state.Rows {
		if _, err = tx.Exec(`INSERT INTO heartbeat_models(model_key,position,latency_ms) VALUES(?,?,?)
 ON CONFLICT(model_key) DO UPDATE SET position=excluded.position,latency_ms=excluded.latency_ms WHERE position<>excluded.position OR latency_ms<>excluded.latency_ms`, row.Key, i, row.Millis); err != nil {
			return err
		}
		prior := oldByKey[row.Key].Samples
		start, keep := retainedWindow(prior, row.Samples)
		seq, err := trimOrderedWindow(tx, "heartbeat_samples", "model_key", row.Key, sequences[row.Key], start, keep)
		if err != nil {
			return err
		}
		for _, sample := range row.Samples[keep:] {
			if _, err = stmt.ExecContext(sqliteStatementContext(tx), row.Key, seq, sampleTime(sample), sample >= 0); err != nil {
				return err
			}
			seq++
		}
	}
	return nil
}

const globalUsageSelect = `SELECT seq,ts,model,workspace,session_id,run_id,input_tokens,output_tokens,cache_hit_tokens,cache_miss_tokens,cache_write_tokens,requests FROM token_usage`

func scanGlobalUsage(rows *sql.Rows, record *statsRecord, seq *int64) error {
	return rows.Scan(seq, &record.Ts, &record.Model, &record.Workspace, &record.SessionID, &record.RunID, &record.InputTokens, &record.OutputTokens, &record.CacheHitTokens, &record.CacheMissTokens, &record.CacheWriteTokens, &record.Requests)
}

func readGlobalStatsDay(db globalQuerier, day string, sequences ...*[]int64) ([]statsRecord, error) {
	rows, err := db.Query(globalUsageSelect+" WHERE day=? ORDER BY seq", day)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []statsRecord
	for rows.Next() {
		var record statsRecord
		var seq int64
		if err = scanGlobalUsage(rows, &record, &seq); err != nil {
			return nil, err
		}
		records = append(records, record)
		if len(sequences) > 0 {
			*sequences[0] = append(*sequences[0], seq)
		}
	}
	return records, rows.Err()
}

type statsDayState struct {
	records   []statsRecord
	sequences []int64
}

func replaceGlobalStatsDay(tx globalRecordTx, day string, records []statsRecord) error {
	_, err := writeGlobalStatsDay(tx, day, records, nil)
	return err
}

// The recorder owns a bounded snapshot of its last successful flush. Reuse
// that exact committed window instead of loading up to 10,000 SQLite rows on
// every flush. On cache miss (startup/change of day) read once.
func writeGlobalStatsDay(tx globalRecordTx, day string, records []statsRecord, prior *statsDayState) (statsDayState, error) {
	var old statsDayState
	if prior != nil {
		old = *prior
	} else {
		var err error
		old.records, err = readGlobalStatsDay(tx, day, &old.sequences)
		if err != nil {
			return statsDayState{}, err
		}
	}
	start, keep := retainedWindow(old.records, records)
	seq, err := trimOrderedWindow(tx, "token_usage", "day", day, old.sequences, start, keep)
	if err != nil {
		return statsDayState{}, err
	}
	next := statsDayState{records: records, sequences: make([]int64, len(records))}
	copy(next.sequences, old.sequences[start:start+keep])
	if keep == len(records) {
		return next, nil
	}
	stmt, err := tx.Prepare("INSERT INTO token_usage VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)")
	if err != nil {
		return statsDayState{}, err
	}
	defer stmt.Close()
	for i := keep; i < len(records); i++ {
		r := records[i]
		if _, err = stmt.ExecContext(sqliteStatementContext(tx), day, seq, r.Ts, r.Model, r.Workspace, r.SessionID, r.RunID, r.InputTokens, r.OutputTokens, r.CacheHitTokens, r.CacheMissTokens, r.CacheWriteTokens, r.Requests); err != nil {
			return statsDayState{}, err
		}
		next.sequences[i] = seq
		seq++
	}
	return next, nil
}

func oldGlobalFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if _, e := os.Lstat(path); errors.Is(e, os.ErrNotExist) {
			return nil, nil
		}
	}
	return raw, err
}

func migrateGlobalRecords(tx globalRecordTx, root string) error {
	if raw, err := oldGlobalFile(filepath.Join(root, "scheduled_tasks.json")); err != nil {
		return err
	} else if raw != nil {
		var tasks []ScheduledTask
		if err = json.Unmarshal(bytesTrimUTF8BOM(raw), &tasks); err != nil {
			return fmt.Errorf("migrate scheduled tasks: %w", err)
		}
		if err = replaceGlobalTasks(tx, tasks); err != nil {
			return err
		}
		got, err := readGlobalTasks(tx)
		if err != nil {
			return err
		}
		slices.SortFunc(tasks, func(a, b ScheduledTask) int { return strings.Compare(a.ID, b.ID) })
		if len(got) != len(tasks) || len(tasks) > 0 && !sameDatabaseJSON(tasks, got) {
			return errors.New("scheduled task migration verification failed")
		}
	}
	if raw, err := oldGlobalFile(filepath.Join(root, "heartbeat.json")); err != nil {
		return err
	} else if raw != nil {
		var state heartbeatFile
		if err = json.Unmarshal(bytesTrimUTF8BOM(raw), &state); err != nil {
			return fmt.Errorf("migrate heartbeat: %w", err)
		}
		if err = replaceGlobalHeartbeat(tx, state); err != nil {
			return err
		}
		got, err := readGlobalHeartbeat(tx)
		if err != nil {
			return err
		}
		if got.Minutes != state.Minutes || len(got.Rows) != len(state.Rows) {
			return errors.New("heartbeat migration verification failed")
		}
		for i, row := range state.Rows {
			if got.Rows[i].Key != row.Key || got.Rows[i].Millis != row.Millis || !slices.Equal(got.Rows[i].Samples, row.Samples) {
				return errors.New("heartbeat sample migration verification failed")
			}
		}
	}
	dir := filepath.Join(root, statsSubDir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	days := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".bak")
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		day := strings.TrimSuffix(name, ".json")
		if _, e := time.ParseInLocation("2006-01-02", day, time.Local); e == nil {
			days[day] = true
		}
	}
	for day := range days {
		path := filepath.Join(dir, day+".json")
		records, e := readStatsDayFile(path, day)
		if e != nil {
			records, e = readStatsDayFile(path+".bak", day)
		}
		if e != nil {
			return fmt.Errorf("migrate token usage %s: %w", day, e)
		}
		if e = replaceGlobalStatsDay(tx, day, records); e != nil {
			return e
		}
		got, e := readGlobalStatsDay(tx, day)
		if e != nil {
			return e
		}
		if !slices.Equal(records, got) {
			return fmt.Errorf("token usage migration verification failed: %s", day)
		}
	}
	return nil
}

// Import already retained records into the existing in-memory dashboard
// snapshot. Database retention also removes fully evicted days, not just
// files that happen to be discovered on a later startup.
func (s *statsRecorder) loadGlobalStats() error {
	now := time.Now()
	cutoff := now.AddDate(0, 0, -(statsRetentionDays - 1)).Format("2006-01-02")
	if _, err := s.globalDB.Exec("DELETE FROM token_usage WHERE day<?", cutoff); err != nil {
		return err
	}
	rows, err := s.globalDB.Query("SELECT DISTINCT day FROM token_usage WHERE day<=? ORDER BY day DESC", now.Format("2006-01-02"))
	if err != nil {
		return err
	}
	var days []string
	for rows.Next() {
		var day string
		if err = rows.Scan(&day); err != nil {
			_ = rows.Close()
			return err
		}
		days = append(days, day)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return err
	}
	for _, day := range days {
		records, err := readGlobalStatsDay(s.globalDB, day)
		if err != nil {
			return err
		}
		s.mu.Lock()
		existing := s.days[day]
		available := minInt(statsMaxRecordsPerDay-len(existing), statsMaxTotalRecords-totalStatsRecords(s.days))
		if available > 0 {
			if len(records) > available {
				records = slices.Clone(records[len(records)-available:])
			}
			s.days[day] = append(records, existing...)
		}
		s.mu.Unlock()
	}
	return nil
}
