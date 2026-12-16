package desktop

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestUserMessageDeleteWorksAfterBusyEnds(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "delete-after-busy", Busy: true}
	conv.Messages = []map[string]any{{"role": "user", "content": "帮我改一下这里"}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			a.userMessage(conv, 0, conv.Messages[0])
		})
	}, 600, 300)
	t.Cleanup(tt.Close)

	if err := tt.Hover("用户消息"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	conv.Busy = false
	conv.publishActivity()
	tt.Frame()
	if err := tt.Click("删除该提问及之后"); err != nil {
		t.Fatal(err)
	}
	if a.deletePrompt == nil || a.deletePrompt.MessageIndex != 0 {
		t.Fatal("删除按钮没有打开确认弹窗")
	}
}
