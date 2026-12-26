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
	running := (taskViewData{services: services}).counts().services
	fieldNote(fmt.Sprintf(locales.Text("运行中 %d"), running), a.secondaryInk())
	if len(services) == 0 {
		emptyState(locales.Text("暂无后台服务"), locales.Text("模型通过 service 工具启动的后台进程会出现在这里。"), a.secondaryInk())
		return
	}

	for _, service := range services {
		service := service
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
			}, Actions: func() {
				cardFlat(locales.Text("查看完整日志")).OnClick(func() { a.openServiceLog(service) })
				if service.Status == "running" {
					label := locales.Text("停止")
					if d.stopBusy[service.ID] {
						label = locales.Text("停止中…")
					}
					cardDanger(label).Disabled(d.stopBusy[service.ID]).OnClick(func() { a.stopService(service) })
				}
			}})

			uikit.Reveal(detailsOpen, func() {

				ui.Column().Style(style.Width(style.Fill), style.Gap(gapField)).Style(style.Padding(gapField, 0, 0)).Children(func() {
					kv("ID", service.ID, a.secondaryInk())
					kv("PID", fmt.Sprint(service.PID), a.secondaryInk())
					kv(locales.Text("工作目录"), service.Cwd, a.secondaryInk())
					if service.Command != "" {
						codeBlock("service-cmd-"+service.ID, service.Command, 60, a.secondaryInk())
					}
					if service.Status == "running" {
						kv(locales.Text("启动时间"), fmtTime(service.StartedAt), a.secondaryInk())
					} else {
						kv(locales.Text("退出码"), fmt.Sprint(service.ExitCode), a.secondaryInk())
						kv(locales.Text("停止时间"), fmtTime(service.StoppedAt), a.secondaryInk())
					}
					kv(locales.Text("输出缓冲"), fmt.Sprintf(locales.Text("%s（保留最新部分）"), fmtBytes(service.OutputBytes)), a.secondaryInk())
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

func taskRowsInScope[T any](rows []T, sel taskSelection, workspace func(T) string) (out []T) {
	for _, row := range rows {
		if sel.scope != 0 || sameWorkspace(workspace(row), sel.workspace) {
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
		info, err := a.core.StopService(backend.StopServiceRequest{ID: service.ID})
		a.win.Update(func() {
			a.tasksF.data.change(func(d *taskViewData) { d.stopBusy = taskFlag(d.stopBusy, service.ID, false) })
			if err != nil {
				a.notifyError(err.Error())
				return
			}
			a.applyServiceInfo(info)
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
	running := (taskViewData{tasks: tasks}).counts().scheduled
	fieldNote(fmt.Sprintf(locales.Text("运行中 %d · 任务会持久保存，重新启动 Ally 后继续运行"), running), a.secondaryInk())
	if len(tasks) == 0 {
		emptyState(locales.Text("暂无定时任务"), locales.Text("可以让模型通过 scheduled_task 工具创建。"), a.secondaryInk())
		return
	}

	for _, task := range tasks {
		task := task
		uikit.ListItemCard("task-"+task.ID, uikit.ListHeaderOptions{Title: task.Name, Metadata: func() {
			status := task.LastStatus
			if task.Running {
				status = "running"
			}
			statusBadge(taskStatusLabel(status), status)
			if task.Command != "" {
				neutralChip(locales.Text("命令"))
			} else {
				neutralChip("Agent")
			}
			fieldNote(task.ID, a.secondaryInk())
		}, Actions: func() {
			if task.LastSummary != "" || task.LastError != "" {
				cardFlat(locales.Text("查看运行结果")).OnClick(func() { a.openTaskLog(task) })
			}
			busy := d.deleteBusy[task.ID]
			label := locales.Text("删除任务")
			if busy {
				label = locales.Text("删除中…")
			}
			cardDanger(label).Disabled(busy).OnClick(func() { a.deleteTask(task) })
		}}, func() {
			schedule := scheduleText(task.Schedule)
			next := locales.Text("不再触发")
			if task.NextRunAt > 0 {
				next = locales.Text("下次运行 ") + time.UnixMilli(task.NextRunAt).Local().Format("2006-01-02 15:04")
			}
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
			facts := []string{fmt.Sprintf(locales.Text("上次运行 %s"), fmtTime(task.LastRunAt)), fmt.Sprintf(locales.Text("运行 %d 次"), task.RunCount)}
			if task.ConsecutiveFailures > 0 {
				facts = append(facts, fmt.Sprintf(locales.Text("连续失败 %d 次"), task.ConsecutiveFailures))
			}
			if task.Command != "" {
				facts = append(facts, fmt.Sprintf("%s %ds", locales.Text("超时"), task.CommandTimeoutSeconds()))
			} else if task.MaxSteps > 0 || task.TimeoutSeconds > 0 {
				facts = append(facts, fmt.Sprintf(locales.Text("单次 %d 步 · %d 秒"), task.MaxSteps, task.TimeoutSeconds))
			}
			fieldNote(strings.Join(facts, "  ·  "), a.secondaryInk())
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

func (a *desktop) taskPopupDialog() {
	a.modalCard(&a.taskPopup, widthModalWide, func() {
		ui.DynamicOn(a.taskSelection, func(sel taskSelection) {
			a.tasksF.data.show(func(d taskViewData) { a.taskPopupContent(d, sel) })
		})
	})
}

func (a *desktop) taskPopupContent(d taskViewData, sel taskSelection) {
	title := locales.Text("后台服务")
	if sel.tab == 1 {
		title = locales.Text("定时任务")
	}
	ui.Row().Style(style.Align(style.Center)).Children(func() {
		uikit.TitleText(title, uikit.TitleDialog)
		ui.Spacer()
		iconAction("task-popup-close", locales.Text("关闭"), "close", 24, func() { a.taskPopup.Set(false) })
	})
	ui.Row().Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {
		a.taskScopeControl("popup-task-scope", sel)
		if sel.scope == 0 {
			uikit.Tooltip(neutralChip(short(sel.workspace, 60)).Style(style.MinWidth(0), style.Shrink(1)), sel.workspace)
		}
		ui.Spacer()
		flat(locales.Text("刷新")).OnClick(func() { a.loadTaskCenter(true) })
	})
	if sel.tab == 0 {
		a.servicesSection(d, sel.scope, d.filteredServices(sel))
	} else {
		a.scheduledSection(d, sel.scope, d.filteredTasks(sel))
	}
}
