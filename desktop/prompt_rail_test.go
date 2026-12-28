// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strconv"
	"testing"

	"ally-dev/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestPromptRailAfterCancelledCompaction(t *testing.T) {
	conv := &conversation{ID: "rail", Messages: []map[string]any{
		{"role": "user", "content": "first"},
		{"role": "assistant", "content": "temporary", compactPreviewFlag: true},
	}}
	a := &desktop{page: "chat", tabs: []*conversation{conv}, prefs: defaultPrefs()}
	a.prefs.ShowPromptRail = true
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { a.chatMessages(conv, 900) })
	}, 900, 350)
	defer tt.Close()
	tt.Frame()
	if _, ok := tt.Find(locales.Text("提问")); ok {
		t.Fatal("a single prompt should not display the rail")
	}
	const question = "question after preview"
	conv.Messages = append(conv.Messages,
		map[string]any{"role": "user", "content": question},
		map[string]any{"role": "assistant", "content": "shifted answer"})
	conv.publishChatRows()
	tt.Frame()
	if _, ok := tt.Find(locales.Text("提问")); !ok {
		t.Fatal("second prompt did not reveal the rail")
	}
	for i := range 8 {
		conv.Messages = append(conv.Messages,
			map[string]any{"role": "user", "content": "later " + strconv.Itoa(i)},
			map[string]any{"role": "assistant", "content": "another answer"})
	}
	conv.publishChatRows()
	tt.Frame()
	dropCompactPreview(conv)
	conv.publishChatRows()
	conv.chatTimeline().FollowLatest()
	tt.Frame()
	first, last := conv.mountedChatList().Visible()
	if row := conv.rowOfMessage(1); row >= first && row < last {
		t.Fatal("test requires a prompt outside the viewport")
	}
	if err := tt.Hover(question); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText(question) {
		t.Fatalf("missing prompt preview after cancellation: %v", tt.Texts())
	}
	if err := tt.Click(question); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	first, last = conv.mountedChatList().Visible()
	if row := conv.rowOfMessage(1); row < first || row >= last {
		t.Fatalf("jump missed shifted question: row %d, visible [%d,%d)", row, first, last)
	}
}
