package desktop

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	backend "ally-dev/internal/app"
)

func TestPlanPanelAnimatesWhilePlanUpdates(t *testing.T) {
	conv := &conversation{ID: "plan", Messages: []map[string]any{
		{"role": "user", "content": "你好"},
		{"role": "assistant", "content": "在的"},
	}}
	a := &desktop{page: "chat", tabs: []*conversation{conv}, prefs: defaultPrefs()}
	steps := []backend.PlanStep{
		{Title: "第一步", Status: "in_progress"},
		{Title: "第二步", Status: "pending"},
	}
	updatePlan := func() {
		a.applyEvent("plan:update", map[string]any{"sessionId": conv.ID, "plan": steps})
	}
	updatePlan()
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.chatMessages(conv, 900) })
	}, 900, 700)
	tt.Frame()
	expanded := planTestY(t, tt, "plan")
	steps[0].Status, steps[1].Status = "done", "done"
	updatePlan()
	tt.Advance(64 * time.Millisecond)
	closing := planTestY(t, tt, "plan")
	tt.Advance(time.Second)
	collapsed := planTestY(t, tt, "plan")
	if !(expanded < closing && closing < collapsed) {
		t.Fatalf("completed plan should collapse gradually: expanded=%v closing=%v collapsed=%v", expanded, closing, collapsed)
	}
	if err := tt.Click("plan"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(64 * time.Millisecond)
	opening := planTestY(t, tt, "plan")
	steps[1].Status = "in_progress"
	updatePlan()
	tt.Advance(32 * time.Millisecond)
	updated := planTestY(t, tt, "plan")
	if _, ok := tt.Find("1/2"); !ok {
		t.Fatal("the header count did not follow the plan")
	}
	tt.Advance(time.Second)
	reopened := planTestY(t, tt, "plan")
	if !(reopened < updated && updated < opening && opening < collapsed) {
		t.Fatalf("progress interrupted the expansion: collapsed=%v opening=%v updated=%v reopened=%v", collapsed, opening, updated, reopened)
	}
}

func planTestY(t *testing.T, tt *ui.Tester, label string) float32 {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("%q is missing", label)
	}
	return r.Y
}
