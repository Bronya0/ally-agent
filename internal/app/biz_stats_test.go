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
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestMarshalStatsDayMatchesMarshal(t *testing.T) {
	t.Parallel()
	records := []statsRecord{
		{Ts: 1, Model: "model \"quoted\"", Workspace: "/w", InputTokens: 3, OutputTokens: 4, Requests: 1},
		{Ts: 2, Model: "m2", Workspace: "/w2", SessionID: "s", CacheHitTokens: 7, Requests: 2},
	}
	buf := new(bytes.Buffer)
	got, err := marshalStatsDay(buf, records)
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("encoded day differs from json.Marshal:\n got %q\nwant %q", got, want)
	}

	// The buffer is reused: a second, shorter day must not inherit the first
	// day's bytes.
	again, err := marshalStatsDay(buf, records[:1])
	if err != nil {
		t.Fatal(err)
	}
	want, err = json.Marshal(records[:1])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, want) {
		t.Fatalf("reused buffer kept stale bytes:\n got %q\nwant %q", again, want)
	}
}

func TestGetTokenStatsAggregatesDashboard(t *testing.T) {
	app := NewApp()
	// 记录时间必须落在 [今天午夜, 现在] 内：午夜边界（00:00–00:20）运行时
	// -10min/-20min 会跨到昨天，而未来时间戳会被 GetTokenStats 的时间窗
	// （上限为真实 now）排除。clamp 到午夜开始处保证三条记录始终算入今日。
	now := time.Now()
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	clamp := func(t time.Time) time.Time {
		if t.Before(midnight) {
			return midnight
		}
		return t
	}

	records := []statsRecord{
		{
			Model: "gpt-5", Workspace: "/workspace/a",
			Ts: clamp(now).UnixMilli(), InputTokens: 1000, OutputTokens: 200, CacheHitTokens: 600, CacheMissTokens: 400, Requests: 1,
		},
		{
			Model: "gpt-5", Workspace: "/workspace/a",
			Ts: clamp(now.Add(-10 * time.Minute)).UnixMilli(), InputTokens: 500, OutputTokens: 100, CacheHitTokens: 200, CacheMissTokens: 300, Requests: 1,
		},
		{
			Model: "claude", Workspace: "/workspace/b",
			Ts: clamp(now.Add(-20 * time.Minute)).UnixMilli(), InputTokens: 300, OutputTokens: 50, CacheHitTokens: 0, CacheMissTokens: 300, Requests: 1,
		},
	}
	for _, record := range records {
		app.stats.record(record)
	}

	result := app.GetTokenStats()
	if !result.OK {
		t.Fatalf("GetTokenStats() error = %q", result.Error)
	}
	if result.SummaryToday.TotalTokens != 2150 || result.SummaryToday.Requests != 3 {
		t.Fatalf("today summary = %#v", result.SummaryToday)
	}
	if result.Summary7Days.TotalTokens != 2150 || result.SummaryMonth.TotalTokens != 2150 {
		t.Fatalf("week/month summary = %#v / %#v", result.Summary7Days, result.SummaryMonth)
	}
	if result.SummaryToday.InputTokens != 1800 || result.SummaryToday.OutputTokens != 350 {
		t.Fatalf("today input/output = %d/%d", result.SummaryToday.InputTokens, result.SummaryToday.OutputTokens)
	}
	wantCacheRate := float64(800) / float64(1800)
	if math.Abs(result.SummaryToday.CacheHitRate-wantCacheRate) > 0.000001 {
		t.Fatalf("today cache hit rate = %f, want %f", result.SummaryToday.CacheHitRate, wantCacheRate)
	}
	if result.SummaryToday.AvgPerRequest != 2150/3 {
		t.Fatalf("avg per request = %d, want %d", result.SummaryToday.AvgPerRequest, 2150/3)
	}
	if len(result.Daily) != statsDailyRangeDays {
		t.Fatalf("daily length = %d, want %d", len(result.Daily), statsDailyRangeDays)
	}
	last := result.Daily[len(result.Daily)-1]
	if last.Date != now.Format("2006-01-02") || last.InputTokens != 1800 || last.OutputTokens != 350 || last.Requests != 3 {
		t.Fatalf("last daily bucket = %#v", last)
	}
	// Workspace names are shortened to the last path segment.
	if len(result.WorkspaceWeek) != 2 || result.WorkspaceWeek[0].Name != "a" || result.WorkspaceWeek[0].FullName != "/workspace/a" {
		t.Fatalf("workspace week = %#v", result.WorkspaceWeek)
	}
	if result.WorkspaceWeek[0].InputTokens != 1500 || result.WorkspaceWeek[0].OutputTokens != 300 {
		t.Fatalf("workspace week totals = %#v", result.WorkspaceWeek[0])
	}
	if len(result.WorkspaceMonth) != 2 || result.WorkspaceMonth[1].Name != "b" {
		t.Fatalf("workspace month = %#v", result.WorkspaceMonth)
	}
	if len(result.ModelWeek) != 2 || result.ModelWeek[0].Name != "gpt-5" || result.ModelWeek[0].Requests != 2 {
		t.Fatalf("model week = %#v", result.ModelWeek)
	}
	if len(result.ModelMonth) != 2 || result.ModelMonth[1].Name != "claude" {
		t.Fatalf("model month = %#v", result.ModelMonth)
	}
}

func TestBuildStatsDailyBucketsAcrossDays(t *testing.T) {
	start := time.Date(2026, 1, 10, 0, 0, 0, 0, time.Local)
	records := []statsRecord{
		{Ts: start.AddDate(0, 0, 1).Add(3 * time.Hour).UnixMilli(), InputTokens: 100, OutputTokens: 10, Requests: 1},
		{Ts: start.AddDate(0, 0, 1).Add(4 * time.Hour).UnixMilli(), InputTokens: 50, OutputTokens: 5, Requests: 1},
		{Ts: start.AddDate(0, 0, 3).Add(2 * time.Hour).UnixMilli(), InputTokens: 20, OutputTokens: 2, Requests: 1},
	}
	daily := buildStatsDaily(records, start, 7)
	if len(daily) != 7 {
		t.Fatalf("daily length = %d, want 7", len(daily))
	}
	if daily[1].InputTokens != 150 || daily[1].OutputTokens != 15 || daily[1].Requests != 2 {
		t.Fatalf("day 1 bucket = %#v", daily[1])
	}
	if daily[3].InputTokens != 20 || daily[3].OutputTokens != 2 {
		t.Fatalf("day 3 bucket = %#v", daily[3])
	}
	if daily[0].Requests != 0 || daily[2].Requests != 0 {
		t.Fatalf("zero-filled buckets expected: %#v / %#v", daily[0], daily[2])
	}
}

// TestRecordTokenStatsWithoutUsageCountsOutputOnly: a turn whose provider
// reported no prompt usage contributes output only. Counting the estimated
// request size instead would invent input tokens — the estimate covers the whole
// retained context — and put the dashboard at odds with the footer total, which
// has always refused to count those.
func TestRecordTokenStatsWithoutUsageCountsOutputOnly(t *testing.T) {
	app := NewApp()
	app.recordTokenStatsForIdentity("model", "/workspace", nil, 30, usageIdentity{})
	result := app.GetTokenStats()
	if result.SummaryToday.InputTokens != 0 || result.SummaryToday.OutputTokens != 30 {
		t.Fatalf("totals = %d/%d, want 0/30", result.SummaryToday.InputTokens, result.SummaryToday.OutputTokens)
	}
	if len(result.ModelWeek) != 1 || result.ModelWeek[0].Name != "model" {
		t.Fatalf("model week = %#v, want model", result.ModelWeek)
	}
}

// TestRecordLLMUsageFeedsBothSinks pins the single accounting entry point: the
// footer running total and the token dashboard must be two views of one event, so
// a single call has to reach both. A route that fed only one of them — what
// sub-agents and compaction used to do — made the two totals irreconcilable for
// the same workspace.
func TestRecordLLMUsageFeedsBothSinks(t *testing.T) {
	app := NewApp()
	app.recordLLMUsageContext(context.Background(), "model", "/workspace", &modelUsage{PromptTokens: 100, CompletionTokens: 20}, 0)

	if got := app.GetWorkspaceTokenUsage("/workspace"); got.InputTokens != 100 || got.OutputTokens != 20 {
		t.Fatalf("workspace total = %#v, want 100/20", got)
	}
	summary := app.GetTokenStats().SummaryToday
	if summary.InputTokens != 100 || summary.OutputTokens != 20 || summary.Requests != 1 {
		t.Fatalf("dashboard summary = %#v, want 100/20 over 1 request", summary)
	}
}

func TestStatsRecorderQueueNeverBlocksWhenFull(t *testing.T) {
	recorder := newStatsRecorder("")
	for i := 0; i < statsQueueSize; i++ {
		recorder.record(statsRecord{Model: "model", InputTokens: 1})
	}
	if got := len(recorder.queue); got != statsQueueSize {
		t.Fatalf("queue length = %d, want %d", got, statsQueueSize)
	}

	done := make(chan struct{})
	go func() {
		recorder.record(statsRecord{Model: "dropped", InputTokens: 1})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("record blocked while telemetry queue was full")
	}
	if got := len(recorder.queue); got != statsQueueSize {
		t.Fatalf("queue length after drop = %d, want %d", got, statsQueueSize)
	}
}

func TestStatsRecorderStopFlushesPendingRecords(t *testing.T) {
	dir := t.TempDir()
	recorder := newStatsRecorder("")
	recorder.storageDir = dir
	recorder.start(context.Background())
	now := time.Now()
	recorder.record(statsRecord{Model: "model", Ts: now.UnixMilli(), InputTokens: 42, Requests: 1})
	if err := recorder.stop(2 * time.Second); err != nil {
		t.Fatalf("stop() error = %v", err)
	}

	date := statsDateKey(now.UnixMilli())
	records, err := readStatsDayFile(filepath.Join(dir, date+".json"), date)
	if err != nil {
		t.Fatalf("read flushed stats: %v", err)
	}
	if len(records) != 1 || records[0].InputTokens != 42 {
		t.Fatalf("flushed records = %#v", records)
	}
}

func TestStatsRecorderStopFlushesAfterRuntimeCancellation(t *testing.T) {
	r := newStatsRecorder(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	r.start(ctx)
	cancel()
	<-r.done // stopRuntime cancels workers before waiting for active providers.

	now := time.Now().UnixMilli()
	r.record(statsRecord{Ts: now, InputTokens: 42})
	r.drainQueue() // A dashboard read may already have consumed a late record.
	r.record(statsRecord{Ts: now, InputTokens: 7})
	r.flushNow()
	for range 2 {
		if err := r.stop(2 * time.Second); err != nil {
			t.Fatal(err)
		}
	}
	date := statsDateKey(now)
	records, err := readStatsDayFile(filepath.Join(r.storageDir, date+".json"), date)
	if err != nil || len(records) != 2 || records[0].InputTokens != 42 || records[1].InputTokens != 7 {
		t.Fatalf("late records = %#v, err = %v", records, err)
	}
}

func TestReadStatsDayFileFiltersInvalidRecords(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	date := statsDateKey(now.UnixMilli())
	path := filepath.Join(dir, date+".json")
	records := []statsRecord{
		{Model: "valid", Ts: now.UnixMilli(), InputTokens: 5, Requests: 1},
		{Model: "negative", Ts: now.UnixMilli(), InputTokens: -1, Requests: 1},
		{Model: "oversized", Ts: now.UnixMilli(), InputTokens: statsMaxTokensPerRecord + 1, Requests: 1},
		{Model: "negative-write", Ts: now.UnixMilli(), CacheWriteTokens: -1, Requests: 1},
		{Model: "oversized-write", Ts: now.UnixMilli(), CacheWriteTokens: statsMaxTokensPerRecord + 1, Requests: 1},
		{Model: "wrong-day", Ts: now.AddDate(0, 0, -1).UnixMilli(), InputTokens: 1, Requests: 1},
	}
	data, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := readStatsDayFile(path, date)
	if err != nil {
		t.Fatalf("readStatsDayFile() error = %v", err)
	}
	if len(loaded) != 1 || loaded[0].Model != "valid" {
		t.Fatalf("loaded records = %#v", loaded)
	}
}

// TestReadStatsDayFileAcceptsLegacyFields verifies that day files written by
// the previous schema (with Provider/SessionID/Source fields) still decode:
// encoding/json ignores unknown fields, and the simplified record keeps only
// the fields the dashboard needs.
func TestReadStatsDayFileAcceptsLegacyFields(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	date := statsDateKey(now.UnixMilli())
	path := filepath.Join(dir, date+".json")
	legacy := []map[string]any{
		{
			"provider": "OpenAI", "model": "gpt-5", "workspace": "/ws/a",
			"sessionId": "s-1", "source": "main",
			"ts": now.UnixMilli(), "inputTokens": 100, "outputTokens": 20,
			"cacheHitTokens": 60, "cacheMissTokens": 40, "requests": 1,
		},
	}
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := readStatsDayFile(path, date)
	if err != nil {
		t.Fatalf("readStatsDayFile(legacy) error = %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("loaded legacy records = %#v", loaded)
	}
	record := loaded[0]
	if record.Model != "gpt-5" || record.Workspace != "/ws/a" ||
		record.InputTokens != 100 || record.OutputTokens != 20 ||
		record.CacheHitTokens != 60 || record.CacheMissTokens != 40 || record.Requests != 1 {
		t.Fatalf("legacy record fields = %#v", record)
	}
}

func TestGetTokenStatsEmptyFreshInstall(t *testing.T) {
	app := NewApp()
	result := app.GetTokenStats()
	if !result.OK {
		t.Fatalf("GetTokenStats() error = %q", result.Error)
	}
	if result.SummaryToday.TotalTokens != 0 || result.SummaryMonth.TotalTokens != 0 ||
		result.SummaryToday.Requests != 0 || len(result.Daily) != statsDailyRangeDays ||
		len(result.WorkspaceWeek) != 0 || len(result.ModelWeek) != 0 {
		t.Fatalf("empty result = %#v", result)
	}
}

// TestStatsWindowsMonthStartCoverage simulates querying on the 31st of a
// 31-day month: the monthly window starts Aug 1, earlier than the 30-day bar
// window (Aug 2), and the snapshot must cover Aug 1 so monthly summary and
// month pies include day 1.
func TestStatsWindowsMonthStartCoverage(t *testing.T) {
	query := time.Date(2026, 8, 31, 12, 0, 0, 0, time.Local)
	midnight, monthStart, _, dailyStart, snapshotStart := statsWindows(query)
	if midnight.Day() != 31 {
		t.Fatalf("midnight = %v", midnight)
	}
	if monthStart.Format("2006-01-02") != "2026-08-01" {
		t.Fatalf("monthStart = %v", monthStart)
	}
	if dailyStart.Format("2006-01-02") != "2026-08-02" {
		t.Fatalf("dailyStart = %v, want 2026-08-02", dailyStart)
	}
	if snapshotStart.Format("2006-01-02") != "2026-08-01" {
		t.Fatalf("snapshotStart = %v, want 2026-08-01 (must cover month start)", snapshotStart)
	}
}

func TestStatsHeatmapKeepsFirstDayOf31DayMonth(t *testing.T) {
	now := time.Date(2026, 8, 31, 12, 0, 0, 0, time.Local)
	_, monthStart, _, dailyStart, _ := statsWindows(now)
	records := []statsRecord{{Ts: monthStart.Add(time.Hour).UnixMilli(), InputTokens: 100, Requests: 1}}
	bars := buildStatsDaily(records, dailyStart, statsDailyRangeDays)
	heatmap := buildStatsDaily(records, monthStart, now.Day())
	if bars[0].Date != "2026-08-02" || len(heatmap) != 31 || heatmap[0].Date != "2026-08-01" || heatmap[0].InputTokens != 100 {
		t.Fatalf("heatmap lost month start: bars=%+v heatmap=%+v", bars[0], heatmap)
	}
}

func TestStatsMissingCacheTelemetryDoesNotCountTowardsHitRate(t *testing.T) {
	summary := summarizeStatsRecords([]statsRecord{
		{InputTokens: 100, CacheHitTokens: 80, CacheMissTokens: 20},
		{InputTokens: 100, CacheHitTokens: 80}, // older hit-only record
		{InputTokens: 100},
	})
	if summary.CacheHitRate != 0.8 || summary.CacheMissTokens != 40 || summary.InputTokens != 300 {
		t.Fatalf("missing cache telemetry affected the hit rate or input total: %+v", summary)
	}
}

// TestStatsWindowsMondayStart verifies the week window starts on Monday,
// matching the heatmap's Monday-first layout.
func TestStatsWindowsMondayStart(t *testing.T) {
	// 2026-08-17 is a Monday.
	monday := time.Date(2026, 8, 17, 10, 0, 0, 0, time.Local)
	_, _, weekStart, _, _ := statsWindows(monday)
	if weekStart.Format("2006-01-02") != "2026-08-17" {
		t.Fatalf("weekStart on Monday = %v, want 2026-08-17", weekStart)
	}
	// 2026-08-19 is a Wednesday: week start is still Monday the 17th.
	wednesday := time.Date(2026, 8, 19, 10, 0, 0, 0, time.Local)
	_, _, weekStart, _, _ = statsWindows(wednesday)
	if weekStart.Format("2006-01-02") != "2026-08-17" {
		t.Fatalf("weekStart on Wednesday = %v, want 2026-08-17", weekStart)
	}
	// 2026-08-23 is a Sunday: week start is the previous Monday (Aug 17).
	sunday := time.Date(2026, 8, 23, 10, 0, 0, 0, time.Local)
	_, _, weekStart, _, _ = statsWindows(sunday)
	if weekStart.Format("2006-01-02") != "2026-08-17" {
		t.Fatalf("weekStart on Sunday = %v, want 2026-08-17", weekStart)
	}
}

func TestWorkspaceDisplayNameEdges(t *testing.T) {
	cases := map[string]string{
		"":               statsUnknownName,
		"   ":            statsUnknownName,
		statsUnknownName: statsUnknownName,
		"/":              statsUnknownName,
		"C:\\":           "C:",
		"C:\\work\\proj": "proj",
		"//server/share": "share",
		"/home/u/proj/":  "proj",
		"/a/b/c":         "c",
		"proj":           "proj",
	}
	for input, want := range cases {
		if got := workspaceDisplayName(input); got != want {
			t.Errorf("workspaceDisplayName(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestReadStatsDayFileRejectsOversizedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oversized.json")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(statsMaxFileBytes + 1); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := readStatsDayFile(path, "2026-01-01"); err == nil {
		t.Fatal("expected oversized stats file to be rejected")
	}
}

func TestRecoverStatsBackupsRestoresMissingDayFile(t *testing.T) {
	dir := t.TempDir()
	backup := filepath.Join(dir, "2026-01-01.json.bak")
	if err := os.WriteFile(backup, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	recoverStatsBackups(dir)
	if _, err := os.Stat(filepath.Join(dir, "2026-01-01.json")); err != nil {
		t.Fatalf("restored day file: %v", err)
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("backup should be consumed, stat error = %v", err)
	}
}

func TestRecoverStatsBackupsReplacesCorruptDestination(t *testing.T) {
	dir := t.TempDir()
	date := "2026-01-01"
	dst := filepath.Join(dir, date+".json")
	backup := dst + ".bak"
	if err := os.WriteFile(dst, []byte("corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backup, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	recoverStatsBackups(dir)
	if _, err := readStatsDayFile(dst, date); err != nil {
		t.Fatalf("recovered destination: %v", err)
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Fatalf("backup should be consumed, stat error = %v", err)
	}
}

func TestStatsRecorderRejectsRecordsAfterStop(t *testing.T) {
	recorder := newStatsRecorder("")
	if err := recorder.stop(time.Second); err != nil {
		t.Fatalf("stop() error = %v", err)
	}
	recorder.record(statsRecord{Model: "late", InputTokens: 1})
	if got := len(recorder.queue); got != 0 {
		t.Fatalf("queue length after stop = %d, want 0", got)
	}
}

func TestDropOldestStatsRecord(t *testing.T) {
	old := []statsRecord{{Model: "old-1"}, {Model: "old-2"}}
	days := map[string][]statsRecord{
		"2026-01-01": old,
		"2026-01-02": {{Model: "new"}},
	}
	if dropped := dropOldestStatsRecord(days); dropped != "2026-01-01" {
		t.Fatalf("dropped date = %q", dropped)
	}
	if len(days["2026-01-01"]) != 1 || days["2026-01-01"][0].Model != "old-2" {
		t.Fatalf("remaining oldest day = %#v", days["2026-01-01"])
	}
	if old[0] != (statsRecord{}) {
		t.Fatal("evicted record remains reachable in the day backing array")
	}
}

func TestStatsRecorderDayLimitReleasesEvictedRecord(t *testing.T) {
	now := time.Now().UnixMilli()
	date := statsDateKey(now)
	recorder := newStatsRecorder("")
	backing := make([]statsRecord, statsMaxRecordsPerDay, statsMaxRecordsPerDay+1)
	backing[0] = statsRecord{Model: "evicted", Workspace: "old-workspace", SessionID: "old-session", RunID: "old-run"}
	backing[1] = statsRecord{Model: "oldest-kept"}
	recorder.days[date] = backing
	latest := statsRecord{Model: "latest", Ts: now, InputTokens: 42, Requests: 1}
	recorder.appendRecord(latest)
	got := recorder.days[date]
	if len(got) != statsMaxRecordsPerDay || got[0].Model != "oldest-kept" || got[len(got)-1] != latest || !recorder.dirtyDays[date] {
		t.Fatal("day limit lost newest records, order, or persistence state")
	}
	if backing[0] != (statsRecord{}) {
		t.Fatal("day limit retained evicted record strings")
	}
}

func TestReadStatsDayFileDoesNotRetainFileSizedCapacity(t *testing.T) {
	now := time.Now().UnixMilli()
	date := statsDateKey(now)
	path := filepath.Join(t.TempDir(), date+".json")
	// Legacy metadata can make a file large without adding valid records.
	data, err := json.Marshal([]map[string]any{{
		"model": "kept", "ts": now, "requests": 1, "legacy": strings.Repeat("x", 256<<10),
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	got, err := readStatsDayFile(path, date)
	if err != nil || len(got) != 1 || got[0].Model != "kept" {
		t.Fatalf("loaded records = %v, err = %v", got, err)
	}
	if cap(got) != 1 {
		t.Fatalf("single record retains capacity %d", cap(got))
	}
}

func TestStatsRecorderLoadDetachesTruncatedDay(t *testing.T) {
	now := time.Now()
	date := statsDateKey(now.UnixMilli())
	recorder := newStatsRecorder(t.TempDir())
	records := make([]statsRecord, 100)
	for i := range records {
		records[i] = statsRecord{Ts: now.UnixMilli(), InputTokens: i, Requests: 1}
	}
	data, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(recorder.storageDir, date+".json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	yesterday := statsDateKey(now.AddDate(0, 0, -1).UnixMilli())
	older := statsDateKey(now.AddDate(0, 0, -2).UnixMilli())
	recorder.days[yesterday] = make([]statsRecord, statsMaxRecordsPerDay)
	recorder.days[older] = make([]statsRecord, statsMaxTotalRecords-statsMaxRecordsPerDay-1)
	recorder.load()
	got := recorder.days[date]
	if len(got) != 1 || got[0].InputTokens != len(records)-1 || totalStatsRecords(recorder.days) != statsMaxTotalRecords {
		t.Fatalf("load did not keep newest record within total cap: %v", got)
	}
	if cap(got) != 1 {
		t.Fatalf("one retained record still references a day array of capacity %d", cap(got))
	}
}

func TestStatsDimensionKeepsDisplayLabelsAndGroupedTotals(t *testing.T) {
	records := []statsRecord{
		{Workspace: "/alpha/src", Model: "m1", InputTokens: 12, OutputTokens: 1, Requests: 1},
		{Workspace: "/beta/src", Model: "m2", InputTokens: 7, OutputTokens: 3, Requests: 2},
		{Workspace: "/alpha/src", Model: "m1", InputTokens: 5, OutputTokens: 2, Requests: 2},
		{InputTokens: 1, Requests: 1},
	}
	wantWorkspace := []TokenDimensionStat{
		{Name: "src", FullName: "/alpha/src", InputTokens: 17, OutputTokens: 3, Requests: 3},
		{Name: "src", FullName: "/beta/src", InputTokens: 7, OutputTokens: 3, Requests: 2},
		{Name: statsUnknownName, InputTokens: 1, Requests: 1},
	}
	wantModel := []TokenDimensionStat{
		{Name: "m1", InputTokens: 17, OutputTokens: 3, Requests: 3},
		{Name: "m2", InputTokens: 7, OutputTokens: 3, Requests: 2},
		{Name: statsUnknownName, InputTokens: 1, Requests: 1},
	}
	if got := buildStatsDimension(records, workspaceKey, workspaceDisplayName); !slices.Equal(got, wantWorkspace) {
		t.Fatalf("workspace breakdown: %+v, want %+v", got, wantWorkspace)
	}
	if got := buildStatsDimension(records, modelKey, nil); !slices.Equal(got, wantModel) {
		t.Fatalf("model breakdown: %+v, want %+v", got, wantModel)
	}
}
