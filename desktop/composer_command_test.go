// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/ui"
)

func TestMentionWaitsForResultsAndLeavesCaretAfterPath(t *testing.T) {
	conv := &conversation{ID: "mention", Draft: "查看 @ma"}
	a := &desktop{ready: true, page: "chat", tabs: []*conversation{conv}}
	tt := ui.NewTester(func() { a.composer(conv) }, 800, 400)
	t.Cleanup(tt.Close)
	if err := tt.Click("消息输入框"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEnd)
	mention := &conv.uiState().Mention
	mention.Loading = true
	mention.Open.Set(true)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	if len(a.notifications) != 0 || conv.Draft != "查看 @ma" || !mention.Open.Peek() {
		t.Fatal("Enter reached send while the file lookup was pending")
	}
	mention.Loading = false
	mention.Entries = []backend.WorkspacePathEntry{{Path: "src/main.go"}}
	a.publishComposerPickers(conv)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	tt.Type("这里")
	if conv.Draft != "查看 @src/main.go 这里" || mention.Open.Peek() {
		t.Fatalf("typing after completion changed the path or reopened the picker: %q", conv.Draft)
	}
}

// A skill takes arguments, so completing one leaves the space that starts them and
// hands the input back; a built-in command must stay whole so Enter runs it.
func TestTabCompletionAddsSpaceOnlyForSkills(t *testing.T) {
	conv := &conversation{ID: "cmd-tab-skill", Workspace: t.TempDir()}
	a := &desktop{ready: true, page: "chat", tabs: []*conversation{conv}, skills: []backend.SkillDefinition{{Name: "review-nav"}}}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.composer(conv)
	}, 800, 400)
	if err := tester.Click("消息输入框"); err != nil {
		t.Fatal(err)
	}
	tester.Type("/review-nav")
	tester.Key(0, ui.KeyTab)
	if got, want := conv.Draft, "/review-nav "; got != want {
		t.Fatalf("skill completion = %q, want %q", got, want)
	}
	if conv.uiState().CmdOpen.Peek() {
		t.Fatal("the command menu stayed open over the arguments of a skill")
	}
	tester.Type("src/app.go")
	if got, want := conv.Draft, "/review-nav src/app.go"; got != want {
		t.Fatalf("typing arguments produced %q, want %q", got, want)
	}
}

func TestTabCompletionMovesCaretToEnd(t *testing.T) {
	conv := &conversation{ID: "cmd-tab-caret"}
	a := &desktop{ready: true, page: "chat", tabs: []*conversation{conv}}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.composer(conv)
	}, 800, 400)
	if err := tester.Click("消息输入框"); err != nil {
		t.Fatal(err)
	}
	tester.Type("/session")
	tester.Key(0, ui.KeyTab)
	tester.Type(" x")
	if got, want := conv.Draft, "/sessions x"; got != want {
		t.Fatalf("typing after Tab completion produced %q, want %q", got, want)
	}
}

func TestTabCompletedCommandRunsOnEnterWithoutSpace(t *testing.T) {
	workspace := t.TempDir()
	conv := &conversation{ID: "cmd-tab-enter", Workspace: workspace}
	a := &desktop{ready: true, page: "chat", tabs: []*conversation{conv}}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.composer(conv)
	}, 800, 400)
	if err := tester.Click("消息输入框"); err != nil {
		t.Fatal(err)
	}
	tester.Type("/session")
	tester.Key(0, ui.KeyTab)
	tester.Key(0, ui.KeyEnter)
	if !conv.uiState().SessionsOpen.Peek() {
		t.Fatal("Enter after Tab completion did not run /sessions")
	}
}

func TestTabCompletedCommandRemainsClickable(t *testing.T) {
	workspace := t.TempDir()
	conv := &conversation{ID: "cmd-tab", Workspace: workspace}
	a := &desktop{ready: true, page: "chat", tabs: []*conversation{conv}}
	tester := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		a.composer(conv)
	}, 800, 400)
	if err := tester.Click("消息输入框"); err != nil {
		t.Fatal(err)
	}
	tester.Type("/session")
	if !conv.uiState().CmdOpen.Peek() {
		t.Fatal("typing a slash command did not open the command menu")
	}
	tester.Key(0, ui.KeyTab)
	if conv.Draft != "/sessions" {
		t.Fatalf("Tab completion = %q, want /sessions", conv.Draft)
	}
	if !conv.uiState().CmdOpen.Peek() {
		t.Fatal("Tab completion closed the command menu before the user could activate the command")
	}
	if got, want := conv.uiState().DraftCaret, len([]rune(conv.Draft)); got != want {
		t.Fatalf("caret index = %d, want end of completed command (%d)", got, want)
	}
	if err := tester.Click("/sessions"); err != nil {
		t.Fatal(err)
	}
	if !conv.uiState().SessionsOpen.Peek() {
		t.Fatal("clicking the completed /sessions command did not open the session picker")
	}
	tester.Frame()
	if _, ok := tester.Find("历史会话面板"); !ok {
		t.Fatal("session picker is not visible after switching from the command picker")
	}
	tester.Key(0, ui.KeyEscape)
	if conv.uiState().SessionsOpen.Peek() || !tester.Focused("消息输入框") {
		t.Fatal("Escape should close the session picker and retain input focus")
	}
}

func TestMentionPickerDoesNotAcceptIMECompositionKeys(t *testing.T) {
	conv := &conversation{ID: "mention-ime", Draft: "查看 @ma"}
	a := &desktop{ready: true, page: "chat", tabs: []*conversation{conv}}
	tt := ui.NewTester(func() { a.composer(conv) }, 800, 400)
	t.Cleanup(tt.Close)
	if err := tt.Click("消息输入框"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyEnd)
	m := &conv.uiState().Mention
	m.Entries = []backend.WorkspacePathEntry{{Path: "src/main.go"}, {Path: "src/mapper.go"}}
	m.Open.Set(true)
	a.publishComposerPickers(conv)
	tt.Frame()
	tt.Compose("文", 1)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	// Modified chords reach the native text editor; its OnTextKey
	// contract must still not dispatch a composing key to the picker.
	tt.Key(ui.Ctrl, ui.KeyEnter)
	if m.Index != 0 || !m.Open.Peek() || conv.Draft != "查看 @ma" || len(conv.Messages) != 0 {
		t.Fatalf("IME candidate navigation accepted a mention or sent the draft: %q / %d", conv.Draft, m.Index)
	}
	tt.Type("文件")
	if conv.Draft != "查看 @ma文件" {
		t.Fatalf("committing composition lost text: %q", conv.Draft)
	}
}
