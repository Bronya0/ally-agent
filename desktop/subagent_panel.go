// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"maps"
	"slices"
	"time"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Tabs own their panel independently of the mounted transcript and its
// virtual rows. A summary rewrite can retire an inline card mid-flight.
type agentPanel struct {
	card     *activityCard
	selected viewValue[string]
	items    viewData[[]*agentPanelItem]
	// Counts depend on item identity, status and run ownership, not progress.
	statusRevision viewValue[uint64]
	lastRun        viewValue[string] // Remains current until the next parent run.
	active         int
	scroll         *ui.ScrollState
}

type agentPanelItem struct {
	id           string
	created      int64
	data         viewData[map[string]any]
	detailTab    viewValue[int]
	detailScroll [agentDetailTabCount]*ui.ScrollState
}

func (p *agentPanel) item(id string) *agentPanelItem {
	for _, item := range p.items.peek() {
		if item.id == id {
			return item
		}
	}
	return nil
}

func (p *agentPanel) publish(row map[string]any) {
	id := str(row, "subId")
	if id == "" {
		return
	}
	// Only the display projection survives transcript compaction. These
	// slices are replaced as a unit on each event, never changed in place.
	copy := maps.Clone(row)
	delete(copy, "toolCalls")
	active := agentActive(str(copy, "status"))
	created := int64(num(copy, "startTime"))
	if item := p.item(id); item != nil {
		previous := item.data.peek()
		wasActive := agentActive(str(previous, "status"))
		statusChanged := wasActive != active || agentCountBucket(previous) != agentCountBucket(copy) || str(previous, "parentRunId") != str(copy, "parentRunId")
		item.data.set(copy)
		if statusChanged {
			p.statusRevision.Set(p.statusRevision.Peek() + 1)
		}
		if item.created == 0 && created > 0 {
			item.created = created
			p.items.set(newestAgentItems(slices.Clone(p.items.peek())))
		}
		if !active && statusChanged {
			p.pruneHistory()
		}
		p.updateActivity(wasActive, active)
		return
	}
	item := &agentPanelItem{id: id, created: created}
	item.data.set(copy)
	items := newestAgentItems(append([]*agentPanelItem{item}, p.items.peek()...))
	p.items.set(retainAgentHistory(items, p.lastRun.Peek()))
	p.updateActivity(false, active)
}

// Keep every active worker and all completed rows of the latest parent run.
// Only older terminal rows share the bounded history allowance.
func retainAgentHistory(items []*agentPanelItem, lastRun string) []*agentPanelItem {
	const keep = 50
	historical := 0
	for i, item := range items {
		if agentHistorical(item.data.peek(), lastRun) {
			historical++
			if historical > keep {
				retained := slices.Clone(items[:i])
				for _, later := range items[i+1:] {
					if !agentHistorical(later.data.peek(), lastRun) {
						retained = append(retained, later)
					}
				}
				return retained
			}
		}
	}
	return items
}

func (p *agentPanel) pruneHistory() {
	items := p.items.peek()
	if kept := retainAgentHistory(items, p.lastRun.Peek()); len(kept) != len(items) {
		p.items.set(kept)
	}
}

func (p *agentPanel) beginRun(id string) {
	if p.lastRun.Peek() != id {
		p.lastRun.Set(id)
		p.pruneHistory()
	}
}

// Runtime events can arrive out of creation order. Start time is independent
// of the status, and stable sorting leaves ties in their established order.
func newestAgentItems(items []*agentPanelItem) []*agentPanelItem {
	slices.SortStableFunc(items, func(a, b *agentPanelItem) int {
		switch {
		case a.created > b.created:
			return -1
		case a.created < b.created:
			return 1
		default:
			return 0
		}
	})
	return items
}

// A progress event or another child in the same batch must not reopen the
// card. Only update the combined activity state when its projection changes.
func (p *agentPanel) updateActivity(wasActive, active bool) {
	if wasActive != active {
		if active {
			p.active++
		} else {
			p.active--
		}
	}
	if p.card != nil {
		p.card.set(activityAgents, len(p.items.peek()) > 0, p.active > 0)
	}
}

// detachedRows returns oldest first (storage and restore order). Retain only
// rows that no longer have a transcript owner so inline reports aren't duplicated.
func (p *agentPanel) detachedRows(messages []map[string]any) []map[string]any {
	items := p.items.peek()
	if len(items) == 0 {
		return nil
	}
	inline := make(map[string]bool, len(items))
	for _, row := range messages {
		if str(row, "role") == "subagent" {
			inline[str(row, "subId")] = true
		}
	}
	var rows []map[string]any
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if !inline[item.id] {
			rows = append(rows, item.data.peek())
		}
	}
	return rows
}

func (p *agentPanel) restore(messages, detached []map[string]any, reopened bool) {
	if reopened {
		p.lastRun.Set("")
	}
	p.items.set(nil)
	p.selected.Set("")
	card := p.card
	p.card = nil // Rebuild the projection without replaying historical batch edges.
	p.active = 0
	if p.scroll != nil {
		p.scroll.ScrollTo(0, 0)
	}
	for _, rows := range [][]map[string]any{detached, messages} {
		for _, row := range rows {
			if str(row, "role") != "subagent" {
				continue
			}
			if reopened && agentActive(str(row, "status")) {
				row["status"] = "cancelled"
			}
			p.publish(row)
		}
	}
	p.card = card
	if card != nil {
		card.set(activityAgents, len(p.items.peek()) > 0, p.active > 0)
	}
}

func agentActive(status string) bool {
	switch status {
	case "queued", "running", "waiting", "pending":
		return true
	}
	return false
}

// A worker still running belongs in the foreground even if its parent run
// has already changed. Only terminal rows from older (or restored) runs fade.
func agentHistorical(row map[string]any, lastRun string) bool {
	return !agentActive(str(row, "status")) && (lastRun == "" || str(row, "parentRunId") != lastRun)
}

func agentStatus(m map[string]any) (string, string) {
	status := str(m, "status")
	if str(m, "error") == "cancelled" {
		status = "cancelled"
	}
	switch status {
	case "queued", "pending":
		return "pending", "Queue"
	case "waiting":
		return "waiting", "Wait"
	case "cancelled", "canceled":
		return "cancelled", "Cancel"
	case "running":
		if boolOf(m, "compacting") {
			return status, "Compact…"
		}
		return status, "Run"
	case "timed_out":
		return "error", "Timeout"
	case "success", "completed", "partial":
		if str(m, "error") == "" {
			if status == "partial" || str(m, "stopReason") == "step_limit" {
				return "partial", "Limit"
			}
			return "success", "Done"
		}
	}
	return "error", "Fail"
}

func agentRole(m map[string]any) string {
	if role := str(m, "subagentRole"); role != "" {
		return role
	}
	return locales.Text("子代理")
}

// Completed and cancelled work recede into the transcript; only live work or
// a state that needs attention earns a stronger semantic ink.
func agentQuietStatusInk(status string, ink s.Color) s.Color {
	switch status {
	case "success", "cancelled", "":
		return ink
	case "running":
		return s.Palette.Accent
	default:
		return pillColor(agentDotTone(status), ink)
	}
}

func agentDotTone(status string) pillTone {
	if status == "cancelled" {
		return pillNeutral
	}
	return pillToneOf(status)
}

func agentError(m map[string]any) string {
	if status, _ := agentStatus(m); status == "cancelled" {
		return ""
	}
	return str(m, "error")
}

func agentTask(m map[string]any) string {
	if task := str(m, "task"); task != "" {
		return task
	}
	return str(m, "description")
}

type agentCount int

const (
	agentCountRunning agentCount = iota
	agentCountWaiting
	agentCountFinished
	agentCountFailed
	agentCountCancelled
	agentCountQueued
	agentCountLimit
	agentCountTimeout
	agentCountSize
)

func agentCountBucket(row map[string]any) agentCount {
	status, label := agentStatus(row)
	switch status {
	case "running":
		return agentCountRunning
	case "pending":
		return agentCountQueued
	case "waiting":
		return agentCountWaiting
	case "success":
		return agentCountFinished
	case "partial":
		return agentCountLimit
	case "error":
		if label == "Timeout" {
			return agentCountTimeout
		}
		return agentCountFailed
	case "cancelled":
		return agentCountCancelled
	default:
		return agentCountFailed
	}
}

// The same status snapshot drives both total counts and foreground styling.
// Progress-only row updates don't invalidate this aggregate.
type agentCounts struct {
	total, current [agentCountSize]int
}

func (p *agentPanel) counts() (counts agentCounts) {
	p.statusRevision.Get()
	lastRun := p.lastRun.Get()
	for _, item := range p.items.get() {
		row := item.data.peek()
		bucket := agentCountBucket(row)
		counts.total[bucket]++
		if !agentHistorical(row, lastRun) {
			counts.current[bucket]++
		}
	}
	return counts
}

// Header labels also supply the compact tooltip wording and status tone.
var agentCountLabels = [agentCountSize]struct {
	label string
	tone  pillTone
}{
	agentCountRunning:   {"Run", pillAccent},
	agentCountWaiting:   {"Wait", pillWarn},
	agentCountQueued:    {"Queue", pillWarn},
	agentCountFinished:  {"Done", pillOK},
	agentCountFailed:    {"Fail", pillDanger},
	agentCountTimeout:   {"Timeout", pillDanger},
	agentCountLimit:     {"Limit", pillWarn},
	agentCountCancelled: {"Cancel", pillNeutral},
}

func agentCountLabel(counts func() agentCounts, bucket agentCount, secondary s.Color) {
	label, tone := agentCountLabels[bucket].label, agentCountLabels[bucket].tone
	quiet := func() bool { return counts().current[bucket] == 0 }
	ui.Show(func() bool { return counts().total[bucket] > 0 }, func() {
		row := ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true))
		row.Children(func() {
			ink := secondary
			if tone != pillNeutral && tone != pillOK {
				ink = pillColor(tone)
			}
			ui.Text(func() string { return fmt.Sprintf("%d %s", counts().total[bucket], label) }).Style(
				s.FontSize(fsTiny), s.FontWeight(s.Regular), s.TextColor(secondary), s.SingleLine(true),
				s.When(func() bool { return !quiet() }, s.TextColor(ink)),
			)
		})
	})
}

func agentListHeightCap(windowHeight float32) float32 {
	return min(220, max(96, windowHeight*0.31))
}

func (a *desktop) subagentPanelBody(t *conversation, counts func() [agentCountSize]int) {
	p := &t.uiState().agents
	size := ui.Current().Size()
	// The ticker belongs to the visible agent pane and stops on collapse or
	// when switching to the plan. The scroll state survives tab switches.
	now := secondClockWhile(func() bool {
		v := counts()
		return p.card.open.Get() && (v[agentCountRunning]+v[agentCountWaiting]+v[agentCountQueued] > 0)
	})
	if p.scroll == nil {
		p.scroll = ui.NewScrollState()
	}
	ui.ScrollView().Key("agent-feed").TrackScroll(p.scroll).Style(
		s.MaxHeight(func() float32 { return agentListHeightCap(size.Get().Height) }), s.NoShrink(true), s.Width(s.Fill), s.Padding(0, 6, 4),
	).Children(func() {
		ui.For(p.items.get, func(item *agentPanelItem) string { return item.id }, func(item *agentPanelItem) {
			a.agentPanelRow(t, item, now)
		})
	})
}

func disclosureArrow(open func() bool) {
	iconGlyph("chevron", sizeCaretInline).Style(s.NoShrink(true), s.Rotate(func() float32 {
		if open() {
			return 90
		}
		return 0
	}))
}

func agentLatestTool(m map[string]any) string {
	name, purpose := str(m, "latestToolName"), str(m, "latestToolPurpose")
	if name == "" {
		return str(m, "latestTool") // older snapshots store a formatted label
	}
	label := describeTool(name).label
	if purpose != "" {
		return label + " · " + purpose
	}
	return label
}

func agentElapsed(m map[string]any, now func() time.Time) string {
	ms := int64(num(m, "durationMs"))
	if start := int64(num(m, "startTime")); start > 0 && agentActive(str(m, "status")) {
		ms = max(1, ms, now().UnixMilli()-start)
	}
	if label := fmtDur(ms); label != "" {
		return label
	}
	return "—"
}

func agentContextUsage(m map[string]any) string {
	used, window := "—", "—"
	if _, ok := m["contextTokens"]; ok {
		used = fmtK(int(num(m, "contextTokens")))
	}
	if limit := int(num(m, "contextWindow")); limit > 0 {
		window = fmtK(limit)
	}
	return used + "/" + window
}

func agentSteps(m map[string]any) string {
	steps, limit := int(num(m, "steps")), int(num(m, "maxSteps"))
	if limit > 0 {
		return fmt.Sprintf(locales.Text("%d/%d 步"), steps, limit)
	}
	return fmt.Sprintf(locales.Text("%d 步"), steps)
}

func (a *desktop) agentPanelRow(t *conversation, item *agentPanelItem, now func() time.Time) {
	panel := &t.uiState().agents
	ink := a.secondaryInk()
	expanded := func() bool { return panel.selected.Get() == item.id }
	active := func() bool { return agentActive(str(item.data.get(), "status")) }
	historical := func() bool { return agentHistorical(item.data.get(), panel.lastRun.Get()) }
	compactText := s.Of(s.FontSize(fsSmall), s.MinWidth(0), s.SingleLine(true))
	ui.Column().Key("agent-"+item.id).Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(gapTight), s.Padding(0, 4, 0, 0)).Children(func() {
			ui.ButtonBase().Label(locales.Text("子代理详情")+" "+item.id).Style(s.Grow(1), s.MinWidth(0), s.Padding(7, 8), s.Radius(radiusSmall), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover))).OnClick(func() {
				if expanded() {
					panel.selected.Set("")
				} else {
					panel.selected.Set(item.id)
				}
			}).Children(func() {
				ui.Row().Style(s.Width(s.Fill), s.Gap(9), s.Align(s.Center)).Children(func() {
					ui.Row().Style(s.Gap(4), s.Align(s.Center), s.MinWidth(0), s.MinHeight(16), s.MaxWidth(s.Percent(22)), s.Shrink(1)).Children(func() {
						ui.Show(func() bool {
							status, _ := agentStatus(item.data.get())
							return !historical() && status == "running"
						}, func() { a.planMark("in_progress") })
						ui.Text(func() string { _, label := agentStatus(item.data.get()); return label }).Style(s.FontSize(fsTiny), s.MinWidth(0), s.Shrink(1), s.SingleLine(true), s.TextColor(func() s.Color {
							status, _ := agentStatus(item.data.get())
							if historical() || status == "running" {
								return ink
							}
							return agentQuietStatusInk(status, ink)
						}))
					})
					title := func() string { return agentRole(item.data.get()) }
					ui.Text(title).Style(compactText, s.MaxWidth(s.Percent(24)), s.Shrink(1), s.FontWeight(s.Regular), s.When(func() bool { return !historical() }, s.FontWeight(s.Bold)), s.TextColor(func() s.Color {
						if historical() {
							return ink
						}
						if status, _ := agentStatus(item.data.get()); status == "success" {
							return ink
						}
						return s.Palette.Text
					})).TooltipTruncated()
					latest := func() string { return agentLatestTool(item.data.get()) }
					ui.Text(func() string {
						if label := latest(); label != "" {
							return label
						}
						return "—"
					}).Style(compactText, s.Grow(1), s.Shrink(1), s.TextColor(ink)).TooltipTruncated()
					elapsed := func() string { return agentElapsed(item.data.get(), now) }
					metric := s.Of(s.FontSize(fsTiny), s.TextColor(ink), s.SingleLine(true), s.NoShrink(true))
					ui.Text(elapsed).Style(metric)
					uikit.Tooltip(ui.Text(func() string { return agentContextUsage(item.data.get()) }).Style(metric), locales.Text("上下文窗口"))
					ui.Text(func() string { return agentSteps(item.data.get()) }).Style(metric)

					disclosureArrow(expanded)
				})
			})
			// Completion must not move the details target under a pending stop click.
			ui.Box().Style(s.Width(26), s.NoShrink(true)).Children(func() {
				ui.Show(active, func() {
					uikit.IconButton("cancel-"+item.id, locales.Text("取消子代理，保留已完成的改动")+" · "+agentRole(item.data.peek()), iconImage("stop"), 26, uikit.IconDanger, func() {
						sid, id := t.ID, item.id
						a.job(func() error { return a.core.CancelSubagent(sid, id) })
					}, s.Palette.Danger)
				})
			})
		})
		ui.Show(expanded, func() { a.agentDetailTabs(item) })
	})
}

const (
	agentDetailTask = iota
	agentDetailResult
	agentDetailTabCount
)

func (a *desktop) agentDetailTabs(item *agentPanelItem) {
	size := ui.Current().Size()
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), uikit.FadeIn()).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(0, 14, 2, 23)).Children(func() {
			uikit.TabsSignal(item.detailTab.signal(), uikit.TabOptions{Style: uikit.TabSegmented, Secondary: true},
				locales.Text("任务"), locales.Text("结果"))
		})
		ui.DynamicOn(item.detailTab.Get, func(tab int) {
			scroll := &item.detailScroll[tab]
			if *scroll == nil {
				*scroll = ui.NewScrollState()
			}
			ui.ScrollView().Key(fmt.Sprintf("agent-detail-%s-%d", item.id, tab)).TrackScroll(*scroll).Style(
				s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true),
				s.MaxHeight(func() float32 { return min(156, max(36, agentListHeightCap(size.Get().Height)-66)) }),
			).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(7), s.Padding(4, 14, 12, 23)).Selectable().Children(func() {
					item.data.show(func(m map[string]any) { a.agentDetail(m, tab) })
				})
			})
		})
	})
}

func agentDetailSection(title, text string, ink, background s.Color) {
	if text == "" {
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4), s.Padding(6, 9), s.Background(background), s.Radius(radiusSmall)).Children(func() {
		if title != "" {
			ui.Text(title).Style(s.FontSize(fsSmall), s.FontWeight(s.Bold), s.TextColor(ink))
		}
		ui.Text(text).Style(s.Width(s.Fill), s.FontSize(fsSmall), s.TextColor(s.Palette.Text), s.LineHeight(1.5))
	})
}

func (a *desktop) agentDetail(m map[string]any, tab int) {
	ink := a.secondaryInk()
	section := func(title, text string) {
		if text == "" {
			return
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
			ui.Text(title).Style(s.FontSize(fsTiny), s.FontWeight(s.Bold), s.TextColor(ink))
			ui.Text(text).Style(s.Width(s.Fill), s.FontSize(fsSmall), s.LineHeight(1.5))
		})
	}
	switch tab {
	case agentDetailTask:
		agentDetailSection("", agentTask(m), s.Palette.Accent, s.Palette.SurfaceHover)
		if str(m, "status") == "waiting" {
			section(locales.Text("卡点"), str(m, "blocker"))
		}
		if agentActive(str(m, "status")) {
			section(locales.Text("工具"), agentLatestTool(m))
			section(locales.Text("最近进展"), str(m, "progress"))
		}
	case agentDetailResult:
		status, label := agentStatus(m)
		title, tone := "", s.Palette.Success
		if status != "success" {
			title, tone = locales.Text("部分成果"), s.Palette.Warning
		}
		report, err := str(m, "summary"), agentError(m)
		if report == "" && err == "" {
			fieldNote(label, ink)
		}
		agentDetailSection(title, report, tone, s.Palette.Background)
		section(locales.Text("错误"), err)
	}
}
