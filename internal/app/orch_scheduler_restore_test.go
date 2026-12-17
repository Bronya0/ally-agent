// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
