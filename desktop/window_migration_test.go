// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"
	"testing"

	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestMainChromeKeepsDragAndComposerFooterReachable(t *testing.T) {
	chat := &conversation{ID: "chat", Workspace: t.TempDir(), ContextTokens: 3200,
		Messages: []map[string]any{{"role": "assistant", "content": strings.Repeat("Conversation paragraph.\n\n", 30)}}}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), explorer: true, tabs: []*conversation{chat}}
	tt := ui.NewTester(a.view, 1000, 620)
	t.Cleanup(tt.Close)
	tt.Drag(ui.Point{X: 630, Y: 22}, ui.Point{X: 640, Y: 22})
	if tt.WindowDrags() != 1 {
		t.Errorf("the title bar's empty space did not start a window drag")
	}
	if err := tt.Click(locales.Text("打开工作区历史")); err != nil {
		t.Error(err)
	} else if !tt.HasText(locales.Text("临时工作区")) {
		t.Error("title bar history button did not open its menu")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Resize(900, 560)
	chat.ContextTokens = 8300
	chat.publishFooter()
	tt.Frame()
	if !tt.HasText(fmtK(chat.ContextTokens)) {
		t.Error("the conversation's updated token count is missing")
	}
	if err := tt.Click(locales.Text("查看和切换历史会话")); err != nil {
		t.Error(err)
	} else if !a.current().uiState().SessionsOpen.Peek() {
		t.Error("composer footer did not receive the click")
	}
}

func TestRefreshingAndClosingMarkdownKeepsTheCurrentEditor(t *testing.T) {
	root := t.TempDir()
	newFile := func(text string) *workspaceFile {
		return &workspaceFile{Path: "notes.md", Editor: &editor.State{Buffer: editor.NewBuffer(text)}}
	}
	file := newFile("# First draft")
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), explorer: true,
		tabs: []*conversation{{ID: "chat", Workspace: root}}, workspaceFiles: map[string]*workspaceFile{workspaceKey(root): file}}
	tt := ui.NewTester(a.view, 1000, 620)
	t.Cleanup(tt.Close)
	click := func(action string) {
		t.Helper()
		if err := tt.Click(locales.Text(action)); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	for _, preview := range []bool{false, true} {
		if preview {
			click("预览")
		}
		// The file read is in flight; presses reach the real toolbar while
		// the completion is held here so there is no test-time I/O race.
		ctx, request := a.workspacePreview.beginLoad(root, file.Path)
		click("刷新")
		click("刷新")
		if ctx.Err() != nil || !a.workspacePreview.finishLoad(request) {
			t.Fatal("repeated refresh interrupted the pending read")
		}
		next := newFile("# Reloaded markdown")
		a.installWorkspaceFile(root, next)
		a.refreshWorkspaceFile(file) // a late action from the replaced toolbar
		tt.Frame()
		if a.activeFile() != next || next.MarkupPreview != preview || !a.workspaceFileCurrent(root, next) {
			t.Fatal("refresh lost the current file or changed its mode")
		}
		file = next
	}
	if !tt.HasText("Reloaded markdown") {
		t.Fatal("preview did not use the reloaded file")
	}
	a.notifySuccess(locales.Text("文件已刷新"))
	tt.Frame()
	click("关闭编辑器")
	if a.activeFile() != nil || !tt.HasText(locales.Text("消息输入框")) {
		t.Fatal("closing preview did not restore the conversation")
	}
}

func TestSettingsRailSwitchesTheMountedSection(t *testing.T) {
	a := settingsLayoutFixture()
	a.ready = true
	tt := ui.NewTester(a.view, 1000, 620)
	t.Cleanup(tt.Close)
	if err := tt.Click(locales.Text("关于")); err != nil {
		t.Fatal(err)
	}
	if !tt.HasExactText(locales.Text("关于 Ally")) {
		t.Fatal("the settings rail changed selection without showing the section")
	}
	if err := tt.Click(locales.Text("通用")); err != nil {
		t.Fatal(err)
	}
	if tt.HasExactText(locales.Text("关于 Ally")) {
		t.Fatal("returning to General left the About section mounted")
	}
	if err := tt.Click(locales.Text("网络")); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click(locales.Text("手动代理")); err != nil {
		t.Fatal(err)
	}
	if !tt.HasExactText(locales.Text("代理地址")) {
		t.Fatal("the manual proxy option did not reveal its address input")
	}
	if err := tt.Click(locales.Text("关闭代理")); err != nil {
		t.Fatal(err)
	}
	if tt.HasExactText(locales.Text("代理地址")) {
		t.Fatal("turning the proxy off left the manual field mounted")
	}
}
