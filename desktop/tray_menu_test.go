package desktop

import (
	"strings"
	"testing"
)

func TestAllyTrayMenuUsesSharedItems(t *testing.T) {
	items := (&desktop{}).trayMenuItems()
	if len(items) != 4 {
		t.Fatalf("got %d items", len(items))
	}
	for i, item := range items {
		if item.Key == "" || item.Label == "" || item.Icon == nil || (item.OnClick == nil && len(item.Children) == 0) {
			t.Fatalf("item %d is incomplete: %+v", i, item)
		}
	}
	if items[0].SeparatorBefore || len(items[0].Children) != 3 || !items[0].Children[0].Checked || !items[1].SeparatorBefore || items[2].SeparatorBefore || !items[3].SeparatorBefore {
		t.Fatal("tray menu grouping changed")
	}
}

func TestTrayListsTabsWithRunState(t *testing.T) {
	a := &desktop{tabs: []*conversation{
		{ID: "running", Workspace: "project", Title: "First", Busy: true},
		{ID: "done", Workspace: "project", Title: "Second", trayOutcome: "done"},
		{ID: "failed", Workspace: "other", trayOutcome: "error"},
	}, active: 1}
	items := a.trayMenuItems()
	if len(items) != 5 {
		t.Fatalf("got %d items", len(items))
	}
	if items[0].Key != "tabs" || len(items[0].Children) != 3 {
		t.Fatal("tabs submenu missing")
	}
	tabs := items[0].Children
	for i, want := range []struct{ id, icon, status string }{
		{"running", "refresh", "运行中"}, {"done", "check", "已完成"}, {"failed", "alert", "失败"},
	} {
		item := tabs[i]
		if item.Key != "tab:"+want.id || item.Icon != iconImage(want.icon) || item.StatusColor.A == 0 || !strings.Contains(item.AccessibilityLabel, want.status) || item.OnClick == nil {
			t.Fatalf("tab %s: %+v", want.id, item)
		}
	}
	if items[1].Key != "proxy" || len(items[1].Children) != 3 || !items[1].Children[0].Checked || items[1].Children[1].Key != "proxy:system" || items[1].Children[2].Key != "proxy:manual" || items[2].Key != "open" || !items[2].SeparatorBefore || items[3].Key != "update" || items[4].Key != "quit" {
		t.Fatal("fixed actions must follow the tab list")
	}
	if strings.Contains(tabs[0].Label, "运行中") {
		t.Fatal("status should be represented by icon")
	}
	if strings.Contains(tabs[0].Label, "First") || strings.Contains(tabs[0].AccessibilityLabel, "First") {
		t.Fatal("tray exposed conversation title")
	}
}

func TestTrayOnlyShowsTerminalRunCompletionAfterReopening(t *testing.T) {
	for _, tc := range []struct {
		name, terminal, status, reply, icon string
	}{
		{"cancelled while parked", "run:error", "cancelled", "", "close"},
		{"completed without another reply", "run:done", "done", "", "check"},
		{"completed after another reply", "run:done", "done", "Final reply", "check"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := desktopExtraRootsTestApp(t)
			tab := &conversation{ID: "parked-parent", RunID: "current", Busy: true}
			a.tabs = []*conversation{tab}
			apply := func(event string, p map[string]any) {
				p["sessionId"], p["runId"] = tab.ID, "current"
				a.applyEvent(event, p)
			}
			const completion = "2026-12-20T12:55:39+08:00"
			apply("run:attempt", map[string]any{})
			apply("run:stream", map[string]any{"content": "Waiting on another agent"})
			apply("run:waiting_children", map[string]any{"completedAt": completion, "inputTokens": 125})
			reopen := func() *conversation {
				t.Helper()
				waitExtraRootsWrites(t, a)
				stored, err := a.core.LoadSession(tab.ID)
				if err != nil {
					t.Fatal(err)
				}
				next := a.conversationFromSnapshot(stored)
				for _, message := range next.Messages {
					normalizeLoadedCancellation(message)
				}
				restoreRoundStats(next)
				if stat := next.uiState().Round[0]; stat == nil || !stat.AtReply || stat.CompletedAt != completion || stat.InputTokens != 125 {
					t.Fatalf("interim footer was not restored: %+v", stat)
				}
				return next
			}
			parked := reopen()
			if icon, _ := trayTabStatus(parked); icon != "info" || num(parked.Messages[0], "roundDoneAt") != 0 || str(parked.Messages[0], "runOutcome") != "" {
				t.Fatalf("parked reply was already marked completed: icon=%q row=%+v", icon, parked.Messages[0])
			}
			if tc.terminal == "run:done" {
				apply("run:attempt", map[string]any{})
				if tc.reply != "" {
					apply("run:stream", map[string]any{"content": tc.reply})
				}
			}
			apply(tc.terminal, map[string]any{"status": tc.status, "completedAt": completion, "inputTokens": 250})
			if icon, label := trayTabStatus(reopen()); icon != tc.icon {
				t.Fatalf("reopened tray icon=%q (%s), want %q", icon, label, tc.icon)
			}
		})
	}
}

func TestTrayDistinguishesLegacyInterimAndCompletedFooters(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	for _, tc := range []struct {
		id, icon string
		stats    map[string]any
	}{
		{"interim", "info", map[string]any{"atReply": true}},
		{"terminal", "check", map[string]any{"inputTokens": 100}},
	} {
		tab := &conversation{ID: tc.id, Messages: []map[string]any{{
			"role": "assistant", "content": "Saved reply", "roundDoneAt": int64(1797571496000), "roundStats": tc.stats,
		}}}
		a.persist(tab)
		waitExtraRootsWrites(t, a)
		stored, err := a.core.LoadSession(tab.ID)
		if err != nil {
			t.Fatal(err)
		}
		if icon, label := trayTabStatus(a.conversationFromSnapshot(stored)); icon != tc.icon {
			t.Errorf("legacy %s footer shows %q (%s), want %q", tc.id, icon, label, tc.icon)
		}
	}
}
