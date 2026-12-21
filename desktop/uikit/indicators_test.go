package uikit

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestIndicatorAndFooterBadgeFollowTheme(t *testing.T) {
	var ctx *ui.Context
	light, dark := ui.LightTheme(), ui.DarkTheme()
	light.Surface, light.Accent = s.Hex("#eeeeee"), s.Hex("#a25900")
	dark.Surface, dark.Accent = s.Hex("#222222"), s.Hex("#ffbb55")
	dark.Success = s.Hex("#8822dd")
	// This color can be computed even outside a mounted component, and the
	// same token must follow both theme objects.
	mark := IndicatorInk(Success)
	if got := light.Resolve(mark); got != s.Hex("#25a66b") {
		t.Fatalf("light indicator = %v", got)
	}
	if got := dark.Resolve(mark); got != dark.Success {
		t.Fatalf("dark indicator = %v (want %v)", got, dark.Success)
	}
	tt := ui.NewTester(func() {
		ctx = ui.Current()
		FooterBadge("fixture", "SSH", "4", s.Palette.Accent, "servers", func() {})
	}, 240, 100)
	t.Cleanup(tt.Close)
	for _, theme := range []*ui.Theme{light, dark} {
		ctx.SetTheme(theme)
		tt.Frame()
		expected := theme.Surface.Mix(theme.Accent, .18)
		if n := renderedColorCount(tt, expected); n < 20 {
			t.Fatalf("badge missing themed fill %+v dark=%v pixels=%d", expected, theme.Dark, n)
		}
	}
}
