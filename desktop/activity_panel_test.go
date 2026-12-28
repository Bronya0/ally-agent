// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"
	"time"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestActivityPanelSharesDisclosureAndKeepsBothTabs(t *testing.T) {
	chat := &conversation{ID: "activity", Workspace: t.TempDir(), RunID: "main", Busy: true}
	other := &conversation{ID: "other"}
	a, _ := desktopExtraRootsTestApp(t)
	a.prefs, a.tabs = defaultPrefs(), []*conversation{chat, other}
	state := chat.uiState()
	card := state.card
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Current().SetTheme(a.theme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			a.activityPanel(chat)
			ui.Text("composer below")
		})
	}, 900, 680)
	t.Cleanup(tt.Close)
	event := func(name string, payload map[string]any) {
		payload["sessionId"] = chat.ID
		a.applyEvent(name, payload)
		tt.Advance(time.Second)
	}
	steps := []backend.PlanStep{{Title: "Plan first step", Status: "in_progress"}, {Title: "Plan final step", Status: "pending"}}
	plan := func() { event("plan:update", map[string]any{"plan": steps}) }
	agent := func(name, status string) {
		event("sub:"+name, map[string]any{"id": "A", "status": status, "role": "Agent alpha"})
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v (%v)", label, err, tt.Texts())
		}
		tt.Advance(time.Second)
	}
	expectBody := func(plan, agent bool) {
		t.Helper()
		_, hasPlan := tt.Find("Plan first step")
		_, hasAgent := tt.AccessNamed(locales.Text("子代理详情") + " A")
		if plan != hasPlan || agent != hasAgent {
			t.Fatalf("unexpected panes: plan=%v agent=%v; %v", hasPlan, hasAgent, tt.Texts())
		}
	}
	plan()
	expectBody(true, false)
	agent("spawn", "running")
	expectBody(true, false)
	for _, label := range []string{"Plan", locales.Text("子代理")} {
		if _, ok := tt.AccessByRole(ui.RoleTab, label); !ok {
			t.Fatalf("missing accessible tab %q", label)
		}
	}
	toggle := locales.Text("展开/收起活动")
	if _, ok := tt.AccessByRole(ui.RoleDisclosure, toggle); !ok {
		t.Fatal("missing shared disclosure")
	}
	if !tt.HasText("0/2") || !tt.HasText("1 Run") {
		t.Fatalf("missing activity summaries: %v", tt.Texts())
	}
	if err := tt.Focus("Plan"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyRight)
	tt.Advance(time.Second)
	expectBody(false, true)
	stop := locales.Text("取消子代理，保留已完成的改动") + " · Agent alpha"
	if err := tt.Hover(stop); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if !tt.HasText(stop) {
		t.Fatal("active agent has no cancellation hint")
	}
	click("Plan")
	steps[0].Status, steps[1].Status = "done", "done"
	plan()
	if !card.open.Peek() {
		t.Fatal("plan completion collapsed an active child")
	}
	expectBody(true, false) // Explicit selection remains respected.
	if !tt.HasText("2/2") || !tt.HasText("1 Run") {
		t.Fatal("inactive tab header lost status")
	}
	disclosure, _ := tt.AccessByRole(ui.RoleDisclosure, toggle)
	blank := ui.Point{X: 560, Y: disclosure.Bounds.Center().Y}
	for _, want := range []bool{false, true} {
		tt.ClickAt(blank)
		tt.Advance(time.Second)
		if card.open.Peek() != want {
			t.Fatalf("blank header click did not toggle activity to %v", want)
		}
	}
	expectBody(true, false)
	click(toggle)
	agent("state", "waiting")
	if card.open.Peek() || !tt.HasText("1 Wait") {
		t.Fatal("progress reopened a manually closed panel or lost status")
	}
	click(locales.Text("子代理")) // A collapsed tab opens directly.
	expectBody(false, true)
	// The parent may end early even while a blocked child remains actionable.
	steps[1].Status = "pending"
	plan()
	event("run:done", map[string]any{"runId": "main"})
	if !card.open.Peek() || !tt.HasText("1 Wait") {
		t.Fatal("parent completion hid an active child")
	}
	agent("done", "completed")
	if card.open.Peek() || !tt.HasText("1 Done") {
		t.Fatal("all-terminal batch did not collapse the common card")
	}
	click("Plan")
	expectBody(true, false)
	agent("state", "completed")
	if !card.open.Peek() {
		t.Fatal("late terminal receipt folded the manually opened card")
	}
	event("sub:spawn", map[string]any{"id": "B", "role": "New batch", "status": "queued"})
	if !card.open.Peek() || !tt.HasText("New batch") {
		t.Fatal("new activity did not open its tab")
	}
	event("sub:done", map[string]any{"id": "B", "status": "completed", "stopReason": "step_limit"})
	event("sub:spawn", map[string]any{"id": "C", "status": "queued"})
	event("sub:done", map[string]any{"id": "C", "status": "timed_out", "stopReason": "step_limit", "error": "no final report"})
	for _, label := range []string{"1 Done", "1 Limit", "1 Timeout"} {
		if !tt.HasText(label) {
			t.Fatalf("missing separate terminal status %q: %v", label, tt.Texts())
		}
	}
	if tt.HasText("2 Done") || tt.HasText("1 Fail") {
		t.Fatalf("terminal statuses were miscounted: %v", tt.Texts())
	}
	waitExtraRootsWrites(t, a)
	if other.uiState().card.open.Peek() || len(other.uiState().card.tabs()) != 0 {
		t.Fatal("activity leaked into another conversation")
	}
}

func TestActivityCardPreservesSelectionAndDisclosureDuringRestore(t *testing.T) {
	st := (&conversation{ID: "restore"}).uiState()
	c := st.card
	st.setPlan([]backend.PlanStep{{Title: "plan", Status: "in_progress"}}, true)
	st.agents.publish(map[string]any{"subId": "A", "status": "running"})
	if c.selected.Peek() != 0 || !c.open.Peek() {
		t.Fatal("plan selection changed while active")
	}
	st.setPlan([]backend.PlanStep{{Title: "plan", Status: "done"}}, true)
	if c.selected.Peek() != 1 || !c.open.Peek() {
		t.Fatal("automatic selection did not follow the remaining active work")
	}
	st.setPlan(nil, true)
	if c.selected.Peek() != 0 || len(c.tabs()) != 1 || c.tabs()[0] != activityAgents {
		t.Fatal("removing plan did not preserve the agent tab")
	}
	st.setPlan([]backend.PlanStep{{Title: "next plan", Status: "in_progress"}}, true)
	c.selected.Set(0)
	c.manual = true
	c.open.Set(false)
	st.agents.restore(nil, []map[string]any{
		{"role": "subagent", "subId": "old", "status": "completed"},
		{"role": "subagent", "subId": "A", "status": "running"},
	}, false)
	if c.open.Peek() || c.selected.Peek() != 0 {
		t.Fatal("restoring historical rows reopened the card or changed selection")
	}
}

// A chat at its split-pane minimum (320 DIP minus the card's 40 DIP
// side padding) must not let finished history hide the active blocker.
func TestActivityPanelNarrowKeepsLiveStatusVisible(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	chat := &conversation{ID: "narrow"}
	st := chat.uiState()
	st.setPlan([]backend.PlanStep{{Title: "step", Status: "in_progress"}}, true)
	for i, status := range []string{"running", "error", "completed", "waiting", "cancelled", "timed_out", "partial"} {
		st.agents.publish(map[string]any{"subId": string(rune('a' + i)), "status": status})
	}
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Current().SetTheme(a.theme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.activityPanel(chat) })
	}, 280, 500)
	t.Cleanup(tt.Close)
	tt.Advance(time.Second)
	toggle, ok := tt.Find(locales.Text("展开/收起活动"))
	if !ok {
		t.Fatal("missing collapse button")
	}
	for _, label := range []string{"0/1", "1 Wait", "1 Run"} {
		r, found := tt.Find(label)
		if !found || r.W <= 0 || r.X+r.W > toggle.X {
			t.Fatalf("narrow header clipped %q: rect=%+v, toggle=%+v", label, r, toggle)
		}
	}
	st.agents.publish(map[string]any{"subId": "queued", "status": "queued"})
	tt.Advance(time.Second)
	for _, label := range []string{"0/1", "1R · 1Q · 1W", "1 Run · 1 Queue · 1 Wait · 1 Fail · 1 Timeout · 1 Limit · 1 Done · 1 Cancel"} {
		r, found := tt.Find(label)
		if !found || r.W <= 0 || r.X+r.W > toggle.X {
			t.Fatalf("queued header clipped %q: rect=%+v, toggle=%+v", label, r, toggle)
		}
	}
	st.setPlan([]backend.PlanStep{{Title: "step", Status: "done"}}, true)
	for _, id := range []string{"a", "d", "queued"} {
		st.agents.publish(map[string]any{"subId": id, "status": "completed"})
	}
	tt.Advance(time.Second)
	for _, label := range []string{"1/1", "8 Ended", "1 Fail · 1 Timeout · 1 Limit · 4 Done · 1 Cancel"} {
		r, found := tt.Find(label)
		if !found || r.W <= 0 || r.X+r.W > toggle.X {
			t.Fatalf("terminal header clipped %q: rect=%+v", label, r)
		}
	}
	// A narrow all-Done card can show the real terminal state rather than
	// the generic mixed-status total.
	for _, id := range []string{"b", "e", "f", "g"} {
		st.agents.publish(map[string]any{"subId": id, "status": "completed"})
	}
	tt.Advance(time.Second)
	if !tt.HasText("8 Done") || tt.HasText("8 Ended") {
		t.Fatalf("single terminal status should remain explicit: %v", tt.Texts())
	}
}
