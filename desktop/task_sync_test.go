package desktop

import (
	"ally-dev/locales"
	"strings"
	"testing"

	backend "ally-dev/internal/app"

	"github.com/egoist/mygo/ui"
)

func TestTaskCenterReceivesScheduledLifecycle(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	a.tasksF.tab.Set(1)
	tt := ui.NewTester(a.taskPopupDialog, 960, 620)
	t.Cleanup(tt.Close)
	a.taskPopup.Set(true)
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
		a.applyEvent(tc.event, map[string]any{"task": map[string]any{"id": "task", "name": "daily index", "lastStatus": tc.status, "running": tc.running, "runCount": tc.count, "lastSummary": "current log"}})
		if len(a.tasksF.data.peek().tasks) != 1 {
			t.Fatalf("task missing/duplicated after %s", tc.event)
		}
		tt.Frame()
		if !tt.HasExactText("daily index") || !tt.HasExactText(taskStatusLabel(tc.status)) {
			t.Fatalf("the open task popup did not follow %s: %v", tc.event, tt.Texts())
		}
		got := a.tasksF.data.peek().tasks[0]
		if got.LastStatus != tc.status || got.Running != tc.running || got.RunCount != tc.count || got.LastSummary != "current log" {
			t.Fatalf("stale task after %s: %+v", tc.event, got)
		}
	}
	a.applyEvent("scheduled:update", map[string]any{"deleted": "task"})
	tt.Frame()
	if len(a.tasksF.data.peek().tasks) != 0 || tt.HasExactText("daily index") {
		t.Fatal("deleted task still visible")
	}
}

func TestDeleteRunningScheduledTaskReleasesOnlyItsAvatar(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	a.applyEvent("run:start", map[string]any{"runId": "other"})
	a.applyEvent("scheduled:run_start", map[string]any{"task": map[string]any{"id": "task", "running": true}})
	if len(a.pet.working) != 2 || a.tasksF.data.peek().counts().scheduled != 1 {
		t.Fatalf("expected both activities: %v", a.pet.working)
	}
	a.applyEvent("scheduled:update", map[string]any{"deleted": "task"})
	if a.tasksF.data.peek().counts().scheduled != 0 || len(a.pet.working) != 1 || !a.pet.working["run:other"] {
		t.Fatalf("task center and avatar disagree after deletion: %v", a.pet.working)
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
	update("running", "\x1b[0m \n")
	assertActionDisabled(t, tt, "复制", true)
	tt.SetClipboard("keep")
	_ = tt.Click("复制")
	if tt.Clipboard() != "keep" {
		t.Fatal("empty output replaced clipboard contents")
	}
	update("stopped", "  \x1b[32mindex complete\x1b[0m\n")
	assertActionDisabled(t, tt, "复制", false)
	click("复制")
	if tt.Clipboard() != "  index complete\n" {
		t.Fatalf("unexpected copied log: %q", tt.Clipboard())
	}
	if !tt.HasText("index complete") || tt.HasText("starting index") {
		t.Fatal("the open log did not update on a service event")
	}
	tt.Key(0, ui.KeyEscape)
	if a.tasksF.LogOpen.Peek() || a.tasksF.log.peek().body != "" || !a.taskPopup.Peek() || !tt.HasExactText("已停止") {
		t.Fatal("dismissing the live log did not restore the updated service list")
	}
	tt.Key(0, ui.KeyEscape)
	if a.taskPopup.Peek() || !tt.HasText("后台服务 · 运行中 0") {
		t.Fatal("the footer still shows the old count after the service stopped")
	}
}

func TestServiceDeletedEventRemovesServiceAndBlocksStaleSnapshot(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	a.tasksF.ServiceChanges = make(map[string]serviceChange)
	a.applyServiceInfo(backend.ServiceInfo{ID: "svc", Name: "worker", Workspace: t.TempDir(), Status: "running"})
	a.tasksF.data.change(func(d *taskViewData) { d.loading = true })
	a.applyEvent("service:update", map[string]any{"deleted": "svc"})
	if services := a.tasksF.data.peek().services; len(services) != 0 {
		t.Fatalf("deleted service still visible: %#v", services)
	}
	if !a.tasksF.ServiceChanges["svc"].deleted {
		t.Fatal("deleted service was not recorded for the in-flight load")
	}
}

func TestServiceLogFollowsUntilReaderScrollsUp(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	service := backend.ServiceInfo{ID: "worker", OutputTail: strings.Repeat("output\n", 40) + "newest line"}
	a.showServiceLog(service)
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		a.taskLogDialog()
	}, 960, 620)
	t.Cleanup(tt.Close)
	viewport, ok := tt.Find("服务日志")
	if !ok {
		t.Fatal("the log viewport did not open")
	}
	assertLatest := func(visible bool) {
		t.Helper()
		body, ok := tt.Find(service.OutputTail)
		if !ok || (body.Y+body.H <= viewport.Y+viewport.H+1) != visible {
			t.Fatalf("latest log line visible: want %t, viewport=%v body=%v", visible, viewport, body)
		}
	}
	appendOutput := func() {
		service.OutputTail += "\nextra output"
		a.applyServiceInfo(service)
		tt.Frame()
	}
	assertLatest(true)
	appendOutput()
	assertLatest(true)
	tt.Scroll(viewport.Center(), 0, -150)
	appendOutput()
	assertLatest(false)
	if err := tt.Click("回到最新"); err != nil {
		t.Fatal(err)
	}
	appendOutput()
	assertLatest(true)
}

func TestTaskSectionsPreserveScopeAndRowOrder(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	a := &desktop{tabs: []*conversation{{Workspace: root}}}
	localService := backend.ServiceInfo{ID: "local-service", Name: "Old service", Workspace: root, Status: "running"}
	localTask := backend.ScheduledTask{ID: "local-task", Name: "Old task", Workspace: root, Running: true}
	taskEvent := func(task backend.ScheduledTask) {
		a.applyScheduledUpdate(map[string]any{"task": task})
	}
	a.applyServiceInfo(localService)
	a.applyServiceInfo(backend.ServiceInfo{ID: "foreign-service", Workspace: other, Status: "stopped"})
	taskEvent(localTask)
	taskEvent(backend.ScheduledTask{ID: "foreign-task", Workspace: other, Running: true})
	before := a.tasksF.data.peek()

	localService.Name, localTask.Name = "Updated service", "Updated task"
	a.applyServiceInfo(localService)
	taskEvent(localTask)
	after := a.tasksF.data.peek()
	if before.services[1].Name != "Old service" || before.tasks[0].Name != "Old task" {
		t.Fatal("publishing a new task-center snapshot modified its previous rows")
	}
	if len(after.services) != 2 || after.services[0].ID != "foreign-service" || after.services[1].Name != localService.Name ||
		len(after.tasks) != 2 || after.tasks[0].Name != localTask.Name || after.tasks[1].ID != "foreign-task" {
		t.Fatal("updating existing rows changed service prepend or scheduled append order")
	}
	for _, scope := range []int{0, 1} {
		sel := taskSelection{workspace: root, scope: scope}
		view := taskViewData{services: after.filteredServices(sel), tasks: after.filteredTasks(sel)}
		if counts := view.counts(); counts.services != 1 || counts.scheduled != 1+scope ||
			len(view.services) != 1+scope || len(view.tasks) != 1+scope {
			t.Fatalf("task scope %d: wrong rows or running counts: %+v", scope, counts)
		}
	}
	a.removeService(localService.ID)
	a.removeTask(localTask.ID)
	removed := a.tasksF.data.peek()
	if len(after.services) != 2 || len(after.tasks) != 2 || len(removed.services) != 1 || removed.services[0].ID != "foreign-service" ||
		len(removed.tasks) != 1 || removed.tasks[0].ID != "foreign-task" {
		t.Fatal("removing a row affected another entry or an earlier snapshot")
	}
}

func TestTasksDoNotShowEmptyStateBeforeLoadFinishes(t *testing.T) {
	a := &desktop{ready: true, page: "tasks", prefs: defaultPrefs(), tabs: []*conversation{{ID: "task-load", Workspace: t.TempDir()}}}
	a.tasksF.data.change(func(d *taskViewData) { d.loading = true })
	tt := ui.NewTester(a.view, 900, 620)
	t.Cleanup(tt.Close)
	if !tt.HasExactText(locales.Text("正在加载…")) || tt.HasExactText(locales.Text("暂无后台服务")) {
		t.Fatal("pending load was presented as empty results")
	}
	a.tasksF.data.change(func(d *taskViewData) { d.loading = false })
	tt.Frame()
	if tt.HasExactText(locales.Text("正在加载…")) || !tt.HasExactText(locales.Text("暂无后台服务")) {
		t.Fatal("loaded empty list did not present its actual empty state")
	}
}
