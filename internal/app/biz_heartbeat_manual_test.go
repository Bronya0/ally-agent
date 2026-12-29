// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHeartbeatManualRound(t *testing.T) {
	a := newIsolatedTestApp(t)
	a.loadHeartbeat()
	calls := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode probe: %v", err)
			return
		}
		calls <- req.Model
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"OK\"}}]}\n\n")
	}))
	defer server.Close()
	for _, name := range []string{"first", "second", "unmonitored"} {
		a.config.Models = append(a.config.Models, ModelConfig{Model: name, BaseURL: server.URL + "/v1", APIKey: "dummy"})
	}
	keys := []string{a.config.Models[0].HeartbeatKey(), a.config.Models[1].HeartbeatKey()}
	if err := a.SaveHeartbeat(30, keys); err != nil {
		t.Fatal(err)
	}
	select {
	case <-a.heartbeat.wake:
	default:
		t.Fatal("saving monitor did not wake worker")
	}
	check := func(total int, wantCalls ...string) {
		t.Helper()
		for _, want := range wantCalls {
			select {
			case got := <-calls:
				if got != want {
					t.Fatalf("probe model = %q, want %q", got, want)
				}
			default:
				t.Fatalf("missing probe for %q", want)
			}
		}
		select {
		case got := <-calls:
			t.Fatalf("unexpected probe for %q", got)
		default:
		}
		minutes, health := a.HeartbeatSnapshot()
		if minutes != 30 || len(health) != len(keys) {
			t.Fatalf("snapshot interval=%d targets=%d", minutes, len(health))
		}
		for _, key := range keys {
			if h := health[key]; h.Total != total || h.Good != total || !h.OK {
				t.Fatalf("target %s health=%+v, want %d successful samples", key, h, total)
			}
		}
		if _, ok := health[a.config.Models[2].HeartbeatKey()]; ok {
			t.Fatal("unmonitored model has history")
		}
		if a.HeartbeatRunning() {
			t.Fatal("completed round remained busy")
		}
	}
	a.heartbeatRound(t.Context())
	check(1, "first", "second")
	a.heartbeatRound(t.Context())
	check(1)
	if err := a.TriggerHeartbeat(); err != nil {
		t.Fatal(err)
	}
	if !a.HeartbeatRunning() {
		t.Fatal("queued round is not busy")
	}
	if err := a.TriggerHeartbeat(); err == nil {
		t.Fatal("duplicate queued request accepted")
	}
	select {
	case <-a.heartbeat.wake:
	default:
		t.Fatal("manual request did not wake existing worker")
	}
	select {
	case got := <-calls:
		t.Fatalf("trigger started competing probe for %q", got)
	default:
	}
	a.heartbeatRound(t.Context())
	check(2, "first", "second")
	a.heartbeatRound(t.Context())
	check(2)
}

func TestHeartbeatManualCancel(t *testing.T) {
	a := newIsolatedTestApp(t)
	a.loadHeartbeat()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode probe: %v", err)
			return
		}
		started <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	m := ModelConfig{Model: "blocked", BaseURL: server.URL + "/v1", APIKey: "dummy"}
	a.config.Models = []ModelConfig{m}
	if err := a.SaveHeartbeat(30, []string{m.HeartbeatKey()}); err != nil {
		t.Fatal(err)
	}
	if err := a.writeHeartbeat(heartbeatFile{Minutes: 30, Rows: []heartbeatSeries{{Key: m.HeartbeatKey(), Samples: []int64{time.Now().Unix()}}}}); err != nil {
		t.Fatal(err)
	}
	idle := make(chan struct{}, 2)
	a.events = nativeEventSink{send: func(name string, _ any) {
		if name == "heartbeat:update" && !a.HeartbeatRunning() {
			select {
			case idle <- struct{}{}:
			default:
			}
		}
	}}
	ctx, cancel := context.WithCancel(t.Context())
	a.startHeartbeat(ctx)
	done := make(chan struct{})
	go func() {
		a.runtime.background.Wait()
		close(done)
	}()
	defer func() {
		cancel()
		close(release)
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("cancelled heartbeat round did not exit")
		}
	}()
	select {
	case <-idle:
	case <-time.After(time.Second):
		t.Fatal("worker did not finish its initial not-due round")
	}
	if err := a.TriggerHeartbeat(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("manual request did not wake worker")
	}
	if !a.HeartbeatRunning() {
		t.Fatal("executing round is not busy")
	}
	if err := a.TriggerHeartbeat(); err == nil {
		t.Fatal("duplicate executing request accepted")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancellation did not stop round")
	}
	if a.HeartbeatRunning() {
		t.Fatal("cancelled round remained busy")
	}
	if _, health := a.HeartbeatSnapshot(); health[m.HeartbeatKey()].Total != 1 || health[m.HeartbeatKey()].Good != 1 {
		t.Fatal("cancelled probe changed saved history")
	}
	if err := a.TriggerHeartbeat(); err != nil {
		t.Fatalf("cannot queue after cancellation: %v", err)
	}
	a.heartbeatRound(ctx)
	if a.HeartbeatRunning() {
		t.Fatal("already-cancelled round remained busy")
	}
}

func TestHeartbeatManualUnavailable(t *testing.T) {
	for _, name := range []string{"no monitored models", "fallback settings", "settings load error"} {
		t.Run(name, func(t *testing.T) {
			a := newIsolatedTestApp(t)
			a.loadHeartbeat()
			if name != "no monitored models" {
				m := ModelConfig{Model: "saved", BaseURL: "http://127.0.0.1:1/v1", APIKey: "dummy"}
				a.config.Models = []ModelConfig{m}
				if err := a.SaveHeartbeat(30, []string{m.HeartbeatKey()}); err != nil {
					t.Fatal(err)
				}
				select {
				case <-a.heartbeat.wake:
				default:
					t.Fatal("saving monitor did not wake worker")
				}
				a.configFallback = name == "fallback settings"
				if name == "settings load error" {
					a.configLoadErr = errors.New("test settings error")
				}
			}
			if err := a.TriggerHeartbeat(); err == nil {
				t.Fatal("unavailable manual probe accepted")
			}
			if a.HeartbeatRunning() {
				t.Fatal("rejected request left monitor busy")
			}
			select {
			case <-a.heartbeat.wake:
				t.Fatal("rejected request woke worker")
			default:
			}
		})
	}
}
