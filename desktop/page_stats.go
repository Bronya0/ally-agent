// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"fmt"
	"math"
	"time"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/i18n"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/chart"
)

var chartPalette = []s.Color{
	s.Hex("#8da5df"), s.Hex("#6fbf8f"), s.Hex("#e0a458"), s.Hex("#c98bd8"),
	s.Hex("#63b3d8"), s.Hex("#e85454"), s.Hex("#a0b46a"), s.Hex("#d88bb0"),
	s.Hex("#7f9ad6"), s.Hex("#bfa05f"),
}

// MyGo handles decimal rounding/grouping; only the token-specific unit choice
// lives here. Promote before rounding so a boundary never reads "1000k".
func statsNumber(value float64) string {
	units := [...]string{"", "k", "M", "B", "T"}
	i := 0
	for math.Abs(value) >= 999.95 && i < len(units)-1 {
		value /= 1000
		i++
	}
	return i18n.FormatNumber("en", value, i18n.NumberOptions{NoGrouping: true, MaxFractionDigits: 1}) + units[i]
}

func statsExact(value int) string {
	return i18n.FormatNumber("en", value, i18n.NumberOptions{Integer: true})
}

func statsTokens(value int) ui.Element {
	return uikit.Tooltip(ui.Text(statsNumber(float64(value))).Style(s.SingleLine(true)), statsExact(value)+" tokens")
}

// loadStats refills the dashboard. It runs when the page opens, so the card
// reflects the usage recorded up to the moment the page is entered.
func (a *desktop) loadStats() {
	go func() {
		stats := a.core.GetTokenStats()
		a.updateRegions([]string{"stats"}, func() {
			a.stats = stats
			a.statsChart = buildStatsBars(stats.Daily)
		})
	}()
}

func (a *desktop) statsPageBody() {
	if a.stats.Error != "" {
		notice("error", a.stats.Error, a.secondaryInk())
	}
	empty := a.stats.SummaryMonth.TotalTokens == 0 && a.stats.Summary7Days.TotalTokens == 0 && a.stats.SummaryToday.TotalTokens == 0
	if empty {
		emptyState(locales.Text("暂无用量数据"), locales.Text("开始对话后，这里会显示 token 用量与缓存命中率。"), a.secondaryInk())
		return
	}
	ui.Row().Key("stats-overview").Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Stretch), s.Gap(gapSection)).Children(func() {
		a.statsSummaryCard(locales.Text("今日"), a.stats.SummaryToday)
		a.statsSummaryCard(locales.Text("近 7 日"), a.stats.Summary7Days)
		a.statsSummaryCard(locales.Text("本月"), a.stats.SummaryMonth)
	})
	ui.Row().Key("stats-daily-panels").Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Stretch), s.Gap(gapSection)).Children(func() {
		a.statsBars()
		a.statsHeatmap()
	})
	ui.Row().Key("stats-donuts").Style(s.Width(s.Fill), s.Wrap(true), s.Align(s.Stretch), s.Gap(gapSection)).Children(func() {
		a.statsDonut(locales.Text("模型 · 近 7 日"), a.stats.ModelWeek)
		a.statsDonut(locales.Text("模型 · 本月"), a.stats.ModelMonth)
		a.statsDonut(locales.Text("工作区 · 近 7 日"), a.stats.WorkspaceWeek)
		a.statsDonut(locales.Text("工作区 · 本月"), a.stats.WorkspaceMonth)
	})
}

func (a *desktop) statsSummaryCard(title string, summary backend.TokenStatsSummary) {
	card("stats-summary-"+title, func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {

			ui.Text(title).Style(s.FontSize(fsSmall), s.TextColor(a.secondaryInk()))
			ui.Spacer()

			uikit.Tooltip(ui.Text(statsNumber(float64(summary.Requests))+locales.Text(" 次请求")).Style(s.FontSize(fsSmall), s.TextColor(a.secondaryInk()), s.NoWrap(true)), statsExact(summary.Requests)+locales.Text(" 次请求"))
		})
		ui.Row().Style(s.Gap(gapField), s.Align(s.Baseline)).Children(func() {
			statsTokens(summary.TotalTokens).Style(s.FontSize(fsDisplay), s.FontWeight(s.Bold))
			fieldNote("tokens", a.secondaryInk())
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(gapSection), s.Wrap(true)).Children(func() {
			ui.Row().Style(s.Gap(gapTight)).Children(func() {
				fieldNote(locales.Text("输入"), a.secondaryInk())
				statsTokens(summary.InputTokens).Style(s.FontSize(fsSmall))
			})
			ui.Row().Style(s.Gap(gapTight)).Children(func() {
				fieldNote(locales.Text("输出"), a.secondaryInk())
				statsTokens(summary.OutputTokens).Style(s.FontSize(fsSmall))
			})
		})
		ui.Row().Style(s.Gap(gapTight)).Children(func() {
			fieldNote(locales.Text("单次平均"), a.secondaryInk())

			statsTokens(summary.AvgPerRequest).Style(s.FontSize(fsSmall), s.TextColor(a.secondaryInk()))
		})
		ui.Row().Style(s.Width(s.Fill)).Children(func() {
			fieldNote(locales.Text("缓存命中"), a.secondaryInk())
			ui.Spacer()
			fieldNote(fmt.Sprintf("%.1f%%", summary.CacheHitRate*100), a.secondaryInk())
		})
		uikit.Tooltip(ui.Meter(summary.CacheHitRate, 0, 1, nil).Key("stats-cache-"+title).Style(s.Width(s.Fill), s.Height(4)).Label(title+locales.Text("缓存命中率")), locales.Text("命中 ")+statsExact(summary.CacheHitTokens)+locales.Text(" / 未命中 ")+statsExact(summary.CacheMissTokens)+" tokens")
		if summary.CacheWriteTokens > 0 {
			ui.Row().Style(s.Gap(gapTight)).Children(func() {
				fieldNote(locales.Text("缓存写入"), a.secondaryInk())

				statsTokens(summary.CacheWriteTokens).Style(s.FontSize(fsSmall), s.TextColor(a.secondaryInk()))
			})
		}
	}).Style(s.Basis(240), s.Grow(1), s.MinWidth(0)).Label(title + locales.Text("用量概览"))
}

// statsBarsData is the 30-day chart's derived series. The page rebuilds the
// widget tree every frame; dates/tips/slices change only when the snapshot does.
type statsBarsData struct {
	dates  []string
	input  []float64
	output []float64
	tips   []string
	max    float64
}

func buildStatsBars(daily []backend.TokenDailyStat) statsBarsData {
	data := statsBarsData{
		dates:  make([]string, len(daily)),
		input:  make([]float64, len(daily)),
		output: make([]float64, len(daily)),
		tips:   make([]string, len(daily)),
		max:    1.0,
	}
	for i, d := range daily {
		data.dates[i] = monthDay(d.Date)
		data.input[i] = float64(d.InputTokens)
		data.output[i] = float64(d.OutputTokens)
		if total := data.input[i] + data.output[i]; total > data.max {
			data.max = total
		}
		data.tips[i] = fmt.Sprintf(locales.Text("%s · 输入 %s · 输出 %s · 合计 %s tokens"), d.Date, statsExact(d.InputTokens), statsExact(d.OutputTokens), statsExact(d.InputTokens+d.OutputTokens))
	}
	return data
}

// statsBars draws the fixed 30-day stacked bar chart with mygo's chart package:
// a band scale places the bars and a linear scale their heights, so the axis
// ticks, the bar geometry and the hover target come from the package instead of
// being recomputed by hand against the plot box.
func (a *desktop) statsBars() {
	daily := a.stats.Daily
	card("stats-bars", func() {
		ui.Row().Style(s.Gap(gapField), s.Align(s.Center)).Children(func() {
			sectionTitle(locales.Text("近 30 天用量"))
			ui.Spacer()
			legendSwatch(locales.Text("输入"), chartPalette[0])
			legendSwatch(locales.Text("输出"), chartPalette[1])
		})
		if len(daily) == 0 {
			fieldNote(locales.Text("近 30 天暂无数据。"), a.secondaryInk())
			return
		}
		bars := a.statsChart
		if len(bars.dates) != len(daily) {
			bars = buildStatsBars(daily)
		}
		dates := bars.dates
		input := bars.input
		output := bars.output
		maxValue := bars.max
		x := chart.NewBand(dates...).Padding(0.28, 0.06)
		y := chart.NewLinear(0, maxValue).Nice(4)
		y.Format = statsNumber
		ticks := y.Ticks(4)

		chart.Plot(chart.Axes{Left: ticks, Label: func(_ chart.Side, tick chart.Tick) {

			ui.Text(tick.Label).Style(s.FontSize(fsTiny), s.TextColor(a.secondaryInk()), s.NoWrap(true))
		}}, func(area ui.Element) {
			area.Draw(func(p *ui.Painter, r ui.Rect) {
				for _, tick := range ticks {
					p.Line(r.X, chart.Y(r, tick.At), r.X+r.W, chart.Y(r, tick.At), 1, s.Palette.Border)
				}
			})
			for i := range daily {
				tip := bars.tips[i]
				// Stacked: input from zero, output on top of it.
				uikit.Tooltip(chart.Rect(x.Band(i), y.Span(0, input[i])).Style(s.Radius(2)).Style(s.Background(chartPalette[0])), tip)
				uikit.Tooltip(chart.Rect(x.Band(i), y.Span(input[i], input[i]+output[i])).Style(s.Radius(2)).Style(s.Background(chartPalette[1])), tip)
			}
		}).Key("stats-bars-plot").
			Label(locales.Text("近30天用量图")).Style(s.Height(200)).Style(s.Gap(gapInline))
		ui.Row().Style(s.Width(s.Fill)).Children(func() {
			fieldNote(monthDay(daily[0].Date), a.secondaryInk())
			ui.Spacer()
			fieldNote(monthDay(daily[len(daily)-1].Date), a.secondaryInk())
		})
	}).Style(s.Basis(400), s.Grow(1), s.MinWidth(0))
}

func monthDay(date string) string {
	if len(date) >= 10 {
		return date[5:10]
	}
	return date
}

func legendSwatch(label string, color s.Color) {
	ui.Row().Style(s.Gap(gapTight), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Width(8), s.Height(8), s.Radius(2), s.Background(color))
		fieldNote(label)
	})
}

// heatmapDay is one day of the month grid: the text and the tooltip are
// formatted once per month instead of once per frame.
type heatmapDay struct {
	label   string
	tooltip string
	ratio   float64
	value   int
}

// heatmapKey is the month plus a fingerprint of the day totals behind it.
type heatmapKey struct {
	month string
	sum   uint64
}

// statsHeatmap draws the current month as a 7-column weekday grid.
func (a *desktop) statsHeatmap() {
	c := ui.Current()
	card("stats-heatmap", func() {
		sectionTitle(locales.Text("当月热力图"))
		ui.Box().Style(s.Columns(s.Repeat(7, s.Fr(1))), s.Gap(gapTight)).Children(func() {
			for _, day := range []string{locales.Text("一"), locales.Text("二"), locales.Text("三"), locales.Text("四"), locales.Text("五"), locales.Text("六"), locales.Text("日")} {

				ui.Text(day).Style(s.FontSize(fsTiny), s.TextAlign(s.Center), s.TextColor(a.secondaryInk()))
			}
		})
		daily := a.stats.MonthDaily
		now := time.Now()
		// The month and the day totals are the whole input of the cells. Both go
		// into the key, so a new month, a new day or new numbers rebuild them.
		key := heatmapKey{month: now.Format("2006-01"), sum: 14695981039346656037}
		for _, d := range daily {
			for i := 0; i < len(d.Date); i++ {
				key.sum = (key.sum ^ uint64(d.Date[i])) * 1099511628211
			}
			key.sum = (key.sum ^ uint64(d.InputTokens)) * 1099511628211
			key.sum = (key.sum ^ uint64(d.OutputTokens)) * 1099511628211
		}
		first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
		daysInMonth := time.Date(now.Year(), now.Month()+1, 0, 0, 0, 0, 0, time.Local).Day()
		offset := (int(first.Weekday()) + 6) % 7 // Monday-first
		cells := offset + daysInMonth
		rows := (cells + 6) / 7
		grid := ui.Box().Key("heatmap-grid").Style(s.Columns(s.Repeat(7, s.Fr(1))), s.Gap(gapTight))
		days := new(memoOf[heatmapKey, []heatmapDay]).get(key, func(heatmapKey) []heatmapDay {
			byDay := make(map[string]int, len(daily))
			maxValue := 1
			for _, d := range daily {
				total := d.InputTokens + d.OutputTokens
				byDay[d.Date] = total
				if total > maxValue {
					maxValue = total
				}
			}
			monthDays := make([]heatmapDay, daysInMonth)
			for day := 1; day <= daysInMonth; day++ {
				date := time.Date(now.Year(), now.Month(), day, 0, 0, 0, 0, time.Local)
				dateKey := date.Format("2006-01-02")
				value := byDay[dateKey]
				monthDays[day-1] = heatmapDay{
					label:   fmt.Sprint(day),
					tooltip: fmt.Sprintf("%s · %s tokens", dateKey, statsExact(value)),
					ratio:   float64(value) / float64(maxValue),
					value:   value,
				}
			}
			return monthDays
		})
		grid.Children(func() {
			for i := 0; i < rows*7; i++ {
				day := i - offset + 1
				if day < 1 || day > daysInMonth {
					ui.Box().Style(s.Height(26))
					continue
				}
				data := days[day-1]
				fill := s.Palette.SurfaceHover
				if data.value > 0 {
					fill = fill.Mix(ui.Untrack(c.Theme).Success, float32(0.15+0.45*data.ratio))
				}
				cell := ui.Box().Style(s.Height(26), s.Radius(4), s.Background(fill), s.Align(s.Center), s.Justify(s.Center))
				uikit.Tooltip(cell, data.tooltip)
				cell.Children(func() { ui.Text(data.label).Style(s.FontSize(fsTiny), s.TextColor(s.Palette.Text)) })
			}
		})
		fieldNote(locales.Text("色彩越明显，用量越高"), a.secondaryInk())
	}).Style(s.Basis(400), s.Grow(1), s.MinWidth(0))
}

type statsDonutRow struct {
	name, legendTip, hoverTip, percent, value string
}

// The input is checked field by field by the heading's local memo. Derived
// labels and shares belong only to this card, including after same-size edits.
type statsDonutData struct {
	total                int
	totalLabel, totalTip string
	slices               []chart.Slice
	rows                 []statsDonutRow
}

func buildStatsDonut(stats []backend.TokenDimensionStat) statsDonutData {
	var data statsDonutData
	for _, item := range stats {
		data.total += item.InputTokens + item.OutputTokens
	}
	if data.total == 0 || len(stats) == 0 {
		return data
	}
	data.totalLabel = statsNumber(float64(data.total))
	data.totalTip = statsExact(data.total) + " tokens"
	values := make([]float64, len(stats))
	data.rows = make([]statsDonutRow, len(stats))
	for i, item := range stats {
		value := item.InputTokens + item.OutputTokens
		values[i] = float64(value)
		name := item.Name
		if name == "" {
			name = item.FullName
		}
		fullName := item.FullName
		if fullName == "" {
			fullName = name
		}
		percent := fmt.Sprintf("%.1f%%", float64(value)*100/float64(data.total))
		data.rows[i] = statsDonutRow{
			name:      name,
			legendTip: fmt.Sprintf(locales.Text("%s · 输入 %s · 输出 %s tokens"), fullName, statsExact(item.InputTokens), statsExact(item.OutputTokens)),
			hoverTip:  fmt.Sprintf(locales.Text("%s · 输入 %s · 输出 %s · %s"), name, statsExact(item.InputTokens), statsExact(item.OutputTokens), percent),
			percent:   percent,
			value:     statsNumber(float64(value)),
		}
	}
	data.slices = chart.Pie(values, 0.03)
	return data
}

type statsDonutSectorKey struct {
	cx, cy, outer float32
	slice         chart.Slice
}

// A sector changes with its live center, share or hover radius. Keep one path
// per slice so repainting does not rebuild its curves, without fixing geometry
// to an earlier layout or retaining paths for past snapshots.
type statsDonutSectorMemo = memoOf[statsDonutSectorKey, *ui.Path]

func statsDonutSector(key statsDonutSectorKey) *ui.Path {
	return chart.Sector(key.cx, key.cy, 47, key.outer, key.slice)
}

// statsDonut draws a ring with a legend: chart.Pie divides the circle, chart.Sector
// gives each slice's path and chart.SliceAt says which slice is under the pointer,
// so the ring is no longer painted as a fan of small quads.
func (a *desktop) statsDonut(title string, stats []backend.TokenDimensionStat) {
	card("donut-"+title, func() {

		sectionTitle(title)
		data := new(indexedMemo[backend.TokenDimensionStat, statsDonutData]).get(len(stats), "",
			func(i int) backend.TokenDimensionStat { return stats[i] },
			func() statsDonutData { return buildStatsDonut(stats) })
		if data.total == 0 || len(stats) == 0 {
			fieldNote(locales.Text("该区间暂无数据。"), a.secondaryInk())
			return
		}
		slices := data.slices
		ui.Row().Style(s.Gap(gapSection), s.Align(s.Center)).Children(func() {
			box := ui.Box().Style(s.Width(142), s.Height(142), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Label(title + locales.Text("环形图"))
			sectors := new([]statsDonutSectorMemo)
			if len(*sectors) != len(slices) {
				*sectors = make([]statsDonutSectorMemo, len(slices))
			}
			hover := ui.NewSignal(-1)
			box.OnHover(func(in bool) {
				if !in {
					hover.Set(-1)
				}
			}).OnPointerMove(func(px, py float32) {
				bounds := box.Bounds()
				if i, ok := chart.SliceAt(slices, px-bounds.W/2, py-bounds.H/2, 47, 63); ok {
					hover.Set(i)
				} else {
					hover.Set(-1)
				}
			})
			// The hovered sector grows: the paint reads the choice without
			// subscribing, and the watch below repaints when it changes.
			ui.Watch(hover.Get, func(_, _ int) { box.Repaint() })
			box.Draw(func(p *ui.Painter, r ui.Rect) {
				cx, cy := r.X+r.W/2, r.Y+r.H/2
				for i, slice := range slices {
					outer := float32(63)
					if i == hover.Peek() {
						outer = 67
					}
					path := (*sectors)[i].get(statsDonutSectorKey{cx, cy, outer, slice}, statsDonutSector)
					p.FillPath(path, chartPalette[i%len(chartPalette)])
				}
			})
			box.Children(func() {
				ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(2)).PassThrough(true).Children(func() {
					ui.Text(data.totalLabel).Style(s.FontSize(fsHeading), s.FontWeight(s.Bold))
					fieldNote("tokens", a.secondaryInk())
				})
			})
			ui.TooltipBase(box, data.totalTip, func(panel ui.Element) {
				ui.Text(func() string {
					if i := hover.Get(); i >= 0 {
						return data.rows[i].hoverTip
					}
					return data.totalTip
				})
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(gapInline)).Children(func() {

				for i, item := range data.rows {
					uikit.Tooltip(ui.Row().Key(widgetKey(title, "stats-legend", i)).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(gapField), s.Align(s.Center)), item.legendTip).Children(func() {

						ui.Box().Style(s.Width(8), s.Height(8), s.NoShrink(true), s.Radius(2), s.Background(chartPalette[i%len(chartPalette)]))
						ui.Text(item.name).Style(s.FontSize(fsTiny), s.SingleLine(true), s.Grow(1), s.MinWidth(0))

						ui.Text(item.percent).Style(s.FontSize(fsTiny), s.TextColor(a.secondaryInk()), s.Width(46), s.NoShrink(true), s.TextAlign(s.End), s.NoWrap(true))

						ui.Text(item.value).Style(s.Width(58), s.NoShrink(true), s.TextAlign(s.End), s.SingleLine(true), s.FontSize(fsTiny), s.TextColor(a.secondaryInk()))
					})
				}
			})
		})
	}).Style(s.Basis(400), s.Grow(1), s.MinWidth(0))
}
