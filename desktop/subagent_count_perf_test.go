package desktop

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestAgentPanelCountsIgnoreProgress(t *testing.T) {
	var p agentPanel
	row := map[string]any{"subId": "first", "status": "running"}
	p.publish(row)
	computations := 0
	tt := ui.NewTester(func() {
		counts := ui.NewMemo(func() [agentCountSize]int {
			computations++
			return p.counts()
		})
		ui.Text(func() string { return fmt.Sprint(counts.Get()) })
	}, 240, 80)
	t.Cleanup(tt.Close)
	tt.Frame()
	if !tt.HasText("[1 0 0 0 0]") {
		t.Fatal("initial count did not mount")
	}
	before := computations
	for i := range 20 {
		row["steps"] = i
		p.publish(row)
		tt.Frame()
	}
	if computations != before {
		t.Fatal("progress invalidated the agent status summary")
	}
	row["status"] = "waiting"
	p.publish(row)
	tt.Frame()
	if !tt.HasText("[0 1 0 0 0]") {
		t.Fatal("waiting status did not update the summary")
	}
	p.publish(map[string]any{"subId": "second", "status": "completed"})
	tt.Frame()
	if !tt.HasText("[0 1 1 0 0]") {
		t.Fatal("a new terminal child did not update the summary")
	}
	row["error"] = "cancelled"
	p.publish(row)
	tt.Frame()
	if !tt.HasText("[0 0 1 0 1]") {
		t.Fatal("cancelled error did not update the displayed status bucket")
	}
}

// Benchmark the live summary's reactive work, without the independent row
// rendering cost, when one of many agents sends progress updates.
func BenchmarkAgentPanelProgressSummary(b *testing.B) {
	for _, size := range []int{50, 300, 1000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			var p agentPanel
			for i := range size {
				p.publish(map[string]any{"subId": fmt.Sprint(i), "status": "running", "startTime": i + 1})
			}
			tt := ui.NewTester(func() {
				counts := ui.NewMemo(p.counts)
				ui.Text(func() string { return fmt.Sprint(counts.Get()[agentCountActive]) })
			}, 240, 80)
			defer tt.Close()
			tt.Frame()
			if !tt.HasText(fmt.Sprint(size)) {
				b.Fatal("summary did not mount")
			}
			row := map[string]any{"subId": "0", "status": "running", "startTime": 1}
			b.ReportAllocs()
			b.ResetTimer()
			for i := range b.N {
				row["steps"] = i
				p.publish(row)
				tt.Frame()
			}
			b.StopTimer()
			if !tt.HasText(fmt.Sprint(size)) {
				b.Fatal("progress changed the summary count")
			}
		})
	}
}
