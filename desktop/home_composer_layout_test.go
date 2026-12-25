// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestHomeComposerUsesMoreSpaceOnlyOnHomepage(t *testing.T) {
	chat := &conversation{ID: "home-composer-size", Workspace: t.TempDir()}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{chat}}
	tt := ui.NewTester(a.view, 1400, 800)
	t.Cleanup(tt.Close)
	input := func() ui.Rect {
		t.Helper()
		b, ok := tt.Find(locales.Text("消息输入框"))
		if !ok {
			t.Fatal("missing composer")
		}
		return b
	}
	tt.Frame()
	normal := input()
	if normal.H >= 80 {
		t.Errorf("the windowed homepage composer is still too large: %v", normal)
	}

	label := locales.Text("消息输入框")
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Type("draft before maximizing")
	a.windowExpanded.Set(true)
	tt.Frame()
	wide := input()
	if !nearWidth(wide.W, normal.W) || wide.H > 100 || wide.H <= normal.H {
		t.Errorf("the expanded window should change only the composer height: normal=%v expanded=%v", normal, wide)
	}
	if chat.Draft != "draft before maximizing" || !tt.Focused(label) {
		t.Fatal("expanding the window lost the draft or input focus")
	}
	a.windowExpanded.Set(false)
	tt.Frame()
	if restored := input(); restored.W != normal.W || restored.H != normal.H {
		t.Errorf("restoring the window did not restore the normal dimensions: normal=%v restored=%v", normal, restored)
	}

	tt.Resize(620, 620)
	tt.Frame()
	narrow := input()
	if narrow.X < 0 || narrow.X+narrow.W > 620.5 || narrow.W >= wide.W {
		t.Errorf("the homepage must fit smaller windows: wide=%v narrow=%v", wide, narrow)
	}

	chat.Messages = []map[string]any{{"role": "user", "content": "A message"}}
	chat.publishChatRows()
	tt.Frame()
	if transcript := input(); transcript.H >= wide.H {
		t.Errorf("the transcript composer must not inherit the homepage height: %v", transcript)
	}
}

// The home configuration controls remain usable after the first turn: mode
// moves to the welcome header and model/reasoning share the compact footer.
func TestHomeComposerConfigurationMovesToConversation(t *testing.T) {
	conv := &conversation{ID: "home-config", Workspace: t.TempDir(), Model: "provider / model", Reasoning: "high"}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Current().DisableAnimations()
		a.chatColumn(1100)
	}, 1100, 720)
	t.Cleanup(tt.Close)
	find := func(label string) {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok || r.W <= 0 || r.H <= 0 {
			t.Fatalf("missing control %q (%v)", label, r)
		}
	}
	modeLabel, modelLabel, reasonLabel, inputLabel := locales.Text("对话模式"), "provider · model", locales.Text("思考强度"), locales.Text("消息输入框")
	checkHome := func() {
		t.Helper()
		for _, label := range []string{inputLabel, modeLabel, modelLabel, reasonLabel, locales.Text("新建会话")} {
			find(label)
		}
	}
	tt.Frame()
	tt.Frame()
	checkHome()
	find(locales.Text("欢迎页头像"))
	if err := tt.Click(modeLabel); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(locales.Text("聊天模式")); err != nil {
		t.Fatal(err)
	}
	if conv.ToolMode != backend.ChatMode {
		t.Fatalf("mode not applied: %q", conv.ToolMode)
	}
	if err := tt.Click(reasonLabel); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("medium"); err != nil {
		t.Fatal(err)
	}
	if conv.Reasoning != "medium" {
		t.Fatalf("reasoning not applied: %q", conv.Reasoning)
	}
	if err := tt.Click(modelLabel); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText(locales.Text("搜索模型或供应商")) {
		t.Fatal("home model menu did not open")
	}
	tt.Key(0, ui.KeyEscape)
	if err := tt.Click(inputLabel); err != nil {
		t.Fatal(err)
	}
	tt.Type("draft stays")
	tt.Resize(320, 720)
	tt.Frame()
	tt.Frame()
	checkHome()
	if err := tt.Click(modeLabel); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText(locales.Text("聊天模式")) {
		t.Fatal("mode menu did not open in the narrow composer")
	}
	tt.Key(0, ui.KeyEscape)
	if err := tt.Click(inputLabel); err != nil {
		t.Fatal(err)
	}
	conv.Messages = []map[string]any{{"role": "user", "content": "first turn"}}
	conv.publishChatRows()
	tt.Resize(1100, 720)
	tt.Frame()
	tt.Frame()
	for _, label := range []string{modeLabel, modelLabel, reasonLabel} {
		find(label)
	}
	if conv.Draft != "draft stays" || !tt.Focused(inputLabel) || conv.ToolMode != backend.ChatMode || conv.Reasoning != "medium" {
		t.Fatal("moving the controls changed the draft, focus, or conversation configuration")
	}
	mode, _ := tt.Find(modeLabel)
	input, _ := tt.Find(inputLabel)
	if mode.Y >= input.Y {
		t.Fatal("conversation mode remained in the composer instead of the welcome header")
	}
	count := 0
	for _, node := range tt.AccessAll() {
		if node.Name == modeLabel {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected one mode trigger, got %d", count)
	}
	if err := tt.Click(modeLabel); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText(locales.Text("标准模式")) {
		t.Fatal("the header mode menu did not open")
	}
}
