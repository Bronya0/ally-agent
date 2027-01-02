// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"fmt"
	"maps"
	"math"
	"strings"
	"time"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type taskCounts struct{ services, scheduled int }

func (d taskViewData) counts() (counts taskCounts) {
	for _, service := range d.services {
		if service.Status == "running" {
			counts.services++
		}
	}
	for _, task := range d.tasks {
		if task.Running {
			counts.scheduled++
		}
	}
	return counts
}

func taskFlag(flags map[string]bool, id string, on bool) map[string]bool {
	if on == flags[id] {
		return flags
	}
	if flags == nil {
		return map[string]bool{id: true}
	}
	next := maps.Clone(flags)
	if on {
		next[id] = true
	} else {
		delete(next, id)
	}
	return next
}

func (a *desktop) loadTaskCenter(manual ...bool) {
	if a.core == nil || a.win == nil {
		return
	}
	isManual := len(manual) > 0 && manual[0]
	if a.tasksF.data.peek().loading {
		// A click that lands while a snapshot is in flight must still produce
		// a fresh load; remember it and start one when the current one ends.
		if isManual {
			a.tasksF.ManualPending = true
		}
		return
	}
	a.tasksF.ScheduledChanges = make(map[string]scheduledTaskChange)
	a.tasksF.ServiceChanges = make(map[string]serviceChange)
	a.tasksF.data.change(func(d *taskViewData) { d.loading = true })
	go func() {
		tasks := a.core.ListScheduledTasks()
		services := a.core.ListServices().Services
		a.win.Update(func() {
			// The backend snapshots can predate lifecycle events already delivered
			// to this window while the requests were in flight. Reapply the latest
			// event per ID before publishing the snapshot.
			for id, change := range a.tasksF.ScheduledChanges {
				if change.deleted {
					tasks = removeScheduledTask(tasks, id)
				} else {
					tasks = upsertScheduledTask(tasks, change.task)
				}
			}
			for id, change := range a.tasksF.ServiceChanges {
				if change.deleted {
					services = removeServiceInfo(services, id)
				} else {
					services = upsertServiceInfo(services, change.service)
				}
			}
			a.tasksF.ScheduledChanges = nil
			a.tasksF.ServiceChanges = nil
			if len(a.tasksF.serviceDetails) != 0 {
				keep := make(map[string]bool, len(services))
				for _, service := range services {
					keep[service.ID] = true
				}
				maps.DeleteFunc(a.tasksF.serviceDetails, func(id string, _ *ui.Signal[bool]) bool { return !keep[id] })
			}
			a.tasksF.data.change(func(d *taskViewData) {
				d.tasks, d.services, d.loading = tasks, services, false
			})
			a.syncTaskActivities()
			if a.tasksF.ManualPending {
				a.tasksF.ManualPending = false
				a.loadTaskCenter(true)
			} else if isManual {
				a.notifySuccess(locales.Text("任务列表已刷新"))
			}
		})
	}()
}

type taskSelection struct {
	workspace  string
	tab, scope int
}

func (a *desktop) taskSelection() taskSelection {
	t := a.current()
	if a.route != nil {
		t = a.route.Get().conversation
	}
	sel := taskSelection{tab: a.tasksF.tab.Get(), scope: a.tasksF.scope.Get()}
	if t != nil {
		sel.workspace = t.Workspace
	}
	if sel.workspace == "" {
		sel.scope = 1
	}
	return sel
}

func (a *desktop) taskScopeControl(id string, sel taskSelection) {
	value := a.tasksF.scope.signal()
	if sel.workspace == "" {
		value = ui.NewSignal(1)
	}
	current, all := locales.Text("当前工作区"), locales.Text("全部")
	uikit.SegmentedSignal(value, []style.Color{a.secondaryInk()}, current, all).Key(id).
		Label(current).Disabled(sel.workspace == "").Style(style.Cursor(style.CursorPointer))
}

func (a *desktop) taskPageActions() {
	ui.DynamicOn(a.taskSelection, func(sel taskSelection) {
		a.taskScopeControl("task-scope", sel)
	})
	pageAction(locales.Text("刷新"), "refresh").OnClick(func() { a.loadTaskCenter(true) })
}

func (a *desktop) tasksPageBody() {
	ui.DynamicOn(a.taskSelection, func(sel taskSelection) {
		a.tasksF.data.show(func(d taskViewData) { a.taskPageView(d, sel) })
	})
}

func (a *desktop) taskPageView(d taskViewData, sel taskSelection) {
	// The counts and sections must use the same workspace filter.
	services := d.filteredServices(sel)
	tasks := d.filteredTasks(sel)
	counts := (taskViewData{services: services, tasks: tasks}).counts()
	empty := (sel.tab == 0 && len(services) == 0) || (sel.tab != 0 && len(tasks) == 0)
	uikit.FilterBar(uikit.FilterBarOptions{Tabs: func() {
		a.scrollSignalTabs("tasks-tabs", a.tasksF.tab.signal(), uikit.TabOptions{Style: uikit.DefaultTabStyle}, nil,
			fmt.Sprintf(locales.Text("后台服务 (%d/%d)"), counts.services, len(services)),
			fmt.Sprintf(locales.Text("定时任务 (%d/%d)"), counts.scheduled, len(tasks)))
	}}, nil, func() {
		if d.loading && !empty {
			ui.Spinner().Style(style.Width(14), style.Height(14)).Label(locales.Text("正在加载…"))
		}
		if sel.scope == 0 {
			uikit.EllipsisText(locales.Text("工作区")+"  ·  "+workspaceLabel(sel.workspace), uikit.EllipsisOptions{Tooltip: sel.workspace}).Style(style.MaxWidth(210))
		}
	})
	if d.loading && empty {
		busyRow(locales.Text("正在加载…"), a.secondaryInk())
		return
	}
	if sel.tab == 0 && len(services) == 0 {
		uikit.EmptyPanel(iconImage("terminal"), locales.Text("暂无后台服务"), locales.Text("让 Ally 在后台启动开发服务器，运行状态和日志会显示在这里。"), nil)
		return
	}
	if sel.tab != 0 && len(tasks) == 0 {
		uikit.EmptyPanel(iconImage("clock"), locales.Text("暂无定时任务"), locales.Text("在对话里告诉 Ally 何时执行什么任务，就能在这里查看进度和结果。"), nil)
		return
	}
	scope := ""
	if sel.scope == 0 {
		scope = sel.workspace
	}
	a.pageScroller(pagePane{section: scope, tab: sel.tab}).Children(func() {
		ui.Column().Style(style.Gap(uikit.GapList)).Children(func() {
			if sel.tab == 0 {
				a.servicesSection(d, sel.scope, services)
			} else {
				a.scheduledSection(d, sel.scope, tasks)
			}
		})
	})
}

func (f *tasksForm) serviceDetail(id string) *ui.Signal[bool] {
	if f.serviceDetails == nil {
		f.serviceDetails = make(map[string]*ui.Signal[bool])
	}
	details := f.serviceDetails[id]
	if details == nil {
		details = ui.NewSignal(false)
		f.serviceDetails[id] = details
	}
	return details
}

func (a *desktop) servicesSection(d taskViewData, scope int, services []backend.ServiceInfo) {
	for _, service := range services {
		rowCard("service-"+service.ID, func() {
			detailsOpen := a.tasksF.serviceDetail(service.ID)
			name := service.Name
			if name == "" {
				name = service.ID
			}
			uikit.ListItemHeader(uikit.ListHeaderOptions{Title: name, Metadata: func() {
				statusBadge(serviceStatusLabel(service.Status), service.Status)
				if service.Promoted {
					statusBadge(locales.Text("超时转后台"), "warn")
				}
				liveDisclosure("service-details-toggle-"+service.ID, locales.Text("详情"), disclosureCard, detailsOpen).
					Style(style.NoShrink(true)).OnClick(func() {
					detailsOpen.Set(!detailsOpen.Peek())
				})
			}, Actions: func() { a.serviceActions(d, service, false) }})

			uikit.Reveal(detailsOpen, func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(gapField), style.Padding(gapField, 0, 0)).Children(func() {
					a.serviceDetailFields(service, 60)
				})
			}).Key("service-details-" + service.ID)

			if service.Description != "" {
				uikit.EllipsisText(service.Description, uikit.EllipsisOptions{Size: fsSmall, Ink: []style.Color{a.secondaryInk()}})
			}
			if scope == 1 && service.Workspace != "" {
				fieldNote(locales.Text("工作区 · ")+service.Workspace, a.secondaryInk())
			}
			if service.Error != "" {
				inlineError("service-error-"+service.ID, service.Error)
			}
		})
	}
}

// Keep the snapshot order so a status update does not move the row being read.
func taskRowsInScope[T any](rows []T, sel taskSelection, workspace func(T) string) (out []T) {
	if sel.scope != 0 {
		return rows
	}
	for _, row := range rows {
		if sameWorkspace(workspace(row), sel.workspace) {
			out = append(out, row)
		}
	}
	return out
}

func (d taskViewData) filteredServices(sel taskSelection) []backend.ServiceInfo {
	return taskRowsInScope(d.services, sel, func(service backend.ServiceInfo) string { return service.Workspace })
}

func serviceStatusLabel(status string) string {
	switch status {
	case "running":
		return locales.Text("运行中")
	case "exited", "stopped":
		return locales.Text("已停止")
	case "failed":
		return locales.Text("失败")
	}
	return status
}

func (a *desktop) stopService(service backend.ServiceInfo) {
	if a.tasksF.data.peek().stopBusy[service.ID] || a.core == nil || a.win == nil {
		return
	}
	a.tasksF.data.change(func(d *taskViewData) { d.stopBusy = taskFlag(d.stopBusy, service.ID, true) })
	go func() {
		_, err := a.core.StopService(backend.StopServiceRequest{ID: service.ID})
		a.win.Update(func() {
			a.tasksF.data.change(func(d *taskViewData) { d.stopBusy = taskFlag(d.stopBusy, service.ID, false) })
			if err != nil {
				a.notifyError(err.Error())
				return
			}
			// The serialized service:update event owns the row. A late stop
			// callback must not resurrect a deleted or evicted service.
			a.notify(locales.Text("服务已停止"))
		})
	}()
}

// showServiceLog opens the dialog on the newest output the list already has; it
// keeps the fetch separate so the dialog state can be checked on its own.
func (a *desktop) showServiceLog(service backend.ServiceInfo) {
	title := service.Name
	if title == "" {
		title = service.ID
	}
	a.tasksF.LogRequestSeq++
	a.tasksF.log.set(taskLogView{title: title, meta: serviceMeta(service), body: service.OutputTail, service: service.ID})
	a.tasksF.LogOpen.Set(true)
}

func (a *desktop) openServiceLog(service backend.ServiceInfo) {
	a.showServiceLog(service)
	a.fetchServiceLog(service.ID)
}

// loggedService is the service the open log dialog belongs to. The dialog stays
// usable when that service has already left the list (stopped, or a refreshed
// list raced the dialog), so the callers treat a miss as "nothing to refresh".
func (a *desktop) loggedService() (backend.ServiceInfo, bool) {
	id := a.tasksF.log.peek().service
	for _, service := range a.tasksF.data.peek().services {
		if id != "" && service.ID == id {
			return service, true
		}
	}
	return backend.ServiceInfo{}, false
}

func (a *desktop) fetchServiceLog(id string) {
	if a.core == nil || a.win == nil {
		return
	}
	a.tasksF.LogRequestSeq++
	seq := a.tasksF.LogRequestSeq
	go func() {
		result, err := a.core.GetServiceOutput(id)
		a.win.Update(func() {
			log := a.tasksF.log.peek()
			if log.service != id || !a.tasksF.LogOpen.Peek() || a.tasksF.LogRequestSeq != seq {
				return
			}
			if err != nil {
				if !log.complete {
					log.body = err.Error()
					a.tasksF.log.set(log)
				}
				a.notifyError(locales.Text("读取服务日志失败：") + err.Error())
				return
			}
			log.body, log.complete, log.truncated = result.Output, true, result.Truncated
			a.tasksF.log.set(log)
		})
	}()
}

func serviceMeta(service backend.ServiceInfo) string {
	parts := []string{serviceStatusLabel(service.Status)}
	if service.PID > 0 {
		parts = append(parts, fmt.Sprintf("PID %d", service.PID))
	}
	if service.Cwd != "" {
		parts = append(parts, service.Cwd)
	}
	if service.OutputBytes > 0 {
		parts = append(parts, fmtBytes(service.OutputBytes))
	}
	return strings.Join(parts, " · ")
}

func (a *desktop) scheduledSection(d taskViewData, scope int, tasks []backend.ScheduledTask) {
	fieldNote(locales.Text("任务会持久保存，重新启动 Ally 后继续运行"), a.secondaryInk())
	for _, task := range tasks {
		uikit.ListItemCard("task-"+task.ID, uikit.ListHeaderOptions{Title: task.Name, Metadata: func() {
			status := scheduledStatus(task)
			statusBadge(taskStatusLabel(status), status)
			if task.Command != "" {
				neutralChip(locales.Text("命令"))
			} else {
				neutralChip("Agent")
			}
			fieldNote(task.ID, a.secondaryInk())
		}, Actions: func() { a.scheduledActions(d, task, false) }}, func() {
			schedule := scheduleText(task.Schedule)
			next := scheduledNextRun(task)
			ui.Row().Style(style.Gap(gapSection)).Children(func() {
				fieldNote(schedule, a.secondaryInk())
				ui.Spacer()
				fieldNote(next, a.secondaryInk())
			})
			content := task.Instruction
			if task.Command != "" {
				content = task.Command
			}
			if content != "" {
				open := d.instructionOpen[task.ID]
				ui.Row().Style(style.Width(style.Fill), style.Gap(gapField), style.Align(style.Start)).Children(func() {
					text := ui.Text(content).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()), style.MinWidth(0), style.Grow(1))
					if !open {
						text.Style(style.MaxLines(1))
					}
					label, icon := locales.Text("展开指令"), "chevron"
					if open {
						label, icon = locales.Text("收起指令"), "chevrondown"
					}
					disclosure("task-instruction-"+task.ID, label, disclosureCard, icon).Style(style.NoShrink(true)).OnClick(func() {
						a.tasksF.data.change(func(next *taskViewData) {
							next.instructionOpen = taskFlag(next.instructionOpen, task.ID, !open)
						})
					})
				})
			}
			if scope == 1 && task.Workspace != "" {
				fieldNote(locales.Text("工作区 · ")+task.Workspace, a.secondaryInk())
			}
			fieldNote(scheduledFacts(task), a.secondaryInk())
		})
	}
}

func (d taskViewData) filteredTasks(sel taskSelection) []backend.ScheduledTask {
	return taskRowsInScope(d.tasks, sel, func(task backend.ScheduledTask) string { return task.Workspace })
}

func taskStatusLabel(status string) string {
	switch strings.ToLower(status) {
	case "running":
		return locales.Text("运行中")
	case "done", "completed":
		return locales.Text("已完成")
	case "pending", "waiting", "scheduled":
		return locales.Text("等待中")
	case "failed", "error":
		return locales.Text("失败")
	case "timeout", "timed_out":
		return locales.Text("超时")
	case "cancelled", "canceled":
		return locales.Text("已取消")
	case "skipped":
		return locales.Text("已跳过")
	case "missed":
		return locales.Text("已错过")
	case "interrupted":
		return locales.Text("已中断")
	case "invalid":
		return locales.Text("无效")
	}
	if status == "" {
		return locales.Text("未运行")
	}
	return status
}

func scheduleText(s backend.ScheduledTaskSchedule) string {
	switch {
	case s.At != "":
		return locales.Text("单次 · ") + s.At
	case s.Every != "":
		return locales.Text("每 ") + s.Every
	case s.Cron != "":
		return "Cron " + s.Cron
	}
	return locales.Text("调度未知")
}

func (a *desktop) deleteTask(task backend.ScheduledTask) {
	a.confirmAction(locales.Text("删除定时任务"), locales.Text("删除后会取消正在运行的任务，且无法恢复。"), nil, func() {
		if a.tasksF.data.peek().deleteBusy[task.ID] || a.closing || a.core == nil || a.win == nil {
			return
		}
		a.tasksF.data.change(func(d *taskViewData) { d.deleteBusy = taskFlag(d.deleteBusy, task.ID, true) })
		go func() {
			err := a.core.DeleteScheduledTask(task.ID)
			a.win.Update(func() {
				a.tasksF.data.change(func(d *taskViewData) { d.deleteBusy = taskFlag(d.deleteBusy, task.ID, false) })
				if err != nil {
					a.notifyError(err.Error())
					return
				}
				a.removeTask(task.ID)
			})
		}()
	})
}

func (a *desktop) openTaskLog(task backend.ScheduledTask) {
	body := task.LastSummary
	if task.LastError != "" {
		if body != "" {
			body += "\n\n"
		}
		body += task.LastError
	}
	a.tasksF.LogRequestSeq++
	a.tasksF.log.set(taskLogView{title: task.Name, meta: scheduleText(task.Schedule), body: body})
	a.tasksF.LogOpen.Set(true)
}

func (a *desktop) closeTaskLog() {
	a.tasksF.LogOpen.Set(false)
	a.tasksF.LogRequestSeq++
	a.tasksF.log.set(taskLogView{})
}

func (a *desktop) taskLogDialog() {
	a.modalCard(&a.tasksF.LogOpen, 900, func() {
		// Keep the scroll view mounted as output or service metadata changes.
		ui.DynamicOn(func() string { return a.tasksF.log.get().service }, a.taskLogContent)
	}, a.closeTaskLog)
}

func (a *desktop) taskLogContent(serviceID string) {
	c := ui.Current()
	size := c.Size()
	log := &a.tasksF.log
	var text memoOf[string, string]
	plainText := func() string {
		return text.get(log.get().body, asciiStrip)
	}
	var scroll ui.Element
	ui.Row().Style(style.Align(style.Center)).Children(func() {
		uikit.TitleText(func() string { return log.get().title }, uikit.TitleDialog)
		ui.Spacer()
		if serviceID != "" {
			flat(locales.Text("回到最新")).OnClick(func() {
				scroll.ScrollTo(0, math.MaxFloat32)
				if service, ok := a.loggedService(); ok {
					a.fetchServiceLog(service.ID)
				}
			})
		}
		flat(locales.Text("复制")).Disabled(func() bool {
			return strings.TrimSpace(plainText()) == ""
		}).OnClick(func() {
			body := plainText()
			if strings.TrimSpace(body) == "" {
				return
			}
			c.WriteClipboard(body)
			c.Toast(locales.Text("已复制日志"))
		})
	})
	ui.DynamicOn(func() string {
		data := log.get()
		if data.truncated {
			return data.meta + locales.Text(" · 已截断")
		}
		return data.meta
	}, func(meta string) { fieldNote(meta, a.secondaryInk()) })
	// Log lines keep their row: a build command is wider than the dialog, so the
	// view scrolls sideways too instead of cutting the line at its edge.
	scroll = ui.ScrollView().Key("task-log-body").Label(locales.Text("服务日志")).Style(
		style.Width(style.Fill), style.MinWidth(0), style.Height(func() float32 { return min(460, max(160, size.Get().Height*0.45)) }),
		style.NoShrink(true), style.Background(style.Palette.Background), style.Radius(radiusSmall), style.Overflow(style.ScrollBoth))
	if serviceID != "" {
		scroll.FollowEnd()
	}
	scroll.Children(func() {
		ui.DynamicOn(plainText, func(body string) {
			toolCodeLines(body, "", a.secondaryInk())
		})
	})
	modalActions(func() {
		flat(locales.Text("关闭")).OnClick(a.closeTaskLog)
	})
}

// asciiStrip removes ANSI escape sequences so the native text view shows the
// same readable output the web terminal did.
func asciiStrip(s string) string {
	if !strings.ContainsRune(s, '\x1b') {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != 0x1b {
			out.WriteByte(s[i])
			continue
		}
		if i+1 < len(s) && s[i+1] == '[' {
			i += 2
			for i < len(s) && (s[i] < '@' || s[i] > '~') {
				i++
			}
			continue
		}
		if i+1 < len(s) {
			i++
		}
	}
	return out.String()
}

// Task resources belong to a workspace, rather than a particular chat session.
// Reuse the task center's snapshot and actions; keep disclosure per chat.
type taskActivityCount struct{ running, total int }
type workspaceTaskActivity struct{ services, scheduled taskActivityCount }

func (d taskViewData) activityFor(workspace string) (out workspaceTaskActivity) {
	for _, service := range d.services {
		if sameWorkspace(service.Workspace, workspace) {
			out.services.total++
			if service.Status == "running" {
				out.services.running++
			}
		}
	}
	for _, task := range d.tasks {
		if sameWorkspace(task.Workspace, workspace) {
			out.scheduled.total++
			if task.Running {
				out.scheduled.running++
			}
		}
	}
	return
}

func (a *desktop) syncTaskActivity(t *conversation) {
	d := a.tasksF.data.peek().activityFor(t.Workspace)
	card := t.uiState().card
	present, active := card.present.Peek(), card.active
	present[activityServices], active[activityServices] = d.services.total > 0, d.services.running > 0
	present[activityScheduled], active[activityScheduled] = d.scheduled.total > 0, d.scheduled.running > 0
	card.setState(present, active)
}

func (a *desktop) syncTaskActivities() {
	for _, t := range a.tabs {
		a.syncTaskActivity(t)
	}
}

// The chat activity pane is a summary, not a second management page. Reuse
// action handlers and status labels; keep every resource on a single row.
func (a *desktop) taskActivityBody(t *conversation, tab activityTab) {
	size := ui.Current().Size()
	sel := taskSelection{workspace: t.Workspace}
	ui.ScrollView().Key(fmt.Sprintf("task-activity-%d", tab)).Style(
		style.MaxHeight(func() float32 { return agentListHeightCap(size.Get().Height) }),
		style.NoShrink(true), style.Width(style.Fill), style.Padding(0, 6, 4),
	).Children(func() {
		a.tasksF.data.show(func(d taskViewData) {
			ui.Column().Style(style.Gap(gapTight)).Children(func() {
				if tab == activityServices {
					for _, service := range d.filteredServices(sel) {
						name := service.Name
						if name == "" {
							name = service.ID
						}
						a.taskActivityRow("service-"+service.ID, name, serviceStatusLabel(service.Status), service.Status, "", func() {
							a.openTaskDetails(activityServices, service.ID)
						}, func() { a.serviceActions(d, service, true) })
					}
				} else {
					for _, task := range d.filteredTasks(sel) {
						status := scheduledStatus(task)
						a.taskActivityRow("task-"+task.ID, task.Name, taskStatusLabel(status), status,
							scheduleText(task.Schedule)+" · "+scheduledNextRun(task), func() { a.openTaskDetails(activityScheduled, task.ID) }, func() { a.scheduledActions(d, task, true) })
					}
				}
			})
		})
	})
}

func (a *desktop) taskActivityRow(key, name, label, status, detail string, open, actions func()) {
	ui.Row().Key(key).Style(style.Width(style.Fill), style.MinWidth(0), style.NoShrink(true),
		style.Height(uikit.ButtonHeightSmall), style.Padding(0, 4), style.Align(style.Center), style.Gap(gapInline)).Children(func() {
		uikit.ListItemTitle(name).Style(style.MaxWidth(style.Percent(55)), style.MinWidth(0), style.Shrink(1))
		statusBadge(label, status).Style(style.NoShrink(true))
		if detail != "" {
			uikit.EllipsisText(detail, uikit.EllipsisOptions{Size: fsTiny, Ink: []style.Color{a.secondaryInk()}}).
				Style(style.MaxWidth(style.Percent(35)), style.MinWidth(0), style.Shrink(1))
		}
		ui.Spacer()
		iconAction(key+"-detail", locales.Text("详情"), "info", 24, open)
		actions()
	})
}

type taskDetailTarget struct {
	tab activityTab
	id  string
}

type taskDetailSnapshot struct {
	service backend.ServiceInfo
	task    backend.ScheduledTask
}

func (a *desktop) openTaskDetails(tab activityTab, id string) {
	a.tasksF.detail.Set(taskDetailTarget{tab: tab, id: id})
	a.tasksF.DetailOpen.Set(true)
}

func (a *desktop) closeTaskDetails() {
	a.tasksF.DetailOpen.Set(false)
	a.tasksF.detail.Set(taskDetailTarget{})
}

// Project the selected entry from the existing live snapshot; do not rebuild
// the dialog merely because another task or the service log tail changed.
func (a *desktop) taskDetailSnapshot() taskDetailSnapshot {
	target := a.tasksF.detail.Get()
	d := a.tasksF.data.get()
	if target.tab == activityServices {
		for _, service := range d.services {
			if service.ID == target.id {
				service.OutputTail = ""
				return taskDetailSnapshot{service: service}
			}
		}
	} else if target.tab == activityScheduled {
		for _, task := range d.tasks {
			if task.ID == target.id {
				task.LastSummary = ""
				return taskDetailSnapshot{task: task}
			}
		}
	}
	return taskDetailSnapshot{}
}

func (a *desktop) taskDetailDialog() {
	a.modalCard(&a.tasksF.DetailOpen, 640, func() {
		ui.DynamicOn(a.taskDetailSnapshot, func(detail taskDetailSnapshot) {
			if service := detail.service; service.ID != "" {
				name := service.Name
				if name == "" {
					name = service.ID
				}
				modalTitle(name, serviceStatusLabel(service.Status))
				if service.Description != "" {
					fieldNote(service.Description, a.secondaryInk())
				}
				kv(locales.Text("工作区"), service.Workspace, a.secondaryInk())
				a.serviceDetailFields(service, 160)
				inlineError("service-detail-error", service.Error)
			} else if task := detail.task; task.ID != "" {
				modalTitle(task.Name, taskStatusLabel(scheduledStatus(task)))
				kv("ID", task.ID, a.secondaryInk())
				kv(locales.Text("工作区"), task.Workspace, a.secondaryInk())
				kv(locales.Text("调度"), scheduleText(task.Schedule), a.secondaryInk())
				fieldNote(scheduledNextRun(task), a.secondaryInk())
				fieldNote(scheduledFacts(task), a.secondaryInk())
				if task.Command != "" {
					fieldNote(locales.Text("命令"), a.secondaryInk())
					codeBlock("task-detail-command", task.Command, 160, a.secondaryInk())
				} else if task.Instruction != "" {
					fieldNote("Agent", a.secondaryInk())
					ui.Text(task.Instruction).Style(style.FontSize(fsSmall), style.Width(style.Fill)).Selectable()
				}
				inlineError("task-detail-error", task.LastError)
			} else {
				modalTitle(locales.Text("任务详情"), locales.Text("已删除"))
			}
		})
		modalActions(func() { flat(locales.Text("关闭")).OnClick(a.closeTaskDetails) })
	}, a.closeTaskDetails)
}

func (a *desktop) serviceDetailFields(service backend.ServiceInfo, commandHeight float32) {
	kv("ID", service.ID, a.secondaryInk())
	kv("PID", fmt.Sprint(service.PID), a.secondaryInk())
	kv(locales.Text("工作目录"), service.Cwd, a.secondaryInk())
	if service.Command != "" {
		fieldNote(locales.Text("命令"), a.secondaryInk())
		codeBlock("service-cmd-"+service.ID, service.Command, commandHeight, a.secondaryInk())
	}
	if service.Status == "running" {
		kv(locales.Text("启动时间"), fmtTime(service.StartedAt*1000), a.secondaryInk())
	} else {
		kv(locales.Text("退出码"), fmt.Sprint(service.ExitCode), a.secondaryInk())
		kv(locales.Text("停止时间"), fmtTime(service.StoppedAt*1000), a.secondaryInk())
	}
	kv(locales.Text("输出缓冲"), fmt.Sprintf(locales.Text("%s（保留最新部分）"), fmtBytes(service.OutputBytes)), a.secondaryInk())
}

func scheduledFacts(task backend.ScheduledTask) string {
	facts := []string{fmt.Sprintf(locales.Text("上次运行 %s"), fmtTime(task.LastRunAt)), fmt.Sprintf(locales.Text("运行 %d 次"), task.RunCount)}
	if task.ConsecutiveFailures > 0 {
		facts = append(facts, fmt.Sprintf(locales.Text("连续失败 %d 次"), task.ConsecutiveFailures))
	}
	if task.Command != "" {
		facts = append(facts, fmt.Sprintf("%s %ds", locales.Text("超时"), task.CommandTimeoutSeconds()))
	} else if task.MaxSteps > 0 || task.TimeoutSeconds > 0 {
		facts = append(facts, fmt.Sprintf(locales.Text("单次 %d 步 · %d 秒"), task.MaxSteps, task.TimeoutSeconds))
	}
	return strings.Join(facts, "  ·  ")
}

// Keep the same actions and accessible labels on both surfaces. The chat
// pane uses icons so long names and schedules still have room.
func taskAction(compact bool, key, label, icon string, danger bool, run func()) ui.Element {
	if compact {
		if danger {
			return dangerIconAction(key, label, icon, 24, run)
		}
		return iconAction(key, label, icon, 24, run)
	}
	if danger {
		return cardDanger(label).OnClick(run)
	}
	return cardFlat(label).OnClick(run)
}

func (a *desktop) serviceActions(d taskViewData, service backend.ServiceInfo, compact bool) {
	id := service.ID
	taskAction(compact, "service-log-"+id, locales.Text("查看完整日志"), "terminal", false, func() { a.openServiceLog(service) })
	if service.Status == "running" {
		label := locales.Text("停止")
		if d.stopBusy[service.ID] {
			label = locales.Text("停止中…")
		}
		taskAction(compact, "service-stop-"+id, label, "stop", true, func() { a.stopService(service) }).Disabled(d.stopBusy[id])
	} else if service.Status == "stopped" || service.Status == "exited" {
		taskAction(compact, "service-delete-"+id, locales.Text("删除记录"), "trash", true, func() {
			name := service.Name
			if name == "" {
				name = id
			}
			a.confirmAction(locales.Text("删除服务记录"), fmt.Sprintf(locales.Text("将移除“%s”的记录和日志，不会删除工作区文件。"), name), func() error {
				return a.core.DeleteFinishedService(id)
			}, nil)
		}).Disabled(d.stopBusy[id])
	}
}

func scheduledStatus(task backend.ScheduledTask) string {
	if task.Running {
		return "running"
	}
	return task.LastStatus
}

func scheduledNextRun(task backend.ScheduledTask) string {
	if task.NextRunAt > 0 {
		return locales.Text("下次运行 ") + time.UnixMilli(task.NextRunAt).Local().Format("2006-01-02 15:04")
	}
	return locales.Text("不再触发")
}

func (a *desktop) scheduledActions(d taskViewData, task backend.ScheduledTask, compact bool) {
	if task.LastSummary != "" || task.LastError != "" {
		taskAction(compact, "task-result-"+task.ID, locales.Text("查看运行结果"), "file", false, func() { a.openTaskLog(task) })
	}
	busy := d.deleteBusy[task.ID]
	label := locales.Text("删除任务")
	if busy {
		label = locales.Text("删除中…")
	}
	taskAction(compact, "task-delete-"+task.ID, label, "trash", true, func() { a.deleteTask(task) }).Disabled(busy)
}
