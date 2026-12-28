package uikit

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// BenchmarkDiffRowsMount represents an expanded diff with 250 rendered lines.
func BenchmarkDiffRowsMount(b *testing.B) {
	b.ReportAllocs()
	for range b.N {
		tt := ui.NewTester(func() {
			ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				for i := range 250 {
					marker := "+"
					if i%2 == 0 {
						marker = "-"
					}
					DiffRow(marker, "  value := renderDiffRow(existingText, lineNumber)", "monospace", true, i+1, 32, false)
				}
			})
		}, 1000, 600)
		tt.Close()
	}
}
