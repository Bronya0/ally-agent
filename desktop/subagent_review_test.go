// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"
	"time"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestSubagentTaskOnlyShowsAnActiveBlocker(t *testing.T) {
	const blocker = "A question that no longer needs an answer"
	const agentID = "waiting-agent"
	a := &desktop{prefs: defaultPrefs()}
	chat := &conversation{ID: "chat"}
	a.tabs = []*conversation{chat}
	a.applyEvent("sub:spawn", map[string]any{"id": agentID, "sessionId": chat.ID, "role": "Reviewer", "task": "Review source"})
	a.applyEvent("sub:state", map[string]any{"id": agentID, "sessionId": chat.ID, "status": "waiting", "blocker": blocker})
	check := func(t *testing.T, chat *conversation, collapsed, wantBlocker bool, label string) {
		t.Helper()
		tt := ui.NewTester(func() {
			ui.Current().DisableAnimations()
			ui.Current().SetTheme(a.theme())
			a.subagentPanel(chat)
		}, 780, 400)
		defer tt.Close()
		if collapsed {
			if err := tt.Click(locales.Text("子代理")); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
		}
		if err := tt.Click(locales.Text("子代理详情") + " " + agentID); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
		if !tt.HasText(label) || !tt.HasText("Review source") || tt.HasText(blocker) != wantBlocker {
			t.Fatalf("wrong blocker visibility: want %v, rendered %v", wantBlocker, tt.Texts())
		}
	}
	t.Run("waiting", func(t *testing.T) {
		check(t, chat, false, true, "Waiting")
	})
	waiting := snapshot(chat)
	t.Run("reopened", func(t *testing.T) {
		// Reopening from disk after a restart cannot resume a saved blocker.
		reopened := a.conversationFromSnapshot(backend.SessionSnapshot{ID: waiting.ID, Messages: waiting.Messages})
		check(t, reopened, true, false, "Cancel")
	})
	t.Run("cancelled live", func(t *testing.T) {
		chat.uiState().agents.selected.Set("")
		a.applyEvent("sub:error", map[string]any{"id": agentID, "sessionId": chat.ID, "status": "cancelled"})
		check(t, chat, true, false, "Cancel")
	})
}
