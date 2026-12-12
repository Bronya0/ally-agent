// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"testing"

	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func TestAskSubmitsWhenEveryTabHasAnAnswer(t *testing.T) {
	conv := &conversation{ID: "session"}
	ask := newAskForm("request", "call", []backend.AskQuestion{
		{ID: "q1", Question: "First question", Options: []backend.AskOption{{ID: "a", Label: "Option A", Description: "Option details"}}},
		{ID: "q2", Question: "Second question"},
	})
	conv.askValue().Set(ask)
	a := &desktop{}
	var sent []backend.AskSubmitRequest
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		a.askComposer(conv, ask, func(req backend.AskSubmitRequest) { sent = append(sent, req) })
	}, 800, 500)
	t.Cleanup(tt.Close)
	submit, custom := locales.Text("提交回答"), locales.Text("自定义回复")
	next, prev := locales.Text("下一题"), locales.Text("上一题")
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	checkSubmit := func(allowed bool) {
		t.Helper()
		if btn, ok := tt.AccessByRole(ui.RoleButton, submit); !ok || btn.Disabled == allowed {
			t.Fatalf("submit found=%v, disabled=%v; want allowed=%v", ok, btn.Disabled, allowed)
		}
	}
	checkSubmit(false)
	click("Option A")
	checkSubmit(false)
	click(next)
	click(custom)
	tt.Type("   ")
	checkSubmit(false)
	tt.Type("hello")
	tt.Key(0, ui.KeyBackspace)
	checkSubmit(true)
	click(prev)
	click("Option details")
	checkSubmit(false)
	click("Option A")
	checkSubmit(true)
	click(next)
	click(custom)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	checkSubmit(false)
	tt.Type(" final answer ")
	checkSubmit(true)
	click(submit)
	checkSubmit(false)
	if len(sent) != 1 {
		t.Fatalf("submitted %d requests, want one", len(sent))
	}
	req := sent[0]
	if req.AskID != "request" || req.SessionID != conv.ID || len(req.Answers) != 2 ||
		req.Answers[0].QuestionID != "q1" || !slices.Equal(req.Answers[0].SelectedOptionIDs, []string{"a"}) ||
		req.Answers[1].QuestionID != "q2" || req.Answers[1].CustomText != "final answer" {
		t.Fatalf("wrong answers submitted: %+v", req)
	}
}

func TestAskUsesOneChatPanelAndRestoresComposer(t *testing.T) {
	conv := &conversation{ID: "session", Busy: true, Draft: "draft to keep", Messages: []map[string]any{{"role": "user", "content": "prompt"}}}
	a := &desktop{ready: true, page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}}
	tt := ui.NewTester(a.view, 900, 800)
	t.Cleanup(tt.Close)
	a.applyEvent("tool:start", map[string]any{"sessionId": conv.ID, "toolCallId": "call", "name": "ask"})
	a.applyEvent("ask:ready", map[string]any{"sessionId": conv.ID, "toolCallId": "call", "askId": "request", "questions": []backend.AskQuestion{{ID: "q1", Question: "Pick one", Options: []backend.AskOption{{ID: "a", Label: "An option"}}}}})
	tt.Frame()
	submit := locales.Text("提交回答")
	panels := 0
	for _, control := range tt.AccessAll() {
		if control.Role == ui.RoleButton && control.Name == submit {
			panels++
		}
	}
	if panels != 1 {
		t.Fatalf("mounted %d Ask panels, want one", panels)
	}
	a.applyEvent("tool:result", map[string]any{"sessionId": conv.ID, "toolCallId": "call", "name": "ask", "result": map[string]any{"answers": []any{map[string]any{
		"question": "Pick one", "selections": []any{map[string]any{"label": "Recorded answer", "custom": true}},
	}}}})
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, submit); ok {
		t.Fatal("Ask form is still mounted after its tool completed")
	}
	if input, ok := tt.AccessNamed(locales.Text("消息输入框")); !ok || input.Value != "draft to keep" {
		t.Fatalf("regular composer did not restore its draft: %+v", input)
	}
	if !tt.HasText("Recorded answer") {
		t.Fatal("the answered question was not recorded in the transcript")
	}
}

func TestAskPasteInsertsImageNameAtCaret(t *testing.T) {
	conv := &conversation{ID: "session"}
	ask := newAskForm("request", "call", []backend.AskQuestion{{ID: "q1", Question: "选择"}})
	conv.askValue().Set(ask)
	a := &desktop{}
	tt := ui.NewTester(func() { a.askComposer(conv, ask, func(backend.AskSubmitRequest) {}) }, 800, 500)
	t.Cleanup(tt.Close)
	if err := tt.Click(locales.Text("自定义回复")); err != nil {
		t.Fatal(err)
	}
	tt.Type("前后")
	tt.Key(0, ui.KeyLeft)
	tt.SetClipboardData(clipboardPNG(t))
	tt.Key(ui.Cmd, ui.KeyV)
	if got := ask.questions[0].custom.Peek(); got != "前 img-1.png 后" {
		t.Fatalf("custom answer = %q", got)
	}
}
