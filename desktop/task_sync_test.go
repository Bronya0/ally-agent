package desktop

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestTaskCenterReceivesScheduledLifecycle(t *testing.T) {
	a := &desktop{}
	for _, tc := range []struct {
		event, status string
		running       bool
		count         int
	}{
		{"scheduled:update", "scheduled", false, 0},
		{"scheduled:run_start", "running", true, 0},
		{"scheduled:run_done", "completed", false, 1},
		{"scheduled:run_start", "running", true, 1},
		{"scheduled:run_error", "failed", false, 2},
	} {
		a.applyEvent(tc.event, map[string]any{"task": map[string]any{"id": "task", "lastStatus": tc.status, "running": tc.running, "runCount": tc.count, "lastSummary": "current log"}})
		if len(a.tasks) != 1 {
			t.Fatalf("task missing/duplicated after %s", tc.event)
		}
		got := a.tasks[0]
		if got.LastStatus != tc.status || got.Running != tc.running || got.RunCount != tc.count || got.LastSummary != "current log" {
			t.Fatalf("stale task after %s: %+v", tc.event, got)
		}
	}
	a.applyEvent("scheduled:update", map[string]any{"deleted": "task"})
	if len(a.tasks) != 0 {
		t.Fatal("deleted task still visible")
	}
}

func TestTaskPopupFooterAndLogFollowServiceEvents(t *testing.T) {
	root := t.TempDir()
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{{Workspace: root}}}
	tt := ui.NewTester(a.view, 1000, 670)
	t.Cleanup(tt.Close)
	update := func(status, tail string) {
		a.applyEvent("service:update", map[string]any{"service": map[string]any{
			"id": "svc", "name": "index worker", "workspace": root, "status": status, "pid": 731, "outputTail": tail,
		}})
		tt.Frame()
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	update("running", "starting index")
	click("后台服务 · 运行中 1")
	if !tt.HasExactText("index worker") {
		t.Fatal("the popup did not show the running service")
	}
	click("详情")
	if !tt.HasExactText("731") {
		t.Fatal("service details did not expand")
	}
	click("查看完整日志")
	if !tt.HasText("starting index") {
		t.Fatal("the log did not open on the service's output")
	}
	update("stopped", "index complete")
	if !tt.HasText("index complete") || tt.HasText("starting index") {
		t.Fatal("the open log did not update on a service event")
	}
	tt.Key(0, ui.KeyEscape)
	if a.tasksF.LogOpen || a.tasksF.LogBody != "" || !a.taskPopup || !tt.HasExactText("已停止") {
		t.Fatal("dismissing the live log did not restore the updated service list")
	}
	tt.Key(0, ui.KeyEscape)
	if a.taskPopup || !tt.HasText("后台服务 · 运行中 0") {
		t.Fatal("the footer still shows the old count after the service stopped")
	}
}
