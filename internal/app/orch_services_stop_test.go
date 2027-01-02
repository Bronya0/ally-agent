package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUpdateRejectsNewServiceWithoutStartingAProcess(t *testing.T) {
	a := newApiTestApp(t)
	if err := a.beginUpdateOperation("applying"); err != nil {
		t.Fatal(err)
	}
	defer a.endUpdateOperation()
	if _, err := a.startServiceWithConfig(t.Context(), a.config, StartServiceRequest{}); err == nil || !strings.Contains(err.Error(), "applying an update") {
		t.Fatalf("service admission was not blocked: %v", err)
	}
}

func TestStoppedServicesRespectFinishedRetentionBeforeOutputDrain(t *testing.T) {
	t.Parallel()
	a := newApiTestApp(t)
	a.ctx = context.Background()
	var oldest *managedService
	deleted := map[string]bool{}
	a.events = apiSSHTestEventSink(func(name string, payload any) {
		if name == "service:update" {
			if row, ok := payload.(map[string]any); ok {
				if id, ok := row["deleted"].(string); ok {
					deleted[id] = true
				}
			}
		}
	})
	for i := 0; i < maxFinishedServices+3; i++ {
		id := fmt.Sprintf("stopped-%d", i)
		svc := &managedService{
			info:     ServiceInfo{ID: id, Status: "running"},
			output:   newRollingBuffer(serviceOutputLimit),
			stopTree: func() error { return nil },
		}
		if oldest == nil {
			oldest = svc
		}
		a.services[id] = svc
		if _, err := a.StopService(StopServiceRequest{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	if len(a.services) != maxFinishedServices || len(a.finishedQueue) != maxFinishedServices {
		t.Fatalf("stopped records escaped retention: registry=%d queue=%d", len(a.services), len(a.finishedQueue))
	}
	if _, err := a.GetServiceOutput(oldest.info.ID); !errors.Is(err, errServiceNotFound) {
		t.Fatalf("evicted service output still retained: %v", err)
	}
	if !deleted[oldest.info.ID] {
		t.Fatalf("retention did not remove the evicted card: %v", deleted)
	}
	// A delayed output-drain callback must not requeue an already evicted record.
	a.finalizeService(oldest.info.ID, oldest)
	if len(a.finishedQueue) != maxFinishedServices || a.finishedQueue[0] != "stopped-3" {
		t.Fatalf("late finalization evicted a newer record: %v", a.finishedQueue)
	}
}

func TestRuntimeServiceStopFailureStillFlushesStats(t *testing.T) {
	a := newApiTestApp(t)
	t.Setenv("ALLY_DATA_DIR", t.TempDir())
	if err := a.acquireRuntimeLock(); err != nil {
		t.Fatal(err)
	}
	// Cleanup must preserve directories a surviving service could still write.
	a.runtime.mcpCwd = t.TempDir()
	marker := filepath.Join(a.runtime.mcpCwd, "still-in-use")
	if err := os.WriteFile(marker, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	svc := &managedService{info: ServiceInfo{ID: "failing-stop", Status: "running"}, output: newRollingBuffer(serviceOutputLimit), waitDone: make(chan struct{}), stopTree: func() error { return errors.New("termination refused") }}
	a.services[svc.info.ID] = svc
	a.stats = newStatsRecorder("")
	a.stats.storageDir = t.TempDir()
	a.stats.start(context.Background())
	t.Cleanup(func() {
		_ = a.stats.stop(time.Second)
		if a.runtime.lock != nil {
			_ = a.runtime.lock.Unlock()
		}
	})
	now := time.Now()
	a.stats.record(statsRecord{Model: "shutdown-test", Ts: now.UnixMilli(), InputTokens: 42, Requests: 1})
	if err := a.stopRuntime(2 * time.Second); err == nil || !strings.Contains(err.Error(), "termination refused") {
		t.Fatalf("stop error: %v", err)
	}
	date := statsDateKey(now.UnixMilli())
	records, err := readStatsDayFile(filepath.Join(a.stats.storageDir, date+".json"), date)
	if err != nil || len(records) != 1 || records[0].InputTokens != 42 {
		t.Fatalf("statistics not flushed: %+v %v", records, err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("deleted directory still owned by live service")
	}
	if a.runtime.lock == nil {
		t.Fatal("released data lock while service could still write")
	}
	// A subsequent confirmed exit allows the remaining cleanup and lock release.
	svc.mu.Lock()
	svc.info.Status = "exited"
	svc.mu.Unlock()
	if err := a.stopRuntime(2 * time.Second); err != nil {
		t.Fatal(err)
	}
	if a.runtime.lock != nil {
		t.Fatal("data lock retained after safe shutdown")
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary directory not cleaned: %v", err)
	}
}

func TestServiceConfirmedStopDoesNotWaitForOutputDrain(t *testing.T) {
	redirectAppStateDir(t)
	a := NewApp()
	svc := &managedService{info: ServiceInfo{ID: "slow-output", Status: "running"}, output: newRollingBuffer(serviceOutputLimit), waitDone: make(chan struct{}), stopTree: func() error { return nil }}
	a.services[svc.info.ID] = svc
	started := time.Now()
	info, err := a.StopService(StopServiceRequest{ID: svc.info.ID})
	if err != nil || info.Status != "stopped" {
		t.Fatalf("confirmed termination reported as failure: %+v %v", info, err)
	}
	if time.Since(started) > time.Second {
		t.Fatal("output drain blocked confirmed stop")
	}
	if len(a.finishedQueue) != 1 {
		t.Fatal("confirmed stop not retained as finished")
	}
}

func TestServiceExitClearsOnlyTransientStopError(t *testing.T) {
	for _, exitErr := range []error{nil, errors.New("real process wait failure")} {
		t.Run(func() string {
			if exitErr == nil {
				return "normal-exit"
			}
			return "execution-error"
		}(), func(t *testing.T) {
			redirectAppStateDir(t)
			a := NewApp()
			svc := &managedService{info: ServiceInfo{ID: "recover", Status: "running"}, output: newRollingBuffer(serviceOutputLimit), waitDone: make(chan struct{}), stopTree: func() error { return errors.New("temporary termination failure") }}
			a.services[svc.info.ID] = svc
			if _, err := a.StopService(StopServiceRequest{ID: svc.info.ID}); err == nil {
				t.Fatal("stop failure hidden")
			}
			svc.recordExit(exitErr)
			info := svc.snapshot()
			if info.Status != "exited" {
				t.Fatalf("status: %+v", info)
			}
			want := ""
			if exitErr != nil {
				want = exitErr.Error()
			}
			if info.Error != want {
				t.Fatalf("stale or lost error: got %q want %q", info.Error, want)
			}
		})
	}
}

func TestDeleteFinishedServiceRejectsLiveAndIgnoresLateExit(t *testing.T) {
	a := newApiTestApp(t)
	a.ctx = t.Context()
	var deleted string
	updates := 0
	a.events = apiSSHTestEventSink(func(name string, payload any) {
		if name == "service:update" {
			updates++
			deleted, _ = payload.(map[string]any)["deleted"].(string)
		}
	})
	svc := &managedService{info: ServiceInfo{ID: "worker", Status: "running"}, output: newRollingBuffer(serviceOutputLimit)}
	a.services["worker"] = svc
	if err := a.DeleteFinishedService("worker"); err == nil || a.services["worker"] != svc || updates != 0 {
		t.Fatal("live process was removed")
	}
	svc.recordExit(nil)
	a.finalizeService("worker", svc)
	if err := a.DeleteFinishedService("worker"); err != nil {
		t.Fatal(err)
	}
	a.finalizeService("worker", svc)
	if err := a.DeleteFinishedService("worker"); err != nil {
		t.Fatal(err)
	}
	if deleted != "worker" || updates != 2 || len(a.finishedQueue) != 0 || len(a.ListServices().Services) != 0 {
		t.Fatalf("unexpected service state: %q, %d events, %v", deleted, updates, a.finishedQueue)
	}
	if _, err := a.GetServiceOutput("worker"); !errors.Is(err, errServiceNotFound) {
		t.Fatalf("output retained: %v", err)
	}
}
