package uikit

import (
	"github.com/egoist/mygo/ui"
	"testing"
)

// The established UI-kit fixtures use Chinese labels; specify their locale
// explicitly rather than relying on the tester's default language.
func chineseTester(view func(), width, height int) *ui.Tester {
	tester := ui.NewTester(view, float32(width), float32(height))
	tester.SetLocale("zh-Hans")
	return tester
}

func TestKitTextAcceptsRegionalLocaleTags(t *testing.T) {
	for _, tc := range []struct{ locale, want string }{{"zh-CN", "关闭标签"}, {"zh-Hans-CN", "关闭标签"}, {"ja-JP", "タブを閉じる"}, {"ko-KR", "탭 닫기"}, {"en-GB", "Close tab"}} {
		t.Run(tc.locale, func(t *testing.T) {
			tt := ui.NewTester(func() { ui.Text(kitText("关闭标签")) }, 200, 100)
			t.Cleanup(tt.Close)
			tt.SetLocale(tc.locale)
			if _, ok := tt.Find(tc.want); !ok {
				t.Fatalf("missing %q", tc.want)
			}
		})
	}
}
