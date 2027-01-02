// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"encoding/json"
	"fmt"
	"maps"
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

// A provider attempt may be retried after rendering partial output. Its
// boundary is not necessarily the last user message: one run can execute
// several model steps and the user can queue more input while it streams.
type responseAttempt struct {
	runID string
	first int
	slots map[attemptToolSlot]int
}

// The provider ID can be empty or reused until the adapter emits the
// execution ID. Only the batch and call index are stable during streaming.
type attemptToolSlot struct {
	batch string
	index int
}

func (t *conversation) toolEventTarget(name string, p map[string]any) (int, string) {
	id := str(p, "toolCallId")
	index := t.toolCallIndex(id)
	attempt := t.uiState().attempt
	batch := str(p, "toolBatchId")
	if attempt == nil || attempt.runID == "" || attempt.runID != str(p, "runId") || batch == "" || p["toolCallIndex"] == nil {
		return index, id
	}
	slot := attemptToolSlot{batch, int(num(p, "toolCallIndex"))}
	row, known := attempt.slots[slot]
	if !known {
		if name != "tool:start" {
			return index, id
		}
		if attempt.slots == nil {
			attempt.slots = make(map[attemptToolSlot]int)
		}
		attempt.slots[slot] = len(t.Messages)
		row = -1 // Each newly started slot owns a distinct card.
	} else if row >= len(t.Messages) {
		return index, id
	}
	if index >= 0 && index != row && boolOf(p, "argsStreaming") {
		id = "" // Use the row's fallback key until the adapter disambiguates.
	}
	return row, id
}

func (t *conversation) startsAssistantRow() bool {
	n := len(t.Messages)
	if n == 0 || (t.UI != nil && t.UI.attempt != nil && n == t.UI.attempt.first) {
		return true
	}
	last := t.Messages[n-1]
	return str(last, "role") != "assistant" || str(last, "toolCallId") != "" || boolOf(last, transcriptSummaryFlag)
}

func pendingDelegateNotice(m map[string]any) bool {
	return str(m, "role") == "notice" && boolOf(m, "delegatePending")
}

func (t *conversation) pendingDelegateNoticeRange() (start, end int) {
	if attempt := t.uiState().attempt; attempt != nil {
		start = attempt.first
		end = start
		for end < len(t.Messages) && pendingDelegateNotice(t.Messages[end]) {
			end++
		}
	}
	return start, end
}

func (a *desktop) removePendingDelegateNotice(t *conversation) {
	if start, end := t.pendingDelegateNoticeRange(); start < end {
		st := t.uiState()
		shines := maps.Clone(st.toolShines)
		t.Messages = slices.Delete(t.Messages, start, end)
		invalidateChatSearch(t)
		resetTranscriptTail(t, start)
		for index, shine := range shines {
			if index >= end {
				st.toolShines[index-(end-start)] = shine
			}
		}
		a.refreshRewrittenSearch(t)
	}
}

// Delivery notices carry the same structured terminal/waiting status as the
// child update. Older snapshots lack it; never infer a status from role text.
func delegateNoticeState(update map[string]any) (status, label string) {
	switch str(update, "status") {
	case "completed", "failed", "cancelled", "timed_out", "waiting":
		return agentStatus(update)
	default:
		return "", ""
	}
}

func delegateNoticeText(update map[string]any) string {
	_, label := delegateNoticeState(update)
	if label == "" {
		return ""
	}
	role := strings.Join(strings.Fields(str(update, "role")), " ")
	if role == "" {
		role = locales.Text("子代理")
	}
	return role + " · " + label
}

func (a *desktop) discardResponse(t *conversation, runID string) {
	st := t.uiState()
	attempt := st.attempt
	if attempt == nil || attempt.runID != runID || runID == "" {
		return // No proven boundary: never guess which earlier answer to delete.
	}
	st.attempt = nil
	clear(st.toolShines)
	if attempt.first >= len(t.Messages) {
		return
	}
	kept := t.Messages[:attempt.first]
	for offset, m := range t.Messages[attempt.first:] {
		switch {
		case pendingDelegateNotice(m): // The retry will show a new pending notice.
		case str(m, "role") == "assistant" && !boolOf(m, transcriptSummaryFlag) && !boolOf(m, compactPreviewFlag):
			for _, att := range messageAttachmentList(m) {
				id := str(att, "id")
				if boolOf(att, "generated") && t.AttachmentImageVersions[id] != 0 {
					t.AttachmentImageVersions[id]++ // Ignore a late thumbnail decode.
					t.cancelAttachmentDecode(id)
					delete(t.AttachmentImages, id)
				}
			}
		case str(m, "role") == "tool_call" && boolOf(m, "argsStreaming"):
			key := toolCardKey(t, attempt.first+offset, m)
			delete(st.ToolOpen, key)
			delete(st.CommandDetails, key)
		default:
			kept = append(kept, m)
		}
	}
	if len(kept) == len(t.Messages) {
		return
	}
	clear(t.Messages[len(kept):])
	t.Messages = kept
	st.Stream = nil
	invalidateChatSearch(t)
	resetTranscriptTail(t, attempt.first)
	a.refreshRewrittenSearch(t)
}

func (a *desktop) applyEvent(name string, p map[string]any) {
	if a.closing {
		if name != "service:update" && !a.quitDrain.accepts(name, p) {
			return
		}
	} else {
		a.notifyRunCompletion(name, p)
		a.updatePetForEvent(name, p)
	}

	switch name {
	case "sessions:index-changed":
		if a.core != nil && a.win != nil {
			go a.publishSavedSessionIndex()
		}
		return
	case "heartbeat:update":
		a.refreshHeartbeat()
		return
	case "service:update":
		a.applyServiceUpdate(p)
		return
	case "mcp:status":
		a.applyMCPStatus(p)
		a.invalidateDraftFooters()
		return
	case backend.SkillScanChangedEvent:
		if a.core != nil && a.win != nil && a.ready {
			a.loadSkills()
		}
		return
	case backend.ContextChangedEvent:
		a.invalidateDraftFooters()
		return
	case "config:warning":
		if msg := str(p, "message"); msg != "" {
			a.notify(msg)
		}
	case "tokens:update":
		a.applyTokenUsage(p)
	case "ssh:clusters-changed":
		a.refreshSSH()
	case "git:changed":
		workspace := str(p, "workspace")
		if t := a.current(); t != nil && a.win != nil && sameWorkspace(workspace, t.Workspace) {
			t.uiState().gitRefresh.schedule(a.win.Update, func() {
				if !a.closing && t == a.current() && sameWorkspace(workspace, t.Workspace) {
					a.refreshGit(t)
				}
			})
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
		// Reopening a cached tab reuses its transcript and draft. Keep that copy
		// current if an API client starts a run while the tab is closed.
		t = a.openSessions[str(p, "sessionId")]
		if t == nil || !(name == "run:start" && boolOf(p, "api") || t.Busy && t.RunID != "" && t.RunID == str(p, "runId")) {
			return
		}
	}
	// finishRun releases the session before dispatching its terminal event.
	// An API successor can already own this tab, including its retry notice.
	if name == "run:done" || name == "run:error" || name == "run:attempt" || name == "run:retry" || name == "run:waiting_children" || name == "run:delegate_received" {
		if id := str(p, "runId"); id != "" {
			if t.RunID != "" {
				if id != t.RunID {
					return
				}
			} else if t.UI != nil && slices.Contains(t.UI.supersededRunIDs, id) {
				return // The successor may already have finished too.
			}
		}
	}
	// Thinking-only ticks have no transcript changes to publish.
	if (name != "run:stream" && name != "run:delta" && name != "compact:delta") || str(p, "content") != "" {
		defer t.publishChatRows()
	}
	defer t.publishActivity()
	if name == "run:context" {
		a.refreshSessionFooter(t)
		return
	}
	// Streaming and tool events can mutate existing rows without a layout change.
	t.savedState = nil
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
	case "plan:update":
		var steps []backend.PlanStep
		if raw, err := json.Marshal(p["plan"]); err == nil && json.Unmarshal(raw, &steps) == nil {
			ui.setPlan(steps, true)
		}
	case "run:queued":
		if t.RunID == str(p, "runId") {
			appendAPIInput(t, p)
		}
	case "run:start":
		if boolOf(p, "api") {
			appendAPIInput(t, p)
		}
		a.removePendingDelegateNotice(t)
		ui.WaitingChildren, ui.ParentInterrupted = false, false
		ui.attempt = nil
		t.trayOutcome = ""
		wasStarting := t.Busy
		if !wasStarting {
			defer a.refreshNativeTray()
		}
		id := str(p, "runId")
		if id != "" && t.RunID != "" && id != t.RunID {
			const keep = 8
			ids := ui.supersededRunIDs
			if len(ids) == keep {
				copy(ids, ids[1:])
				ids = ids[:keep-1]
			}
			ui.supersededRunIDs = append(ids, t.RunID)
		}
		t.RunID = id
		ui.agents.beginRun(id)
		a.setConversationBusy(t, true)
		t.Status = locales.Text("正在连接模型…")
		if a.dispatchPendingConversationCancel(t) {
			t.Status = ""
		}
		ui.resetThinking()
		// send already requested the end. Preserve any manual scroll made
		// before this asynchronous acknowledgement reached the window.
		if !wasStarting {
			followLatest(t)
		}
		ui.CompactNote = ""
	case "run:attempt":
		ui.resetThinking()
		a.removePendingDelegateNotice(t)
		ui.WaitingChildren, ui.ParentInterrupted = false, false
		t.finishChatBody()
		ui.Stream = nil
		ui.attempt = &responseAttempt{runID: str(p, "runId"), first: len(t.Messages)}
		if !t.Busy {
			break
		}
		for _, raw := range list(p, "delegateUpdates") {
			m, _ := raw.(map[string]any)
			text := delegateNoticeText(m)
			if text == "" {
				continue
			}
			invalidateChatSearch(t)
			t.Messages = append(t.Messages, map[string]any{
				"role": "notice", "tone": "subagent", "delegatePending": true, "content": text,
				"status": str(m, "status"), "stopReason": str(m, "stopReason"),
			})
		}
	case "run:delegate_received":
		if t.Busy && num(p, "delegateUpdateCount") > 0 {
			start, end := t.pendingDelegateNoticeRange()
			for i := start; i < end; i++ {
				delete(t.Messages[i], "delegatePending")
			}
		}
	case "run:attachment":
		a.recordAttachmentReference(t, p)
	case "run:image":
		ui.resetThinking()
		a.recordGeneratedImage(t, p)
	case "run:stream", "run:delta":
		content := str(p, "content")
		if content != "" {
			invalidateChatSearchTail(t)
			ui.resetThinking()
			// A summary that replaced the transcript is not this run's answer: the
			// next delta opens a fresh row instead of growing the summary.
			if t.startsAssistantRow() {
				t.finishChatBody()
				t.Messages = append(t.Messages, map[string]any{"role": "assistant", "content": ""})
			}
			m := t.Messages[len(t.Messages)-1]
			// Appending through the row's own builder keeps a long answer from
			// being copied again on every delta.
			before := str(m, "content")
			m["content"] = appendStreamChunk(ui, len(t.Messages)-1, before, content)
			t.publishChatBody(len(t.Messages)-1, false)
			t.noteStreamGrow(len(t.Messages)-1, before)
			t.Status = locales.Text("正在回复…")
		} else if n := int(num(p, "reasoningLen")); n > 0 {
			ui.ThinkingBytes += n
			a.updateThinkingPreview(ui, p)
			t.Status = locales.Text("正在思考…")
		}
	case "tool:start", "tool:update", "tool:execute", "tool:result", "tool:error":
		if name == "tool:start" {
			t.finishChatBody()
		}
		a.applyToolEvent(t, name, p)
	case "tool:trimmed":
		a.applyToolTrimmed(t, p)
	case "ask:ready":
		ui.resetThinking()
		var questions []backend.AskQuestion
		b, _ := json.Marshal(p["questions"])
		if id := str(p, "askId"); id != "" && json.Unmarshal(b, &questions) == nil && len(questions) > 0 {
			t.askValue().Set(newAskForm(id, str(p, "toolCallId"), questions))
			t.Status = locales.Text("等待你的回答")
			// The form blocks the run, so it must not wait below the fold.
			followLatest(t)
		}
	case "ask:closed":
		if t.ask != nil {
			if ask := t.ask.Peek(); ask != nil && ask.id == str(p, "askId") {
				t.ask.Set(nil)
			}
		}
	case "run:retry":
		// An adapter retry/key switch continues the same response attempt.
		// Keep its pending delivery notices until the model acknowledges them;
		// a replacement attempt or terminal event removes unconfirmed notices.
		if boolOf(p, "discardCurrentResponse") {
			a.discardResponse(t, str(p, "runId"))
		}
		ui.resetThinking()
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
		ui.AutoCompactInputs = make([]map[string]any, 0)
		// The automatic path announces its summary request before running it: this
		// is a start, not a result. The result arrives as run:compacted.
		ui.resetThinking()
		ui.CompactBusy = true
		ui.resetCompactThinking()
		ui.CompactNote = compactStartNote(p)
		t.Status = ui.CompactNote
	case "compact:start":
		ui.resetThinking()
		ui.CompactBusy = true
		ui.resetCompactThinking()
		ui.CompactNote = compactStartNote(p)
		t.Status = ui.CompactNote
		// A previous compaction that never closed must not leave its half-written
		// summary in front of the new one.
		dropCompactPreview(t)
	case "compact:delta":
		// The summary streams like a normal answer, so the user watches it being
		// written instead of a frozen timer.
		a.compactDelta(t, str(p, "content"), int(num(p, "reasoningLen")))
		if ui.CompactThinking > 0 {
			a.updateThinkingPreview(ui, p)
		}
	case "compact:done":
		// A manual request may have one more UI callback that applies its
		// result. Do not admit a new send or drop the tab in that gap.
		ui.CompactBusy = ui.compactResultWait
		ui.resetCompactThinking()
		ui.CompactNote = ""
		if ok, _ := p["ok"].(bool); !ok {
			// A failed or cancelled compaction must not leave its half-written
			// summary in the transcript as if it had been applied.
			dropCompactPreview(t)
		}
	case "run:compacted":
		a.removePendingDelegateNotice(t)
		ui.resetThinking()
		ui.CompactBusy = false
		ui.resetCompactThinking()
		ui.CompactNote = ""
		if msg := str(p, "error"); msg != "" {
			ui.AutoCompactInputs = nil
			if t == a.current() {
				a.notify(locales.Text("上下文压缩失败：") + msg)
			}
			a.refreshSessionFooter(t)
			return
		}
		// The backend already replaced or trimmed the history: mirror that here,
		// otherwise the transcript keeps showing a conversation the next request
		// is no longer built from.
		a.applyAutoCompactionResult(t, p)
		a.persist(t)
		a.refreshSessionFooter(t)
		if t == a.current() {
			a.notify(compactionToast(p))
		}
	case "run:waiting_children":
		if !t.Busy {
			return
		}
		ui.WaitingChildren, ui.ParentInterrupted = true, boolOf(p, "parentInterrupted")
		t.finishChatBody()
		ui.Stream = nil
		ui.resetThinking()
		if ui.ParentInterrupted {
			t.Status = locales.Text("主代理已中断，再按 Esc 停止子代理")
		} else {
			t.Status = locales.Text("等待子代理，可继续对话")
			if attempt := ui.attempt; attempt != nil && str(p, "completedAt") != "" {
				for i := len(t.Messages) - 1; i >= attempt.first; i-- {
					m := t.Messages[i]
					if str(m, "role") == "assistant" && !emptyAssistantRow(m) {
						t.setRoundStats(i, p, true, true)
						a.persist(t)
						break
					}
				}
			}
		}
	case "run:inject":
		ui.resetThinking()
		t.Status = locales.Text("已注入新消息，继续执行…")
	case "run:done", "run:error":
		a.removePendingDelegateNotice(t)
		ui.WaitingChildren, ui.ParentInterrupted = false, false
		ui.attempt = nil
		ui.AutoCompactInputs = nil
		defer a.refreshNativeTray()
		t.trayOutcome = str(p, "status")
		if t.trayOutcome == "" {
			if name == "run:done" {
				t.trayOutcome = "done"
			} else {
				t.trayOutcome = "error"
			}
		}
		ui.resetThinking()
		ui.resetCompactThinking()
		ui.card.set(activityPlan, len(ui.plan.peek().steps) > 0, false)
		settleRunningToolMessages(t, str(p, "status"), str(p, "error"))
		a.setConversationBusy(t, false)
		t.RunID = ""
		if t.ask != nil {
			t.ask.Set(nil)
		}
		ui.CompactBusy = false
		// Release the streaming builder: its buffer aliases the row's content, so
		// keeping it would hold one extra copy of the whole answer per tab.
		t.finishChatBody()
		ui.Stream = nil
		// Preserve terminal completion separately from display-only round
		// timing. On cancellation the partial reply remains in the transcript,
		// and on failure a separate error row follows it.
		if idx := lastContentIndex(t.Messages); idx >= 0 && str(t.Messages[idx], "role") == "assistant" && t.Messages[idx]["error"] == nil {
			t.Messages[idx]["runOutcome"] = t.trayOutcome
		}
		if name == "run:done" {
			t.Status = locales.Text("任务完成")
		} else {
			msg := str(p, "error")
			if msg == "" {
				msg = locales.Text("运行失败")
			}
			applyRunFailure(t, msg, str(p, "status"))
		}
		if idx := lastContentIndex(t.Messages); idx >= 0 {
			if stat := ui.Round[idx]; stat == nil || !stat.AtReply {
				t.setRoundStats(idx, p, false, name == "run:done")
			} else if t.trayOutcome == "done" || t.trayOutcome == "cancelled" {
				// The run can end without another reply. Keep the earlier
				// footer intact while recording the actual terminal outcome.
				t.Messages[idx]["runOutcome"] = t.trayOutcome
			}
		}
		a.persist(t)
		if a.closing {
			return
		}
		a.refreshSessionFooter(t)
		current := a.current()
		if t == current {
			a.refreshFiles()
		}
		// Run finalization has already invalidated the backend cache. Flush
		// immediately, including when another tab shows the same workspace.
		if current != nil && sameWorkspace(current.Workspace, t.Workspace) {
			a.refreshGit(current)
		}
	}
}

func (t *conversation) setRoundStats(idx int, p map[string]any, atReply, save bool) {
	finishedAt, err := time.Parse(time.RFC3339, str(p, "completedAt"))
	if err != nil {
		finishedAt = time.Now()
	}
	stat := &roundStat{
		CompletedAt:     finishedAt.Format(time.RFC3339),
		DurationMS:      int64(num(p, "durationMs")),
		ModelDurationMS: int64(num(p, "modelDurationMs")),
		Steps:           roundStepCount(p),
		InputTokens:     int(num(p, "inputTokens")),
		OutputTokens:    int(num(p, "outputTokens")),
		CacheHit:        int(num(p, "cacheHit")),
		CacheMiss:       int(num(p, "cacheMiss")),
		Done:            true,
		AtReply:         atReply,
	}
	st := t.uiState()
	st.Round[idx] = stat
	st.roundVersion++
	if save {
		m := t.Messages[idx]
		if !atReply {
			m["roundDoneAt"] = finishedAt.UnixMilli()
		}
		stats := map[string]any{
			"completedAt": stat.CompletedAt, "durationMs": stat.DurationMS, "modelDurationMs": stat.ModelDurationMS,
			"inputTokens": stat.InputTokens, "outputTokens": stat.OutputTokens, "cacheHit": stat.CacheHit,
			"cacheMiss": stat.CacheMiss, "atReply": atReply,
		}
		if stat.Steps != nil {
			stats["steps"] = *stat.Steps
		}
		m["roundStats"] = stats
	}
}

func (st *chatUI) finishToolShine(index int, now time.Time) {
	shine := st.toolShines[index].Finish(now)
	if shine.Start.IsZero() {
		delete(st.toolShines, index)
	} else {
		st.toolShines[index] = shine
	}
}

func settleRunningToolMessages(t *conversation, status, reason string) {
	st, now := t.uiState(), time.Now()
	for index := range st.toolShines {
		st.finishToolShine(index, now)
	}
	for index, call := range t.Messages {
		if str(call, "role") != "tool_call" {
			continue
		}
		state := toolState(call)
		queued := state == "pending" && str(call, "status") == "pending" && str(call, "toolState") != ""
		if state != "running" && !queued {
			continue
		}

		// No individual receipt arrived. Freeze the elapsed frontend time
		// at this terminal event rather than losing the visible running timer.
		if started, ok := call["startedAt"].(time.Time); ok && !started.IsZero() && toolDuration(call, toolResult(call)) == 0 {
			if elapsed := time.Since(started).Milliseconds(); elapsed > 0 {
				call["durationMs"] = elapsed
			}
		}
		// A run ending is not proof that an individual call succeeded. A missing
		// receipt remains unknown rather than being turned into a fake result.
		if status == "cancelled" || status == "error" {
			call["status"], call["error"] = status, reason
		} else {
			call["status"], call["outcome"], call["error"] = "error", "unknown", locales.Text("当前上下文暂不可用")
		}
		call["toolState"] = "tool:error"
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
	// Capture owners before any member leaves its old group. Publish only
	// the final grouping, even when the event lists calls out of order.
	type trim struct {
		index, previousOwner int
		reason               string
	}
	changes := make([]trim, 0, len(items))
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
		changes = append(changes, trim{index, t.mountedToolOwner(index), reason})
	}
	if len(changes) == 0 {
		return
	}
	for _, change := range changes {
		m := t.Messages[change.index]
		m["trimmedReason"] = change.reason
		m["body"] = ""
	}
	t.markHistory()
	for _, change := range changes {
		t.refreshTranscriptTool(change.index, change.previousOwner)
	}
	// The cleared results are no longer in the next request: move the meter
	// with them instead of waiting for the run to end.
	a.refreshSessionFooter(t)
}

func (a *desktop) applyToolEvent(t *conversation, name string, p map[string]any) {
	index, id := t.toolEventTarget(name, p)
	var m map[string]any
	if index >= 0 {
		m = t.Messages[index]
	}
	terminal := name == "tool:result" || name == "tool:error"
	wasTerminal := false
	if m != nil {
		switch toolState(m) {
		case "success", "error", "cancelled":
			wasTerminal = true
			if !terminal {
				return // a late nonterminal event cannot reopen a completed call
			}
		}
	}
	previousOwner := t.mountedToolOwner(index)
	if m == nil {
		invalidateChatSearchToolAppend(t)
		m = map[string]any{"role": "tool_call", "toolCallId": id}
		t.Messages = append(t.Messages, m)
		index = len(t.Messages) - 1
	} else if id != "" && id != str(m, "toolCallId") {
		old := toolCardKey(t, index, m)
		toggles := t.uiState().ToolOpen
		if open, set := toggles[old]; set {
			toggles[id] = open
			delete(toggles, old)
		}
		m["toolCallId"] = id
		t.resetTranscriptLookup()
		t.markHistoryAt(index)
	}
	activity, now := t.uiState(), time.Now()
	// Reclaim completed sweeps on activity, without a timer per finished tool.
	if !now.Before(activity.shineCleanup) {
		maps.DeleteFunc(activity.toolShines, func(_ int, shine uikit.ActivityShine) bool {
			return !shine.Active(now)
		})
		activity.shineCleanup = now.Add(uikit.ActivityShineSweep)
	}
	// Tool kind and sub-agent identity can arrive after the
	// transcript has already decided which rows open a block.
	beforeKind := toolMessageKind(m)
	beforeHidden := hiddenSubagentRecord(m)
	beforeAgent := ""
	if beforeKind == "subagent" {
		beforeAgent = str(toolResult(m), "agentId")
	}
	defer func() {
		afterKind := toolMessageKind(m)
		if beforeKind != afterKind || beforeHidden != hiddenSubagentRecord(m) ||
			(afterKind == "subagent" && beforeAgent != str(toolResult(m), "agentId")) {
			t.markHistoryAt(index)
		}
		t.refreshTranscriptTool(index, previousOwner)
	}()
	for _, k := range []string{"name", "args", "result", "error", "errorCode", "outcome", "durationMs", "mcpServer", "mcpTool", "purposeField", "argsStreaming", "transferBytes", "transferTotal"} {
		if v, ok := p[k]; ok {
			if k == "args" {
				delete(m, "createPreviewTrimmed")
				delete(m, "createPreviewStartLine")
			}
			m[k] = v
		}
	}
	t.uiState().resetThinking()
	m["toolState"] = name
	if name == "tool:result" || name == "tool:error" {
		if started, ok := m["startedAt"].(time.Time); ok && p["durationMs"] == nil && num(m, "durationMs") == 0 {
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
		if boolOf(p, "streaming") {
			// Generated arguments are visible immediately, but the tool has not
			// yet acquired a worker. Do not start its elapsed timer early.
			m["status"] = "pending"
		} else {
			m["startedAt"] = time.Now() // older event producers
			m["status"] = "running"
		}
	}
	if name == "tool:execute" {
		delete(m, "argsStreaming")
		if ms := int64(num(p, "startedAtMs")); ms > 0 {
			m["startedAt"] = time.UnixMilli(ms)
		} else {
			m["startedAt"] = time.Now()
		}
		m["status"] = "running"
	}
	if name == "tool:update" && m["status"] != "pending" {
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
	// Start the sweep when a grouped title can display its purpose rather
	// than while its raw arguments stream. A result arriving first also sweeps.
	if !wasTerminal {
		if activity.toolShines[index].Start.IsZero() {
			kind := toolMessageKind(m)
			grouped := isFoldableToolGroupItem(m)
			ready := kind != "" && (!grouped || toolPurpose(m, nil) != "")
			if terminal || ready {
				if activity.toolShines == nil {
					activity.toolShines = make(map[int]uikit.ActivityShine)
				}
				activity.toolShines[index] = uikit.ActivityShine{Start: now}
			}
		}
		if terminal {
			activity.finishToolShine(index, now)
		}
	}
	if terminal && (toolKind(toolMessageName(m)) == "command" || isMCPDisplayTool(m)) {
		a.loadOpenContextDetail(t, index, toolCardKey(t, index, m))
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
	return workspaceKey(a) == workspaceKey(b)
}

func (a *desktop) applyServiceUpdate(p map[string]any) {
	if id := str(p, "deleted"); id != "" {
		a.removeService(id)
		return
	}
	b, _ := json.Marshal(p["service"])
	var service backend.ServiceInfo
	if json.Unmarshal(b, &service) != nil || service.ID == "" {
		return
	}
	a.applyServiceInfo(service)
}

func (a *desktop) applyServiceInfo(service backend.ServiceInfo) {
	a.tasksF.data.change(func(d *taskViewData) {
		d.services = upsertServiceInfo(slices.Clone(d.services), service)
		if d.loading {
			a.tasksF.ServiceChanges[service.ID] = serviceChange{service: service}
		}
	})
	a.syncTaskActivities()
	log := a.tasksF.log.peek()
	if log.service != service.ID || !a.tasksF.LogOpen.Peek() {
		return
	}
	log.meta = serviceMeta(service)
	// An event is only a short tail; never discard an already fetched log.
	if !log.complete {
		log.body = service.OutputTail
	}
	a.tasksF.log.set(log)
}

func (a *desktop) removeService(id string) {
	delete(a.tasksF.serviceDetails, id)
	a.tasksF.data.change(func(d *taskViewData) {
		d.services = removeServiceInfo(slices.Clone(d.services), id)
		d.stopBusy = taskFlag(d.stopBusy, id, false)
		if d.loading {
			a.tasksF.ServiceChanges[id] = serviceChange{deleted: true}
		}
	})
	a.syncTaskActivities()
}

func upsertServiceInfo(services []backend.ServiceInfo, service backend.ServiceInfo) []backend.ServiceInfo {
	if i := slices.IndexFunc(services, func(row backend.ServiceInfo) bool { return row.ID == service.ID }); i >= 0 {
		services[i] = service
		return services
	}
	return append([]backend.ServiceInfo{service}, services...)
}

func removeServiceInfo(services []backend.ServiceInfo, id string) []backend.ServiceInfo {
	if i := slices.IndexFunc(services, func(row backend.ServiceInfo) bool { return row.ID == id }); i >= 0 {
		return slices.Delete(services, i, i+1)
	}
	return services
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
	if id := str(p, "deleted"); id != "" {
		a.removeTask(id)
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
	a.tasksF.data.change(func(d *taskViewData) {
		d.tasks = upsertScheduledTask(slices.Clone(d.tasks), task)
		if d.loading {
			a.tasksF.ScheduledChanges[task.ID] = scheduledTaskChange{task: task}
		}
	})
	a.syncTaskActivities()
}

func (a *desktop) removeTask(id string) {
	a.tasksF.data.change(func(d *taskViewData) {
		d.tasks = removeScheduledTask(slices.Clone(d.tasks), id)
		d.instructionOpen = taskFlag(d.instructionOpen, id, false)
		if d.loading {
			a.tasksF.ScheduledChanges[id] = scheduledTaskChange{deleted: true}
		}
	})
	a.syncTaskActivities()
}

func upsertScheduledTask(tasks []backend.ScheduledTask, task backend.ScheduledTask) []backend.ScheduledTask {
	if i := slices.IndexFunc(tasks, func(row backend.ScheduledTask) bool { return row.ID == task.ID }); i >= 0 {
		tasks[i] = task
		return tasks
	}
	return append(tasks, task)
}

func removeScheduledTask(tasks []backend.ScheduledTask, id string) []backend.ScheduledTask {
	if i := slices.IndexFunc(tasks, func(row backend.ScheduledTask) bool { return row.ID == id }); i >= 0 {
		return slices.Delete(tasks, i, i+1)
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
	t.savedState = nil
	// A sub-agent row is a message so it keeps its chronological place among
	// the parent's tool cards; the event stream keeps that row up to date.
	index := t.subagentIndex(id)
	var row map[string]any
	if index >= 0 {
		row = t.Messages[index]
	}
	panel := &t.uiState().agents
	if row == nil {
		if item := panel.item(id); item != nil {
			row = maps.Clone(item.data.peek())
		}
	}
	defer func() {
		if row == nil {
			return
		}
		panel.publish(row)
	}()

	if row == nil {
		invalidateChatSearch(t)
		row = map[string]any{"role": "subagent", "subId": id, "parentToolCallId": str(p, "toolCallId")}
		t.Messages = append(t.Messages, row)
		index = len(t.Messages) - 1
	}
	if rev := num(p, "revision"); rev > num(row, "revision") {
		row["exchange"], row["revision"] = p["exchange"], rev
	}
	// "error" is deliberately absent: a sub:tool:error carries the failing
	// tool's message, and copying it here marked the whole run failed while it
	// was still working. Terminal events set the row's error explicitly below.
	for _, k := range []string{"description", "task", "progress", "blocker", "profile", "status", "maxSteps", "startTime", "stopReason", "step", "model", "providerName", "reasoningEffort", "independentModel"} {
		if v, ok := p[k]; ok {
			row[k] = v
		}
	}
	for _, k := range []string{"inputTokens", "outputTokens", "totalTokens", "contextTokens", "contextWindow", "cacheHitTokens", "cacheMissTokens", "durationMs"} {
		if v, ok := p[k]; ok {
			row[k] = v
		}
	}
	if tool := str(p, "latestToolName"); tool != "" {
		row["latestToolName"], row["latestToolPurpose"] = tool, str(p, "latestToolPurpose")
	} else if label := str(p, "latestTool"); label != "" && str(row, "latestToolName") == "" {
		row["latestTool"] = label
	}
	if role := str(p, "role"); role != "" {
		row["subagentRole"] = role
	}
	// The final report counts its own turn in "steps"; progress uses "step".
	if steps, ok := p["steps"]; ok {
		row["steps"] = steps
	} else if step := num(p, "step"); step > 0 {
		row["steps"] = step
	}
	if name == "sub:done" || name == "sub:error" {
		row["summary"] = str(p, "summary")
	}
	switch name {
	case "sub:spawn":
		if runID := str(p, "runId"); runID != "" {
			row["parentRunId"] = runID
		}
		row["subagentName"] = str(p, "name")
		if str(p, "status") == "" {
			row["status"] = "running"
		}
	case "sub:compact":
		row["compacting"] = true
	case "sub:compacted":
		delete(row, "compacting")
	case "sub:done":
		delete(row, "compacting")
		row["status"] = "success"
		if str(p, "status") == "timed_out" {
			row["status"] = "timed_out"
		} else if stop := str(p, "stopReason"); strings.Contains(strings.ToLower(stop), "limit") {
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
		if str(p, "status") == "cancelled" || str(p, "error") == "cancelled" {
			row["status"] = "cancelled"
		} else if str(p, "status") == "timed_out" {
			row["status"] = "timed_out"
		}
		if e := str(p, "error"); e != "" {
			row["error"] = e
		}
	case "sub:tool:start":
		row["latestToolName"], row["latestToolPurpose"] = str(p, "name"), str(p, "purpose")
		row["latestTool"] = agentLatestTool(row)
	}
}

func (a *desktop) draftFooterCandidate(t *conversation) bool {
	return t != nil && !t.Busy && t.RunID == "" && len(t.Messages) == 0 &&
		(a.core == nil || !a.core.SessionContextStarted(t.ID))
}

func (a *desktop) invalidateDraftFooters() {
	for _, t := range a.tabs {
		if a.draftFooterCandidate(t) {
			t.uiState().FooterDirty = true
		}
	}
	a.refreshDirtyDraftFooter()
}

func (a *desktop) refreshDirtyDraftFooter() {
	t := a.current()
	if a.page == "chat" && a.draftFooterCandidate(t) &&
		t.uiState().FooterDirty && !t.uiState().FooterBusy {
		a.loadSessionFooter(t, true)
	}
}

func (a *desktop) refreshSessionFooter(t *conversation) {
	a.loadSessionFooter(t, false)
}

func (a *desktop) loadSessionFooter(t *conversation, draftOnly bool) {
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
	ui.FooterBusy, ui.FooterDirty = true, false
	sid, workspace := t.ID, t.Workspace
	mode, revision := t.ToolMode, t.toolModeRevision
	backend.GoSafe("session footer refresh", func() {
		var breakdown backend.ContextBreakdown
		valid := true
		if draftOnly {
			breakdown, valid = a.core.DraftContextBreakdown(sid, workspace, mode)
		} else {
			breakdown = a.core.GetContextBreakdown(sid, workspace, mode)
		}
		usage := a.core.GetWorkspaceTokenUsage(workspace)
		a.win.Update(func() {
			a.completeSessionFooter(t, sid, workspace, draftOnly, valid && t.toolModeRevision == revision, breakdown, usage)
		})
	}, func() {
		a.win.Update(func() { ui.FooterBusy = false })
	})
}

func (a *desktop) completeSessionFooter(t *conversation, sid, workspace string, draftOnly, valid bool, breakdown backend.ContextBreakdown, usage backend.WorkspaceTokenUsage) {
	ui := t.uiState()
	ui.FooterBusy = false
	if t.ID == sid && sameWorkspace(t.Workspace, workspace) && slices.Contains(a.tabs, t) {
		stillDraft := a.draftFooterCandidate(t)
		if valid && (!draftOnly || stillDraft) && (!ui.FooterDirty || !stillDraft) {
			ui.FooterLoaded = true
			ui.Breakdown, ui.Usage = breakdown, usage
			if breakdown.Total > 0 || stillDraft {
				t.ContextTokens = breakdown.Total
			}
			t.publishFooter()
		}
		if !stillDraft {
			ui.FooterDirty = false
		}
		if ui.FooterPending {
			ui.FooterPending = false
			a.refreshSessionFooter(t)
		}
	}
	a.refreshDirtyDraftFooter()
}

type gitRefreshState struct {
	timer   *time.Timer
	version uint64
}

// Stop cannot withdraw a callback already queued on the window thread.
func (s *gitRefreshState) supersede() uint64 {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.version++
	return s.version
}

func (s *gitRefreshState) schedule(post func(func()), refresh func()) {
	version := s.supersede()
	s.timer = time.AfterFunc(500*time.Millisecond, func() {
		post(func() {
			if version == s.version {
				s.timer = nil
				refresh()
			}
		})
	})
}

func (a *desktop) refreshGit(t *conversation) {
	if t == nil || t.Workspace == "" || a.core == nil || a.win == nil {
		return
	}
	workspace := t.Workspace
	ui := t.uiState()
	version := ui.gitRefresh.supersede()
	backend.GoSafe("git status refresh", func() {
		status := a.core.GetGitStatus(workspace)
		a.win.Update(func() {
			if a.closing || version != ui.gitRefresh.version || !sameWorkspace(t.Workspace, workspace) {
				return
			}
			ui.Git = status
			ui.GitLoaded = true
			t.publishFooter()
		})
	})
}

func (a *desktop) applyUpdateEvent(name string, p map[string]any) {
	u := a.upd.status.peek()
	if version := str(p, "version"); version != "" && u.Tag != "" && version != u.Tag {
		return
	}
	switch name {
	case "update:progress":
		if u.Cancelling || u.Applied {
			return
		}
		u.Progress = num(p, "percent")
		u.BytesNow, u.BytesTotal = int64(num(p, "bytesDownloaded")), int64(num(p, "bytesTotal"))
		if u.State == "downloading" && str(p, "stage") == "extract" {
			u.State = "extracting"
		}
		a.upd.status.set(u)
	case "update:ready":
		if u.Cancelling {
			return
		}
		u.State, u.Tag, u.Progress = "ready", str(p, "version"), 100
		if u.Tag == "" {
			u.Tag = str(p, "tag")
		}
		a.upd.status.set(u)
		a.upd.Open.Set(true)
	case "update:error":
		// The worker owns Busy until its final callback, preventing an old
		// error/cancellation from racing with the next download.
		u.State, u.Error = "error", str(p, "error")
		a.upd.status.set(u)
		if !u.Silent {
			a.upd.Open.Set(true)
		}
	case "update:applied":
		// ApplyUpdate's completion callback owns saving and then quitting.
	case "update:cancelled":
		u.State = "idle"
		a.upd.status.set(u)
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
	if a.sshF.AuthOpen.Peek() {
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
	authWasReady := f.AuthReady
	if ids, loaded := allowed[f.AuthWorkspace]; f.AuthOpen.Peek() && loaded {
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
	if authWasReady != f.AuthReady {
		a.touchUI("ssh-auth") // Replace the loading panel with the form.
	} else if f.AuthOpen.Peek() && f.AuthReady {
		// An open form only needs new rows; keep its search field and focus.
		a.touchUI("ssh-auth-results")
	}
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

// The desktop composer already inserts its own messages. Only remote API
// inputs need to be inserted here, leaving the local unsent draft alone.
func appendAPIInput(t *conversation, p map[string]any) {
	if input := str(p, "input"); input != "" {
		invalidateChatSearch(t)
		t.finishChatBody()
		t.Messages = append(t.Messages, map[string]any{"role": "user", "content": input})
	}
}
