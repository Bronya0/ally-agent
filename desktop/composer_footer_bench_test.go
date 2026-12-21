package desktop

import (
	"github.com/egoist/mygo/ui"
	"testing"
)

// An unrelated context/Git notification updates the footer frequently while a
// user may be browsing selectors. Measure the mounted fixed action group.
func BenchmarkComposerFooterActionRefresh(b *testing.B) {
	conv := &conversation{ID: "bench", Workspace: b.TempDir(), Model: "provider / model", Reasoning: "high", ExtraRoots: []string{"/fixture/extra"}}
	a := &desktop{prefs: defaultPrefs()}
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Row().Children(func() { a.composerInfoBarActions(conv, func() float32 { return 800 }) })
	}, 900, 160)
	b.Cleanup(tt.Close)
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		conv.publishFooter()
		tt.Frame()
	}
}
