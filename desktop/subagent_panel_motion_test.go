// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"
	"time"

	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSubagentCardAnimatesOnAppearanceAndLastCompletion(t *testing.T) {
	chat := &conversation{ID: "animated-agent"}
	app := &desktop{prefs: defaultPrefs(), tabs: []*conversation{chat}}
	panel := &chat.uiState().agents
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			app.activityPanel(chat)
			ui.Text("composer below")
		})
	}, 750, 650)
	defer tt.Close()
	publish := func(id, status string) {
		panel.publish(map[string]any{"role": "subagent", "subId": id, "subagentRole": id, "status": status})
	}
	y := func() float32 { return planTestY(t, tt, "composer below") }
	tt.Frame()
	empty := y()
	publish("First worker", "running")
	publish("Second worker", "running")
	tt.Advance(64 * time.Millisecond)
	opening := y()
	tt.Advance(time.Second)
	expanded := y()
	if !(empty < opening && opening < expanded) {
		t.Fatalf("arrival should animate: empty=%v opening=%v expanded=%v", empty, opening, expanded)
	}
	publish("First worker", "completed")
	tt.Advance(time.Second)
	if !panel.card.open.Peek() || y() != expanded {
		t.Fatal("the first completion must not collapse an active batch")
	}
	publish("Second worker", "completed")
	tt.Advance(64 * time.Millisecond)
	closing := y()
	tt.Advance(time.Second)
	collapsed := y()
	if !(collapsed < closing && closing < expanded) {
		t.Fatalf("last completion should animate: expanded=%v closing=%v collapsed=%v", expanded, closing, collapsed)
	}
	if err := tt.Click(locales.Text("子代理")); err != nil {
		t.Fatal(err)
	}
	tt.Advance(64 * time.Millisecond)
	reopening := y()
	tt.Advance(time.Second)
	if !(collapsed < reopening && reopening < y()) {
		t.Fatalf("manual opening should also animate: collapsed=%v reopening=%v final=%v", collapsed, reopening, y())
	}
}
