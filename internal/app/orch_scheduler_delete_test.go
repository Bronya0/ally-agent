package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSchedulerDoesNotPublishEmptyStateWhenStoreIsUnreadable(t *testing.T) {
	a := newApiTestApp(t)
	a.configPath = filepath.Join(t.TempDir(), "config.json")
	store := filepath.Join(filepath.Dir(a.configPath), "scheduled_tasks.json")
	if err := os.Mkdir(store, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := a.startScheduledTaskManager(); err == nil || a.scheduled != nil {
		t.Fatalf("unreadable store should not start an empty scheduler: %v", err)
	}
	if err := a.shutdownScheduledTasks(time.Second); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(store)
	if err != nil || !info.IsDir() {
		t.Fatalf("startup/shutdown changed the unreadable store: %v", err)
	}
}

func TestScheduledDeletePersistenceFailureKeepsTask(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(parent, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	task := &ScheduledTask{ID: "task", Name: "keep"}
	manager := &scheduledTaskManager{path: filepath.Join(parent, "tasks.json"), tasks: map[string]*ScheduledTask{task.ID: task}}
	if err := manager.delete(task.ID); err == nil {
		t.Fatal("expected persistence failure")
	}
	if manager.tasks[task.ID] != task {
		t.Fatal("failed deletion removed task from memory")
	}
}
