package desktop

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	backend "ally-dev/internal/app"
)

func TestPlanPanelSpringsOpenAsThePlanArrives(t *testing.T) {
	conv := &conversation{ID: "probe"}
	a := &desktop{page: "chat", tabs: []*conversation{conv}, prefs: defaultPrefs()}
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			a.activityPanel(conv)
			ui.Text("below")
		})
	}, 900, 700)
	tt.Frame()
	start := planTestY(t, tt, "below")
	if start > 0 {
		t.Fatalf("empty card reserved %v pixels", start)
	}
	a.applyEvent("plan:update", map[string]any{
		"sessionId": conv.ID,
		"plan":      []backend.PlanStep{{Title: "第一步", Status: "in_progress"}},
	})
	tt.Advance(64 * time.Millisecond)
	during := planTestY(t, tt, "below")
	tt.Advance(time.Second)
	end := planTestY(t, tt, "below")
	if !(start < during && during < end) {
		t.Fatalf("plan arrival should reserve space gradually: start=%v during=%v end=%v", start, during, end)
	}
}
