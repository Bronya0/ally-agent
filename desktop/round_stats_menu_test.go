// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"testing"
	"time"

	"ally-dev/locales"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Finishing a streamed reply does not change its row identity. The footer must
// appear on the mounted reply and keep its menu anchored off the row.
func TestRoundStatsMenuStaysOpenUnderThePointer(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "conv", Messages: []map[string]any{
		{"role": "assistant", "content": "streamed reply"},
	}}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.chatMessages(conv, 720)
	}, 720, 430)
	t.Cleanup(tester.Close)
	copyButton := locales.Text("复制总结")
	if _, ok := tester.Find(copyButton); ok {
		t.Fatal("the reply already has a footer before completion")
	}
	viewport := conv.mountedChatList()
	conv.uiState().Round[0] = &roundStat{DurationMS: 1500, OutputTokens: 120, Done: true}
	conv.publishChatRows()
	tester.Frame()
	if conv.mountedChatList() != viewport || !tester.HasText("↑0 ↓120") {
		t.Fatalf("round metrics didn't reach the mounted viewport: %v", tester.Texts())
	}
	if err := tester.Hover("streamed reply"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("导出"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("导出回答") {
		t.Fatalf("the export panel did not open: %v", tester.Texts())
	}
	item, ok := tester.Find("导出回答")
	if !ok {
		t.Fatalf("missing the first entry: %v", tester.Texts())
	}
	tester.MoveTo(ui.Point{X: item.X + item.W/2, Y: item.Y + item.H/2})
	tester.Frame()
	if !tester.HasText("导出回答") || !tester.HasText("导出会话") {
		t.Fatalf("the panel closed as the pointer left the row: %v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	if tester.HasText("导出回答") {
		t.Fatal("Escape did not close the panel")
	}
}

// A round whose message row draws nothing yet (no first token, so no row to take
// a hover from) must still answer the pointer: its footer used to be left inert.
func TestRoundStatsMenuAnswersWithoutAHoveredRow(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "conv"}
	stat := &roundStat{DurationMS: 1500, OutputTokens: 120, Done: true}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(10)).Children(func() {
			a.roundStatsRow(conv, 0, stat, nil)
		})
	}, 420, 300)
	t.Cleanup(tester.Close)
	tester.Frame()
	tester.MoveTo(ui.Point{X: 80, Y: 12})
	tester.Frame()
	if _, ok := tester.Find(locales.Text("记录项目结论")); ok {
		t.Fatal("project conclusions still has a standalone action")
	}
	if err := tester.Click(locales.Text("快捷消息")); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText(locales.Text("保持代码整洁")) || !tester.HasText(locales.Text("记录项目结论")) {
		t.Fatalf("the quick-message menu is missing actions: %v", tester.Texts())
	}
}

func TestRoundStatsCompletionTimeFromLiveEventAndSavedHistory(t *testing.T) {
	a, _ := desktopExtraRootsTestApp(t)
	const timestamp = "2026-12-18T13:24:56+08:00"
	initial := &conversation{ID: "round-time", Workspace: t.TempDir(), Busy: true, RunID: "r",
		Messages: []map[string]any{{"role": "user", "content": "question"}, {"role": "assistant", "content": "answer"}}}
	a.tabs = []*conversation{initial}
	a.applyEvent("run:done", map[string]any{"runId": "r", "sessionId": initial.ID, "completedAt": timestamp,
		"durationMs": 1500, "inputTokens": 20, "outputTokens": 120, "steps": 3})
	check := func(conv *conversation, want string, haveSteps bool) {
		t.Helper()
		if stat := conv.uiState().Round[1]; (stat.Steps != nil) != haveSteps {
			t.Fatalf("unexpected step availability: %+v", stat)
		}
		tt := ui.NewTester(func() {
			ui.Current().SetTheme(a.theme())
			a.roundStatsRow(conv, 1, conv.uiState().Round[1], func() bool { return true })
		}, 720, 100)
		defer tt.Close()
		if !tt.HasExactText(want) || !tt.HasExactText("↑20 ↓120") || tt.HasExactText(fmt.Sprintf(locales.Text("%d 步"), 3)) != haveSteps {
			t.Fatalf("completion time, token counts and known steps must appear together: %v", tt.Texts())
		}
	}
	check(initial, "13:24", true)
	if err := a.core.SaveSession(snapshot(initial)); err != nil {
		t.Fatal(err)
	}
	saved, err := a.core.LoadSession(initial.ID)
	if err != nil {
		t.Fatal(err)
	}
	restored := &conversation{ID: saved.ID, Messages: saved.Messages}
	restoreRoundStats(restored)
	check(restored, "13:24", true)

	oldNative := &conversation{ID: "old-native", Messages: []map[string]any{
		{"role": "user"},
		{"role": "assistant", "roundDoneAt": int64(1797571496000), "roundStats": map[string]any{"inputTokens": 20, "outputTokens": 120}},
	}}
	restoreRoundStats(oldNative)
	check(oldNative, time.UnixMilli(1797571496000).Format("15:04"), false)

	oldWeb := &conversation{ID: "old-web", Messages: []map[string]any{
		{"role": "user"},
		{"role": "assistant", "completedAtText": "09:37", "roundDurationText": "1.5s", "runInputTokens": 20, "runOutputTokens": 120},
	}}
	restoreRoundStats(oldWeb)
	check(oldWeb, "09:37", false)
}
