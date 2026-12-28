package uikit

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
)

var chartColors = [...]s.Color{
	s.Hex("#8da5df"), s.Hex("#6fbf8f"), s.Hex("#e0a458"), s.Hex("#c98bd8"),
	s.Hex("#63b3d8"), s.Hex("#e85454"), s.Hex("#a0b46a"), s.Hex("#d88bb0"),
	s.Hex("#7f9ad6"), s.Hex("#bfa05f"),
}

// ChartColor returns the kit's categorical palette, wrapping for long series.
func ChartColor(index int) s.Color { return chartColors[max(0, index)%len(chartColors)] }

type BarSeries struct {
	Values []float64
	Color  s.Color
}

type StackedBarOptions struct {
	Key              any
	Label            string
	Categories, Tips []string
	Series           []BarSeries
	Max              float64 // optional fixed upper bound; zero scales to the tallest stack
	Format           func(float64) string
	Height           float32
	Ink              []s.Color
}

// StackedBars presents non-negative values using MyGo's chart geometry and
// hover targets. Data ordering, labels and number formatting are supplied by
// the caller; neither the plot nor the kit knows what the metrics represent.
func StackedBars(o StackedBarOptions) ui.Element {
	if o.Height <= 0 {
		o.Height = 200
	}
	maximum := stackedBarMaximum(o)
	x := chart.NewBand(o.Categories...).Padding(0.28, 0.06)
	y := chart.NewLinear(0, maximum).Nice(4)
	if o.Format != nil {
		y.Format = o.Format
	}
	ticks := y.Ticks(4)
	return Chart(chart.Axes{Left: ticks, Label: func(_ chart.Side, tick chart.Tick) {
		Muted(tick.Label, FontTiny, o.Ink...).Style(s.NoWrap(true))
	}}, func(area ui.Element) {
		area.Draw(func(p *ui.Painter, r ui.Rect) {
			width := StrokeSize(p, 1)
			for _, tick := range ticks {
				p.Line(r.X, chart.Y(r, tick.At), r.X+r.W, chart.Y(r, tick.At), width, s.Palette.Border)
			}
		})
		for i := range o.Categories {
			var tip string
			if i < len(o.Tips) {
				tip = o.Tips[i]
			}
			var bottom float64
			for seriesIndex, series := range o.Series {
				// A zero-height segment cannot paint or receive a pointer.
				// Avoid mounting a native node and its tooltip for every
				// empty day/series; retain each non-empty segment's identity.
				if i >= len(series.Values) || series.Values[i] == 0 {
					continue
				}
				top := bottom + series.Values[i]
				bar := chart.Rect(x.Band(i), y.Span(bottom, top)).Key([2]int{i, seriesIndex}).Style(s.Radius(2), s.Background(series.Color))
				if tip != "" {
					Tooltip(bar, tip)
				}
				bottom = top
			}
		}
	}).Key(o.Key).Label(o.Label).Style(s.Height(o.Height), s.Gap(GapInline))
}

// Compute the default domain once, using actual stacks rather than each
// series' independent maximum. A fixed maximum retains the caller's scale.
func stackedBarMaximum(o StackedBarOptions) float64 {
	if o.Max > 0 {
		return max(1, o.Max)
	}
	maximum := float64(1)
	for i := range o.Categories {
		var total float64
		for _, series := range o.Series {
			if i < len(series.Values) {
				total += series.Values[i]
			}
		}
		maximum = max(maximum, total)
	}
	return maximum
}

type HeatmapCell struct {
	Label, Tooltip string
	Ratio          float64 // normalized [0,1] across the rendered period
	Active         bool    // distinguish a zero value from the lightest intensity
}

// CalendarHeatmap renders an aligned seven-column calendar from preformatted
// cells. The caller owns the date range, starting weekday, and metric values.
func CalendarHeatmap(key any, weekdays []string, offset int, cells []HeatmapCell, ink ...s.Color) {
	if len(weekdays) != 7 {
		return
	}
	offset = min(6, max(0, offset))
	ui.Box().Style(s.Columns(s.Repeat(7, s.Fr(1))), s.Gap(GapTight)).Children(func() {
		for _, day := range weekdays {
			Muted(day, FontTiny, ink...).Style(s.TextAlign(s.Center))
		}
	})
	count := ((offset + len(cells) + 6) / 7) * 7
	ctx := ui.Current()
	ui.Box().Key(key).Style(s.Columns(s.Repeat(7, s.Fr(1))), s.Gap(GapTight)).Children(func() {
		for i := 0; i < count; i++ {
			day := i - offset
			if day < 0 || day >= len(cells) {
				ui.Box().Style(s.Height(26))
				continue
			}
			entry := cells[day]
			background := s.Background(s.Palette.SurfaceHover)
			if entry.Active {
				strength := float32(0.15 + 0.45*min(1, max(0, entry.Ratio)))
				background = s.Background(func() s.Color {
					theme := ctx.Theme()
					// Palette tokens are not RGB colors until resolved.
					return theme.Resolve(s.Palette.SurfaceHover).Mix(theme.Resolve(s.Palette.Success), strength)
				})
			}
			cell := ui.Box().Style(s.Height(26), s.Radius(4), background, s.Align(s.Center), s.Justify(s.Center))
			Tooltip(cell, entry.Tooltip)
			cell.Children(func() { ui.Text(entry.Label).Style(s.FontSize(FontTiny), s.TextColor(s.Palette.Text)) })
		}
	})
}

type DonutLegendRow struct {
	Name, LegendTip, HoverTip, Percent, Value string
}

type DonutOptions struct {
	Label, LegendKey, Total, Unit, TotalTip string
	Slices                                  []chart.Slice
	Rows                                    []DonutLegendRow
	Ink                                     []s.Color
	Colors                                  []s.Color
}

type donutPathKey struct {
	cx, cy, outer float32
	slice         chart.Slice
}

type donutPathMemo struct {
	key  donutPathKey
	path *ui.Path
}

func (m *donutPathMemo) get(key donutPathKey) *ui.Path {
	if m.path == nil || m.key != key {
		m.key = key
		m.path = chart.Sector(key.cx, key.cy, 47, key.outer, key.slice)
	}
	return m.path
}

// Donut renders a native ring and its legend. A caller can calculate arbitrary
// slices with chart.Pie and supply their formatting, avoiding a second data
// model or a hard-coded unit. Geometry, hover, tooltip and path caching stay
// in the kit.
func Donut(o DonutOptions) ui.Element {
	color := func(i int) s.Color {
		if len(o.Colors) != 0 {
			return o.Colors[i%len(o.Colors)]
		}
		return ChartColor(i)
	}
	return ui.Row().Style(s.Gap(GapSection), s.Align(s.Center)).Children(func() {
		box := ui.Box().Style(s.Width(142), s.Height(142), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Label(o.Label)
		sectors := make([]donutPathMemo, len(o.Slices))
		hover := ui.NewSignal(-1)
		box.OnHover(func(in bool) {
			if !in {
				hover.Set(-1)
			}
		}).OnPointerMove(func(px, py float32) {
			bounds := box.Bounds()
			if i, ok := chart.SliceAt(o.Slices, px-bounds.W/2, py-bounds.H/2, 47, 63); ok {
				hover.Set(i)
			} else {
				hover.Set(-1)
			}
		})
		ui.Watch(hover.Get, func(_, _ int) { box.Repaint() })
		box.Draw(func(p *ui.Painter, r ui.Rect) {
			cx, cy := r.X+r.W/2, r.Y+r.H/2
			for i, slice := range o.Slices {
				outer := float32(63)
				if i == hover.Peek() {
					outer = 67
				}
				path := sectors[i].get(donutPathKey{cx, cy, outer, slice})
				p.FillPath(path, color(i))
			}
		})
		box.Children(func() {
			ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(2)).PassThrough(true).Children(func() {
				ui.Text(o.Total).Style(s.FontSize(FontHeading), s.FontWeight(s.Bold))
				FieldNote(o.Unit, o.Ink...)
			})
		})
		ui.TooltipBase(box, o.TotalTip, func(panel ui.Element) {
			ui.Text(func() string {
				if i := hover.Get(); i >= 0 && i < len(o.Rows) {
					return o.Rows[i].HoverTip
				}
				return o.TotalTip
			})
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(GapInline)).Children(func() {
			for i, item := range o.Rows {
				Tooltip(ui.Row().Key(fmt.Sprintf("%s-%d", o.LegendKey, i)).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(GapField), s.Align(s.Center)), item.LegendTip).Children(func() {
					LegendMarker(color(i))
					ui.Text(item.Name).Style(s.FontSize(FontTiny), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
					Muted(item.Percent, FontTiny, o.Ink...).Style(s.Width(46), s.NoShrink(true), s.TextAlign(s.End), s.NoWrap(true))
					Muted(item.Value, FontTiny, o.Ink...).Style(s.Width(58), s.NoShrink(true), s.TextAlign(s.End), s.SingleLine(true))
				})
			}
		})
	})
}
