// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestHeartbeatRound(t *testing.T) {
	a := newIsolatedTestApp(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Model      string
			Messages   []struct{ Content string }
			Max        int `json:"max_tokens"`
			Completion int `json:"max_completion_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Max+req.Completion != 16 || len(req.Messages) != 1 || req.Messages[0].Content != "Reply OK" {
			t.Errorf("bad probe %+v: %v", req, err)
		}
		if req.Model == "bad" {
			http.Error(w, "secret-error", 503)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"OK\"}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("did not stop after first token")
		}
	}))
	defer server.Close()
	for _, name := range []string{"ok", "bad", "skip"} {
		a.config.Models = append(a.config.Models, ModelConfig{Model: name, BaseURL: server.URL + "/v1", APIKey: "secret-key"})
	}
	good, bad := a.config.Models[0].HeartbeatKey(), a.config.Models[1].HeartbeatKey()
	if m, h := a.HeartbeatSnapshot(); m != 10 || len(h) != 0 {
		t.Fatal("not initially disabled")
	}
	if err := a.SaveHeartbeat(10, []string{good, bad}); err != nil {
		t.Fatal(err)
	}
	a.heartbeatRound(context.Background())
	if err := a.SaveHeartbeat(24*60, []string{good, bad}); err != nil {
		t.Fatal(err)
	}
	b := newAppState(a.dataDir)
	b.config = a.config
	b.loadHeartbeat()
	delay := b.heartbeatRound(context.Background())
	minutes, health := b.HeartbeatSnapshot()
	if minutes != 24*60 || delay < 24*time.Hour-time.Minute || delay > 24*time.Hour {
		t.Fatalf("daily probe after reload: minutes=%d delay=%v", minutes, delay)
	}
	if calls.Load() != 2 || !health[good].OK || health[bad].OK || health[bad].Total != 1 || len(health) != 2 {
		t.Fatalf("calls=%d success=%d failure=%d", calls.Load(), health[good].Good, health[bad].Total)
	}
	data, err := os.ReadFile(filepath.Join(a.dataDir, "heartbeat.json"))
	if err != nil || strings.Contains(string(data), "secret") || strings.Contains(string(data), server.URL) {
		t.Fatal("unsafe storage")
	}
	b.config.Models[0].BaseURL += "/other"
	b.heartbeatRound(context.Background())
	if _, h := b.HeartbeatSnapshot(); len(h) != 1 {
		t.Fatal("stale target")
	}
	if err := b.SaveHeartbeat(30, nil); err != nil || b.heartbeatRound(context.Background()) != 0 {
		t.Fatal("failed to stop")
	}
}

func TestHeartbeatResumesAfterRestoringModels(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	a.configFallback = true
	model := ModelConfig{ModelID: "m_restored", Model: "restored", BaseURL: "http://127.0.0.1:1/v1"}
	key := model.HeartbeatKey()
	row := heartbeatSeries{Key: key, Samples: []int64{time.Now().Unix()}}
	if err := a.writeHeartbeat(heartbeatFile{Minutes: 10, Rows: []heartbeatSeries{row}}); err != nil {
		t.Fatal(err)
	}
	a.loadHeartbeat()
	if err := a.updateConfigAndPersist(func(cfg *ConfigState) { cfg.CustomPrompt = "test" }); err != nil {
		t.Fatal(err)
	}
	if a.heartbeatRound(t.Context()) != 0 || a.SaveHeartbeat(10, nil) == nil {
		t.Fatal("missing settings must not discard monitored targets")
	}
	if err := a.updateConfigAndPersist(func(cfg *ConfigState) { cfg.Models = []ModelConfig{model} }); err != nil {
		t.Fatal(err)
	}
	select {
	case <-a.heartbeat.wake:
	default:
		t.Fatal("restored models left the heartbeat worker asleep")
	}
	if delay := a.heartbeatRound(t.Context()); delay <= 0 {
		t.Fatal("heartbeat did not resume")
	}
	if _, health := a.HeartbeatSnapshot(); health[key].Good != 1 {
		t.Fatal("lost history while settings were unavailable")
	}
}

func TestHeartbeatHistory(t *testing.T) {
	var s heartbeatSeries
	now := time.Now().Unix()
	for i := heartbeatLimit + 20; i >= 0; i-- {
		s.record(now-int64(i*300), i%2 == 0, 20)
	}
	h := s.health(now)
	if len(s.Samples) != heartbeatLimit || h.Total != 864 || h.Good != 432 || h.Hours[71] != HeartbeatMixed || h.Hours[0] != HeartbeatMixed {
		t.Fatal("rolling window")
	}
	s.prune(now + 72*3600)
	if len(s.Samples) != 0 || s.Millis != 0 {
		t.Fatal("expired history")
	}
}

func BenchmarkHeartbeatHistory(b *testing.B) {
	var rows [50]heartbeatSeries
	now := time.Now().Unix()
	for i := range rows {
		for j := heartbeatLimit - 1; j >= 0; j-- {
			rows[i].record(now-int64(j*300), true, 30)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		now += 300
		for j := range rows {
			rows[j].record(now, true, 10)
			if rows[j].health(now).Total != 864 {
				b.Fatal("history")
			}
		}
	}
}

func TestHeartbeatTimeoutAndStop(t *testing.T) {
	a := newIsolatedTestApp(t)
	started := make(chan struct{}, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		started <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
			t.Error("probe still running")
		}
	}))
	defer server.Close()
	m := ModelConfig{Model: "slow", BaseURL: server.URL + "/v1", APIKey: "dummy"}
	a.config.Models = []ModelConfig{m}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if a.probeHeartbeat(ctx, a.configForModelEntry(m)) {
		t.Fatal("timeout counted as available")
	}
	select {
	case <-started:
	default:
		t.Fatal("probe did not start")
	}
	life, stop := context.WithCancel(context.Background())
	a.startHeartbeat(life)
	defer func() { stop(); a.runtime.background.Wait() }()
	if err := a.SaveHeartbeat(5, []string{m.HeartbeatKey()}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("scheduler did not wake")
	}
	if err := a.SaveHeartbeat(10, nil); err != nil {
		t.Fatal(err)
	}
	if _, rows := a.HeartbeatSnapshot(); len(rows) != 0 {
		t.Fatal("cancelled probe retained")
	}
}

func fullHeartbeatState() heartbeatFile {
	state := heartbeatFile{Minutes: 10}
	now := time.Now().Unix()
	for i := range 50 {
		s := heartbeatSeries{Key: fmt.Sprintf("%032d", i)}
		for j := 431; j >= 0; j-- {
			s.record(now-int64(j*600), j%10 != 0, 50)
		}
		state.Rows = append(state.Rows, s)
	}
	return state
}

func TestHeartbeatStorageBudget(t *testing.T) {
	a := newIsolatedTestApp(t)
	state := fullHeartbeatState()
	if err := a.writeHeartbeat(state); err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(filepath.Join(a.dataDir, "heartbeat.json"))
	if err != nil {
		t.Fatal(err)
	}
	size := 0
	for _, s := range state.Rows {
		size += cap(s.Samples) * 8
	}
	t.Logf("50 models at 10 min: file %d bytes, sample capacity %d bytes", stat.Size(), size)
	if stat.Size() > 300*1024 || size > 256*1024 {
		t.Fatal("history budget exceeded")
	}
}

func BenchmarkHeartbeatSnapshot(b *testing.B) {
	a := &App{}
	a.heartbeat.state = fullHeartbeatState()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.HeartbeatSnapshot()
	}
}
