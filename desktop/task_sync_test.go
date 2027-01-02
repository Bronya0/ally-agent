package desktop

import (
	"ally-dev/locales"
	"strings"
	"testing"
	"time"

	backend "ally-dev/internal/app"

	"github.com/egoist/mygo/ui"
)

func TestTaskCenterReceivesScheduledLifecycle(t *testing.T) {
	chat := &conversation{ID: "task-lifecycle", Workspace: t.TempDir(), Messages: []map[string]any{{"role": "user", "content": "start task"}}}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{chat}}
	card := chat.uiState().card
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		a.view()
	}, 1000, 670)
	t.Cleanup(tt.Close)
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
		a.applyEvent(tc.event, map[string]any{"task": map[string]any{"id": "task", "workspace": chat.Workspace, "name": "daily index", "command": "python daily.py", "lastStatus": tc.status, "running": tc.running, "runCount": tc.count, "lastSummary": "current log"}})
		if len(a.tasksF.data.peek().tasks) != 1 {
			t.Fatalf("task missing/duplicated after %s", tc.event)
		}
		tt.Frame()
		if card.open.Peek() != tc.running || len(card.tabs()) != 1 || card.tabs()[0] != activityScheduled {
			t.Fatalf("scheduled activity lifecycle differs after %s: %v", tc.event, card.tabs())
		}
		if tc.running && (!tt.HasExactText("daily index") || !tt.HasExactText(taskStatusLabel(tc.status))) {
			t.Fatalf("the open task tab did not follow %s: %v", tc.event, tt.Texts())
		}
		if tc.running && tc.count == 0 {
			tt.Advance(time.Second)
			if err := tt.Click(locales.Text("详情")); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if !a.tasksF.DetailOpen.Peek() || !tt.HasText("python daily.py") {
				t.Fatal("scheduled details must show the command")
			}
			tt.Key(0, ui.KeyEscape)
			if a.tasksF.DetailOpen.Peek() || !card.open.Peek() {
				t.Fatal("closing task details changed activity disclosure")
			}
		}
		got := a.tasksF.data.peek().tasks[0]
		if got.LastStatus != tc.status || got.Running != tc.running || got.RunCount != tc.count || got.LastSummary != "current log" {
			t.Fatalf("stale task after %s: %+v", tc.event, got)
		}
	}
	a.applyEvent("scheduled:update", map[string]any{"deleted": "task"})
	tt.Frame()
	if len(a.tasksF.data.peek().tasks) != 0 || len(card.tabs()) != 0 || tt.HasExactText("daily index") {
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

func TestTaskActivityAndLogFollowServiceEvents(t *testing.T) {
	root := t.TempDir()
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{{ID: "service-chat", Workspace: root, Messages: []map[string]any{{"role": "user", "content": "start service"}}}}}
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		a.view()
	}, 1000, 670)
	t.Cleanup(tt.Close)
	update := func(status, tail string) {
		a.applyEvent("service:update", map[string]any{"service": map[string]any{
			"id": "svc", "name": "index worker", "workspace": root, "status": status, "pid": 731, "command": "python worker.py", "cwd": root, "outputTail": tail,
		}})
		tt.Frame()
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
	}
	update("running", "starting index")
	tt.Advance(time.Second)
	card := a.current().uiState().card
	if !card.open.Peek() || !tt.HasExactText("index worker") {
		t.Fatal("the activity did not show the running service")
	}
	if _, ok := tt.Find(locales.Text("删除记录")); ok {
		t.Fatal("live service offers deletion")
	}
	if tt.HasExactText("731") || tt.HasText("python worker.py") {
		t.Fatal("chat activity still renders management details")
	}
	click("详情")
	if !tt.HasExactText("731") || !tt.HasText("python worker.py") || a.page != "chat" {
		t.Fatal("service detail should show the command without leaving chat")
	}
	tt.Key(0, ui.KeyEscape)
	if a.tasksF.DetailOpen.Peek() || !card.open.Peek() {
		t.Fatal("detail dismissal changed the activity panel")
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
	if a.tasksF.LogOpen.Peek() || a.tasksF.log.peek().body != "" || card.open.Peek() {
		t.Fatal("dismissing the log did not restore the collapsed activity")
	}
	click(locales.Text("后台服务"))
	if !tt.HasExactText("已停止") {
		t.Fatal("the stopped service cannot be reviewed")
	}
	if _, ok := tt.Find(locales.Text("删除记录")); !ok {
		t.Fatal("finished record has no delete action")
	}
	a.applyEvent("service:update", map[string]any{"deleted": "svc"})
	tt.Frame()
	if len(card.tabs()) != 0 {
		t.Fatal("the service tab did not disappear after deletion")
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

func TestTaskActivitySharesDisclosureWithinWorkspace(t *testing.T) {
	root := t.TempDir()
	chat, peer, other := &conversation{Workspace: root}, &conversation{Workspace: root}, &conversation{Workspace: t.TempDir()}
	a := &desktop{tabs: []*conversation{chat, peer, other}}
	card := chat.uiState().card
	chat.uiState().setPlan([]backend.PlanStep{{Title: "work", Status: "in_progress"}}, true)
	service := backend.ServiceInfo{ID: "s", Workspace: root, Status: "running"}
	a.applyServiceInfo(service)
	a.applyScheduledUpdate(map[string]any{"task": backend.ScheduledTask{ID: "c", Workspace: root, Running: true}})
	if !card.open.Peek() || len(card.tabs()) != 3 || card.tabs()[card.selected.Peek()] != activityPlan {
		t.Fatal("new task displaced the active plan")
	}
	if !peer.uiState().card.open.Peek() || len(peer.uiState().card.tabs()) != 2 || len(other.uiState().card.tabs()) != 0 {
		t.Fatal("workspace activity was not scoped correctly")
	}
	chat.uiState().setPlan(nil, false)
	if card.tabs()[card.selected.Peek()] != activityServices {
		t.Fatal("selection did not follow active service")
	}
	service.Status = "stopped"
	a.applyServiceInfo(service)
	if !card.open.Peek() || card.tabs()[card.selected.Peek()] != activityScheduled {
		t.Fatal("stopping service interrupted scheduled work")
	}
	a.removeTask("c")
	if card.open.Peek() || len(card.tabs()) != 1 || card.tabs()[0] != activityServices {
		t.Fatal("last active task did not collapse while retaining history")
	}
	newChat := &conversation{Workspace: root}
	a.syncTaskActivity(newChat)
	if len(newChat.uiState().card.tabs()) != 1 || newChat.uiState().card.open.Peek() {
		t.Fatal("new chat did not inherit existing workspace resources")
	}
}

func TestTaskActivityFourTabsRemainAccessible(t *testing.T) {
	chat := &conversation{ID: "four-tabs", Workspace: t.TempDir()}
	a := &desktop{tabs: []*conversation{chat}, prefs: defaultPrefs()}
	st := chat.uiState()
	st.setPlan([]backend.PlanStep{{Title: "plan", Status: "in_progress"}}, true)
	st.agents.publish(map[string]any{"subId": "A", "status": "running"})
	a.applyServiceInfo(backend.ServiceInfo{ID: "svc", Workspace: chat.Workspace, Name: "worker", Status: "running"})
	a.applyScheduledUpdate(map[string]any{"task": backend.ScheduledTask{ID: "job", Workspace: chat.Workspace, Name: "scheduled job", Running: true}})
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		a.activityPanel(chat)
	}, 280, 500)
	t.Cleanup(tt.Close)
	tt.Advance(time.Second)
	for _, label := range []string{"Plan", locales.Text("子代理"), locales.Text("后台服务"), locales.Text("定时任务")} {
		if err := tt.Click(label); err != nil {
			t.Fatalf("four-tab header inaccessible: %s: %v; %v", label, err, tt.Texts())
		}
		tt.Advance(time.Second)
	}
	if !tt.HasExactText("scheduled job") {
		t.Fatal("switching activity panes did not show scheduled job")
	}
}
