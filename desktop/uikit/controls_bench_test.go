package uikit

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Repeat typing/backspacing a prefix that matches every option, so this
// measures updates of retained rows rather than row construction.
func BenchmarkComboboxRetainedTyping(b *testing.B) {
	for _, n := range []int{26, 300, 1000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			options := make([]string, n)
			for i := range options {
				options[i] = fmt.Sprintf("Provider/Model-Family-%04d-Instruct", i)
			}
			value := ui.NewSignal("")
			tt := ui.NewTester(func() {
				ui.Current().DisableAnimations()
				ComboboxSignal(value, func() []string { return options }, ComboboxConfig{Label: "model"})
			}, 640, 400)
			b.Cleanup(tt.Close)
			if err := tt.Click("model"); err != nil {
				b.Fatal(err)
			}
			tt.Type("M")
			tt.Frame()
			if !tt.HasText(options[0]) {
				b.Fatal("popup not opened")
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tt.Type("o")
				tt.Frame()
				tt.Key(0, ui.KeyBackspace)
				tt.Frame()
			}
			b.StopTimer()
			if value.Peek() != "M" {
				b.Fatalf("unexpected value=%q", value.Peek())
			}
		})
	}
}
