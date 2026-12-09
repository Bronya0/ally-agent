package desktop

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestCaptionButtonsFillTitleBarHeight(t *testing.T) {
	for _, dark := range []bool{false, true} {
		theme := ui.LightTheme()
		if dark {
			theme = ui.DarkTheme()
		}
		background := theme.Surface.Mix(theme.Accent, 0.10)
		tt := ui.NewTester(func() {
			c := ui.Current()
			c.SetTheme(theme)

			ui.Row().Style(s.Height(48), s.Background(background)).Children(func() {
				windowButton("min", "最小化", "min", background, false, func() {})
				windowButton("max", "最大化", "max", background, false, func() {})
				windowButton("close", "关闭窗口", "close", background, true, func() {})
			})
		}, 300, 100)
		close, _ := tt.Find("关闭窗口")
		if close.Y != 0 || close.H != 48 {
			t.Fatalf("caption does not fill title bar: %v", close)
		}
	}
}
