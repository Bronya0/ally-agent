// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	backend "ally-dev/internal/app"

	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSubagentPanelKeepsChatAndRoutesReceipts(t *testing.T) {
	chat := &conversation{ID: "chat", Workspace: t.TempDir(), Busy: true, RunID: "main"}
	other := &conversation{ID: "other"}
	a := &desktop{prefs: defaultPrefs(), tabs: []*conversation{chat, other}}
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Current().SetTheme(a.theme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			a.chatMessages(chat, 0)
			a.composer(chat)
		})
	}, 780, 760)
	defer tt.Close()
	event := func(name, id string, body map[string]any) {
		body["sessionId"], body["id"] = chat.ID, id
		a.applyEvent("sub:"+name, body)
		tt.Advance(time.Second)
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%v, %v", err, tt.Texts())
		}
		tt.Advance(time.Second)
	}
	input := locales.Text("消息输入框")
	click(input)
	tt.Type("draft")
	event("spawn", "A", map[string]any{"role": "Audit", "task": "audit target"})
	event("spawn", "B", map[string]any{"role": "Review", "task": "review target"})
	event("state", "A", map[string]any{"status": "waiting", "blocker": "decision A"})
	event("tool:start", "B", map[string]any{"toolCallId": "b", "name": "read", "purpose": "progress B"})
	tt.Type(" more")
	if !tt.Focused(input) || chat.Draft != "draft more" {
		t.Fatalf("progress displaced the composer: %q", chat.Draft)
	}
	panel := locales.Text("展开/收起活动")
	projected := &chat.uiState().agents
	_, showsA := tt.Find(locales.Text("子代理详情") + " A")
	_, showsB := tt.Find(locales.Text("子代理详情") + " B")
	if !projected.card.open.Peek() || !showsA || !showsB {
		t.Fatalf("active children did not auto-expand the card: %v", tt.Texts())
	}
	click(panel)
	event("state", "B", map[string]any{"status": "running", "progress": "working"})
	_, showsB = tt.AccessNamed(locales.Text("子代理详情") + " B")
	if projected.card.open.Peek() || showsB {
		t.Fatal("an active child update reopened a manually folded card")
	}
	if !tt.HasText("1 Wait") || !tt.HasText("1 Run") {
		t.Fatalf("collapsed header lost counts: %v", tt.Texts())
	}
	click(panel)
	if tt.HasText("decision A") || tt.HasText("review target") || len(other.uiState().agents.items.peek()) != 0 {
		t.Fatalf("closed rows exposed other activity: %v", tt.Texts())
	}
	click(locales.Text("子代理详情") + " A")
	if !tt.HasText("decision A") {
		t.Fatalf("missing blocker: %v", tt.Texts())
	}
	click(locales.Text("子代理详情") + " B")
	if tt.HasText("decision A") || !tt.HasText("review target") || !tt.HasText("progress B") {
		t.Fatalf("row details are not isolated: %v", tt.Texts())
	}
	event("exchange", "B", map[string]any{"revision": 3, "exchange": []any{map[string]any{"kind": "instruction", "text": "guide B", "received": true}}})
	event("exchange", "B", map[string]any{"revision": 2, "exchange": []any{map[string]any{"kind": "instruction", "text": "obsolete"}}})
	exchange := list(projected.item("B").data.peek(), "exchange")
	if len(exchange) != 1 || str(exchange[0].(map[string]any), "text") != "guide B" {
		t.Fatalf("a stale event replaced the stored receipt: %v", exchange)
	}
	if tt.HasText("guide B") || tt.HasText("obsolete") {
		t.Fatalf("messages unexpectedly appeared in the panel: %v", tt.Texts())
	}
	event("error", "A", map[string]any{"status": "cancelled", "error": "cancelled"})
	if !projected.card.open.Peek() {
		t.Fatal("a partial finish folded the card while another child was active")
	}
	event("done", "B", map[string]any{"status": "completed", "summary": "B report", "filesEdited": []any{"changed.txt"}})
	if projected.card.open.Peek() || tt.HasText("B report") {
		t.Fatalf("last terminal child did not fold the card: %v", tt.Texts())
	}
	click(panel)
	click(locales.Text("结果"))
	if !tt.HasText("B report") || tt.HasText("changed.txt") || tt.HasText("guide B") || !tt.HasText("Cancel") || chat.Draft != "draft more" {
		t.Fatalf("lost result or cancellation, or displayed legacy file data: %v", tt.Texts())
	}
	event("exchange", "B", map[string]any{"revision": 4, "exchange": []any{map[string]any{"kind": "report", "text": "result received", "received": true}}})
	if !projected.card.open.Peek() {
		t.Fatal("a late terminal receipt folded a manually expanded card")
	}
	click(panel)
	event("spawn", "C", map[string]any{"role": "Verify", "task": "new batch", "status": "queued"})
	_, showsC := tt.Find(locales.Text("子代理详情") + " C")
	if !projected.card.open.Peek() || !showsC {
		t.Fatal("first queued child of a new batch did not expand the card")
	}
}

func TestSubagentPanelRestoresReportDetachedByCompaction(t *testing.T) {
	chat := &conversation{ID: "chat", Workspace: t.TempDir(), Busy: true}
	a := &desktop{prefs: defaultPrefs(), tabs: []*conversation{chat}}
	event := func(name, id string, body map[string]any) {
		body["sessionId"], body["id"] = chat.ID, id
		a.applyEvent("sub:"+name, body)
	}
	event("spawn", "A", map[string]any{"role": "Review", "task": "review goal"})
	replaceTranscript(chat, "Compacted history")
	event("done", "A", map[string]any{
		"status": "completed", "summary": "Full detached report", "filesEdited": []any{"changed.txt"},
		"contextTokens": 12500, "contextWindow": 64000, "steps": 4, "maxSteps": 10, "durationMs": 2100,
		"latestToolName": "read", "latestToolPurpose": "confirm saved output",
		"revision": 3, "exchange": []any{map[string]any{"kind": "report", "text": "Short detached receipt", "received": true}},
	})
	event("spawn", "B", map[string]any{"role": "Audit", "task": "audit goal"})
	event("done", "B", map[string]any{"status": "completed", "summary": "Inline report"})
	snapshot, err := snapshotForPersistence(chat)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.DetachedSubagents) != 1 || str(snapshot.DetachedSubagents[0], "subId") != "A" {
		t.Fatalf("want only the detached report stored separately, got %#v", snapshot.DetachedSubagents)
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var decoded backend.SessionSnapshot
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	reopened := a.conversationFromSnapshot(decoded)
	panel := &reopened.uiState().agents
	if len(panel.items.peek()) != 2 || panel.items.peek()[0].id != "B" || panel.card.open.Peek() {
		t.Fatalf("want both reports in newest-first order without expanding the card")
	}
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Current().SetTheme(a.theme())
		a.activityPanel(reopened)
	}, 780, 650)
	defer tt.Close()
	for _, target := range []string{locales.Text("子代理"), locales.Text("子代理详情") + " A", locales.Text("结果")} {
		if err := tt.Click(target); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
	}
	for _, want := range []string{"Full detached report", "12.5k/64.0k", "4/10 步", "2s", describeTool("read").label + " · confirm saved output"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q after reopen: %v", want, tt.Texts())
		}
	}
	if tt.HasText("changed.txt") {
		t.Fatal("legacy file data should not be shown after reopening")
	}
	exchange := list(panel.item("A").data.peek(), "exchange")
	if len(exchange) != 1 || str(exchange[0].(map[string]any), "text") != "Short detached receipt" || tt.HasText("Short detached receipt") {
		t.Fatal("saved receipt must stay in data but not appear in the report UI")
	}
}

func TestSubagentPanelScrollKeepsComposerSlotStable(t *testing.T) {
	chat := &conversation{ID: "chat"}
	a := &desktop{prefs: defaultPrefs(), tabs: []*conversation{chat}}
	for i := range 12 {
		status := "completed"
		if i == 10 {
			status = "failed"
		} else if i == 11 {
			status = "running"
		}
		chat.uiState().agents.publish(map[string]any{
			"role": "subagent", "subId": fmt.Sprint(i), "status": status,
			"subagentRole": fmt.Sprintf("Worker %d", i), "task": fmt.Sprintf("Task detail %d", i),
		})
	}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Current().DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			a.activityPanel(chat)
			ui.Text("composer slot")
		})
	}, 750, 630)
	defer tt.Close()
	header, hasHeader := tt.Find(locales.Text("子代理"))
	running, hasRunning := tt.Find("1 Run")
	failed, hasFailed := tt.Find("1 Fail")
	finished, hasFinished := tt.Find("10 Done")
	if !hasHeader || !hasRunning || !hasFailed || !hasFinished ||
		!(header.X < running.X && running.X < failed.X && failed.X < finished.X && finished.X < 260) {
		t.Fatalf("counts must be grouped after the title: %v %v %v %v", header, running, failed, finished)
	}
	before, ok := tt.Find("composer slot")
	top, hasTop := tt.Find("Worker 11")
	if !ok || !hasTop {
		t.Fatalf("expanded panel missing: %v", tt.Texts())
	}
	point := ui.Point{X: top.X + 10, Y: top.Y + 8}
	tt.Scroll(point, 0, 1200)
	tt.Frame()
	if err := tt.Click(locales.Text("子代理详情") + " 0"); err != nil {
		t.Fatalf("last worker not reachable by internal scrolling: %v", err)
	}
	tt.Frame()
	tt.Scroll(point, 0, 1200)
	tt.Frame()
	after, found := tt.Find("composer slot")
	if !found || after.Y != before.Y || !tt.HasText("Task detail 0") {
		t.Fatalf("detail expansion or scroll moved the composer slot: %v → %v, %v", before, after, tt.Texts())
	}
}

func TestSubagentPanelOneLineLiveToolMetrics(t *testing.T) {
	chat := &conversation{ID: "chat", Workspace: t.TempDir()}
	a := &desktop{prefs: defaultPrefs(), tabs: []*conversation{chat}}
	var started int64
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.DisableAnimations()
		c.SetTheme(a.theme())
		started = c.Now().UnixMilli()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.activityPanel(chat) })
	}, 470, 610)
	defer tt.Close()
	event := func(name string, p map[string]any) {
		p["sessionId"], p["id"] = chat.ID, "A"
		a.applyEvent("sub:"+name, p)
		tt.Frame()
	}
	event("spawn", map[string]any{"role": "Review", "name": "agent-1", "status": "running", "startTime": started, "maxSteps": 20, "contextWindow": 128000})
	purpose := "Compare " + strings.Repeat("the visible preview against the requested layout. ", 6)
	event("tool:start", map[string]any{
		"toolCallId": "actual", "name": "command", "purpose": purpose,
	})
	if !tt.HasText("Review") || tt.HasText("agent-1") || tt.HasText("Review · command") || str(chat.uiState().agents.item("A").data.peek(), "subagentName") != "agent-1" {
		t.Fatalf("tool start replaced agent identity: %v", tt.Texts())
	}
	event("metrics", map[string]any{
		"contextTokens": 12000, "steps": 3, "inputTokens": 98765, "outputTokens": 87654,
		"latestToolName": "command", "latestToolPurpose": purpose,
	})
	tt.Advance(2 * time.Second)
	tt.Frame()
	tool := describeTool("command").label + " · " + purpose
	rows := []string{"Run", "Review", tool, "2s", "12.0k/128.0k", "3/20 步"}
	var lastX, line float32
	for i, want := range rows {
		r, ok := tt.Find(want)
		if !ok || r.W == 0 || r.X+r.W > 470 || (i != 0 && (r.X < lastX || math.Abs(float64(r.Y+r.H/2-line)) > 3)) {
			t.Fatalf("single live metrics row lost or wrapped %q at %v: %v", want, r, tt.Texts())
		}
		lastX, line = r.X+r.W, r.Y+r.H/2
	}
	if tt.HasText("98.8k") || tt.HasText("87.7k") {
		t.Fatal("cumulative input/output leaked into compact row")
	}
	event("metrics", map[string]any{"contextTokens": 3500, "steps": 4})
	if !tt.HasText("3.5k/128.0k") || !tt.HasText("4/20 步") || !tt.HasText(tool) {
		t.Fatalf("new context measurement or latest tool not retained: %v", tt.Texts())
	}
	stop, ok := tt.Find(locales.Text("取消子代理，保留已完成的改动") + " · Review")
	if !ok {
		t.Fatal("missing stop button")
	}
	event("done", map[string]any{"summary": "result", "durationMs": 64550, "steps": 5, "contextTokens": 4200})
	if err := tt.Click(locales.Text("子代理")); err != nil {
		t.Fatal(err)
	}
	tt.Advance(4 * time.Second)
	tt.Frame()
	if details, ok := tt.Find(locales.Text("子代理详情") + " A"); !ok || details.X+details.W > stop.X {
		t.Error("completed task moved the detail action into the stop button slot")
	}
	for _, want := range []string{"1m05s", "4.2k/128.0k", "5/20 步", tool} {
		if !tt.HasText(want) {
			t.Fatalf("terminal metrics did not freeze: missing %q in %v", want, tt.Texts())
		}
	}
}

func TestSubagentPanelUsesCreationOrderAcrossStatuses(t *testing.T) {
	var panel agentPanel
	add := func(id, status string, created int) {
		panel.publish(map[string]any{"role": "subagent", "subId": id, "status": status, "startTime": created})
	}
	add("newest", "completed", 300)
	add("old", "running", 100)
	add("middle", "waiting", 200)
	add("tie", "failed", 200)
	assertOrder := func(want ...string) {
		t.Helper()
		var got []string
		for _, item := range panel.items.peek() {
			got = append(got, item.id)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("order %v, want %v", got, want)
		}
	}
	assertOrder("newest", "tie", "middle", "old")
	add("old", "completed", 100)
	add("middle", "running", 200)
	assertOrder("newest", "tie", "middle", "old")
	add("pending-identity", "running", 0)
	assertOrder("newest", "tie", "middle", "old", "pending-identity")
	add("pending-identity", "running", 250)
	assertOrder("newest", "pending-identity", "tie", "middle", "old")
}

func TestSubagentPanelHistoryFollowsParentRun(t *testing.T) {
	chat := &conversation{ID: "chat"}
	a := &desktop{prefs: defaultPrefs(), tabs: []*conversation{chat}, sessionDeleting: map[string]bool{chat.ID: true}}
	panel := &chat.uiState().agents
	event := func(name string, fields map[string]any) {
		fields["sessionId"] = chat.ID
		a.applyEvent(name, fields)
	}
	check := func(wantAll, wantCurrent [agentCountSize]int) {
		t.Helper()
		if all, current := panel.counts().total, panel.counts().current; all != wantAll || current != wantCurrent {
			t.Fatalf("all %v, current %v, want %v and %v", all, current, wantAll, wantCurrent)
		}
	}
	event("run:start", map[string]any{"runId": "first"})
	event("sub:spawn", map[string]any{"id": "old", "runId": "first"})
	event("sub:done", map[string]any{"id": "old", "summary": "old report"})
	event("run:done", map[string]any{"runId": "first"})
	check([agentCountSize]int{0, 0, 1}, [agentCountSize]int{0, 0, 1}) // last run remains vivid

	event("run:start", map[string]any{"runId": "second"})
	event("sub:spawn", map[string]any{"id": "lingering", "runId": "first"})
	event("sub:spawn", map[string]any{"id": "new", "runId": "second"})
	event("sub:done", map[string]any{"id": "new", "summary": "new report"})
	check([agentCountSize]int{1, 0, 2}, [agentCountSize]int{1, 0, 1}) // earlier active child stays vivid
	event("sub:error", map[string]any{"id": "lingering", "status": "failed"})
	check([agentCountSize]int{0, 0, 2, 1}, [agentCountSize]int{0, 0, 1})
	if row := panel.item("old").data.peek(); !agentHistorical(row, panel.lastRun.Peek()) || str(row, "summary") != "old report" {
		t.Fatalf("old row missing or not historical: %v", row)
	}
	panel.restore(chat.Messages, nil, false) // compaction rebuilds the panel
	check([agentCountSize]int{0, 0, 2, 1}, [agentCountSize]int{0, 0, 1})
	panel.restore(chat.Messages, nil, true) // closed/reopened history
	check([agentCountSize]int{0, 0, 2, 1}, [agentCountSize]int{})
}

func TestSubagentPanelKeepsLargeCurrentRunAndCapsOnlyHistory(t *testing.T) {
	var p agentPanel
	p.beginRun("first")
	add := func(parent string, i int, status string) {
		p.publish(map[string]any{"role": "subagent", "subId": fmt.Sprintf("%s-%d", parent, i), "status": status, "startTime": i, "parentRunId": parent})
	}
	for i := 1; i <= 65; i++ {
		add("first", i, "completed")
	}
	add("first", 66, "running")
	p.beginRun("second")
	for i := 1; i <= 200; i++ {
		add("second", i, "queued")
	}
	if counts := p.counts().total; counts[agentCountQueued] != 200 || counts[agentCountRunning] != 1 || counts[agentCountFinished] != 50 || p.item("first-66") == nil {
		t.Fatalf("queue or old active child lost: %v", counts)
	}
	for i := 1; i <= 200; i++ {
		add("second", i, "running")
		add("second", i, "completed")
	}
	if counts := p.counts().total; counts[agentCountFinished] != 250 || counts[agentCountQueued] != 0 || counts[agentCountRunning] != 1 || len(p.items.peek()) != 251 {
		t.Fatalf("current finishes were evicted or miscounted: %v", counts)
	}
	detached := p.detachedRows(nil)
	p.restore(nil, detached, false)
	if counts := p.counts().total; counts[agentCountFinished] != 250 || counts[agentCountRunning] != 1 ||
		p.counts().current[agentCountFinished] != 200 {
		t.Fatalf("compaction lost current-run counts: %v", counts)
	}
	var reopened agentPanel
	reopened.restore(nil, detached, true)
	if counts := reopened.counts().total; counts[agentCountFinished]+counts[agentCountCancelled] != 50 ||
		counts[agentCountRunning] != 0 || reopened.counts().current != ([agentCountSize]int{}) {
		t.Fatalf("reopened history should have only 50 muted terminal records: %v", counts)
	}
	p.beginRun("third")
	if counts := p.counts().total; counts[agentCountFinished] != 50 || counts[agentCountRunning] != 1 || len(p.items.peek()) != 51 {
		t.Fatalf("old history not bounded: %v", counts)
	}
	add("first", 66, "completed")
	if counts := p.counts().total; counts[agentCountFinished] != 50 || counts[agentCountRunning] != 0 || len(p.items.peek()) != 50 {
		t.Fatalf("old active settling broke history bound: %v", counts)
	}
}

func TestSubagentPanelAdaptsToRowsAndSeparatelyScrollsLongDetail(t *testing.T) {
	chat := &conversation{ID: "chat"}
	a := &desktop{prefs: defaultPrefs(), tabs: []*conversation{chat}}
	panel := &chat.uiState().agents
	add := func(id, status string, created int, task, report string) {
		panel.publish(map[string]any{
			"role": "subagent", "subId": id, "subagentRole": "Worker " + id,
			"status": status, "startTime": created, "task": task, "summary": report,
		})
	}
	add("one", "running", 50, "One short task", "")
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Current().SetTheme(a.theme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			a.activityPanel(chat)
			ui.Text("composer slot")
		})
	}, 750, 680)
	defer tt.Close()
	composerTop := func() float32 {
		t.Helper()
		r, ok := tt.Find("composer slot")
		if !ok {
			t.Fatalf("composer disappeared: %v", tt.Texts())
		}
		return r.Y
	}
	one := composerTop()
	if one > 95 || panel.scroll.MaxY() > 0 {
		t.Fatalf("one child did not shrink the list viewport: Y=%v, overflow=%v", one, panel.scroll.MaxY())
	}
	task, report := "Report task", strings.Repeat("Report line can be read in the separate detail scroller.\n", 60)
	add("report", "completed", 100, task, report)
	tt.Frame()
	two := composerTop()
	if two-one < 18 || two-one > 48 {
		t.Fatalf("second row did not grow the body by one summary: %.1f to %.1f", one, two)
	}
	for i := range 12 {
		add(fmt.Sprint(i), "completed", i+1, "Small row task", "")
	}
	tt.Frame()
	capped := composerTop()
	if capped < two || capped > 30+agentListHeightCap(680)+5 || panel.scroll.MaxY() <= 0 {
		t.Fatalf("large list did not cap and overflow: Y=%.1f, overflow=%.1f", capped, panel.scroll.MaxY())
	}
	if err := tt.Click(locales.Text("子代理详情") + " report"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click(locales.Text("结果")); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	detail := panel.item("report").detailScroll[agentDetailResult]
	if detail == nil || detail.MaxY() < 100 || composerTop() != capped {
		t.Fatal("expanding a long report did not cap its own viewport or moved the composer")
	}
	head, ok := tt.Find(report)
	if !ok {
		t.Fatalf("task header missing: %v", tt.Texts())
	}
	tt.Scroll(ui.Point{X: head.X + 12, Y: head.Y + 2}, 0, 70)
	tt.Frame()
	if detail.Y() <= 0 || panel.scroll.Y() != 0 {
		t.Fatalf("wheel in detail should move only detail: detail %.1f, list %.1f", detail.Y(), panel.scroll.Y())
	}
	row, ok := tt.Find("Worker report")
	if !ok {
		t.Fatal("top summary missing")
	}
	tt.Scroll(ui.Point{X: row.X + 12, Y: row.Y + 2}, 0, 100)
	tt.Frame()
	if panel.scroll.Y() <= 0 || composerTop() != capped {
		t.Fatal("outer list could not scroll independently or moved the composer")
	}
}
