package uikit

import (
	"fmt"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
)

func TestDashboardComponentsRenderFormattedData(t *testing.T) {
	tt := chineseTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(GapField)).Children(func() {
			WrapGrid("metrics", func() {
				MetricCard(MetricCardOptions{Key: "metric", Title: "Overview", Unit: "requests", Value: func() { MetricValue(ui.Text("42")) }, Details: func() {
					MetricPair("Completed", func() { ui.Text("40") })
					MetricProgress("progress", "Success", "95%", "Success ratio", "40 of 42", 0.95)
				}})
			})
			StackedBars(StackedBarOptions{Key: "bars", Label: "Activity bars", Categories: []string{"A", "B"}, Tips: []string{"A info", "B info"}, Series: []BarSeries{{Values: []float64{3, 4}, Color: ChartColor(0)}, {Values: []float64{1, 0}, Color: ChartColor(1)}}, Max: 5, Height: 100})
			CalendarHeatmap("calendar", []string{"M", "T", "W", "Th", "F", "Sa", "Su"}, 2, []HeatmapCell{{Label: "Day1", Tooltip: "first day", Ratio: .5, Active: true}, {Label: "Day2"}})
			Donut(DonutOptions{Label: "Activity share", LegendKey: "legend", Total: "10", Unit: "users", TotalTip: "total ten", Slices: chart.Pie([]float64{4, 6}, .03), Rows: []DonutLegendRow{{Name: "Alpha", Percent: "40%", Value: "4"}, {Name: "Beta", Percent: "60%", Value: "6"}}})
		})
	}, 650, 640)
	t.Cleanup(tt.Close)
	for _, label := range []string{"Overview", "42", "Completed", "95%", "Day1", "Day2", "Alpha", "Beta", "40%", "60%"} {
		if !tt.HasText(label) {
			t.Fatalf("missing dashboard label %q", label)
		}
	}
	day1, ok1 := tt.Find("Day1")
	day2, ok2 := tt.Find("Day2")
	if !ok1 || !ok2 || day1.X >= day2.X {
		t.Fatalf("heatmap cells not in weekday sequence: %+v %+v", day1, day2)
	}
}

// The surface palette must be resolved before mixing, and a mounted calendar
// must repaint its cells after switching between user-selected themes.
func TestHeatmapColorFollowsTheme(t *testing.T) {
	var ctx *ui.Context
	light, dark := ui.LightTheme(), ui.DarkTheme()
	light.SurfaceHover, light.Success = s.Hex("#eeeeee"), s.Hex("#00aa00")
	dark.SurfaceHover, dark.Success = s.Hex("#222222"), s.Hex("#99dd66")
	tt := ui.NewTester(func() {
		ctx = ui.Current()
		CalendarHeatmap("calendar", []string{"M", "T", "W", "Th", "F", "Sa", "Su"}, 0, []HeatmapCell{{Label: "12", Ratio: 1, Active: true}})
	}, 420, 160)
	t.Cleanup(tt.Close)
	for _, theme := range []*ui.Theme{light, dark} {
		ctx.SetTheme(theme)
		tt.Frame()
		expected := theme.SurfaceHover.Mix(theme.Success, .6)
		if n := renderedColorCount(tt, expected); n < 100 {
			t.Fatalf("heatmap missing mixed color %+v (dark=%v, pixels=%d)", expected, theme.Dark, n)
		}
	}
}

func renderedColorCount(tt *ui.Tester, expected s.Color) int {
	img := tt.Image()
	count := 0
	for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
		for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
			px := img.RGBAAt(x, y)
			if px.R == expected.R && px.G == expected.G && px.B == expected.B {
				count++
			}
		}
	}
	return count
}

func TestStackedBarDefaultDomainUsesStackTotals(t *testing.T) {
	o := StackedBarOptions{
		Categories: []string{"A", "B", "C"},
		Series: []BarSeries{
			{Values: []float64{3, 5, 1}},
			{Values: []float64{5, 2}},
		},
	}
	if got := stackedBarMaximum(o); got != 8 {
		t.Fatalf("automatic stacked bar domain=%v, want 8", got)
	}
	o.Max = 12
	if got := stackedBarMaximum(o); got != 12 {
		t.Fatalf("fixed stacked bar domain=%v, want 12", got)
	}
}

func sparseBarsFixture() StackedBarOptions {
	dates := make([]string, 30)
	tips := make([]string, 30)
	a := make([]float64, 30)
	b := make([]float64, 30)
	for i := range dates {
		dates[i] = fmt.Sprintf("day-%d", i+1)
		tips[i] = dates[i]
	}
	for _, i := range []int{0, 15, 29} {
		a[i], b[i] = 3, 2
	}
	return StackedBarOptions{
		Categories: dates, Tips: tips, Series: []BarSeries{
			{Values: a, Color: s.Hex("#8da5df")}, {Values: b, Color: s.Hex("#6fbf8f")},
		}, Max: 5, Height: 200,
	}
}

func BenchmarkSparseStackedBars(b *testing.B) {
	options := sparseBarsFixture()
	nodes := 0
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt := ui.NewTester(func() { StackedBars(options) }, 560, 240)
		nodes += tt.Stats().Made
		tt.Close()
	}
	b.ReportMetric(float64(nodes)/float64(b.N), "nodes/op")
}

func TestSparseStackedBarsPaintAndHoverOnlyActiveSegments(t *testing.T) {
	options := sparseBarsFixture()
	tt := ui.NewTester(func() { StackedBars(options) }, 560, 240)
	t.Cleanup(tt.Close)
	if made := tt.Stats().Made; made >= 45 {
		t.Fatalf("sparse 6-segment plot mounted excessive nodes: %d", made)
	}
	if renderedColorCount(tt, options.Series[0].Color) < 100 || renderedColorCount(tt, options.Series[1].Color) < 100 {
		t.Fatal("skipping empty segments removed a non-empty series")
	}
	// Find an interior pixel of the first rendered bar and hover it. The
	// actual data tip remains reachable through the native chart segment.
	img := tt.Image()
	want := options.Series[0].Color
	var point ui.Point
	found := false
	for x := 1; x < img.Bounds().Max.X-1 && !found; x++ {
		for y := 1; y < img.Bounds().Max.Y-1; y++ {
			matches := true
			for _, xy := range [][2]int{{x, y}, {x - 1, y}, {x + 1, y}, {x, y - 1}, {x, y + 1}} {
				c := img.RGBAAt(xy[0], xy[1])
				matches = matches && c.R == want.R && c.G == want.G && c.B == want.B
			}
			if matches {
				point = ui.Point{X: float32(x), Y: float32(y)}
				found = true
				break
			}
		}
	}
	if !found {
		t.Fatal("no active bar pixel")
	}
	tt.MoveTo(point)
	tt.Advance(time.Second)
	if !tt.HasText("day-1") {
		t.Fatal("active first bar no longer exposes its tooltip")
	}
}
