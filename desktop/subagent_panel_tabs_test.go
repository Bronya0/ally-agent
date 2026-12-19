// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"
	"testing"

	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSubagentDetailTabsKeepPerChildSelectionAndScroll(t *testing.T) {
	chat := &conversation{ID: "chat"}
	a := &desktop{prefs: defaultPrefs(), tabs: []*conversation{chat}}
	panel := &chat.uiState().agents
	for i, id := range []string{"A", "B"} {
		label := "Task " + id
		panel.publish(map[string]any{
			"role": "subagent", "subId": id, "subagentRole": "Worker " + id,
			"status": "completed", "startTime": i + 1, "task": label,
			"summary":  "Report " + id + "\n" + strings.Repeat("One long line of text follows.\n", 50),
			"exchange": []any{map[string]any{"kind": "report", "text": "Message " + id, "received": true}},
		})
	}
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Current().SetTheme(a.theme())
		now := secondClock()
		ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(300)).Children(func() {
			ui.For(panel.items.get, func(item *agentPanelItem) string { return item.id }, func(item *agentPanelItem) {
				a.agentPanelRow(chat, item, now)
			})
		})
	}, 750, 820)
	defer tt.Close()
	child := func(id string) { t.Helper(); tapAgentDetail(tt, t, locales.Text("子代理详情")+" "+id) }
	child("A")
	if !tt.HasText("Task A") || tt.HasText("Report A") || tt.HasText("Message A") {
		t.Fatalf("Task showed other tab content: %v", tt.Texts())
	}
	tapAgentDetail(tt, t, locales.Text("结果"))
	if !tt.HasText("Report A") || tt.HasText("Task A") || tt.HasText("Message A") {
		t.Fatalf("Result showed other tab content: %v", tt.Texts())
	}
	result := panel.item("A").detailScroll[agentDetailResult]
	if result == nil || result.MaxY() <= 60 {
		t.Fatal("long result has no scrollable text")
	}
	result.ScrollTo(0, 50)
	tt.Frame()
	before := result.Y()
	tapAgentDetail(tt, t, locales.Text("任务"))
	if !tt.HasText("Task A") || tt.HasText("Report A") || tt.HasText("Message A") {
		t.Fatalf("Task showed other tab content on return: %v", tt.Texts())
	}
	if other := panel.item("A").detailScroll[agentDetailTask]; other == nil || other == result || other.Y() != 0 {
		t.Fatal("Task inherited Result scroll")
	}
	if _, ok := tt.AccessByRole(ui.RoleTab, "消息"); ok {
		t.Fatal("Messages tab must not be exposed")
	}
	tapAgentDetail(tt, t, locales.Text("结果"))
	child("B")
	if !tt.HasText("Task B") || tt.HasText("Message A") || tt.HasText("Message B") || tt.HasText("Task A") {
		t.Fatalf("B inherited A's tab or content: %v", tt.Texts())
	}
	tapAgentDetail(tt, t, locales.Text("结果"))
	if other := panel.item("B").detailScroll[agentDetailResult]; other == nil || other == result || other.Y() != 0 {
		t.Fatal("B inherited A's result scroll")
	}
	child("A")
	if !tt.HasText("Report A") || tt.HasText("Report B") || tt.HasText("Message A") || tt.HasText("Message B") {
		t.Fatalf("A did not restore its own Result tab: %v", tt.Texts())
	}
	if before <= 0 || result.Y() != before {
		t.Fatalf("A result scroll did not restore: got %.1f, want %.1f", result.Y(), before)
	}
}

func tapAgentDetail(tt *ui.Tester, t *testing.T, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("%v: %v", err, tt.Texts())
	}
	tt.Frame()
}
