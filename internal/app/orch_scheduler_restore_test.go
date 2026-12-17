// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/robfig/cron/v3"
)

func TestScheduledTaskRestoreWithUTF8BOM(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	path := filepath.Join(dir, "scheduled_tasks.json")
	task := ScheduledTask{
		ID: "pending", Workspace: dir, Instruction: "review",
		Schedule:   ScheduledTaskSchedule{Type: "once", At: time.Now().Add(time.Hour).Format(time.RFC3339)},
		LastStatus: "scheduled",
	}
	if err := os.WriteFile(path, append([]byte("\ufeff"), mustJSON([]ScheduledTask{task})...), 0o600); err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.configPath = filepath.Join(dir, "config.json")
	if err := a.startScheduledTaskManager(); err != nil {
		t.Fatal(err)
	}
	tasks := a.ListScheduledTasks()
	if err := a.shutdownScheduledTasks(time.Second); err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].ID != task.ID || tasks[0].NextRunAt <= 0 {
		t.Fatalf("BOM must not quarantine a pending task: %+v", tasks)
	}
	if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("unexpected archive of valid task store: %v", err)
	}
}

func TestScheduledTaskRestoreKeepsOneShotSkippedWhileBusy(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "scheduled_tasks.json")
	newManager := func() *scheduledTaskManager {
		return &scheduledTaskManager{
			path: path, cron: cron.New(), tasks: map[string]*ScheduledTask{},
			entries: map[string]cron.EntryID{}, schedules: map[string]cron.Schedule{},
			timers: map[string]*time.Timer{}, runSem: make(chan struct{}, 1), app: &App{},
		}
	}
	at := time.Now().Add(-time.Hour)
	pending := ScheduledTask{
		ID: "missed", Workspace: root, Instruction: "inspect", LastStatus: "scheduled",
		Schedule: ScheduledTaskSchedule{Type: "once", At: at.Format(time.RFC3339)}, NextRunAt: at.UnixMilli(),
	}
	busy := pending
	busy.ID = "busy"
	rolledBack := busy
	rolledBack.ID = "clock-rollback"
	// Simulate a timer callback after the wall clock moved back.
	future := at.Add(2 * time.Hour)
	rolledBack.Schedule.At = future.Format(time.RFC3339)
	rolledBack.NextRunAt = future.UnixMilli()
	missingWorkspace := busy
	missingWorkspace.ID = "workspace-removed"
	missingWorkspace.Workspace = filepath.Join(root, "removed-project")
	if err := os.Mkdir(missingWorkspace.Workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	before := newManager()
	before.tasks[pending.ID] = &pending
	before.runSem <- struct{}{}
	skipped := []*ScheduledTask{&busy, &rolledBack, &missingWorkspace}
	for _, task := range skipped {
		before.tasks[task.ID] = task
		before.trigger(task.ID)
		if task.LastStatus != "skipped" || task.LastError == "" || task.NextRunAt != 0 || task.LastRunAt != 0 {
			t.Fatalf("busy one-shot should be skipped without running or retrying: %+v", task)
		}
	}

	if err := os.Remove(missingWorkspace.Workspace); err != nil {
		t.Fatal(err)
	}
	after := newManager()
	if err := after.load(); err != nil {
		t.Fatal(err)
	}
	for _, task := range skipped {
		defer after.unregisterLocked(task.ID)
		if got := after.tasks[task.ID]; got == nil || got.LastStatus != task.LastStatus ||
			got.LastError != task.LastError || got.NextRunAt != 0 || got.LastRunAt != 0 || after.timers[task.ID] != nil {
			t.Errorf("restore should retain the terminal skip and its reason (%s): %+v", task.ID, got)
		}
	}
	if got := after.tasks[pending.ID]; got == nil || got.LastStatus != "missed" || got.NextRunAt != 0 {
		t.Errorf("an untriggered one-shot should still be marked missed: %+v", got)
	}
}

func TestScheduledTaskRestoreKeepsDisabledLegacyCron(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "scheduled_tasks.json")
	const legacyCron = "TZ=UTC @every 30s"
	legacy := ScheduledTask{
		ID: "legacy", Name: "legacy task", Instruction: "original instruction", Workspace: root,
		Schedule:  ScheduledTaskSchedule{Type: "cron", Cron: legacyCron},
		NextRunAt: time.Now().Add(time.Minute).UnixMilli(), Running: true, LastStatus: "running", RunCount: 3,
	}
	valid := ScheduledTask{ID: "valid", Workspace: root, Schedule: ScheduledTaskSchedule{Type: "cron", Cron: "TZ=UTC @every 2m"}}
	bad := ScheduledTask{ID: "malformed", Workspace: root, Schedule: ScheduledTaskSchedule{Type: "cron", Cron: "TZ=UTC @every ?"}}
	if err := os.WriteFile(path, mustJSON([]ScheduledTask{legacy, valid, bad}), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &scheduledTaskManager{
		path: path, cron: cron.New(), tasks: map[string]*ScheduledTask{},
		entries: map[string]cron.EntryID{}, schedules: map[string]cron.Schedule{},
	}
	// Don't start the cron engine: this test only exercises restore and save.
	if err := m.load(); err != nil {
		t.Fatal(err)
	}
	checkDisabled := func(task *ScheduledTask) {
		t.Helper()
		if task == nil || task.LastStatus != "invalid" || task.Running || task.NextRunAt != 0 ||
			!strings.Contains(task.LastError, "interval must be at least") ||
			task.Instruction != legacy.Instruction || task.Schedule != legacy.Schedule || task.RunCount != legacy.RunCount {
			t.Fatalf("legacy task must remain recoverable but disabled, got %+v", task)
		}
	}
	checkDisabled(m.tasks[legacy.ID])
	if len(m.tasks) != 2 || len(m.entries) != 1 || m.schedules[valid.ID] == nil || m.schedules[legacy.ID] != nil {
		t.Fatalf("only the valid task may be scheduled: tasks=%v, entries=%v", m.tasks, m.entries)
	}
	if err := m.persistLocked(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored []ScheduledTask
	if err := json.Unmarshal(data, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored) != 2 || stored[0].ID != legacy.ID {
		t.Fatalf("persist removed the legacy task: %+v", stored)
	}
	checkDisabled(&stored[0])

	_, err = m.create(ConfigState{Workspace: root}, ScheduledTaskToolRequest{
		Name: "too fast", Instruction: "not run", Schedule: legacyCron,
	})
	if err == nil || !strings.Contains(err.Error(), "interval must be at least") {
		t.Fatalf("new task with the same cron must still be rejected: %v", err)
	}
}

func TestScheduledTaskRestoreRearmsRecoveredWorkspace(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	workspace := filepath.Join(dir, "project")
	task := ScheduledTask{
		ID: "interval", Workspace: workspace, Instruction: "review",
		Schedule:   ScheduledTaskSchedule{Type: "interval", Every: "1h"},
		LastStatus: "scheduled", RunCount: 3,
	}
	if err := os.WriteFile(filepath.Join(dir, "scheduled_tasks.json"), mustJSON([]ScheduledTask{task}), 0o600); err != nil {
		t.Fatal(err)
	}
	restore := func() ScheduledTask {
		t.Helper()
		a := NewApp()
		a.configPath = filepath.Join(dir, "config.json")
		if err := a.startScheduledTaskManager(); err != nil {
			t.Fatal(err)
		}
		tasks := a.ListScheduledTasks()
		if err := a.shutdownScheduledTasks(time.Second); err != nil {
			t.Fatal(err)
		}
		if len(tasks) != 1 {
			t.Fatalf("tasks: %+v", tasks)
		}
		return tasks[0]
	}
	if missing := restore(); missing.LastStatus != "invalid" || missing.LastError == "" || missing.NextRunAt != 0 {
		t.Fatalf("missing workspace: %+v", missing)
	}
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := restore(); got.LastStatus != "scheduled" || got.LastError != "" || got.NextRunAt <= 0 || got.RunCount != task.RunCount {
		t.Fatalf("recovered workspace: %+v", got)
	}
}

func TestScheduledTaskRejectsCronWithNoNextRunButKeepsLegacy(t *testing.T) {
	root := t.TempDir()
	legacy := ScheduledTask{
		ID: "legacy", Name: "never", Instruction: "inspect", Workspace: root,
		Schedule:   ScheduledTaskSchedule{Type: "cron", Cron: "0 0 31 2 *"},
		LastStatus: "scheduled", RunCount: 2,
	}
	m := &scheduledTaskManager{
		path: filepath.Join(root, "scheduled_tasks.json"), cron: cron.New(), tasks: map[string]*ScheduledTask{},
		entries: map[string]cron.EntryID{}, schedules: map[string]cron.Schedule{},
	}
	if err := os.WriteFile(m.path, mustJSON([]ScheduledTask{legacy}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.load(); err != nil {
		t.Fatal(err)
	}
	got := m.tasks[legacy.ID]
	if got == nil || got.LastStatus != "invalid" || got.LastError == "" || got.NextRunAt != 0 ||
		got.RunCount != legacy.RunCount || got.Schedule != legacy.Schedule || len(m.entries) != 0 {
		t.Errorf("impossible calendar date should remain visible but unscheduled: %+v", got)
	}
	created, err := m.create(ConfigState{Workspace: root}, ScheduledTaskToolRequest{
		Name: "never", Instruction: "inspect", Schedule: "TZ=UTC 0 0 31 2 *",
	})
	if toolErrorCode(err) != "E_SCHEDULED_TASK_CRON" || len(m.tasks) != 1 || len(m.entries) != 0 {
		t.Errorf("creation should not report success or publish an unschedulable task: %+v, %v", created, err)
	}
	// Do not reject leap days or cron's day-of-month OR weekday semantics.
	now := time.Date(2025, 3, 1, 8, 0, 0, 0, time.Local)
	for _, spec := range []string{"0 12 29 2 *", "TZ=UTC 0 12 31 2 MON"} {
		task := &ScheduledTask{ID: "valid", Schedule: ScheduledTaskSchedule{Type: "cron", Cron: spec}}
		if err := m.registerLocked(task, now); err != nil || task.NextRunAt <= now.UnixMilli() {
			t.Fatalf("%q should still schedule across years: %+v, %v", spec, task, err)
		}
	}
}

func TestScheduledTaskRestoreReportsRunningExecutionAfterOverlappingTick(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "scheduled_tasks.json")
	newManager := func() *scheduledTaskManager {
		return &scheduledTaskManager{
			path: path, cron: cron.New(), app: &App{},
			tasks: map[string]*ScheduledTask{}, entries: map[string]cron.EntryID{},
			schedules: map[string]cron.Schedule{}, timers: map[string]*time.Timer{},
		}
	}
	before := newManager()
	task := &ScheduledTask{
		ID: "interval", Name: "inspect", Instruction: "inspect", Workspace: root,
		Schedule:   ScheduledTaskSchedule{Type: "interval", Every: "1h"},
		LastStatus: "running", Running: true, LastRunAt: time.Now().UnixMilli(),
	}
	before.tasks[task.ID] = task
	if err := before.registerLocked(task, time.Now()); err != nil {
		t.Fatal(err)
	}
	before.trigger(task.ID)
	if !task.Running || task.LastStatus != "skipped" {
		t.Fatalf("an overlapping tick must skip while the previous execution remains active: %+v", task)
	}

	after := newManager()
	if err := after.load(); err != nil {
		t.Fatal(err)
	}
	got := after.tasks[task.ID]
	if got == nil || got.Running || got.LastStatus != "interrupted" || got.NextRunAt == 0 || !strings.Contains(got.LastError, "exited") {
		t.Fatalf("after restart, report the interrupted execution and continue scheduling: %+v", got)
	}
}

func TestScheduledTaskRestoreRetainsMissedOneShotAcrossCleanRestarts(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "project")
	if err := os.Mkdir(workspace, 0o700); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	task := ScheduledTask{
		ID: "missed", Name: "inspect", Instruction: "inspect", Workspace: workspace,
		Schedule:   ScheduledTaskSchedule{Type: "once", At: past.Format(time.RFC3339)},
		LastStatus: "scheduled", NextRunAt: past.UnixMilli(),
	}
	path := filepath.Join(root, "scheduled_tasks.json")
	if err := os.WriteFile(path, mustJSON([]ScheduledTask{task}), 0o600); err != nil {
		t.Fatal(err)
	}
	restore := func() ScheduledTask {
		t.Helper()
		a := NewApp()
		a.configPath = filepath.Join(root, "config.json")
		if err := a.startScheduledTaskManager(); err != nil {
			t.Fatal(err)
		}
		tasks := a.ListScheduledTasks()
		if err := a.shutdownScheduledTasks(time.Second); err != nil {
			t.Fatal(err)
		}
		if len(tasks) != 1 || tasks[0].ID != task.ID || tasks[0].LastStatus != "missed" ||
			tasks[0].LastError == "" || tasks[0].NextRunAt != 0 || tasks[0].LastRunAt != 0 || tasks[0].Running {
			t.Fatalf("a missed one-shot must remain visible without being scheduled: %+v", tasks)
		}
		return tasks[0]
	}
	first := restore()
	if err := os.Remove(workspace); err != nil {
		t.Fatal(err)
	}
	if after := restore(); after.LastError != first.LastError {
		t.Fatalf("restore after workspace removal changed the observed result: %+v", after)
	}

	// A persisted missed outcome is terminal even if the wall clock now
	// precedes its due time.
	ahead := first
	ahead.Schedule.At = time.Now().Add(time.Hour).Format(time.RFC3339)
	if err := os.WriteFile(path, mustJSON([]ScheduledTask{ahead}), 0o600); err != nil {
		t.Fatal(err)
	}
	restore()
}

func TestScheduledTaskShutdownRetryWaitsForOutstandingWorker(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	if err := a.acquireRuntimeLock(); err != nil {
		t.Fatal(err)
	}
	if err := a.startScheduledTaskManager(); err != nil {
		t.Fatal(err)
	}
	m, err := a.scheduledTaskManager()
	if err != nil {
		t.Fatal(err)
	}
	// Model the tail of a worker that still owns checkpoint cleanup after
	// it has received cancellation. Cleanup must not release the data lock.
	m.workers.Add(1)
	release := sync.OnceFunc(m.workers.Done)
	t.Cleanup(func() {
		release()
		_ = a.stopRuntime(time.Second)
	})
	if err := a.stopRuntime(50 * time.Millisecond); err == nil || !strings.Contains(err.Error(), "scheduler shutdown timed out") {
		t.Fatalf("first stop must preserve the outstanding worker: %v", err)
	}
	if err := a.stopRuntime(50 * time.Millisecond); err == nil || !strings.Contains(err.Error(), "scheduler shutdown timed out") {
		t.Errorf("retry must preserve the outstanding worker too: %v", err)
	}
	b := newAppState(a.AppDataDir())
	if err := b.acquireRuntimeLock(); err == nil {
		_ = b.runtime.lock.Unlock()
		b.runtime.lock = nil
		t.Error("another runtime acquired the directory while scheduler cleanup was still pending")
	}

	release()
	if err := a.stopRuntime(time.Second); err != nil {
		t.Fatal(err)
	}
	if err := b.acquireRuntimeLock(); err != nil {
		t.Fatalf("completed shutdown did not release the directory: %v", err)
	}
	if err := b.runtime.lock.Unlock(); err != nil {
		t.Fatal(err)
	}
	b.runtime.lock = nil
}

func TestPendingOneShotSurvivesUnavailableWorkspaceUntilItReturns(t *testing.T) {
	for _, phase := range []string{"before_due", "after_due"} {
		t.Run(phase, func(t *testing.T) {
			root := t.TempDir()
			project := filepath.Join(root, "project")
			if err := os.Mkdir(project, 0o700); err != nil {
				t.Fatal(err)
			}
			configPath := filepath.Join(root, "config.json")
			open := func() *App {
				a := newIsolatedTestApp(t)
				a.configPath = configPath
				a.ctx = t.Context()
				if err := a.startScheduledTaskManager(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(a.stopScheduledTaskManager)
				return a
			}
			stop := func(a *App) {
				t.Helper()
				if err := a.shutdownScheduledTasks(time.Second); err != nil {
					t.Fatal(err)
				}
			}
			original := open()
			m, err := original.scheduledTaskManager()
			if err != nil {
				t.Fatal(err)
			}
			due := time.Now().Add(time.Hour).Truncate(time.Second)
			task, err := m.create(ConfigState{Workspace: project}, ScheduledTaskToolRequest{
				Name: "later", Instruction: "inspect", Schedule: due.Format(time.RFC3339),
			})
			if err != nil {
				t.Fatal(err)
			}
			stop(original)
			offline := filepath.Join(root, "offline-project")
			if err := os.Rename(project, offline); err != nil {
				t.Fatal(err)
			}
			unavailable := open()
			if tasks := unavailable.ListScheduledTasks(); len(tasks) != 1 || tasks[0].LastStatus != "invalid" ||
				tasks[0].NextRunAt != 0 || !strings.Contains(tasks[0].LastError, "workspace is no longer available") {
				t.Fatalf("missing project should disable but keep the task: %+v", tasks)
			}
			stop(unavailable)

			if phase == "after_due" {
				// Emulate an unavailable directory spanning the due date
				// without waiting in real time.
				path := filepath.Join(root, "scheduled_tasks.json")
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var stored []ScheduledTask
				if err := json.Unmarshal(data, &stored); err != nil {
					t.Fatal(err)
				}
				if len(stored) != 1 {
					t.Fatalf("pending condition was not persisted: %+v", stored)
				}
				stored[0].Schedule.At = due.Add(-2 * time.Hour).Format(time.RFC3339)
				if err := os.WriteFile(path, mustJSON(stored), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Rename(offline, project); err != nil {
				t.Fatal(err)
			}
			recovered := open()
			tasks := recovered.ListScheduledTasks()
			if len(tasks) != 1 || tasks[0].ID != task.ID || tasks[0].Running || tasks[0].RunCount != 0 || tasks[0].LastRunAt != 0 {
				t.Fatalf("the retained task disappeared or ran before its next schedule: %+v", tasks)
			}
			if phase == "after_due" {
				if tasks[0].NextRunAt != 0 || tasks[0].LastStatus != "missed" || !strings.Contains(tasks[0].LastError, "elapsed") {
					t.Fatalf("elapsed task should be reported missed, not run late: %+v", tasks[0])
				}
			} else if tasks[0].NextRunAt != due.UnixMilli() || tasks[0].LastStatus != "scheduled" || tasks[0].LastError != "" {
				t.Fatalf("the future task did not resume when its directory returned: %+v", tasks[0])
			}
			m, err = recovered.scheduledTaskManager()
			if err != nil {
				t.Fatal(err)
			}
			m.mu.Lock()
			timers := len(m.timers)
			m.mu.Unlock()
			if (phase == "after_due" && timers != 0) || (phase == "before_due" && timers != 1) {
				t.Fatalf("expected no late timer or exactly one future timer, got %d", timers)
			}
		})
	}
}
