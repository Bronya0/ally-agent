// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// 资源卡把短的元信息压成一行标签。这条守的是两件事：端口、用户、风险级别不再各占
// 一行且按顺序排列，以及和标题重复的值不被画第二遍（host 通常就是别名）。
// 一处放松都会让卡片重新变高，或者多出一行重复内容。
func TestResourceCardPutsShortFieldsOnOneLine(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	result := map[string]any{
		"count": 1,
		"servers": []any{map[string]any{
			"alias": "db-1", "host": "db-1", "port": 5432, "username": "deploy",
			"description": "主库，只在内网访问", "riskLevel": "high", "status": "approved",
		}},
	}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			a.toolResourceCards("k", "ssh_cluster", result, false)
		})
	}, 700, 220)
	t.Cleanup(tt.Close)

	port, okPort := tt.Find("端口 5432")
	user, okUser := tt.Find("用户 deploy")
	risk, okRisk := tt.Find("风险级别 高")
	if !okPort || !okUser || !okRisk {
		t.Fatalf("short fields missing from the card: port=%v user=%v risk=%v in %v", okPort, okUser, okRisk, tt.Texts())
	}
	// Native text metrics can differ by a fraction of a DIP between labels
	// on the same row. Guard the row and ordering, not bit-identical coordinates.
	portY, userY, riskY := port.Center().Y, user.Center().Y, risk.Center().Y
	const rowTolerance = 0.5
	if max(portY, userY, riskY)-min(portY, userY, riskY) > rowTolerance ||
		port.X+port.W > user.X || user.X+user.W > risk.X {
		t.Fatalf("port, user and risk must share one row in that order: port=%v user=%v risk=%v", port, user, risk)
	}

	// host 等于别名，只该由标题画一次。
	duplicates := 0
	for _, text := range tt.Texts() {
		if text == "db-1" {
			duplicates++
		}
	}
	if duplicates != 1 {
		t.Fatalf("a host equal to the alias was drawn %d times, want 1: %v", duplicates, tt.Texts())
	}
}

func TestSSHServerCardsScrollInsideToolResult(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	servers := make([]any, 6)
	for i := range servers {
		servers[i] = map[string]any{
			"alias": fmt.Sprintf("server-%d", i+1), "port": 22, "username": "deploy",
			"description": "Test server", "status": "approved",
		}
	}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			a.toolResourceCards("list", "ssh_cluster", map[string]any{"servers": servers}, false)
			ui.Text("Next message")
		})
	}, 700, 420)

	if err := tt.Click("Next message"); err != nil {
		t.Fatalf("server cards pushed the next message out of view: %v", err)
	}
	first, ok := tt.Find("server-1")
	if !ok {
		t.Fatal("first server missing")
	}
	tt.Scroll(ui.Point{X: first.X + first.W/2, Y: first.Y + first.H/2}, 0, 1000)
	if err := tt.Click("server-6"); err != nil {
		t.Fatalf("could not reach the last server by scrolling inside the list: %v", err)
	}
}
