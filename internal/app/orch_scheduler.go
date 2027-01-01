// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

// Section 7: Scheduler (was scheduler.go)
// App-owned scheduled-task manager that binds internal/tools/scheduler cron
// parsing/validation to the cron library, App context, executeDelegate, and
// the scheduled:* event sink.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
	openai "github.com/sashabaranov/go-openai"

	"ally-dev/internal/tools/pathutil"
	"ally-dev/internal/tools/scheduler"
	toolshared "ally-dev/internal/tools/shared"
)

// Constants re-exported from the scheduler tool package so existing call sites
// in app/ keep working without referencing the tool package directly. The
// source of truth lives in internal/tools/scheduler.
const (
	defaultScheduledTaskSteps   = scheduler.DefaultSteps
	maxScheduledTaskSteps       = scheduler.MaxSteps
	defaultScheduledTaskTimeout = scheduler.DefaultTimeout
	// scheduledCommandTimeoutSeconds 是命令工具自身的上限：command 型任务在运行时
	// 被钳到这个数，所以给模型看的行必须报同一个数，不能报记录里的 3600s。
	scheduledCommandTimeoutSeconds = 600
	maxScheduledTasks              = scheduler.MaxTasks
	scheduledTaskSummaryLimit      = scheduler.SummaryLimit
	scheduledTaskErrorTextLimit    = 8 * 1024
)

type ScheduledTaskSchedule struct {
	Type  string `json:"type"`
	At    string `json:"at,omitempty"`
	Every string `json:"every,omitempty"`
	Cron  string `json:"cron,omitempty"`
}

type ScheduledTask struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// 任务内容二选一：Instruction 走 LLM agent 委托，Command 走命令执行
	// （复用 command 工具的安全检查与工作区 cwd 边界）。
	Instruction    string                `json:"instruction,omitempty"`
	Command        string                `json:"command,omitempty"`
	Workspace      string                `json:"workspace"`
	Schedule       ScheduledTaskSchedule `json:"schedule"`
	MaxSteps       int                   `json:"maxSteps"`
	TimeoutSeconds int                   `json:"timeoutSeconds"`
	CreatedAt      int64                 `json:"createdAt"`
	UpdatedAt      int64                 `json:"updatedAt"`
	NextRunAt      int64                 `json:"nextRunAt,omitempty"`
	LastRunAt      int64                 `json:"lastRunAt,omitempty"`
	LastStatus     string                `json:"lastStatus"`
	LastSummary    string                `json:"lastSummary,omitempty"`
	LastError      string                `json:"lastError,omitempty"`
	RunCount       int                   `json:"runCount"`
	// Model 是创建任务时正在使用的模型身份（providerName + model id，只记身份）。
	// LLM 委托型任务按它在每个触发点展开模型，之后界面切模型不影响已建任务；
	// 命令型任务不用模型，留空。身份对应的预设被删掉后，任务会以 failed 收场
	// 并说明原因，而不是静默换一个模型跑（见 modelConfigForTask）。
	Model   *ModelIdentity `json:"model,omitempty"`
	ModelID string         `json:"modelId,omitempty"`
	// ConsecutiveFailures 仅供任务中心展示；没有任何退避/停用策略消费它。
	ConsecutiveFailures int  `json:"consecutiveFailures"`
	Running             bool `json:"running"`
}

type ScheduledTaskToolRequest struct {
	IncludeFinished bool   `json:"includeFinished,omitempty"`
	Action          string `json:"action"`
	ID              string `json:"id,omitempty"`
	Name            string `json:"name,omitempty"`
	Instruction     string `json:"instruction,omitempty"`
	Command         string `json:"command,omitempty"`
	Schedule        string `json:"schedule,omitempty"`
}

type ScheduledTaskToolView struct {
	ID             string                `json:"id"`
	Name           string                `json:"name"`
	Instruction    string                `json:"instruction,omitempty"`
	Command        string                `json:"command,omitempty"`
	Workspace      string                `json:"workspace"`
	Schedule       ScheduledTaskSchedule `json:"schedule"`
	MaxSteps       int                   `json:"maxSteps"`
	TimeoutSeconds int                   `json:"timeoutSeconds"`
	NextRunAt      int64                 `json:"nextRunAt,omitempty"`
	LastRunAt      int64                 `json:"lastRunAt,omitempty"`
	LastStatus     string                `json:"lastStatus"`
	RunCount       int                   `json:"runCount"`
	Running        bool                  `json:"running"`
}

type ScheduledTaskToolResult struct {
	Task *ScheduledTaskToolView `json:"task,omitempty"`
	// Tasks 不带 omitempty：空清单也要把键输出出来（tasks: []）。前端据此把卡片正体换成
	// 带空态文案的网格，模型也能区分「一条都没有」与「结果里根本没有这个字段」——
	// ServiceListToolResult.Services 是同一约定。create / delete 的结果里它是 null，
	// 两种非列表形状都不受影响。
	Tasks       []ScheduledTaskToolView `json:"tasks"`
	Count       int                     `json:"count,omitempty"`
	Truncated   bool                    `json:"truncated,omitempty"`
	Deleted     string                  `json:"deleted,omitempty"`
	DeletedName string                  `json:"deletedName,omitempty"`
}

type scheduledTaskManager struct {
	app        *App
	events     eventSink
	cron       *cron.Cron
	path       string
	mu         sync.Mutex
	eventMu    sync.Mutex
	flushing   bool
	eventQueue []scheduledTaskEvent // protected by mu; published in mutation order
	tasks      map[string]*ScheduledTask
	entries    map[string]cron.EntryID
	timers     map[string]*time.Timer
	schedules  map[string]cron.Schedule
	cancels    map[string]context.CancelFunc
	active     map[string]scheduledTaskExecution // retained until worker cleanup, even after task deletion
	runSem     chan struct{}
	stopped    bool
	workers    sync.WaitGroup
}

type scheduledTaskExecution struct {
	workspace string
	done      chan struct{}
}

type scheduledTaskEvent struct {
	name    string
	payload map[string]any
}

var errScheduledTaskManagerClosing = errors.New("scheduled task manager is shutting down")

func (a *App) startScheduledTaskManager() error {
	a.scheduledMu.Lock()
	defer a.scheduledMu.Unlock()
	if a.scheduledClosing {
		return errScheduledTaskManagerClosing
	}
	if a.scheduled != nil {
		return nil
	}
	if strings.TrimSpace(a.configPath) == "" {
		return errors.New("config path is not initialized")
	}
	manager := &scheduledTaskManager{
		app:       a,
		events:    appEventSink{app: a},
		cron:      cron.New(cron.WithChain(cron.Recover(cron.DefaultLogger))),
		path:      filepath.Join(filepath.Dir(a.configPath), "scheduled_tasks.json"),
		tasks:     map[string]*ScheduledTask{},
		entries:   map[string]cron.EntryID{},
		timers:    map[string]*time.Timer{},
		schedules: map[string]cron.Schedule{},
		cancels:   map[string]context.CancelFunc{},
		runSem:    make(chan struct{}, 1),
	}
	if err := manager.load(); err != nil {
		return err // Never publish an empty store that could overwrite the unread file on exit.
	}
	manager.cron.Start()
	a.scheduled = manager
	return nil
}

func (a *App) stopScheduledTaskManager() {
	if err := a.shutdownScheduledTasks(5 * time.Second); err != nil {
		a.logAppError("scheduler shutdown failed", "error", err.Error())
	}
}

func (a *App) shutdownScheduledTasks(timeout time.Duration) error {
	a.scheduledMu.Lock()
	manager := a.scheduled
	if manager != nil {
		a.scheduledClosing = true
	}
	a.scheduledMu.Unlock()
	if manager == nil {
		return nil
	}

	// A timeout does not complete shutdown. Retain the old manager so a
	// retry waits for its outstanding workers before releasing the data lock.
	if err := manager.stopAndWait(timeout); err != nil {
		return err
	}
	a.scheduledMu.Lock()
	if a.scheduled == manager {
		a.scheduled = nil
		a.scheduledClosing = false
	}
	a.scheduledMu.Unlock()
	return nil
}

func (a *App) scheduledTaskManager() (*scheduledTaskManager, error) {
	a.scheduledMu.Lock()
	manager, closing := a.scheduled, a.scheduledClosing
	a.scheduledMu.Unlock()
	if closing {
		return nil, errScheduledTaskManagerClosing
	}
	if manager == nil {
		return nil, errors.New("scheduled task manager is not initialized")
	}
	return manager, nil
}

func (a *App) ListScheduledTasks() []ScheduledTask {
	manager, err := a.scheduledTaskManager()
	if err != nil {
		return []ScheduledTask{}
	}
	return manager.list()
}

func (a *App) DeleteScheduledTask(id string) error {
	manager, err := a.scheduledTaskManager()
	if err != nil {
		return err
	}
	return manager.delete(id)
}

func (a *App) executeScheduledTaskTool(cfg ConfigState, req ScheduledTaskToolRequest) (any, error) {
	manager, err := a.scheduledTaskManager()
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "create":
		task, err := manager.create(cfg, req)
		if err != nil {
			return nil, err
		}
		view := scheduledTaskToolView(task)
		return ScheduledTaskToolResult{Task: &view}, nil
	case "list":
		tasks := manager.list()
		if !req.IncludeFinished {
			active := make([]ScheduledTask, 0, len(tasks))
			for _, task := range tasks {
				if task.Running || task.NextRunAt > 0 {
					active = append(active, task)
				}
			}
			tasks = active
		}
		limit := len(tasks)
		if limit > toolshared.MaxScheduledTaskListRows {
			limit = toolshared.MaxScheduledTaskListRows
		}
		views := make([]ScheduledTaskToolView, 0, limit)
		for i := 0; i < limit; i++ {
			views = append(views, scheduledTaskToolView(&tasks[i]))
		}
		return ScheduledTaskToolResult{Tasks: views, Count: len(tasks), Truncated: len(tasks) > limit}, nil
	case "delete":
		id := strings.TrimSpace(req.ID)
		if id == "" {
			return nil, codedToolError("E_SCHEDULED_TASK_ID", errors.New("id is required for delete"))
		}
		name := ""
		for _, task := range manager.list() {
			if task.ID == id {
				name = task.Name
				break
			}
		}
		if err := manager.delete(id); err != nil {
			return nil, err
		}
		return ScheduledTaskToolResult{Deleted: id, DeletedName: name}, nil
	default:
		return nil, codedToolError("E_SCHEDULED_TASK_ACTION", errors.New("action must be create, list, or delete"))
	}
}

func (m *scheduledTaskManager) load() error {
	// Scheduled tasks persist across restarts: recurring tasks (interval/cron)
	// resume from "now" without catching up missed fires, pending one-shot tasks
	// survive, fired one-shots are dropped, and skipped or missed one-shots
	// retain their result. Past-due pending one-shots are not fired late.
	// Restoring a one-shot can start its timer before the manager is published.
	// Its callback must see the complete restored state.
	var data []byte
	var err error
	if m.app != nil && m.app.globalDB != nil {
		tasks, e := readGlobalTasks(m.app.globalDB)
		if e != nil {
			return e
		}
		data, err = json.Marshal(tasks)
	} else {
		data, err = os.ReadFile(m.path)
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var stored []ScheduledTask
	if err := json.Unmarshal(bytesTrimUTF8BOM(data), &stored); err != nil {
		// Corrupt store: keep it aside as .bak and start empty instead of
		// blocking startup.
		if m.app != nil && m.app.globalDB != nil {
			return err
		}
		if archiveErr := os.Rename(m.path, m.path+".bak"); archiveErr != nil {
			return fmt.Errorf("preserve invalid scheduled task store: %w", archiveErr)
		}
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	droppedEphemeral := false
	keepInvalid := func(task *ScheduledTask, reason string) {
		task.NextRunAt = 0
		task.LastStatus = "invalid"
		task.LastError = reason
		m.tasks[task.ID] = task
	}
	for i := range stored {
		task := &stored[i]
		// 临时工作区的任务不在本次进程之外存活；旧版本落盘的这类记录直接丢弃，
		// 不再作为无效任务常驻列表或反复记错。
		if scheduledTaskEphemeral(task) {
			droppedEphemeral = true
			continue
		}
		// 落盘的运行标记（running / lastStatus=running）只说明上个进程死在执行中，
		// 那次执行本身已经不存在：清标记并把状态改判为「已中断」。否则任务卡片会
		// 一直显示一个没翻译的 running，还与「运行中 0」自相矛盾。
		if task.Running || task.LastStatus == "running" {
			task.LastStatus = "interrupted"
			task.LastError = "Ally exited while this task was running"
		}
		task.Running = false
		// A one-shot that started is never rearmed, even if the clock has
		// moved back since its recorded execution.
		if task.Schedule.Type == "once" && task.LastRunAt != 0 {
			continue
		}
		if err := normalizeScheduledTask(task, now); err != nil {
			// Older releases accepted sub-minute @every schedules with a
			// timezone prefix. Keep the record, but don't register it.
			if errors.Is(err, scheduler.ErrCronIntervalTooShort) {
				keepInvalid(task, scheduler.ErrCronIntervalTooShort.Error())
			}
			continue
		}
		// 工作区已不在的任务不再排期：项目目录可能被移走，留着只会在每次到点时
		// 白失败一次。保留在列表里标成 invalid 并把 NextRunAt 归零（不再触发），
		// 用户能看到原因并自行删除。
		// Keep an observed one-shot outcome even if its workspace is gone.
		if !terminalScheduledOneShot(task) && !scheduledTaskWorkspaceUsable(task.Workspace) {
			keepInvalid(task, scheduledTaskMissingWorkspacePrefix+task.Workspace)
			m.app.logAppError("scheduled task workspace missing", "taskId", task.ID, "workspace", task.Workspace)
			continue
		}
		if err := m.registerLocked(task, now); err != nil {
			if errors.Is(err, errCronNoNextRun) {
				keepInvalid(task, errCronNoNextRun.Error())
			}
			continue
		}
		// A restored directory re-enables a pending task, but not a one-shot
		// that has since become missed (registerLocked clears its next run).
		if task.NextRunAt > 0 && scheduledTaskWorkspaceMissing(task) {
			task.LastStatus, task.LastError = "scheduled", ""
		}
		m.tasks[task.ID] = task
	}
	if droppedEphemeral {
		_ = m.persistLocked()
	}
	return nil
}

// scheduledTaskEphemeral 报告任务是否绑定在临时工作区。临时工作区随标签关闭或
// 进程退出删除，这类任务只在本次运行期间有效：不落盘，工作区删除时移除。
func scheduledTaskEphemeral(task *ScheduledTask) bool {
	return task != nil && isValidTempWorkspacePath(task.Workspace)
}

const scheduledTaskMissingWorkspacePrefix = "workspace is no longer available: "

func scheduledTaskWorkspaceMissing(task *ScheduledTask) bool {
	return task.LastStatus == "invalid" && task.LastError == scheduledTaskMissingWorkspacePrefix+task.Workspace
}

// scheduledTaskWorkspaceUsable 判断任务记录的工作区是否还是个目录。任务持久化
// 之后会跨进程存活，而工作区可能先一步消失（项目目录被移走），
// 这种任务每次到点都只会失败一次，没有重试价值。
func scheduledTaskWorkspaceUsable(workspace string) bool {
	workspace = pathutil.NormalizeWorkspacePath(workspace)
	if workspace == "" {
		return false
	}
	info, err := os.Stat(workspace)
	return err == nil && info.IsDir()
}

func (m *scheduledTaskManager) stopAndWait(timeout time.Duration) error {
	m.mu.Lock()
	m.stopped = true
	for _, timer := range m.timers {
		timer.Stop()
	}
	for _, cancel := range m.cancels {
		cancel()
	}
	m.mu.Unlock()
	stopped := m.cron.Stop()
	done := make(chan struct{})
	go func() { <-stopped.Done(); m.workers.Wait(); close(done) }()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		m.mu.Lock()
		err := m.persistLocked()
		m.mu.Unlock()
		return err
	case <-timer.C:
		return errors.New("scheduler shutdown timed out")
	}
}

func (m *scheduledTaskManager) create(cfg ConfigState, req ScheduledTaskToolRequest) (*ScheduledTask, error) {
	now := time.Now()
	schedule, err := parseScheduledTaskSchedule(req.Schedule)
	if err != nil {
		return nil, err
	}
	task := &ScheduledTask{
		ID:             "task_" + newID(),
		Name:           strings.TrimSpace(req.Name),
		Instruction:    strings.TrimSpace(req.Instruction),
		Command:        strings.TrimSpace(req.Command),
		Schedule:       schedule,
		MaxSteps:       defaultScheduledTaskSteps,
		TimeoutSeconds: defaultScheduledTaskTimeout,
		CreatedAt:      now.UnixMilli(),
		UpdatedAt:      now.UnixMilli(),
		LastStatus:     "scheduled",
	}
	if task.Name == "" {
		return nil, codedToolError("E_SCHEDULED_TASK_NAME", errors.New("name is required"))
	}
	// 任务内容二选一：instruction（LLM 委托）与 command（命令执行）恰好给一个。
	if (task.Instruction == "") == (task.Command == "") {
		return nil, codedToolError("E_SCHEDULED_TASK_CONTENT", errors.New("provide exactly one of instruction or command"))
	}
	// LLM 委托型任务记下创建时正在使用的模型：任务存盘后跨重启存活，而配置里的
	// "最近使用模型"会被用户切走，所以模型必须跟任务一起定下来（命令型任务不记）。
	if task.Instruction != "" && strings.TrimSpace(cfg.Model) != "" {
		identity := ModelIdentity{ProviderName: strings.TrimSpace(cfg.ProviderName), Model: strings.TrimSpace(cfg.Model), OAuthAccountID: cfg.OAuthAccountID, BaseURL: normalizeIdentityBaseURL(cfg.BaseURL)}
		task.Model = &identity
		task.ModelID = activePresetID(cfg)
		// 尽量落到 models[] 里真实的那一条，带上完整来源地址和稳定 ID。
		if index := presetIndex(cfg.Models, task.ModelID); index >= 0 {
			resolved := identityOfModel(cfg.Models[index])
			task.Model = &resolved
		}
	}
	if strings.TrimSpace(cfg.Workspace) == "" {
		return nil, codedToolError("E_SCHEDULED_TASK_WORKSPACE", errors.New("workspace is required"))
	}
	root, err := workspaceRoot(cfg)
	if err != nil {
		return nil, err
	}
	task.Workspace = root
	if err := normalizeScheduledTask(task, now); err != nil {
		return nil, err
	}
	if task.Schedule.Type == "once" {
		at, _ := time.Parse(time.RFC3339, task.Schedule.At)
		if !at.After(now) {
			return nil, codedToolError("E_SCHEDULED_TASK_AT", errors.New("one-time schedule must be in the future"))
		}
	}
	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return nil, errors.New("scheduled task manager is stopped")
	}
	if len(m.tasks) >= maxScheduledTasks {
		m.mu.Unlock()
		return nil, codedToolError("E_SCHEDULED_TASK_LIMIT", fmt.Errorf("scheduled task limit reached (%d)", maxScheduledTasks))
	}
	m.tasks[task.ID] = task
	if err := m.registerLocked(task, now); err != nil {
		delete(m.tasks, task.ID)
		m.mu.Unlock()
		return nil, err
	}
	if !scheduledTaskEphemeral(task) {
		if err := m.persistLocked(); err != nil {
			m.unregisterLocked(task.ID)
			delete(m.tasks, task.ID)
			m.mu.Unlock()
			return nil, err
		}
	}
	copyTask := cloneScheduledTask(task)
	m.queueEventLocked("scheduled:update", map[string]any{"task": copyTask})
	m.mu.Unlock()
	m.flushEvents()
	return &copyTask, nil
}

// parseScheduledTaskSchedule delegates to the pure scheduler.ParseSchedule
// and converts the tool-local Schedule back to the app-facing type.
func parseScheduledTaskSchedule(value string) (ScheduledTaskSchedule, error) {
	sched, err := scheduler.ParseSchedule(value)
	if err != nil {
		return ScheduledTaskSchedule{}, err
	}
	return ScheduledTaskSchedule{
		Type:  sched.Type,
		At:    sched.At,
		Every: sched.Every,
		Cron:  sched.Cron,
	}, nil
}

func (m *scheduledTaskManager) delete(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("id is required")
	}
	m.mu.Lock()
	task := m.tasks[id]
	if task == nil {
		m.mu.Unlock()
		return codedToolError("E_SCHEDULED_TASK_NOT_FOUND", fmt.Errorf("scheduled task not found: %s", id))
	}
	delete(m.tasks, id)
	if !scheduledTaskEphemeral(task) {
		if err := m.persistLocked(); err != nil {
			m.tasks[id] = task
			m.mu.Unlock()
			return err
		}
	}
	m.unregisterLocked(id)
	if cancel := m.cancels[id]; cancel != nil {
		cancel()
		delete(m.cancels, id)
	}
	m.queueEventLocked("scheduled:update", map[string]any{"deleted": id})
	m.mu.Unlock()
	m.flushEvents()
	return nil
}

// removeWorkspace 移除绑定到指定工作区的内存任务（临时工作区删除时调用），
// 停掉排期并等待正在执行的运行收尾，然后才允许移除服务和工作区目录。
func (m *scheduledTaskManager) removeWorkspace(workspace string) error {
	m.mu.Lock()
	var pending []chan struct{}
	for _, execution := range m.active {
		if samePath(execution.workspace, workspace) {
			pending = append(pending, execution.done)
		}
	}
	removed := make([]string, 0)
	for id, task := range m.tasks {
		if !samePath(task.Workspace, workspace) {
			continue
		}
		delete(m.tasks, id)
		m.unregisterLocked(id)
		if cancel := m.cancels[id]; cancel != nil {
			cancel()
			delete(m.cancels, id)
		}
		removed = append(removed, id)
	}
	sort.Strings(removed)
	for _, id := range removed {
		m.queueEventLocked("scheduled:update", map[string]any{"deleted": id})
	}
	m.mu.Unlock()
	m.flushEvents()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for _, done := range pending {
		select {
		case <-done:
		case <-timer.C:
			return errors.New("timed out waiting for workspace scheduled tasks to stop")
		}
	}
	return nil
}

func (m *scheduledTaskManager) list() []ScheduledTask {
	m.mu.Lock()
	defer m.mu.Unlock()
	tasks := make([]ScheduledTask, 0, len(m.tasks))
	for _, task := range m.tasks {
		tasks = append(tasks, cloneScheduledTask(task))
	}
	sort.Slice(tasks, func(i, j int) bool {
		if tasks[i].Running != tasks[j].Running {
			return tasks[i].Running
		}
		if tasks[i].NextRunAt == 0 {
			return false
		}
		if tasks[j].NextRunAt == 0 {
			return true
		}
		return tasks[i].NextRunAt < tasks[j].NextRunAt
	})
	return tasks
}

var errCronNoNextRun = errors.New("cron expression has no next run within the scheduler's search window")

func terminalScheduledOneShot(task *ScheduledTask) bool {
	return task.Schedule.Type == "once" && (task.LastStatus == "skipped" || task.LastStatus == "missed")
}

func (m *scheduledTaskManager) registerLocked(task *ScheduledTask, now time.Time) error {
	m.unregisterLocked(task.ID)
	switch task.Schedule.Type {
	case "once":
		at, err := time.Parse(time.RFC3339, task.Schedule.At)
		if err != nil {
			return codedToolError("E_SCHEDULED_TASK_AT", fmt.Errorf("invalid RFC3339 time: %w", err))
		}
		if terminalScheduledOneShot(task) {
			// Do not rearm a skipped/missed one-shot if the wall clock moved back.
			task.NextRunAt = 0
			return nil
		}
		if !at.After(now) {
			// Report an untriggered one-shot as missed instead of firing late.
			task.NextRunAt = 0
			if task.LastRunAt == 0 {
				task.LastStatus = "missed"
				task.LastError = "one-time schedule elapsed while Ally was not running"
			}
			return nil
		}
		task.NextRunAt = at.UnixMilli()
		m.timers[task.ID] = time.AfterFunc(time.Until(at), func() { m.safeTrigger(task.ID) })
		return nil
	case "interval":
		duration, err := time.ParseDuration(task.Schedule.Every)
		if err != nil {
			return codedToolError("E_SCHEDULED_TASK_INTERVAL", fmt.Errorf("invalid interval: %w", err))
		}
		schedule := scheduler.EveryDuration(duration)
		m.schedules[task.ID] = schedule
		m.entries[task.ID] = m.cron.Schedule(schedule, cron.FuncJob(func() { m.safeTrigger(task.ID) }))
		task.NextRunAt = schedule.Next(now).UnixMilli()
		return nil
	case "cron":
		schedule, err := scheduler.ParseCron(task.Schedule.Cron)
		if err != nil {
			return codedToolError("E_SCHEDULED_TASK_CRON", fmt.Errorf("invalid cron expression: %w", err))
		}
		// A syntactically valid cron (e.g. February 31) can have no
		// occurrence. Do not publish a zero time as a negative timestamp.
		next := schedule.Next(now)
		if next.IsZero() {
			return codedToolError("E_SCHEDULED_TASK_CRON", errCronNoNextRun)
		}
		m.schedules[task.ID] = schedule
		m.entries[task.ID] = m.cron.Schedule(schedule, cron.FuncJob(func() { m.safeTrigger(task.ID) }))
		task.NextRunAt = next.UnixMilli()
		return nil
	default:
		return codedToolError("E_SCHEDULED_TASK_TYPE", errors.New("schedule.type must be once, interval, or cron"))
	}
}

func (m *scheduledTaskManager) unregisterLocked(id string) {
	if entryID, ok := m.entries[id]; ok {
		m.cron.Remove(entryID)
		delete(m.entries, id)
	}
	if timer := m.timers[id]; timer != nil {
		timer.Stop()
		delete(m.timers, id)
	}
	delete(m.schedules, id)
}

func (m *scheduledTaskManager) trigger(id string) {
	m.mu.Lock()
	task := m.tasks[id]
	if task == nil || m.stopped {
		m.mu.Unlock()
		return
	}
	if task.Running {
		m.advanceNextRunLocked(task, time.Now())
		task.LastStatus = "skipped"
		task.LastError = "previous execution is still running"
		task.UpdatedAt = time.Now().UnixMilli()
		_ = m.persistLocked()
		copyTask := cloneScheduledTask(task)
		m.queueEventLocked("scheduled:update", map[string]any{"task": copyTask})
		m.mu.Unlock()
		m.flushEvents()
		return
	}
	select {
	case m.runSem <- struct{}{}:
	default:
		m.advanceNextRunLocked(task, time.Now())
		task.LastStatus = "skipped"
		task.LastError = "another scheduled task is running"
		task.UpdatedAt = time.Now().UnixMilli()
		_ = m.persistLocked()
		copyTask := cloneScheduledTask(task)
		m.queueEventLocked("scheduled:update", map[string]any{"task": copyTask})
		m.mu.Unlock()
		m.flushEvents()
		return
	}
	now := time.Now()
	task.Running = true
	task.LastRunAt = now.UnixMilli()
	task.LastStatus = "running"
	task.LastError = ""
	task.UpdatedAt = now.UnixMilli()
	if schedule := m.schedules[id]; schedule != nil {
		task.NextRunAt = schedule.Next(now).UnixMilli()
	} else {
		task.NextRunAt = 0
	}
	_ = m.persistLocked()
	copyTask := cloneScheduledTask(task)
	m.queueEventLocked("scheduled:run_start", map[string]any{"task": copyTask})
	if m.active == nil {
		m.active = make(map[string]scheduledTaskExecution)
	}
	done := make(chan struct{})
	m.active[id] = scheduledTaskExecution{workspace: task.Workspace, done: done}
	m.workers.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.workers.Done()
		defer func() {
			m.mu.Lock()
			if m.active[id].done == done {
				delete(m.active, id)
			}
			close(done)
			m.mu.Unlock()
			// Publish after cleanup so a synchronous event sink may close the
			// workspace without waiting for the worker publishing that event.
			m.flushEvents()
		}()
		m.run(copyTask)
	}()
	m.flushEvents()
}

func (m *scheduledTaskManager) safeTrigger(id string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			logBackgroundPanic("scheduler trigger", recovered, debug.Stack())
			m.finish(id, "failed", "", fmt.Sprintf("scheduler panic: %v", recovered))
		}
	}()
	m.trigger(id)
}

func (m *scheduledTaskManager) advanceNextRunLocked(task *ScheduledTask, now time.Time) {
	if schedule := m.schedules[task.ID]; schedule != nil {
		task.NextRunAt = schedule.Next(now).UnixMilli()
	} else {
		task.NextRunAt = 0
	}
}

func (m *scheduledTaskManager) run(task ScheduledTask) {
	defer func() { <-m.runSem }()
	finished := false
	defer func() {
		if recovered := recover(); recovered != nil {
			logBackgroundPanic("scheduled task", recovered, debug.Stack())
			if !finished {
				m.finish(task.ID, "failed", "", fmt.Sprintf("scheduled task panic: %v", recovered))
			}
		}
	}()

	timeout := time.Duration(task.TimeoutSeconds) * time.Second
	// Command tasks use the command runner's hard timeout. The outer context
	// only handles manual cancellation/shutdown so timeout is classified once.
	var ctx context.Context
	var cancel context.CancelFunc
	if strings.TrimSpace(task.Command) != "" {
		ctx, cancel = context.WithCancel(m.app.ctx)
	} else {
		ctx, cancel = context.WithTimeout(m.app.ctx, timeout)
	}
	defer cancel()
	m.mu.Lock()
	if m.tasks[task.ID] == nil {
		m.mu.Unlock()
		return
	}
	if m.stopped {
		m.mu.Unlock()
		m.finish(task.ID, "cancelled", "", "application is shutting down")
		return
	}
	m.cancels[task.ID] = cancel
	m.mu.Unlock()

	cfg := m.app.effectiveConfig(ConfigState{Workspace: task.Workspace})
	cfg.Workspace = task.Workspace
	// LLM 委托型任务用创建时记下的模型身份；身份已失效（预设被删）就报错收场，
	// 不静默退回"最近使用模型"——那会拿别的模型跑用户的任务。
	if task.Instruction != "" {
		expanded, ok := modelConfigForTask(cfg, task)
		if !ok {
			reason := "no model is configured; configure one and recreate the task"
			if label := modelIdentityModelID(task.Model); label != "" {
				reason = fmt.Sprintf("model %q is no longer configured; fix the model list and recreate the task", label)
			}
			m.finish(task.ID, "failed", "", reason)
			finished = true
			return
		}
		cfg = expanded
	}
	// 命令型任务：复用 command 工具的执行边界（AST 安全检查、工作区 cwd、
	// 有界输出），不占 LLM 委托槽、不产生任何模型步骤。
	if strings.TrimSpace(task.Command) != "" {
		m.runCommandTask(task, ctx, cfg, nil)
		finished = true
		return
	}

	if err := m.app.acquireSubagentSlot(ctx); err != nil {
		status, message := "failed", err.Error()
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			status, message = "timed_out", "timed out waiting for an execution slot"
		case errors.Is(err, context.Canceled):
			status = "cancelled"
		}
		m.finish(task.ID, status, "", message)
		finished = true
		return
	}
	// 槽位必须 defer 归还：上面的 recover defer 会吞掉 executeDelegate 的
	// panic 并直接 return，手工写在调用之后的 release 在 panic 路径上永不
	// 执行（与 app.go:2660 的 subagent 分支同形）,漏满槽位后
	// acquireSubagentSlot 会把所有委派阻塞到重启。
	result, runErr := func() (*AgentDelegateResult, error) {
		defer m.app.releaseSubagentSlot()
		return m.app.executeDelegate(ctx, cfg, "scheduled:"+task.ID, AgentDelegateRequest{
			Task:        "You are executing a scheduled task in isolated fresh context. The task persists across Ally restarts. Do not create, list, or delete scheduled tasks. Complete the instruction and finish with a concise report for the user.\n\n" + task.Instruction,
			description: "Scheduled: " + task.Name,
			MaxSteps:    task.MaxSteps,
			tools:       m.app.scheduledTaskTools(cfg),
		})
	}()
	if result != nil && result.AgentID != "" {
		m.app.subRunsMu.Lock()
		delete(m.app.subRuns, result.AgentID)
		m.app.subRunsMu.Unlock()
	}
	status := "completed"
	summary := ""
	errText := ""
	if result != nil {
		summary = tailString(strings.TrimSpace(result.Summary), scheduledTaskSummaryLimit)
		if result.Status != "" && result.Status != "completed" {
			status = result.Status
		}
		if result.StopReason == "step_limit" && status == "completed" {
			status = "timed_out"
			errText = "step budget exhausted; task completion is unknown"
		}
		if result.Error != "" {
			errText = result.Error
		}
	}
	if runErr != nil {
		status = "failed"
		errText = runErr.Error()
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		status = "timed_out"
		errText = fmt.Sprintf("execution exceeded %ds", task.TimeoutSeconds)
	} else if errors.Is(ctx.Err(), context.Canceled) && runErr != nil {
		status = "cancelled"
	}
	m.finish(task.ID, status, summary, tailString(errText, scheduledTaskErrorTextLimit))
	finished = true
}

// CommandTimeoutSeconds reports the command runner's effective limit without
// changing the persisted task budget.
func (task ScheduledTask) CommandTimeoutSeconds() int {
	if task.TimeoutSeconds <= 0 || task.TimeoutSeconds > scheduledCommandTimeoutSeconds {
		return scheduledCommandTimeoutSeconds
	}
	return task.TimeoutSeconds
}

// runCommandTask executes a command-mode scheduled task through the same
// boundary as the command tool (safety AST, workspace cwd, bounded output,
// process-tree kill on cancel) and maps the CommandResult onto the task's
// status/summary fields.
func (m *scheduledTaskManager) runCommandTask(task ScheduledTask, ctx context.Context, cfg ConfigState, timeoutC <-chan time.Time) {
	// Scheduled commands stop at this limit instead of becoming background services.
	timeout := task.CommandTimeoutSeconds()
	result, runErr := m.app.runCommandWithTimer(ctx, cfg, CommandRequest{
		Command: task.Command,
		Timeout: timeout,
	}, timeoutC)
	status := "completed"
	summary := ""
	errText := ""
	switch {
	case runErr != nil:
		status = "failed"
		errText = runErr.Error()
	case result.TimedOut:
		status = "timed_out"
		errText = fmt.Sprintf("command exceeded %ds", timeout)
	case result.Cancelled:
		status = "cancelled"
		errText = "command cancelled"
	case result.ExitCode != 0:
		status = "failed"
		errText = fmt.Sprintf("exit code %d", result.ExitCode)
	}
	// 摘要承载输出尾部（有界），任务中心预览直接看到命令实际打印的内容。
	if output := strings.TrimSpace(result.Output); output != "" {
		summary = tailString(output, scheduledTaskSummaryLimit)
	} else if status == "completed" {
		if dur := FormatDurationMS(result.DurationMS); dur != "" {
			summary = "exit 0 in " + dur
		}
	}
	m.finish(task.ID, status, summary, tailString(errText, scheduledTaskErrorTextLimit))
}

func (m *scheduledTaskManager) finish(id, status, summary, errText string) {
	m.mu.Lock()
	task := m.tasks[id]
	if task == nil {
		delete(m.cancels, id)
		m.mu.Unlock()
		return
	}
	delete(m.cancels, id)
	task.Running = false
	task.LastStatus = status
	task.LastSummary = summary
	task.LastError = errText
	task.RunCount++
	if status == "completed" {
		task.ConsecutiveFailures = 0
	} else {
		task.ConsecutiveFailures++
	}
	task.UpdatedAt = time.Now().UnixMilli()
	_ = m.persistLocked()
	copyTask := cloneScheduledTask(task)
	event := "scheduled:run_done"
	if status != "completed" {
		event = "scheduled:run_error"
	}
	m.queueEventLocked(event, map[string]any{"task": copyTask})
	workerOwned := m.active[id].done != nil
	m.mu.Unlock()
	if status == "failed" || status == "timed_out" {
		m.app.logAppError("scheduled task failed", "taskId", id, "status", status, "error", logHead(errText, 500))
	}
	if !workerOwned {
		m.flushEvents()
	}
}

// queueEventLocked records an event while the task mutation lock is held.
// flushEvents publishes this FIFO only after unlocking, so a create event can
// never arrive after a later delete even when the event sink calls back into app.
func (m *scheduledTaskManager) queueEventLocked(name string, payload map[string]any) {
	m.eventQueue = append(m.eventQueue, scheduledTaskEvent{name: name, payload: payload})
}

func (m *scheduledTaskManager) flushEvents() {
	m.eventMu.Lock()
	if m.flushing {
		m.eventMu.Unlock()
		return
	}
	m.flushing = true
	m.eventMu.Unlock()

	for {
		m.mu.Lock()
		if len(m.eventQueue) > 0 {
			event := m.eventQueue[0]
			m.eventQueue[0] = scheduledTaskEvent{}
			m.eventQueue = m.eventQueue[1:]
			if len(m.eventQueue) == 0 {
				m.eventQueue = nil
			}
			m.mu.Unlock()
			m.emit(event.name, event.payload)
			continue
		}
		m.mu.Unlock()

		// Recheck with both guards so a mutation queued between the empty check
		// and clearing flushing is either drained here or starts a new flusher.
		m.eventMu.Lock()
		m.mu.Lock()
		if len(m.eventQueue) == 0 {
			m.flushing = false
			m.mu.Unlock()
			m.eventMu.Unlock()
			return
		}
		m.mu.Unlock()
		m.eventMu.Unlock()
	}
}

func (m *scheduledTaskManager) emit(name string, payload map[string]any) {
	if m.events != nil {
		m.events.Emit(name, payload)
	}
}

func (m *scheduledTaskManager) persistLocked() error {
	// Keep pending one-shots, including tasks waiting for their directory
	// to return. Skipped/missed ones are retained only for their result.
	stored := make([]ScheduledTask, 0, len(m.tasks))
	for _, task := range m.tasks {
		if scheduledTaskEphemeral(task) {
			continue
		}
		if task.Schedule.Type == "once" && task.NextRunAt == 0 &&
			!terminalScheduledOneShot(task) && !scheduledTaskWorkspaceMissing(task) {
			continue
		}
		stored = append(stored, cloneScheduledTask(task))
	}
	sort.Slice(stored, func(i, j int) bool { return stored[i].ID < stored[j].ID })
	if m.app != nil && m.app.globalDB != nil {
		return globalTransaction(m.app.globalDB, func(tx *sqliteWriteTx) error { return replaceGlobalTasks(tx, stored) })
	}
	data, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return err
	}
	// 落盘走会话索引那条唯一收口（writeAtomicBytes → atomicReplaceFile）：临时
	// 文件 + 原子替换，中途崩溃最多留下一个临时文件，绝不会是半截 store；且
	// Windows 上目标被占用/只读时直接 rename 会失败，helper 会先把旧文件挪开再
	// 重试，而这里的调用点大多是 `_ =` 忽略返回值的后台状态更新。
	return writeAtomicBytes(m.path, data, 0o600)
}

func normalizeScheduledTask(task *ScheduledTask, now time.Time) error {
	task.ID = strings.TrimSpace(task.ID)
	task.Name = strings.TrimSpace(task.Name)
	task.Instruction = strings.TrimSpace(task.Instruction)
	task.Command = strings.TrimSpace(task.Command)
	task.Workspace = pathutil.NormalizeWorkspacePath(task.Workspace)
	// 模型身份字段去空格；空 model id 视为没记。
	if task.Model != nil {
		identity := ModelIdentity{ProviderName: strings.TrimSpace(task.Model.ProviderName), Model: strings.TrimSpace(task.Model.Model), OAuthAccountID: strings.TrimSpace(task.Model.OAuthAccountID), BaseURL: normalizeIdentityBaseURL(task.Model.BaseURL)}
		if identity.Model == "" {
			task.Model = nil
		} else {
			task.Model = &identity
		}
	}
	if task.ID == "" {
		return errors.New("task id is required")
	}

	steps, err := scheduler.ValidateSteps(task.MaxSteps)
	if err != nil {
		return err
	}
	task.MaxSteps = steps

	timeout, err := scheduler.ValidateTimeout(task.TimeoutSeconds)
	if err != nil {
		return err
	}
	task.TimeoutSeconds = timeout

	// Normalize and validate the schedule via the pure scheduler package.
	sched := scheduler.Schedule{
		Type:  task.Schedule.Type,
		At:    task.Schedule.At,
		Every: task.Schedule.Every,
		Cron:  task.Schedule.Cron,
	}
	scheduler.NormalizeSchedule(&sched)
	if err := scheduler.ValidateSchedule(sched); err != nil {
		return err
	}
	// Write the normalized values back so persistence and downstream code
	// see the trimmed/lowercased form.
	task.Schedule.Type = sched.Type
	task.Schedule.At = sched.At
	task.Schedule.Every = sched.Every
	task.Schedule.Cron = sched.Cron

	if task.CreatedAt == 0 {
		task.CreatedAt = now.UnixMilli()
	}
	if task.UpdatedAt == 0 {
		task.UpdatedAt = task.CreatedAt
	}
	return nil
}

func scheduledTaskToolView(task *ScheduledTask) ScheduledTaskToolView {
	return ScheduledTaskToolView{
		ID: task.ID, Name: task.Name, Instruction: task.Instruction, Command: task.Command,
		Workspace: task.Workspace, Schedule: task.Schedule,
		MaxSteps: task.MaxSteps, TimeoutSeconds: task.TimeoutSeconds,
		NextRunAt: task.NextRunAt, LastRunAt: task.LastRunAt, LastStatus: task.LastStatus,
		RunCount: task.RunCount, Running: task.Running,
	}
}

func cloneScheduledTask(task *ScheduledTask) ScheduledTask {
	if task == nil {
		return ScheduledTask{}
	}
	copyTask := *task
	if task.Model != nil {
		identity := *task.Model
		copyTask.Model = &identity
	}
	return copyTask
}

// modelIdentityModelID 取身份里的 model id（无身份时空串），只用于报错文案。
func modelIdentityModelID(id *ModelIdentity) string {
	if id == nil {
		return ""
	}
	return strings.TrimSpace(id.Model)
}

// New tasks pin the preset across edits. Older tasks have only a model
// identity, or no selection at all if created before model pinning.
func modelConfigForTask(cfg ConfigState, task ScheduledTask) (ConfigState, bool) {
	var index int
	switch {
	case task.ModelID != "":
		index = presetIndex(cfg.Models, task.ModelID)
	case task.Model != nil && strings.TrimSpace(task.Model.Model) != "":
		index = storedModelIndex(cfg.Models, *task.Model)
	default:
		return cfg, strings.TrimSpace(cfg.Model) != ""
	}
	if index < 0 {
		return cfg, false
	}
	stripModelFields(&cfg)
	applyModelEntry(&cfg, cfg.Models[index])
	return cfg, true
}

func (a *App) scheduledTaskTools(cfg ConfigState) []openai.Tool {
	all := a.buildToolsForConfig(cfg)
	filtered := make([]openai.Tool, 0, len(all))
	for _, tool := range all {
		if tool.Function != nil {
			switch tool.Function.Name {
			case "scheduled_task", "ask", "subagent":
				// A scheduled worker cannot relay questions or delegate work.
				continue
			}
		}
		filtered = append(filtered, tool)
	}
	return filtered
}
