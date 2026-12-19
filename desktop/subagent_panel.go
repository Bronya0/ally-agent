// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Tabs own their panel independently of the mounted transcript and its
// virtual rows. A summary rewrite can retire an inline card mid-flight.
type agentPanel struct {
	open     viewValue[bool]
	selected viewValue[string]
	items    viewData[[]*agentPanelItem]
	active   int
	scroll   *ui.ScrollState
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
	copy["_edits"] = agentPaths(row, "filesEdited")
	delete(copy, "toolCalls")
	active := agentActive(str(copy, "status"))
	created := int64(num(copy, "startTime"))
	if item := p.item(id); item != nil {
		wasActive := agentActive(str(item.data.peek(), "status"))
		item.data.set(copy)
		if item.created == 0 && created > 0 {
			item.created = created
			p.items.set(newestAgentItems(slices.Clone(p.items.peek())))
		}
		p.updateActivity(wasActive, active)
		return
	}
	item := &agentPanelItem{id: id, created: created}
	item.data.set(copy)
	items := newestAgentItems(append([]*agentPanelItem{item}, p.items.peek()...))
	const keep = 50
	for i := len(items) - 1; len(items) > keep && i >= 0; i-- {
		if !agentActive(str(items[i].data.peek(), "status")) {
			items = slices.Delete(items, i, i+1)
		}
	}
	p.items.set(items)
	p.updateActivity(false, active)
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

// Only the edges of a batch change the disclosure: progress, another queued
// child and partial completion must leave a manual toggle alone.
func (p *agentPanel) updateActivity(wasActive, active bool) {
	if wasActive == active {
		return
	}
	first := p.active == 0
	if active {
		p.active++
		if first {
			p.open.Set(true)
		}
	} else {
		p.active--
		if p.active == 0 {
			p.open.Set(false)
		}
	}
}

func agentPaths(row map[string]any, field string) string {
	var paths []string
	for _, raw := range list(row, field) {
		if path, ok := raw.(string); ok {
			paths = append(paths, path)
		}
	}
	return strings.Join(paths, "\n")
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
	p.items.set(nil)
	p.selected.Set("")
	hadActive := p.active > 0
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
	if reopened || hadActive && p.active == 0 {
		p.open.Set(false)
	}
}

func agentActive(status string) bool {
	switch status {
	case "queued", "running", "waiting", "pending":
		return true
	}
	return false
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
		return "waiting", "Waiting"
	case "cancelled", "canceled":
		return "cancelled", "Cancel"
	case "running":
		if boolOf(m, "compacting") {
			return status, "Compacting…"
		}
		return status, "Running"
	case "success", "completed", "partial":
		if str(m, "error") == "" {
			if status == "partial" || str(m, "stopReason") == "step_limit" {
				return "partial", "Step limit"
			}
			return "success", "Finish"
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

func agentStatusDot(status string) {
	if status == "running" {
		runningToolStatusDot(6)
		return
	}
	if status == "cancelled" {
		status = "idle"
	}
	ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(pillDotColor(pillToneOf(status))))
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
	agentCountActive agentCount = iota
	agentCountWaiting
	agentCountFinished
	agentCountFailed
	agentCountCancelled
	agentCountSize
)

func (p *agentPanel) counts() (counts [agentCountSize]int) {
	for _, item := range p.items.get() {
		status, _ := agentStatus(item.data.get())
		switch status {
		case "running", "pending":
			counts[agentCountActive]++
		case "waiting":
			counts[agentCountWaiting]++
		case "success", "partial":
			counts[agentCountFinished]++
		case "cancelled":
			counts[agentCountCancelled]++
		default:
			counts[agentCountFailed]++
		}
	}
	return counts
}

func agentCountLabel(counts func() [agentCountSize]int, bucket agentCount, tone pillTone, label string) {
	ui.Show(func() bool { return counts()[bucket] > 0 }, func() {
		ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Box().Style(s.Width(6), s.Height(6), s.Radius(3), s.Background(pillDotColor(tone)))
			ink := pillColor(tone)
			if tone == pillNeutral {
				ink = s.Palette.Text
			}
			ui.Text(func() string { return fmt.Sprintf("%d %s", counts()[bucket], label) }).Style(
				s.FontSize(fsSmall), s.FontWeight(s.Bold), s.TextColor(ink), s.SingleLine(true),
			)
		})
	})
}

func agentListHeightCap(windowHeight float32) float32 {
	return min(220, max(96, windowHeight*0.31))
}

func (a *desktop) subagentPanel(t *conversation) {
	p := &t.uiState().agents
	empty := func() bool { return len(p.items.get()) == 0 }
	size := ui.Current().Size()
	ink := a.secondaryInk()
	counts := ui.NewMemo(p.counts)
	ui.Column().Key(t.ID+"-agents").Style(
		chatStatusPanelLayout(), s.Collapse(empty), s.Overflow(s.ClipY),
		s.Radius(radiusCard), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border),
	).AccessHidden(empty).Children(func() {
		ui.CollapsibleBase(p.open.signal()).Trigger.Label(locales.Text("子代理")).Style(
			s.Height(30), s.Width(s.Fill), s.Padding(0, 10), s.Cursor(s.CursorPointer),
		).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Gap(gapField), s.Align(s.Center)).Children(func() {
				iconGlyph("chat", 14).Style(s.NoShrink(true), s.TextColor(ink))
				ui.Text(locales.Text("子代理")).Style(s.FontSize(fsSmall), s.FontWeight(s.Bold), s.TextColor(ink))
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Overflow(s.ClipX), s.Gap(9), s.Align(s.Center)).Children(func() {
					agentCountLabel(counts.Get, agentCountActive, pillAccent, "Running")
					agentCountLabel(counts.Get, agentCountFailed, pillDanger, "Fail")
					agentCountLabel(counts.Get, agentCountFinished, pillOK, "Finish")
					agentCountLabel(counts.Get, agentCountWaiting, pillWarn, "Waiting")
					agentCountLabel(counts.Get, agentCountCancelled, pillNeutral, "Cancel")
				})
				chatStatusPanelChevron(p.open.Get)
			})
		})
		chatStatusPanelBody(p.open.Get, func() {
			// Keep the rows mounted for collapse without ticking a closed or idle panel.
			now := secondClockWhile(func() bool {
				v := counts.Get()
				return p.open.Get() && (v[agentCountActive]+v[agentCountWaiting] > 0)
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
					ui.Row().Style(s.Gap(4), s.Align(s.Center), s.MinWidth(0), s.MaxWidth(s.Percent(22)), s.Shrink(1)).Children(func() {
						ui.Dynamic(func() {
							status, _ := agentStatus(item.data.get())
							agentStatusDot(status)
						})
						ui.Text(func() string { _, label := agentStatus(item.data.get()); return label }).Style(s.FontSize(fsTiny), s.MinWidth(0), s.Shrink(1), s.SingleLine(true), s.TextColor(func() s.Color {
							status, _ := agentStatus(item.data.get())
							switch status {
							case "running":
								return s.Palette.Accent
							case "cancelled":
								return s.Palette.Text
							}
							return toneColor(status, ink)
						}))
					})
					title := func() string { return agentRole(item.data.get()) }
					uikit.Tooltip(ui.Text(title).Style(compactText, s.MaxWidth(s.Percent(24)), s.Shrink(1), s.FontWeight(s.Bold), s.TextColor(func() s.Color {
						if status, _ := agentStatus(item.data.get()); status == "success" {
							return ink
						}
						return s.Palette.Text
					})), title)
					latest := func() string { return agentLatestTool(item.data.get()) }
					uikit.Tooltip(ui.Text(func() string {
						if label := latest(); label != "" {
							return label
						}
						return "—"
					}).Style(compactText, s.Grow(1), s.Shrink(1), s.TextColor(ink)), latest)
					elapsed := func() string { return agentElapsed(item.data.get(), now) }
					metric := s.Of(s.FontSize(fsTiny), s.TextColor(ink), s.SingleLine(true), s.NoShrink(true))
					uikit.Tooltip(ui.Text(elapsed).Style(metric), locales.Text("本轮耗时"))
					uikit.Tooltip(ui.Text(func() string { return agentContextUsage(item.data.get()) }).Style(metric), locales.Text("上下文窗口"))
					ui.Text(func() string { return agentSteps(item.data.get()) }).Style(metric)

					disclosureArrow(expanded)
				})
			})
			ui.Show(active, func() {
				uikit.IconButton("cancel-"+item.id, locales.Text("取消子代理，保留已完成的改动")+" · "+agentRole(item.data.peek()), iconImage("stop"), 26, uikit.IconDanger, func() {
					sid, id := t.ID, item.id
					a.job(func() error { return a.core.CancelSubagent(sid, id) })
				}, s.Palette.Danger)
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
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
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
		report, err, edits := str(m, "summary"), agentError(m), str(m, "_edits")
		if report == "" && err == "" && edits == "" {
			fieldNote(label, ink)
		}
		agentDetailSection(title, report, tone, s.Palette.Background)
		section(locales.Text("错误"), err)
		section(locales.Text("已改动文件"), edits)
	}
}
