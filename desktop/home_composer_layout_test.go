// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"
	"testing"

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
	normal := input()
	if normal.W >= 800 || normal.H >= 130 {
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
	if wide.W < 820 || wide.H < 130 || wide.W <= normal.W || wide.H <= normal.H {
		t.Errorf("the expanded window did not get the roomy composer: normal=%v expanded=%v", normal, wide)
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
