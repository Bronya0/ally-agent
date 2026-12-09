package uikit

import (
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestErrorTextCanCopyFullDiagnostic(t *testing.T) {
	message := "网络错误：详细信息\n" + strings.Repeat("诊断内容 ", 60)
	tt := chineseTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {

			ErrorText(message)
		})
	}, 320, 150)
	tt.RightClickAt(ui.Point{X: 30, Y: 10})
	if err := tt.Click("复制错误全文"); err != nil {
		t.Fatal(err)
	}
	if tt.Clipboard() != message {
		t.Fatal("copied text lost part of the diagnostic")
	}
}
