// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"
	"time"

	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestSubagentStopButtonUsesDangerInkBeforeHover(t *testing.T) {
	for _, appearance := range []string{"light", "dark"} {
		t.Run(appearance, func(t *testing.T) {
			a := &desktop{prefs: defaultPrefs()}
			a.prefs.Appearance = appearance
			chat := &conversation{ID: "stop-test"}
			chat.uiState().agents.publish(map[string]any{
				"role": "subagent", "subId": "A", "subagentRole": "Reviewer", "status": "running",
			})
			tt := ui.NewTester(func() {
				ui.Current().DisableAnimations()
				ui.Current().SetTheme(a.theme())
				a.activityPanel(chat)
			}, 780, 320)
			defer tt.Close()
			hint := locales.Text("取消子代理，保留已完成的改动") + " · Reviewer"
			rect, found := tt.Find(hint)
			if !found {
				t.Fatal("active row has no accessible stop button")
			}
			x, y := int(rect.X+rect.W/2), int(rect.Y+rect.H/2)
			redPixels := func() int {
				img := tt.Image()
				count := 0
				for yy := y - 8; yy <= y+8; yy++ {
					for xx := x - 8; xx <= x+8; xx++ {
						c := img.RGBAAt(xx, yy)
						if int(c.R)-int(c.G) > 45 && int(c.R)-int(c.B) > 35 {
							count++
						}
					}
				}
				return count
			}
			if got := redPixels(); got < 5 {
				t.Fatalf("stop icon is not red at rest: %d red pixels", got)
			}
			tt.MoveTo(ui.Point{X: float32(x), Y: float32(y)})
			tt.Advance(time.Second)
			if !tt.HasText(hint) || redPixels() < 5 {
				t.Fatalf("hover should retain the danger icon and show the stop tooltip: %v", tt.Texts())
			}
		})
	}
}
