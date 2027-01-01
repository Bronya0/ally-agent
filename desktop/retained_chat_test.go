// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"strings"
	"testing"
	"time"

	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestRetainedChatStreamAndFind(t *testing.T) {
	conv := &conversation{ID: "retained-chat", Messages: []map[string]any{{"role": "user", "content": "first prompt"}}, Busy: true}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	tt := ui.NewTester(a.view, 960, 720)
	t.Cleanup(tt.Close)
	list := conv.mountedChatList()
	if list == nil {
		t.Fatal("chat page did not mount its timeline")
	}
	for _, delta := range []string{"**streamed ", "answer**", " with needle"} {
		a.applyEvent("run:delta", map[string]any{"sessionId": conv.ID, "content": delta})
		tt.Frame()
	}
	if conv.mountedChatList() != list {
		t.Fatal("streaming replaced the conversation viewport")
	}
	if got := strings.Join(tt.Texts(), " "); !strings.Contains(got, "streamed answer with needle") {
		t.Fatalf("missing streamed answer: %v", tt.Texts())
	}
	if err := tt.Click(locales.Text("消息输入框")); err != nil {
		t.Fatal(err)
	}
	tt.Type("draft to keep")
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("needle")
	tt.Advance(150 * time.Millisecond)
	if s := &conv.uiState().Search; !s.Open.Peek() || s.Query != "needle" || len(s.cache) != 1 {
		t.Fatalf("search not bound to focused input: open=%v query=%q hits=%d", s.Open.Peek(), s.Query, len(s.cache))
	}
	tt.Key(0, ui.KeyEscape)
	tt.Type("!")
	if conv.uiState().Search.Open.Peek() || !strings.Contains(conv.Draft, "draft to keep") || !strings.Contains(conv.Draft, "!") {
		t.Fatalf("find did not restore composer focus: draft=%q", conv.Draft)
	}
	if conv.mountedChatList() != list || !slices.Contains(tt.Texts(), "first prompt") {
		t.Fatal("find replaced the timeline or dropped an existing message")
	}
}

func TestRetainedStartupAndComposerPicker(t *testing.T) {
	conv := &conversation{ID: "startup", Messages: []map[string]any{{"role": "user", "content": "saved prompt"}}}
	a := &desktop{page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	tt := ui.NewTester(a.view, 900, 650)
	t.Cleanup(tt.Close)
	if conv.mountedChatList() != nil {
		t.Fatal("timeline mounted before startup completed")
	}
	a.ready = true
	a.publishRoute()
	tt.Frame()
	if conv.mountedChatList() == nil {
		t.Fatal("startup completion did not mount the chat")
	}
	if err := tt.Click(locales.Text("消息输入框")); err != nil {
		t.Fatal(err)
	}
	tt.Type("/")
	st := conv.uiState()
	if !st.CmdOpen.Peek() {
		t.Fatal("slash did not open the command picker")
	}
	tt.Key(0, ui.KeyEscape)
	if st.CmdOpen.Peek() {
		t.Fatal("Escape did not dismiss the command picker")
	}
	tt.Type("draft")
	if conv.Draft != "/draft" {
		t.Fatalf("composer lost focus after dismissing picker: %q", conv.Draft)
	}
}
