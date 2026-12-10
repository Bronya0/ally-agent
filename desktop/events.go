// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// dispatchEvent is called from the backend run loop. Payload maps are
// serialized before queueing because the backend may reuse them after Emit
// returns.
func (a *desktop) dispatchEvent(name string, payload any) {
	payload = toolEventForDisplay(name, payload)
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	if a.win == nil {
		return
	}
	a.win.Update(func() {
		var p map[string]any
		_ = json.Unmarshal(data, &p)
		a.applyEvent(name, p)
	})
}

// streamAccumulator grows the text of the transcript row that is streaming. Its
// string goes to the row without a copy, so a delta costs amortized O(1) bytes
// instead of copying the whole answer.
type streamAccumulator struct {
	row  int
	text strings.Builder
}

// appendStreamChunk returns before+delta through the streaming row's builder. It
// rebuilds that builder whenever the row no longer holds what the builder has (a
// reloaded transcript, a compaction preview, another row streaming), so the row
// stays the only source of truth for the text.
func appendStreamChunk(st *chatUI, row int, before, delta string) string {
	acc := st.Stream
	if acc == nil || acc.row != row || acc.text.String() != before {
		acc = &streamAccumulator{row: row}
		acc.text.WriteString(before)
		st.Stream = acc
	}
	acc.text.WriteString(delta)
	return acc.text.String()
}

// A history rewrite can retire the row while a run is still executing tools.
// Drop the accumulator then, rather than retaining that old answer until done.
func releaseStaleStream(t *conversation) {
	if t.UI == nil || t.UI.Stream == nil {
		return
	}
	acc := t.UI.Stream
	if acc.row < 0 || acc.row >= len(t.Messages) || str(t.Messages[acc.row], "content") != acc.text.String() {
		t.UI.Stream = nil
	}
}

func (a *desktop) applyEvent(name string, p map[string]any) {
	if a.closing && name != "service:update" {
		return
	}
	a.notifyRunCompletion(name, p)
	a.updatePetForEvent(name, p)

	switch name {
	case "service:update":
		a.applyServiceUpdate(p)
		return
	case "mcp:status":
		a.applyMCPStatus(p)
	case "config:warning":
		if msg := str(p, "message"); msg != "" {
			a.notify(msg)
		}
	case "plan:update":
		a.applyPlanUpdate(p)
	case "tokens:update":
		a.applyTokenUsage(p)
	case "ssh:clusters-changed":
		a.refreshSSH()
	case "git:changed":
		if t := a.current(); t != nil && strings.EqualFold(str(p, "workspace"), t.Workspace) {
			a.refreshGit(t)
		}
	case "scheduled:update", "scheduled:run_start", "scheduled:run_done", "scheduled:run_error":
		a.applyScheduledUpdate(p)
		return
	case "update:progress", "update:ready", "update:error", "update:applied", "update:cancelled":
		a.applyUpdateEvent(name, p)
		return
	}

	if strings.HasPrefix(name, "sub:") {
		a.applySubagentEvent(name, p)
		return
	}

	var t *conversation
	for _, tab := range a.tabs {
		if tab.ID == str(p, "sessionId") {
			t = tab
			break
		}
	}
	if t == nil {
		// No tab for this session: it runs in the background, so there is no
		// surface for its progress and nothing to report.
		return
	}
	defer t.publishChatRows()
	defer t.publishActivity()
	if name == "run:context" {
		a.refreshSessionFooter(t)
		return
	}
	ui := t.uiState()
	// A retry notice is about the attempt that just failed; it stays up only while
	// the run waits for the next one. Every other event that reaches this tab
	// means the run already moved past that failure, so the notice is dropped
	// here, once, instead of in a list of "progress" events: such a list has to be
	// kept in sync by hand, and whatever is missing (ask:ready, a compaction…)
	// leaves "重试中 1/6" on screen until the whole run ends. The one exception
	// below both re-arms it and is the only writer of this field.
	if name != "run:retry" {
		ui.Retry = nil
	}

	switch name {
	case "run:start":
		t.trayOutcome = ""
		wasStarting := t.Busy
		if !wasStarting {
			defer a.refreshNativeTray()
		}
		t.RunID = str(p, "runId")
		a.setConversationBusy(t, true)
		t.Status = locales.Text("正在连接模型…")
		if t.CancelRequested && t.RunID != "" {
			id := t.RunID
			t.CancelRequested = false
			a.job(func() error { return a.core.CancelRun(id) })
			t.Status = ""
		}
		ui.ThinkingBytes = 0
		// send already requested the end. Preserve any manual scroll made
		// before this asynchronous acknowledgement reached the window.
		if !wasStarting {
			followLatest(t)
		}
		ui.CompactNote = ""
	case "run:attachment":
		a.recordAttachmentReference(t, p)
	case "run:image":
		ui.ThinkingBytes = 0
		a.recordGeneratedImage(t, p)
	case "run:stream", "run:delta":
		content := str(p, "content")
		if content != "" {
			invalidateChatSearchTail(t)
			ui.ThinkingBytes = 0
			n := len(t.Messages)
			// A summary that replaced the transcript is not this run's answer: the
			// next delta opens a fresh row instead of growing the summary.
			if n == 0 || str(t.Messages[n-1], "role") != "assistant" || str(t.Messages[n-1], "toolCallId") != "" || boolOf(t.Messages[n-1], transcriptSummaryFlag) {
				t.finishChatBody()
				t.Messages = append(t.Messages, map[string]any{"role": "assistant", "content": ""})
			}
			m := t.Messages[len(t.Messages)-1]
			// Appending through the row's own builder keeps a long answer from
			// being copied again on every delta.
			before := str(m, "content")
			m["content"] = appendStreamChunk(ui, len(t.Messages)-1, before, content)
			t.publishChatBody(len(t.Messages)-1, false)
			if before == "" {
				// A row that starts drawing may open a history block: the cached
				// block starts have to know without the transcript growing.
				t.markHistoryAt(len(t.Messages) - 1)
			}
			t.Status = locales.Text("正在回复…")
		} else if n := int(num(p, "reasoningLen")); n > 0 {
			ui.ThinkingBytes += n
			t.Status = locales.Text("正在思考…")
		}
	case "tool:start", "tool:update", "tool:result", "tool:error":
		if name == "tool:start" {
			t.finishChatBody()
		}
		a.applyToolEvent(t, name, p)
	case "tool:trimmed":
		a.applyToolTrimmed(t, p)
	case "ask:ready":
		ui.ThinkingBytes = 0
		var questions []backend.AskQuestion
		b, _ := json.Marshal(p["questions"])
		if id := str(p, "askId"); id != "" && json.Unmarshal(b, &questions) == nil && len(questions) > 0 {
			t.askValue().Set(newAskForm(id, str(p, "toolCallId"), questions))
			t.Status = locales.Text("等待你的回答")
		}
	case "ask:closed":
		if t.ask != nil {
			if ask := t.ask.Peek(); ask != nil && ask.id == str(p, "askId") {
				t.ask.Set(nil)
			}
		}
	case "run:retry":
		ui.ThinkingBytes = 0
		ui.Retry = &retryInfo{
			Attempt:     int(num(p, "attempt")),
			MaxAttempts: int(num(p, "maxAttempts")),
			Error:       str(p, "error"),
			HTTPStatus:  int(num(p, "httpStatus")),
			KeyIndex:    int(num(p, "keyIndex")),
			TotalKeys:   int(num(p, "totalKeys")),
		}
		if ui.Retry.Error == "" {
			ui.Retry.Error = str(p, "reason")
		}
		t.Status = fmt.Sprintf(locales.Text("请求重试中（%d/%d）…"), ui.Retry.Attempt, ui.Retry.MaxAttempts)
	case "run:mcp-wait":
		var names []string
		for _, item := range list(p, "servers") {
			if m, ok := item.(map[string]any); ok {
				if n := str(m, "name"); n != "" {
					names = append(names, n)
				}
			} else if s, ok := item.(string); ok {
				names = append(names, s)
			}
		}
		if len(names) > 0 {
			t.Status = locales.Text("正在等待 MCP：") + strings.Join(names, "、")
		} else {
			t.Status = locales.Text("正在等待 MCP…")
		}
	case "run:compact":
		// The automatic path announces its summary request before running it: this
		// is a start, not a result. The result arrives as run:compacted.
		ui.ThinkingBytes = 0
		ui.CompactBusy = true
		ui.CompactThinking = 0
		ui.CompactNote = compactStartNote(p)
		t.Status = ui.CompactNote
	case "compact:start":
		ui.ThinkingBytes = 0
		ui.CompactBusy = true
		ui.CompactThinking = 0
		ui.CompactNote = compactStartNote(p)
		t.Status = ui.CompactNote
		// A previous compaction that never closed must not leave its half-written
		// summary in front of the new one.
		dropCompactPreview(t)
	case "compact:delta":
		// The summary streams like a normal answer, so the user watches it being
		// written instead of a frozen timer.
		a.compactDelta(t, str(p, "content"), int(num(p, "reasoningLen")))
	case "compact:done":
		ui.CompactBusy = false
		ui.CompactThinking = 0
		ui.CompactNote = ""
		if ok, _ := p["ok"].(bool); !ok {
			// A failed or cancelled compaction must not leave its half-written
			// summary in the transcript as if it had been applied.
			dropCompactPreview(t)
		}
	case "run:compacted":
		ui.ThinkingBytes = 0
		ui.CompactBusy = false
		ui.CompactThinking = 0
		ui.CompactNote = ""
		if msg := str(p, "error"); msg != "" {
			if t == a.current() {
				a.notify(locales.Text("上下文压缩失败：") + msg)
			}
			a.refreshSessionFooter(t)
			return
		}
		// The backend already replaced or trimmed the history: mirror that here,
		// otherwise the transcript keeps showing a conversation the next request
		// is no longer built from.
		a.applyCompactionResult(t, p)
		a.persist(t)
		a.refreshSessionFooter(t)
		if t == a.current() {
			a.notify(compactionToast(p))
		}
	case "run:inject":
		ui.ThinkingBytes = 0
		t.Status = locales.Text("已注入新消息，继续执行…")
	case "run:done", "run:error":
		defer a.refreshNativeTray()
		t.trayOutcome = str(p, "status")
		if t.trayOutcome == "" {
			if name == "run:done" {
				t.trayOutcome = "done"
			} else {
				t.trayOutcome = "error"
			}
		}
		t.toolRev++
		ui.ThinkingBytes = 0
		setPlanCollapsed(ui, true)
		settleRunningToolMessages(t, str(p, "status"), str(p, "error"))
		a.setConversationBusy(t, false)
		t.RunID = ""
		t.CancelRequested = false
		if t.ask != nil {
			t.ask.Set(nil)
		}
		ui.CompactBusy = false
		// Release the streaming builder: its buffer aliases the row's content, so
		// keeping it would hold one extra copy of the whole answer per tab.
		t.finishChatBody()
		ui.Stream = nil
		if name == "run:done" {
			t.Status = locales.Text("任务完成")
		} else {
			msg := str(p, "error")
			if msg == "" {
				msg = locales.Text("运行失败")
			}
			applyRunFailure(t, msg, str(p, "status"))
		}
		idx := lastContentIndex(t.Messages)
		if idx >= 0 {
			stat := &roundStat{
				DurationMS:      int64(num(p, "durationMs")),
				ModelDurationMS: int64(num(p, "modelDurationMs")),
				InputTokens:     int(num(p, "inputTokens")),
				OutputTokens:    int(num(p, "outputTokens")),
				CacheHit:        int(num(p, "cacheHit")),
				CacheMiss:       int(num(p, "cacheMiss")),
				Done:            true,
			}
			ui.Round[idx] = stat
			ui.roundVersion++
			if m := t.Messages[idx]; name == "run:done" {
				m["roundDoneAt"] = time.Now().UnixMilli()
				m["roundStats"] = map[string]any{"durationMs": stat.DurationMS, "modelDurationMs": stat.ModelDurationMS, "inputTokens": stat.InputTokens, "outputTokens": stat.OutputTokens, "cacheHit": stat.CacheHit, "cacheMiss": stat.CacheMiss}
			}
		}
		a.persist(t)
		a.refreshSessionFooter(t)
		if t == a.current() {
			a.refreshFiles()
			a.refreshGit(t)
		}
	}
}

func settleRunningToolMessages(t *conversation, status, reason string) {
	for index, call := range t.Messages {
		if str(call, "role") != "tool_call" || toolState(call) != "running" {
			continue
		}
		before := groupItem(call)
		if readGrepGroupName(call) == "remote_run_command" && sshCommandAwaitingArgs(call) {
			delete(call, "argsStreaming")
			t.markHistoryAt(index)
		}
		call["status"], call["toolState"] = "success", "tool:result"
		if status == "error" || status == "cancelled" {
			call["status"], call["error"] = status, reason
		}
		recordToolGroupChange(t, index, before, call)
		t.refreshTranscriptTool(index, -1)
	}
}

func applyRunFailure(t *conversation, msg, status string) {
	if status == "cancelled" {
		t.Status = ""
		return
	}
	t.Status = msg
	if hasErrorTail(t.Messages, msg) {
		return
	}
	invalidateChatSearch(t)
	t.Messages = append(t.Messages, map[string]any{"role": "assistant", "content": msg, "error": true, "status": status})
}

func hasErrorTail(messages []map[string]any, msg string) bool {
	if len(messages) == 0 {
		return false
	}
	last := messages[len(messages)-1]
	return str(last, "role") == "assistant" && str(last, "content") == msg && last["error"] != nil
}

func lastContentIndex(messages []map[string]any) int {
	for i := len(messages) - 1; i >= 0; i-- {
		role := str(messages[i], "role")
		if role == "assistant" || role == "user" {
			return i
		}
	}
	return -1
}

func (a *desktop) applyToolTrimmed(t *conversation, p map[string]any) {
	items, _ := p["trims"].([]any)
	changed := false
	for _, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := str(entry, "toolCallId")
		reason := str(entry, "reason")
		if id == "" || reason == "" {
			continue
		}
		index := t.toolCallIndex(id)
		if index < 0 {
			continue
		}
		m := t.Messages[index]
		before := groupItem(m)
		m["trimmedReason"] = reason
		m["body"] = ""
		t.toolRev++
		recordToolGroupChange(t, index, before, m)
		t.markHistoryAt(index)
		t.refreshTranscriptTool(index, -1)
		changed = true
	}
	if changed {
		// The cleared results are no longer in the next request: move the meter
		// with them instead of waiting for the run to end.
		a.refreshSessionFooter(t)
	}
}

func (a *desktop) applyToolEvent(t *conversation, name string, p map[string]any) {
	t.toolRev++
	id := str(p, "toolCallId")
	var m map[string]any
	index := t.toolCallIndex(id)
	if index >= 0 {
		m = t.Messages[index]
	}
	if name == "tool:update" && m != nil && (str(m, "status") == "success" || str(m, "status") == "error") {
		return // a delayed progress event must not overwrite completed arguments/results
	}
	previousOwner := t.mountedToolOwner(index)
	beforeGroup := groupItem(m)
	if m == nil {
		invalidateChatSearchToolAppend(t)
		m = map[string]any{"role": "tool_call", "toolCallId": id}
		t.Messages = append(t.Messages, m)
		index = len(t.Messages) - 1
	}
	// Tool kind, SSH target and sub-agent identity can arrive after the
	// transcript has already decided which rows open a block.
	beforeKind := readGrepGroupName(m)
	beforeAlias := ""
	beforeAwaitingSSHArgs := false
	if beforeKind == "remote_run_command" {
		beforeAlias = sshCommandAlias(m)
		beforeAwaitingSSHArgs = sshCommandAwaitingArgs(m)
	}
	beforeAgent := ""
	if beforeKind == "subagent" {
		beforeAgent = str(toolResult(m), "agentId")
	}
	defer func() {
		recordToolGroupChange(t, index, beforeGroup, m)
		afterKind := readGrepGroupName(m)
		if beforeKind != afterKind ||
			(afterKind == "subagent" && beforeAgent != str(toolResult(m), "agentId")) ||
			(afterKind == "remote_run_command" && (beforeAlias != sshCommandAlias(m) || beforeAwaitingSSHArgs != sshCommandAwaitingArgs(m))) {
			t.markHistoryAt(index)
		}
		t.refreshTranscriptTool(index, previousOwner)
	}()
	for _, k := range []string{"name", "args", "result", "error", "errorCode", "outcome", "durationMs", "mcpServer", "mcpTool", "purposeField", "argsStreaming"} {
		if v, ok := p[k]; ok {
			if k == "args" {
				delete(m, "createPreviewTrimmed")
				delete(m, "createPreviewStartLine")
			}
			m[k] = v
		}
	}
	t.uiState().ThinkingBytes = 0
	m["toolState"] = name
	if name == "tool:result" || name == "tool:error" {
		if started, ok := m["startedAt"].(time.Time); ok && num(m, "durationMs") == 0 {
			m["durationMs"] = time.Since(started).Milliseconds()
		}
	}
	if name == "tool:result" {
		delete(m, "argsStreaming")
		m["status"] = "success"
		m["body"] = p["result"]
	}
	if name == "tool:error" {
		delete(m, "argsStreaming")
		delete(m, "result")
		m["status"] = "error"
		m["body"] = p["error"]
	}
	if name == "tool:start" {
		m["startedAt"] = time.Now()
		m["status"] = "running"
	}
	if name == "tool:update" && m["status"] != "success" && m["status"] != "error" {
		m["status"] = "running"
	}
	normalizeToolMessage(m)
	if name == "tool:result" || name == "tool:error" {
		m["status"] = toolState(m)
	}
	if name == "tool:result" {
		a.attachToolImage(t, m)
	}
	if !retainMCPDisplaySummary(m) && !isMCPDisplayTool(m) {
		retainLocalCommandSummary(m)
		retainReadDisplaySummary(m)
	}
	retainCreateDisplayPreview(m)
	if toolKind(str(m, "name")) == "command" && (name == "tool:result" || name == "tool:error") {
		key := str(m, "toolCallId")
		if t.uiState().ToolOpen[key] {
			a.loadCommandDetail(t, index, key)
		}
	}
	toolName := str(p, "name")
	if toolName != "" {
		t.Status = locales.Text("正在使用 ") + toolName
	}
	if name == "tool:result" || name == "tool:error" {
		if id != "" && t.ask != nil {
			if ask := t.ask.Peek(); ask != nil && ask.callID == id {
				t.ask.Set(nil)
			}
		}
		// A tool result is the biggest single jump in what the next request will
		// carry: refresh the context meter here, not at the end of the run.
		a.refreshSessionFooter(t)
	}
}

func (a *desktop) applyPlanUpdate(p map[string]any) {
	sid := str(p, "sessionId")
	if sid == "" {
		return
	}
	raw, _ := json.Marshal(p["plan"])
	var steps []backend.PlanStep
	if json.Unmarshal(raw, &steps) != nil {
		return
	}
	if a.plans == nil {
		a.plans = map[string][]backend.PlanStep{}
	}
	if a.planRev == nil {
		a.planRev = map[string]int64{}
	}
	a.plans[sid] = steps
	complete := len(steps) > 0
	for _, step := range steps {
		if step.Status != "done" && step.Status != "completed" {
			complete = false
		}
	}
	for _, t := range a.tabs {
		if t.ID == sid {
			setPlanCollapsed(t.uiState(), complete)
		}
	}
	a.planRev[sid] = int64(num(p, "revision"))
	for _, t := range a.tabs {
		if t.ID == sid && t.UI != nil && t.UI.plan != nil {
			t.UI.plan.Update(func(n int64) int64 { return n + 1 })
		}
	}
}

func (a *desktop) applyTokenUsage(p map[string]any) {
	if a.current() == nil {
		return
	}
	workspace := str(p, "workspace")
	if !sameWorkspace(workspace, a.current().Workspace) {
		return
	}
	a.current().uiState().Usage = backend.WorkspaceTokenUsage{
		InputTokens:  int(num(p, "inputTokens")),
		OutputTokens: int(num(p, "outputTokens")),
	}
	a.current().publishFooter()
}

func sameWorkspace(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func (a *desktop) applyServiceUpdate(p map[string]any) {
	b, _ := json.Marshal(p["service"])
	var service backend.ServiceInfo
	if json.Unmarshal(b, &service) != nil || service.ID == "" {
		return
	}
	a.applyServiceInfo(service)
}

func (a *desktop) applyServiceInfo(service backend.ServiceInfo) {
	defer a.publishTaskViews()
	a.services = upsertServiceInfo(a.services, service)
	if a.tasksF.Loading {
		if a.tasksF.ServiceChanges == nil {
			a.tasksF.ServiceChanges = make(map[string]backend.ServiceInfo)
		}
		a.tasksF.ServiceChanges[service.ID] = service
	}
	if a.tasksF.LogService == service.ID && a.tasksF.LogOpen {
		defer a.touchUI("task-log")
		a.tasksF.LogMeta = serviceMeta(service)
		if a.tasksF.LogComplete {
			// Event snapshots are only a short tail; do not discard a fetched log.
			return
		}
		// A running service appends: keep the dialog on the newest line unless
		// the reader scrolled up from it.
		atEnd := a.serviceLogAtEnd()
		a.tasksF.LogBody = service.OutputTail
		if atEnd {
			a.followServiceLog()
		}
	}
}

func upsertServiceInfo(services []backend.ServiceInfo, service backend.ServiceInfo) []backend.ServiceInfo {
	for i := range services {
		if services[i].ID == service.ID {
			services[i] = service
			return services
		}
	}
	return append([]backend.ServiceInfo{service}, services...)
}

func (a *desktop) applyMCPStatus(p map[string]any) {
	defer a.touchUI("mcp-content")
	b, _ := json.Marshal(p["servers"])
	var servers []map[string]any
	_ = json.Unmarshal(b, &servers)
	a.setMCPServers(servers)
	a.refreshMCPInventory()
}

func (a *desktop) applyScheduledUpdate(p map[string]any) {
	defer a.publishTaskViews()
	if id := str(p, "deleted"); id != "" {
		a.tasks = removeScheduledTask(a.tasks, id)
		delete(a.tasksF.InstructionOpen, id)
		if a.tasksF.Loading {
			if a.tasksF.ScheduledChanges == nil {
				a.tasksF.ScheduledChanges = make(map[string]scheduledTaskChange)
			}
			a.tasksF.ScheduledChanges[id] = scheduledTaskChange{deleted: true}
		}
		return
	}
	raw, ok := p["task"]
	if !ok {
		return
	}
	b, _ := json.Marshal(raw)
	var task backend.ScheduledTask
	if json.Unmarshal(b, &task) != nil || task.ID == "" {
		return
	}
	a.tasks = upsertScheduledTask(a.tasks, task)
	if a.tasksF.Loading {
		if a.tasksF.ScheduledChanges == nil {
			a.tasksF.ScheduledChanges = make(map[string]scheduledTaskChange)
		}
		a.tasksF.ScheduledChanges[task.ID] = scheduledTaskChange{task: task}
	}
}

func upsertScheduledTask(tasks []backend.ScheduledTask, task backend.ScheduledTask) []backend.ScheduledTask {
	for i := range tasks {
		if tasks[i].ID == task.ID {
			tasks[i] = task
			return tasks
		}
	}
	return append(tasks, task)
}

func removeScheduledTask(tasks []backend.ScheduledTask, id string) []backend.ScheduledTask {
	for i := range tasks {
		if tasks[i].ID == id {
			return slices.Delete(tasks, i, i+1)
		}
	}
	return tasks
}

func (a *desktop) applySubagentEvent(name string, p map[string]any) {
	sid := str(p, "sessionId")
	var t *conversation
	for _, tab := range a.tabs {
		if tab.ID == sid {
			t = tab
			break
		}
	}
	if t == nil {
		return
	}
	id := str(p, "id")
	if id == "" {
		return
	}
	// A sub-agent row is a message so it keeps its chronological place among
	// the parent's tool cards; the event stream keeps that row up to date.
	index := t.subagentIndex(id)
	var row map[string]any
	if index >= 0 {
		row = t.Messages[index]
	}
	previousOwner := t.mountedToolOwner(index)
	defer func() { t.refreshTranscriptTool(index, previousOwner) }()
	if name == "sub:blackboard" {
		if row != nil {
			applySubagentBlackboard(row, p)
		}
		return
	}
	if row == nil {
		invalidateChatSearch(t)
		row = map[string]any{"role": "subagent", "subId": id, "parentToolCallId": str(p, "toolCallId")}
		t.Messages = append(t.Messages, row)
		index = len(t.Messages) - 1
	}
	if _, hasCounts := p["blackboardSent"]; hasCounts {
		applySubagentBlackboard(row, p)
	}
	// "error" is deliberately absent: a sub:tool:error carries the failing
	// tool's message, and copying it here marked the whole run failed while it
	// was still working. Terminal events set the row's error explicitly below.
	for _, k := range []string{"description", "profile", "status", "maxSteps", "startTime", "stopReason", "summary", "step", "model", "providerName", "reasoningEffort", "independentModel"} {
		if v, ok := p[k]; ok {
			row[k] = v
		}
	}
	for _, k := range []string{"inputTokens", "outputTokens", "totalTokens", "contextTokens", "cacheHitTokens", "cacheMissTokens", "durationMs"} {
		if v, ok := p[k]; ok {
			row[k] = v
		}
	}
	if role := str(p, "role"); role != "" {
		row["subagentRole"] = role
	}
	if step := num(p, "step"); step > 0 {
		row["steps"] = step
	}
	switch name {
	case "sub:spawn":
		row["status"] = "running"
	case "sub:compact":
		row["compacting"] = true
	case "sub:compacted":
		delete(row, "compacting")
	case "sub:done":
		delete(row, "compacting")
		row["status"] = "success"
		if stop := str(p, "stopReason"); strings.Contains(strings.ToLower(stop), "limit") {
			row["status"] = "partial"
		}
		// Only a terminal event may put an error on the row; a clean finish also
		// clears anything an older event left behind.
		if e := str(p, "error"); e != "" {
			row["error"] = e
		} else {
			delete(row, "error")
		}
	case "sub:error":
		delete(row, "compacting")
		row["status"] = "error"
		if e := str(p, "error"); e != "" {
			row["error"] = e
		}
	case "sub:tool:start", "sub:tool:result", "sub:tool:error":
		if name == "sub:tool:start" {
			latest := describeTool(str(p, "name")).label
			if purpose := str(p, "purpose"); purpose != "" {
				latest += " · " + purpose
			}
			row["latestTool"] = latest
		}
		tools, _ := row["toolCalls"].([]any)
		var entry map[string]any
		for _, raw := range tools {
			if item, ok := raw.(map[string]any); ok && str(item, "toolCallId") == str(p, "toolCallId") {
				entry = item
				break
			}
		}
		if entry == nil {
			entry = map[string]any{"toolCallId": str(p, "toolCallId")}
			tools = append(tools, entry)
		}
		for _, field := range []string{"name", "args", "summary", "error", "errorCode", "durationMs", "purposeField", "outcome"} {
			if v, ok := p[field]; ok {
				entry[field] = v
			}
		}
		entry["state"] = name
		entry["toolState"] = strings.TrimPrefix(name, "sub:")
		entry["status"] = toolState(entry)
		row["toolCalls"] = tools
	}
	if (name == "sub:done" || name == "sub:error") && a.core != nil && a.win != nil {
		// The backend keeps the full report; pull it once so the expanded card
		// can show it.
		backend.GoSafe("subagent run refresh", func() {
			runs := a.core.GetSubagents()
			a.win.Update(func() {
				if !a.hasSubagentConversation(t, sid) {
					return
				}
				for _, run := range runs {
					if run == nil || run.SessionID != sid {
						continue
					}
					if i := t.subagentIndex(run.ID); i >= 0 {
						msg := t.Messages[i]
						msg["steps"] = run.Steps
						msg["summary"] = run.Summary
						msg["error"] = run.Error
						msg["stopReason"] = run.StopReason
						msg["inputTokens"] = run.InputTokens
						msg["outputTokens"] = run.OutputTokens
						msg["contextTokens"] = run.ContextTokens
						msg["cacheHitTokens"] = run.CacheHitTokens
						msg["cacheMissTokens"] = run.CacheMissTokens
						msg["status"] = strings.ToLower(run.Status)
						mergeSubagentBlackboardRun(msg, run)
					}
				}
			})
		})
	}
}

func (a *desktop) refreshSessionFooter(t *conversation) {
	if t == nil || a.core == nil || a.win == nil {
		// No backend to ask: headless fixtures and the window's first frames.
		return
	}
	ui := t.uiState()
	if ui.FooterBusy {
		// A compaction lands while the previous poll is still in flight, and that
		// poll answers for the history it started on. Dropping the request here is
		// what leaves the footer frozen at the pre-compaction number until some
		// later run happens to refresh it, so keep it and rerun once it finishes.
		ui.FooterPending = true
		return
	}
	ui.FooterBusy = true
	sid, workspace := t.ID, t.Workspace
	backend.GoSafe("session footer refresh", func() {
		breakdown := a.core.GetContextBreakdown(sid, workspace)
		usage := a.core.GetWorkspaceTokenUsage(workspace)
		a.win.Update(func() {
			ui.FooterBusy = false
			ui.FooterLoaded = true
			ui.Breakdown = breakdown
			ui.Usage = usage
			defer t.publishFooter()
			if breakdown.Total > 0 {
				t.ContextTokens = breakdown.Total
			}
			if ui.FooterPending {
				ui.FooterPending = false
				a.refreshSessionFooter(t)
			}
		})
	}, func() {
		a.win.Update(func() { ui.FooterBusy = false })
	})
}

func (a *desktop) refreshGit(t *conversation) {
	if t == nil || t.Workspace == "" || a.core == nil || a.win == nil {
		return
	}
	workspace := t.Workspace
	ui := t.uiState()
	backend.GoSafe("git status refresh", func() {
		status := a.core.GetGitStatus(workspace)
		a.win.Update(func() {
			if !sameWorkspace(t.Workspace, workspace) {
				return
			}
			ui.Git = status
			ui.GitLoaded = true
			t.publishFooter()
		})
	})
}

func (a *desktop) applyUpdateEvent(name string, p map[string]any) {
	defer a.touchUI("update-dialog")
	if version := str(p, "version"); version != "" && a.upd.Tag != "" && version != a.upd.Tag {
		return
	}
	switch name {
	case "update:progress":
		if a.upd.Cancelling || a.upd.Applied {
			return
		}
		a.upd.Progress = num(p, "percent")
		a.upd.BytesNow, a.upd.BytesTotal = int64(num(p, "bytesDownloaded")), int64(num(p, "bytesTotal"))
		if a.upd.State == "downloading" && str(p, "stage") == "extract" {
			a.upd.State = "extracting"
		}
	case "update:ready":
		if a.upd.Cancelling {
			return
		}
		a.upd.State = "ready"
		a.upd.Tag = str(p, "version")
		if a.upd.Tag == "" {
			a.upd.Tag = str(p, "tag")
		}
		a.upd.Progress = 100
		a.setSurface(&a.upd.Open, true)
		a.touchUI("update-dialog")
	case "update:error":
		// The worker owns Busy until its final callback, preventing an old
		// error/cancellation from racing with the next download.
		a.upd.State, a.upd.Error = "error", str(p, "error")
		if !a.upd.Silent {
			a.setSurface(&a.upd.Open, true)
			a.touchUI("update-dialog")
		}
	case "update:applied":
		// ApplyUpdate's completion callback owns saving and then quitting.
	case "update:cancelled":
		a.upd.State = "idle"
	}
}

func (a *desktop) refreshSSH(manual ...bool) {
	if a.closing || a.core == nil || a.win == nil {
		return
	}
	a.sshRefreshSeq++
	seq, tail := a.sshRefreshSeq, a.sshAuthTail
	workspaces := map[string]bool{}
	for workspace := range a.sshAllowed {
		workspaces[workspace] = true
	}
	for _, tab := range a.tabs {
		workspaces[tab.Workspace] = true
	}
	if a.sshF.AuthOpen {
		workspaces[a.sshF.AuthWorkspace] = true
	}
	backend.GoSafe("ssh servers refresh", func() {
		if tail != nil {
			<-tail
		}
		servers := a.core.ListAllSSHServers()
		allowed := make(map[string][]string, len(workspaces))
		for workspace := range workspaces {
			allowed[workspace] = a.core.GetWorkspaceAllowedServers(workspace)
		}
		a.win.Update(func() {
			if a.closing || seq != a.sshRefreshSeq {
				return
			}
			a.publishSSHState(servers, allowed)
			if len(manual) > 0 && manual[0] {
				a.notifySuccess(locales.Text("SSH 列表已刷新"))
			}
		})
	})
}

func (a *desktop) publishSSHState(servers []backend.SSHServerNode, allowed map[string][]string) {
	if allowed == nil {
		allowed = make(map[string][]string)
	}
	f := &a.sshF
	if ids, loaded := allowed[f.AuthWorkspace]; f.AuthOpen && loaded {
		draft := make(map[string]bool, len(ids))
		for _, id := range ids {
			draft[id] = true
		}
		if f.AuthReady {
			// Carry edits over the fresh grants by stable ID; do not keep a
			// stale grant to a deleted server or revert a choice made elsewhere.
			old := a.sshAllowed[f.AuthWorkspace]
			for _, node := range servers {
				if checked := f.AuthDraft[node.ID]; checked != slices.Contains(old, node.ID) {
					draft[node.ID] = checked
				}
			}
		}
		f.AuthDraft, f.AuthReady = draft, true
	}
	// Keep grants loaded for workspaces activated after the snapshot started.
	for workspace, ids := range a.sshAllowed {
		if _, loaded := allowed[workspace]; !loaded {
			allowed[workspace] = ids
		}
	}
	a.sshServers, a.sshAllowed = servers, allowed
	a.touchUI("ssh-nodes")
	a.touchUI("ssh-export")
	a.touchUI("ssh-auth")
	a.touchUI("ssh-grants")
}

// ensureSSHWorkspaceLoaded keeps the footer authorization count accurate as
// soon as a workspace tab is activated, including on startup. The map key's
// presence distinguishes a loaded empty grant list from an uncached workspace.
func (a *desktop) ensureSSHWorkspaceLoaded(workspace string) {
	if workspace == "" || !a.ready || a.closing || a.core == nil || a.win == nil {
		return
	}
	if _, loaded := a.sshAllowed[workspace]; loaded {
		return
	}
	if a.sshRefreshPending == nil {
		a.sshRefreshPending = map[string]bool{}
	}
	if a.sshRefreshPending[workspace] {
		return
	}
	a.sshRefreshPending[workspace] = true
	seq, tail := a.sshRefreshSeq, a.sshAuthTail
	backend.GoSafe("ssh workspace refresh", func() {
		if tail != nil {
			<-tail
		}
		allowed := a.core.GetWorkspaceAllowedServers(workspace)
		a.win.Update(func() {
			delete(a.sshRefreshPending, workspace)
			if a.closing || seq != a.sshRefreshSeq {
				return
			}
			if _, loaded := a.sshAllowed[workspace]; loaded {
				return
			}
			if a.sshAllowed == nil {
				a.sshAllowed = map[string][]string{}
			}
			a.sshAllowed[workspace] = allowed
			a.touchUI("ssh-grants")
		})
	}, func() {
		a.win.Update(func() { delete(a.sshRefreshPending, workspace) })
	})
}
