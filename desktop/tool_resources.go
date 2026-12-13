// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"encoding/json"
	"fmt"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"sort"
	"strconv"
	"strings"
	"time"
)

const terminalOutputSize float32 = fsTool - 1

// toolCodeWindow shows a tool's code or terminal output. path names the file the
// text came from (it picks syntax highlighting); it is empty for terminal output.
// ink is the caller's secondary-text tone.
func toolCodeWindow(key, text string, expanded bool, path string, ink ...s.Color) {
	toolCodeWindowHeight(key, text, expanded, path, 240, false, ink...)
}

func toolCodeWindowHeight(key, text string, expanded bool, path string, height float32, maximum bool, ink ...s.Color) {
	body := func() { toolCodeLines(text, path, ink...) }
	if !expanded {
		ui.Box().Key(key).Style(s.Width(s.Fill), s.MaxHeight(150), s.Overflow(s.Clip), s.Background(s.Palette.Background), s.Radius(radiusSmall)).Children(body)
		return
	}
	// Long commands keep their row: the expanded window scrolls sideways as well
	// as down, so the end of a line is reachable instead of cut at the edge.
	scroll := ui.ScrollView().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Background(s.Palette.Background), s.Radius(radiusSmall), s.Overflow(s.ScrollBoth)).Key(key).Label(locales.Text("工具输出 ") + key)
	if maximum {

		scroll.Style(s.MaxHeight(height))
	} else {

		scroll.Style(s.Height(height))
	}
	scroll.Children(body)
}

// toolCodeLines draws the text itself; callers wrap it in the scroll area they want.
func toolCodeLines(text, path string, ink ...s.Color) {
	c := ui.Current()
	base := uikit.SecondaryInk(ink)
	size := readingCodeSize
	if path == "" {
		base = terminalOutputInk(ui.Untrack(c.Theme), ink...)
		size = terminalOutputSize
	}
	spans := codeSpansWithBase(text, path, base)
	ui.Spans(spans).Style(s.AlignSelf(s.Start), s.TextAlign(s.Start), s.Font(monoFamily), s.FontSize(size), s.NoShrink(true), s.Padding(2, 8, 4, 0), s.NoWrap(true)).Selectable()
}

type highlightCacheEntry struct {
	text, path string
	dark       bool
	accent     s.Color
	base       s.Color
	spans      []ui.Span
	bytes      int
}

// Admission bounds source bytes and a weighted span count, rather than just
// one source's size. The weight is an estimate, not actual heap accounting.
const (
	highlightCacheBudget = 256 << 10
	highlightSpanCost    = 48 // admission weight; ui.Span's actual size is larger
	highlightCacheSize   = 32
)

var (
	highlightCache      []highlightCacheEntry
	highlightCacheBytes int
)

// UI-thread-only bounded cache: repeated streaming frames do not retokenize
// unchanged previews. The oldest entries go first once the cache is full.
func codeSpans(text, path string, ink ...s.Color) []ui.Span {
	return codeSpansWithBase(text, path, uikit.SecondaryInk(ink))
}
func codeSpansWithBase(text, path string, base s.Color) []ui.Span {
	c := ui.Current()
	for _, entry := range highlightCache {
		if entry.text == text && entry.path == path && entry.dark == ui.Untrack(c.Theme).Dark && entry.accent == s.Palette.Accent && entry.base == base {
			return entry.spans
		}
	}
	// A tail or snippet can share the backing string of a whole file/log. Own
	// the bounded source before tokenizing: both the key and every span must
	// release that original source when its conversation is released.
	sourceBytes := len(text) + len(path)
	if sourceBytes <= highlightCacheBudget {
		text = strings.Clone(text)
		path = strings.Clone(path)
	}
	spans := buildCodeSpans(text, path, base)
	// A source that would take the whole budget is drawn but not kept, so one
	// huge file cannot push every other preview out on each frame.
	size := sourceBytes + len(spans)*highlightSpanCost
	if size > highlightCacheBudget {
		return spans
	}
	for len(highlightCache) > 0 && (len(highlightCache) >= highlightCacheSize || highlightCacheBytes+size > highlightCacheBudget) {
		highlightCacheBytes -= highlightCache[0].bytes
		copy(highlightCache, highlightCache[1:])
		highlightCache[len(highlightCache)-1] = highlightCacheEntry{}
		highlightCache = highlightCache[:len(highlightCache)-1]
	}
	highlightCache = append(highlightCache, highlightCacheEntry{text: text, path: path, dark: ui.Untrack(c.Theme).Dark, accent: s.Palette.Accent, base: base, spans: spans, bytes: size})
	highlightCacheBytes += size
	return spans
}
func buildCodeSpans(text, path string, base s.Color) []ui.Span {
	language := editor.LanguageFor(path)
	if language == nil || language.Tokenizer == nil {
		return []ui.Span{{Text: text, Style: s.TextColor(base)}}
	}
	var spans []ui.Span
	var state uint64
	var tokens []editor.Token
	first := true
	for line := range strings.SplitSeq(text, "\n") {
		if !first {
			spans = append(spans, ui.Span{Text: "\n"})
		}
		first = false
		tokens, state = language.Tokenizer.Tokenize(line, state, tokens[:0])
		lineFirst, runStart := len(spans), 0
		previous := base
		start := 0
		for _, token := range tokens {
			end := token.End
			if end <= start || end > len(line) {
				continue
			}
			color := base
			switch token.Kind {
			case editor.TokenKeyword, editor.TokenType, editor.TokenFunction:
				color = s.Palette.Accent
			case editor.TokenString, editor.TokenInserted:
				color = s.Palette.Success
			case editor.TokenNumber, editor.TokenConstant:
				color = s.Palette.Warning
			case editor.TokenComment:
				color = base
			case editor.TokenInvalid, editor.TokenDeleted:
				color = s.Palette.Danger
			}
			// Adjacent tokens with the same displayed style can share a span.
			// Extend their source slice without joining or copying their text.
			if len(spans) > lineFirst && previous == color {
				spans[len(spans)-1].Text = line[runStart:end]
			} else {
				runStart = start
				spans = append(spans, ui.Span{Text: line[start:end], Style: s.TextColor(color)})
			}
			previous = color
			start = end
		}
		if start < len(line) {
			if len(spans) > lineFirst && previous == base {
				spans[len(spans)-1].Text = line[runStart:]
			} else {
				spans = append(spans, ui.Span{Text: line[start:], Style: s.TextColor(base)})
			}
		}
	}
	return spans
}

var toolFieldLabels = map[string]string{"action": "操作", "localPath": "本地路径", "remotePath": "远端路径", "files": "文件", "dirs": "目录", "bytes": "大小", "command": "命令", "cwd": "工作目录", "pid": "PID", "schedule": "调度", "nextRunAt": "下次执行", "prompt": "任务", "host": "主机", "port": "端口", "user": "用户", "description": "说明", "id": "ID", "instruction": "任务内容", "username": "用户", "fileCount": "文件", "dirCount": "目录", "totalBytes": "大小", "target": "目标", "alias": "服务器", "riskLevel": "风险级别", "timeoutSeconds": "超时秒数", "outputBytes": "输出大小", "exitCode": "退出码", "model": "模型", "width": "宽度", "height": "高度", "error": "失败原因"}

func toolFields(data map[string]any, keys []string, ink ...s.Color) {
	for _, k := range keys {
		valueText := resourceFieldValue(k, data)
		if valueText == "" {
			continue
		}
		label := locales.Text(toolFieldLabels[k])
		if label == "" {
			label = k
		}
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(gapField), s.Align(s.Start)).Children(func() {
			ui.Text(label+":").Style(s.Width(76), s.NoShrink(true), s.FontSize(fsTiny), s.TextColor(uikit.SecondaryInk(ink)))
			ui.Text(valueText).Style(s.FontSize(fsSmall), s.Grow(1), s.MinWidth(0)).Selectable()
		})
	}
}

func (a *desktop) toolResourceCards(key, kind string, result map[string]any, open bool) {
	collection := map[string]string{"service": "services", "scheduled_task": "tasks", "ssh_cluster": "servers"}[kind]
	items, isList := result[collection].([]any)
	if kind == "service" {
		if max := int(num(result, "maxActive")); max > 0 {
			fieldNote(fmt.Sprintf(locales.Text("运行中 %d / %d"), int(num(result, "activeCount")), max), a.secondaryInk())
		}
		if output, ok := result["output"].(string); ok {
			if !open {
				output = tailLines(output, 6)
			}
			toolCodeWindow(key+"-output", output, open, "", a.secondaryInk())
			return
		}
	}
	if !isList {
		item := result
		if task, ok := result["task"].(map[string]any); ok {
			item = task
		}
		if str(item, "id") == "" && str(item, "name") == "" && str(item, "host") == "" && str(item, "alias") == "" {
			if text := commandOutput(result); text != "" {
				toolCodeWindow(key+"-output", tailLines(text, 6), false, "", a.secondaryInk())
			}
			return
		}
		items = []any{item}
	}
	if len(items) == 0 {
		fieldNote(locales.Text("暂无记录"), a.secondaryInk())
		return
	}
	// A stopped service keeps its full card only when the tool card is open:
	// a list that asked for finished services would otherwise fill the chat
	// with one card per dead process.
	type resourceEntry struct {
		index int
		item  any
	}
	shown := make([]resourceEntry, 0, len(items))
	hidden := 0
	for n, raw := range items {
		if kind == "service" && !open {
			item, ok := raw.(map[string]any)
			if ok && !serviceIsActive(str(item, "status")) {
				hidden++
				continue
			}
		}
		shown = append(shown, resourceEntry{index: n, item: raw})
	}
	var cards ui.Element

	if kind == "ssh_cluster" && isList {
		cards = ui.ScrollView().Key(key+"-servers").Style(s.MaxHeight(320), s.NoShrink(true)).Label(locales.Text("SSH 服务器"))
	} else {
		cards = ui.Column()
	}

	cards.Style(s.Width(s.Fill)).Style(s.MinWidth(0)).Style(s.Gap(gapField)).Children(func() {

		for _, entry := range shown {
			n, raw := entry.index, entry.item
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			ui.Column().Key(fmt.Sprintf("%s-resource-%d", key, n)).Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(8, 10), s.Gap(gapTight), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(radiusCard), s.Background(s.Palette.Surface)).Children(func() {
				title := str(item, "name")
				if title == "" {
					title = str(item, "alias")
				}
				if title == "" {
					title = str(item, "id")
				}
				ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(gapInline), s.Align(s.Center)).Children(func() {
					ui.Text(title).Style(s.FontSize(fsSmall), s.FontWeight(s.Bold), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
					status := str(item, "status")
					if kind == "scheduled_task" {
						status = str(item, "lastStatus")
						if boolOf(item, "running") {
							status = "running"
						}
						if status == "" {
							status = "idle"
						}
					}
					if status != "" {
						chip(resourceStatus(status), toneColor(status, a.secondaryInk()), s.Palette.Background)
					}
				})
				resourceMetaChips(item, title)
				resourceTextLines(item, a.secondaryInk())
				resourceDetailLine(item, a.secondaryInk())
			})
		}
		if hidden > 0 {
			fieldNote(fmt.Sprintf(locales.Text("另有 %d 个已停止的服务，展开卡片查看"), hidden), a.secondaryInk())
		}
	})
}

// serviceIsActive reports a service the card shows without expanding it.
func serviceIsActive(status string) bool {
	return status == "running" || status == "starting"
}

// 资源卡把工具的字段分三类画，而不是一个字段一行：短值排成一行标签，长文本压成
// 一行省略，时间与毫秒数这类零碎值并为一行。三个字段表在包加载时切一次，
// 不再每帧对同一句话做 Fields。
var (
	resourceMetaFields   = strings.Fields("host port username riskLevel")
	resourceTextFields   = strings.Fields("description command cwd instruction error")
	resourceDetailFields = strings.Fields("schedule nextRunAt pid timeoutSeconds outputBytes")
)

// riskLevelText 把后端的 low/high 译成中文；原始值仍然参与颜色判断，
// 所以没有落进这张表的值会原样显示，不会变成空白。
var riskLevelText = map[string]string{"low": "低", "high": "高", "medium": "中"}

// resourceFieldValue 把字段渲染成一行文本。schedule、nextRunAt 和字节数在这里
// 统一转换，三类卡片和 toolFields 因此不会各写一份格式。先判字段是否存在，
// 所以 nextRunAt 为 0 能显示成“—”，而缺失的字段什么都不画。
func resourceFieldValue(k string, item map[string]any) string {
	raw, exists := item[k]
	if !exists || raw == nil {
		return ""
	}
	switch k {
	case "schedule":
		encoded, _ := json.Marshal(raw)
		var schedule backend.ScheduledTaskSchedule
		if json.Unmarshal(encoded, &schedule) == nil {
			return scheduleText(schedule)
		}
	case "nextRunAt":
		if ms := int64(num(item, k)); ms > 0 {
			return time.UnixMilli(ms).Format("01-02 15:04:05")
		}
		return "—"
	case "totalBytes", "bytes", "outputBytes":
		if size := int64(num(item, k)); size > 0 {
			return fmtBytes(size)
		}
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(raw))
}

// resourceMetaChips 把短字段排成一行标签：端口、用户、风险级别以前各占一行。
// 和标题重复的值直接跳过，ssh 节点的 host 通常就等于别名，没必要再写一遍。
func resourceMetaChips(item map[string]any, title string) {
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Wrap(true), s.Gap(gapTight), s.Align(s.Center)).Children(func() {
		for _, k := range resourceMetaFields {
			value := resourceFieldValue(k, item)
			if value == "" || value == title {
				continue
			}
			label := toolFieldLabels[k]
			if label == "" {
				label = k
			}
			if k == "riskLevel" {
				if zh := riskLevelText[strings.ToLower(value)]; zh != "" {
					value = zh
				}
				// 风险是这一行里唯一需要靠颜色区分的值，low 绿、high 红。
				pill(label+" "+value, pillToneOf(str(item, k)))
				continue
			}
			neutralChip(label + " " + value)
		}
	})
}

// resourceTextLines 给长文本一行位置并带省略号，全文放进悬停提示：服务器的说明、
// 服务的启动命令以前会把卡片撑开好几行。
func resourceTextLines(item map[string]any, ink ...s.Color) {

	for _, k := range resourceTextFields {
		value := resourceFieldValue(k, item)
		if value == "" {
			continue
		}
		label := toolFieldLabels[k]
		if label == "" {
			label = k
		}
		color := uikit.SecondaryInk(ink)
		if k == "error" {
			color = s.Palette.Danger
		}
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(gapField), s.Align(s.Center)).Children(func() {
			// 标签列固定宽，并且不许折行：工作目录、任务内容这类四个字的标签会
			// 折成两行，把一整张紧凑卡片又拉高一行。
			ui.Text(label+":").Style(s.Width(64), s.NoShrink(true), s.FontSize(fsTiny), s.TextColor(color), s.NoWrap(true))
			uikit.Tooltip(ui.Text(value).Style(s.FontSize(fsSmall), s.TextColor(color), s.Grow(1), s.MinWidth(0), s.SingleLine(true)), value)
		})
	}
}

// resourceDetailLine 把时间、PID、大小这类零碎值并成一行，用 · 分隔，
// 不再一个字段占一整行。
func resourceDetailLine(item map[string]any, ink ...s.Color) {
	parts := make([]string, 0, len(resourceDetailFields))
	for _, k := range resourceDetailFields {
		value := resourceFieldValue(k, item)
		if value == "" {
			continue
		}
		label := toolFieldLabels[k]
		if label == "" {
			label = k
		}
		parts = append(parts, label+" "+value)
	}
	if len(parts) == 0 {
		return
	}
	ui.Text(strings.Join(parts, " · ")).Style(s.FontSize(fsTiny), s.TextColor(uikit.SecondaryInk(ink)), s.SingleLine(true))
}

type splitDiffRow struct {
	left, right             string
	removed, added          bool
	leftNumber, rightNumber int
	leftOrder, rightOrder   int
	leftPresent             bool
	rightPresent            bool
	gap                     int
}

type diffDisplayLine struct {
	text    string
	number  int
	order   int
	changed bool
	gap     int
}

// isHunkHeader reports a unified-diff hunk line ("@@ -90,7 +90,7 @@"), which
// the card drops: every row already carries its own number, so the header only
// repeats bookkeeping the reader cannot use.
func isHunkHeader(text string) bool {
	return strings.HasPrefix(text, "@@ -") && strings.Contains(text, " +")
}

// foldedDiffLineCount recognizes the edit preview's omitted context marker.
func foldedDiffLineCount(line string) int {
	const prefix, suffix = " … ", " unchanged lines …"
	if !strings.HasPrefix(line, prefix) || !strings.HasSuffix(line, suffix) {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(line, prefix), suffix))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func splitDiffRows(lines []diffVisibleLine) []splitDiffRow {
	// Tabs are expanded once while deriving the memoized display rows, rather
	// than in every code line on every frame.
	for n := range lines {
		lines[n].text = strings.ReplaceAll(lines[n].text, "\t", "    ")
	}
	var rows []splitDiffRow
	for i := 0; i < len(lines); {
		l := lines[i]
		if l.gap > 0 {
			text := diffGapText(l.gap)
			rows = append(rows, splitDiffRow{left: text, right: text, leftOrder: i, rightOrder: i, leftPresent: true, rightPresent: true, gap: l.gap})
			i++
			continue
		}
		if strings.HasPrefix(l.text, "-") && !strings.HasPrefix(l.text, "---") {
			type orderedLine struct {
				text  string
				order int
			}
			var removed, added []orderedLine
			for i < len(lines) && lines[i].gap == 0 && strings.HasPrefix(lines[i].text, "-") && !strings.HasPrefix(lines[i].text, "---") {
				removed = append(removed, orderedLine{text: lines[i].text, order: i})
				i++
			}
			for i < len(lines) && lines[i].gap == 0 && strings.HasPrefix(lines[i].text, "+") && !strings.HasPrefix(lines[i].text, "+++") {
				added = append(added, orderedLine{text: lines[i].text, order: i})
				i++
			}
			count := max(len(removed), len(added))
			for n := 0; n < count; n++ {
				row := splitDiffRow{}
				if n < len(removed) {
					row.left = removed[n].text
					row.leftOrder = removed[n].order
					row.leftPresent = true
					row.removed = true
				}
				if n < len(added) {
					row.right = added[n].text
					row.rightOrder = added[n].order
					row.rightPresent = true
					row.added = true
				}
				rows = append(rows, row)
			}
			continue
		}
		if strings.HasPrefix(l.text, "+") && !strings.HasPrefix(l.text, "+++") {
			rows = append(rows, splitDiffRow{right: l.text, rightOrder: i, rightPresent: true, added: true})
		} else {
			rows = append(rows, splitDiffRow{left: l.text, right: l.text, leftOrder: i, rightOrder: i, leftPresent: true, rightPresent: true})
		}
		i++
	}
	oldLine, newLine := 0, 0
	for n := range rows {
		row := &rows[n]
		if row.gap > 0 {
			oldLine += row.gap
			newLine += row.gap
			continue
		}
		if isHunkHeader(row.left) {
			fields := strings.Fields(row.left)
			if len(fields) >= 3 {
				oldLine, _ = strconv.Atoi(strings.Split(strings.TrimPrefix(fields[1], "-"), ",")[0])
				newLine, _ = strconv.Atoi(strings.Split(strings.TrimPrefix(fields[2], "+"), ",")[0])
			}
			continue
		}
		if strings.HasPrefix(row.left, "---") || strings.HasPrefix(row.right, "+++") {
			continue
		}
		if row.leftPresent && oldLine > 0 {
			row.leftNumber = oldLine
			oldLine++
		}
		if row.rightPresent && newLine > 0 {
			row.rightNumber = newLine
			newLine++
		}
	}
	return rows
}

func singleColumnDiffRows(rows []splitDiffRow) []diffDisplayLine {
	visible := make([]diffDisplayLine, 0, len(rows)*2)
	for _, row := range rows {
		if row.gap > 0 {
			continue
		}
		// The hunk header is dropped here rather than while splitting, because
		// splitting still needs its line numbers to label the rows below it.
		if isHunkHeader(row.left) {
			continue
		}
		if row.removed || row.added {
			if row.removed && row.leftPresent {
				visible = append(visible, diffDisplayLine{text: row.left, number: row.leftNumber, order: row.leftOrder, changed: true})
			}
			if row.added && row.rightPresent {
				visible = append(visible, diffDisplayLine{text: row.right, number: row.rightNumber, order: row.rightOrder, changed: true})
			}
			continue
		}
		if row.leftPresent {
			visible = append(visible, diffDisplayLine{text: row.left, number: row.leftNumber, order: row.leftOrder})
		} else if row.rightPresent {
			visible = append(visible, diffDisplayLine{text: row.right, number: row.rightNumber, order: row.rightOrder})
		}
	}
	sort.SliceStable(visible, func(i, j int) bool { return visible[i].order < visible[j].order })
	return visible
}

// diffColors keeps the established diff palette, independently of status colors.
func diffColors(t *ui.Theme, changed, removed bool) (s.Color, s.Color) {
	if !changed {
		if t.Dark {
			return s.Transparent, s.Hex("#d4d4d4")
		}
		return s.Transparent, s.Hex("#3a3f45")
	}
	if removed {
		if t.Dark {
			return s.Transparent, s.Hex("#f0b5b5")
		}
		return s.Transparent, s.Hex("#a33a3a")
	}
	if t.Dark {
		return s.RGBA(78, 200, 126, 0.10), s.Hex("#8fd4b4")
	}
	return s.RGBA(22, 163, 74, 0.10), s.Hex("#14683c")
}

// diffGapText labels the row that stands in for skipped unchanged lines.
func diffGapText(rows int) string {
	if rows == 1 {
		return "1 unchanged line"
	}
	return fmt.Sprintf("%d unchanged lines", rows)
}

func diffLine(text string, changed bool, number int, ink ...s.Color) {
	diffLineLayout(text, changed, number, 42, false, ink...)
}

func diffLineLayout(text string, changed bool, number int, numberWidth float32, noWrap bool, ink ...s.Color) {
	c := ui.Current()
	marker, body := " ", text
	if text != "" && (text[0] == '+' || text[0] == '-' || text[0] == ' ') {
		marker, body = text[:1], text[1:]
	}
	if body == "" {
		body = " "
	}
	label := " "
	if number > 0 {
		label = strconv.Itoa(number)
	}
	// The row tint depends on the active theme; rebuild only this row when the
	// theme changes instead of capturing a one-time Window value.
	ui.DynamicOn(c.Theme, func(theme *ui.Theme) {
		fill, color := diffColors(theme, changed, marker == "-")
		// 记号独立成列放在行号左边：记号列和行号列宽度固定，上下文行也画一个空格占位，
		// 所以三列始终对齐；列间留固定间距，记号不再和行号、代码粘在一起。
		// 三列用同一行高，行高加内边距正好等于最小行高，文字在行底色里上下留白一致；
		// 折行的长行会让记号和行号居中于整块，代码仍从第一行起排。
		row := ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.MinHeight(22), s.Padding(1, 8), s.Gap(uikit.GapTight), s.Align(s.Center), s.Background(fill))
		row.Children(func() {
			ui.Text(marker).Style(s.Width(diffMarkerWidth), s.NoShrink(true), s.Font(monoFamily), s.FontSize(fsDiff), s.FixedLineHeight(diffLineHeight), s.TextColor(color)).Unselectable()
			ui.Text(label).Style(s.Width(numberWidth), s.NoShrink(true), s.TextAlign(s.End), s.Font(monoFamily), s.FontSize(fsSmall), s.FixedLineHeight(diffLineHeight), s.TextColor(uikit.SecondaryInk(ink))).Unselectable()
			textStyle := s.Of(s.Font(monoFamily), s.FontSize(fsDiff), s.FixedLineHeight(diffLineHeight), s.TextColor(color), s.Grow(1), s.MinWidth(0))
			if noWrap {
				textStyle = s.Of(s.Font(monoFamily), s.FontSize(fsDiff), s.FixedLineHeight(diffLineHeight), s.TextColor(color), s.NoShrink(true), s.NoWrap(true))
			}
			ui.Text(body).Style(textStyle).Selectable()
		})
	})
}

func toolSourceWindow(key, text, path string, start int, ink ...s.Color) {
	body := func() {
		row := ui.Row().Style(s.Align(s.Start), s.Padding(2, 8, 4, 0), s.Gap(gapSection))
		gutter := new(lineMemo)
		row.Children(func() {
			ui.Text(gutter.get(lineKey{text, start}, lineNumberColumn)).Style(s.Font(monoFamily), s.FontSize(readingCodeSize), s.TextColor(uikit.SecondaryInk(ink)), s.FixedLineHeight(20)).Unselectable()
			ui.Spans(codeSpans(text, path, ink...)).Style(s.Font(monoFamily), s.FontSize(readingCodeSize), s.FixedLineHeight(20), s.NoWrap(true)).Selectable()
		})
	}
	ui.Box().Key(key).Style(s.Width(s.Fill), s.MaxHeight(150), s.Overflow(s.Clip)).Children(body)
}

// lineNumberColumn builds the number column of a source window: every line of
// the text, counted up from the first number the window shows.
func lineNumberColumn(key lineKey) string {
	count := strings.Count(strings.TrimSuffix(key.text, "\n"), "\n") + 1
	var b strings.Builder
	b.Grow(count * 4)
	for n := 0; n < count; n++ {
		if n > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(strconv.Itoa(key.start + n))
	}
	return b.String()
}

// Terminal heading and transcript have different roles, especially on light
// surfaces. Secondary ink already supplies the readable transcript tone;
// fading it again would wash out the website's muted ink in the light preset.
// secondary 是调用方的次要文字色：Theme.TextMuted 现在只作占位淡色。
func commandLineInk(t *ui.Theme, secondary ...s.Color) s.Color {
	if t.Dark {
		return uikit.SecondaryInkOf(t, secondary...)
	}
	return t.Text.Mix(uikit.SecondaryInkOf(t, secondary...), 0.30)
}
func terminalOutputInk(t *ui.Theme, secondary ...s.Color) s.Color {
	return uikit.SecondaryInkOf(t, secondary...)
}
