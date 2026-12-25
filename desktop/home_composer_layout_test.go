// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestWorkspacePromptPillsFitTheirAvailableRow(t *testing.T) {
	const full = "ally 底部 Git 统计变更触发时机和工作区切换后自动刷新的验证"
	items := []string{"你好", "更新仓库", full}
	a := &desktop{prefs: defaultPrefs()}
	theme := a.theme()
	lastSent := ""
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(theme)
		workspacePromptRow(items, func(text string) { lastSent = text })
	}, 700, 160)
	t.Cleanup(tt.Close)
	button := func(text string) ui.Rect {
		t.Helper()
		el, ok := tt.AccessByRole(ui.RoleButton, locales.Text("发送消息")+" · "+text)
		if !ok {
			t.Fatalf("missing suggestion for %q", text)
		}
		return el.Bounds
	}

	want := ui.ShapeText(full, s.Of(s.Font(theme.Font), s.FontSize(fsSmall)), 0).Width
	wide := button(full)
	painted, hasFull := tt.Find(full)
	if !hasFull || painted.W+0.5 < want || wide.Y != button(items[0]).Y {
		t.Errorf("roomy suggestion truncated or wrapped early: text bounds=%v natural width=%v button=%v", painted, want, wide)
	}

	tt.Resize(260, 160)
	narrow := button(full)
	if narrow.W >= wide.W || narrow.X < 0 || narrow.X+narrow.W > 260.5 {
		t.Errorf("long suggestion must fit the narrowed row: wide=%v narrow=%v", wide, narrow)
	}
	if err := tt.Click(locales.Text("发送消息") + " · " + full); err != nil || lastSent != full {
		t.Errorf("narrow suggestion must still send the full original: got %q (%v)", lastSent, err)
	}
}

func TestDistinctWorkspacePromptsCanShareALongPrefix(t *testing.T) {
	prefix := strings.Repeat("工作区", 8)
	items := []string{prefix + "一", prefix + "二", prefix + "三"}
	tt := ui.NewTester(func() { workspacePromptRow(items, nil) }, 260, 160)
	t.Cleanup(tt.Close)
	for _, text := range items {
		el, ok := tt.AccessByRole(ui.RoleButton, locales.Text("发送消息")+" · "+text)
		if !ok || el.Bounds.W <= 0 || el.Bounds.X < 0 || el.Bounds.X+el.Bounds.W > 260.5 {
			t.Errorf("the cramped row lost a distinct suggestion: %q %v", text, el.Bounds)
		}
	}
}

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

// Home mode shares the greeting band above the input, while model and
// reasoning have their own row inside. All three return to the compact footer after the first turn.
func TestHomeComposerConfigurationMovesToFooter(t *testing.T) {
	conv := &conversation{ID: "home-config", Workspace: t.TempDir(), Model: "provider / model", Reasoning: "high"}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Current().DisableAnimations()
		a.chatColumn(1100)
	}, 1100, 720)
	t.Cleanup(tt.Close)
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok || r.W <= 0 || r.H <= 0 {
			t.Fatalf("missing control %q (%v)", label, r)
		}
		return r
	}
	modeLabel, modelLabel, reasonLabel, inputLabel := locales.Text("对话模式"), "provider · model", locales.Text("思考强度"), locales.Text("消息输入框")
	checkHome := func() {
		t.Helper()
		input := find(inputLabel)
		mode, model, reason := find(modeLabel), find(modelLabel), find(reasonLabel)
		footer := find(locales.Text("新建会话"))
		if mode.Y+mode.H > input.Y || model.Y < input.Y+input.H || reason.Y < input.Y+input.H ||
			model.X >= reason.X || !nearWidth(reason.X+reason.W, input.X+input.W) ||
			model.Y+model.H > footer.Y || reason.Y+reason.H > footer.Y {
			t.Fatalf("expected mode in greeting band and model/reasoning on their own row before the footer: mode %v model %v reasoning %v input %v footer %v", mode, model, reason, input, footer)
		}
	}
	tt.Frame()
	tt.Frame()
	checkHome()
	avatar, mode := find(locales.Text("欢迎页头像")), find(modeLabel)
	if mode.Y < avatar.Y || mode.Y+mode.H > avatar.Y+avatar.H+2 {
		t.Fatalf("mode must share the greeting row without pushing it upwards: avatar %v mode %v", avatar, mode)
	}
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
	conv.Messages = []map[string]any{{"role": "user", "content": "first turn"}}
	conv.publishChatRows()
	tt.Resize(1100, 720)
	tt.Frame()
	tt.Frame()
	input := find(inputLabel)
	for _, label := range []string{modeLabel, modelLabel, reasonLabel} {
		if r := find(label); r.Y < input.Y+input.H {
			t.Fatalf("%q did not move back below input: %v / %v", label, r, input)
		}
	}
	if conv.Draft != "draft stays" || !tt.Focused(inputLabel) || conv.ToolMode != backend.ChatMode || conv.Reasoning != "medium" {
		t.Fatal("moving the controls changed the draft, focus, or conversation configuration")
	}
}
