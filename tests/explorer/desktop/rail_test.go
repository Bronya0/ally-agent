//go:build ally_explorer

// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TestOnDemandRailSessionScale checks that the rail's session list keeps
// building only the rows in view when a workspace has thousands of sessions:
// only rows in the viewport are built at either size.
func TestOnDemandRailSessionScale(t *testing.T) {
	smallest := 0.0
	for _, total := range []int{80, 2000} {
		a := &desktop{prefs: defaultPrefs(), page: "chat", tabs: []*conversation{{ID: "s0", Workspace: "/work/alpha"}}}
		a.prefs.RailExpanded, a.prefs.RailWorkspaceOpen = true, true
		for i := range total {
			a.sessions = append(a.sessions, backend.SessionIndexEntry{
				ID: fmt.Sprint("s", i), Title: fmt.Sprint("session ", i), Workspace: "/work/alpha", UpdatedAt: int64(total - i), MessageCount: 3,
			})
		}
		a.sessRev = 1
		tt := ui.NewTester(func() {
			c := ui.Current()
			c.SetTheme(a.theme())
			c.DisableAnimations()
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Box().Style(s.Height(heightHeader), s.NoShrink(true))
				ui.Split(ui.NewSignal(a.prefs.RailWidth), func() { a.rail() }, func() { ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)) }).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
			})
		}, 1000, 850)
		t.Cleanup(tt.Close)
		tt.Frame()
		if err := tt.Click(locales.Text("更多会话")); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		state := a.railSessionLists[workspaceKey("/work/alpha")]
		if state == nil || state.MaxY() <= 0 {
			t.Fatal("session list is not scrollable")
		}
		idle, _ := frameCost(tt)
		allocs, perFrame := scrollCost(t, tt, state)
		t.Logf("sessions=%d  %.2fms/jump  %.0f allocs/jump  %.0f idle allocs", total, float64(perFrame.Microseconds())/1000, allocs, idle)
		if !tt.HasText("session 0") {
			t.Fatal("the newest session was not built")
		}
		if tt.HasText("session 79") {
			t.Fatal("a session below the fold was built")
		}
		state.ScrollTo(0, state.MaxY())
		tt.Frame()
		tt.Frame()
		if !tt.HasText(fmt.Sprint("session ", total-1)) || tt.HasText("session 0") {
			t.Fatal("scrolling did not reveal the last session and release the first")
		}
		if total == 80 {
			smallest = allocs
			continue
		}
		if allocs > smallest*1.2 {
			t.Fatalf("%.0f allocations a frame with %d sessions against %.0f with 80", allocs, total, smallest)
		}
	}
}
