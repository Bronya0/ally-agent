// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"strings"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Keep a bounded set of native previews even for very long tool groups.
const toolGroupPreviewLimit = 8

func toolGroupPreviewReady(m map[string]any, state string) bool {
	return !boolOf(m, "argsStreaming") || (state != "running" && state != "pending") || toolPurpose(m, nil) != ""
}

// toolGroupSummary describes one folded group by positions in its member
// list: latestReady is the newest member with a complete purpose or final arguments.
type toolGroupSummary struct {
	count, latestReady int
	ptcCount           int
	status             string
	mixed, allTrimmed  bool
	hasError           bool
}

// The transcript fragment is rebuilt on tool events, not on layout. Read the
// current group in one pass instead of replaying a second log of those events.
func summarizeToolGroup(t *conversation, members []int) toolGroupSummary {
	summary := toolGroupSummary{latestReady: -1, status: "success", allTrimmed: true}
	var read, command bool
	for pos, index := range members {
		m := t.Messages[index]
		state := toolState(m)
		summary.status = aggregateToolState(summary.status, state)
		summary.hasError = summary.hasError || state == "error"
		if toolGroupPreviewReady(m, state) {
			summary.latestReady = pos
		}
		summary.count++
		summary.allTrimmed = summary.allTrimmed && boolOf(m, "fastCompacted")
		switch {
		case isFoldablePTC(m):
			summary.ptcCount++
		case isFoldableCommand(m):
			command = true
		default:
			read = true
		}
	}
	summary.mixed = read && command || summary.ptcCount > 0 && (read || command)
	return summary
}

func (a *desktop) groupHeaderIcon(name, state string, open bool) {
	ink := a.secondaryInk()
	if open || state == "error" {
		ink = a.toolCallIconInk(name, state)
	}
	toolIcon(name, ink)
}

// Single calls keep their direct disclosure and timing, using the same
// preview layout as the group they can grow into.
func (a *desktop) singlePurposeHeader(t *conversation, entry toolGroupEntry, key, label string, open bool) ui.Element {
	members := []int{entry.index}
	summary := summarizeToolGroup(t, members)
	summary.status = entry.state
	summary.hasError = entry.state == "error"
	return uikit.ActivityHeader(key+"-header", label, true).Description(toolStatusLabel(entry.state)).Children(func() {
		a.toolGroupHeaderContent(t, members, summary, []toolGroupEntry{entry}, open)
		result := toolResult(entry.message)
		if entry.name == "command" {
			commandResultSuffix(result, style.Of(style.FontSize(fsTool), style.MinWidth(0)), a.secondaryInk())
		}
		renderToolElapsed(entry.name, entry.message, result, entry.state, false, a.secondaryInk())
	})
}

func (a *desktop) toolGroupHeader(t *conversation, key, label string, members []int, summary toolGroupSummary, entries []toolGroupEntry, open bool) ui.Element {
	row := uikit.ActivityHeader(key+"-header", label, true).Group().Description(toolStatusLabel(summary.status))
	return row.Children(func() {
		a.toolGroupHeaderContent(t, members, summary, entries, open)
	})
}

// Mount a bounded set once. The placer uses this frame's width, so the
// first size notification cannot replace already arranged previews.
func (a *desktop) toolGroupHeaderContent(t *conversation, members []int, summary toolGroupSummary, entries []toolGroupEntry, open bool) {
	ink := a.secondaryInk()
	ptcHead := isFoldablePTC(t.Messages[members[0]])
	if ptcHead {
		// One glyph for the folded PTC sequence, not one per preview.
		a.groupHeaderIcon("run_code", summary.status, open)
		ui.Text("PTC").Style(style.FontSize(fsTool), style.TextColor(a.toolTitleInk()), style.NoShrink(true), style.Margin(0, gapInline, 0, gapTight))
	}
	caret := "chevron"
	if open {
		caret = "chevrondown"
	}
	layout := &toolGroupHeaderLayout{}
	content := ui.Box().Style(style.Width(style.Fill), style.MinWidth(0), style.AlignSelf(style.Stretch), style.Overflow(style.Clip)).Placer(layout)
	content.Children(func() {
		// Select the latest ready calls, then mount them in call order.
		var positions [toolGroupPreviewLimit]int
		start := len(positions)
		for pos := summary.latestReady; pos >= 0 && start > 0; pos-- {
			m := t.Messages[members[pos]]
			if toolGroupPreviewReady(m, toolState(m)) {
				start--
				positions[start] = pos
			}
		}
		if start == len(positions) {
			start--
			positions[start] = 0
		}
		for _, pos := range positions[start:] {
			m := t.Messages[members[pos]]
			state := toolState(m)

			purpose := ""
			if pos < len(entries) {
				state, purpose = entries[pos].state, entries[pos].purpose
			}
			if !toolGroupPreviewReady(m, state) {
				purpose = "…"
			} else {
				if purpose == "" {
					purpose = toolPurpose(m, nil)
				}
				if purpose == "" && len(members) == 1 && len(entries) == 1 {
					purpose = entries[0].title
					if entries[0].summary != "" {
						purpose += " (" + entries[0].summary + ")"
					}
				}
				if purpose == "" {
					purpose = locales.Text(groupPurposeFallbacks[toolGroupCategory(readGrepGroupName(m))])
				}
			}
			if strings.ContainsAny(purpose, "\r\n\u2028\u2029") {
				purpose = strings.Join(strings.Fields(purpose), " ")
			}

			layout.previews[layout.n] = ui.Row().Key(pos).Style(style.Overflow(style.Clip), style.MinWidth(0), style.Gap(gapTight)).Children(func() {
				if !isFoldablePTC(m) || !ptcHead || state == "error" {
					a.groupHeaderIcon(readGrepGroupName(m), state, open)
				}
				ui.Text(fmt.Sprintf("%d.", pos+1)).Style(style.FontSize(fsTool), style.TextColor(ink), style.NoShrink(true))
				var shine uikit.ActivityShine
				if !open {
					shine = t.uiState().toolShine(members[pos], state)
				}
				uikit.ActivityLiveText(purpose, ink, shine, style.Of(style.FontSize(fsTool), style.LineHeight(1.4), style.SingleLine(true), style.MinWidth(0))).TooltipTruncated()
			})
			layout.n++
		}
		layout.caret = iconGlyph(caret, sizeCaretGroupCard).Style(style.TextColor(ink))
		if summary.allTrimmed {
			layout.trimmed = neutralChip(fastCompactChip)
		}
		// A group is a summary, not an executing step. Keep its visible
		// header still while live calls run inside it.
		if summary.status != "running" {
			layout.status = a.toolStatusIndicator(summary.status)
		}
		if !open && summary.hasError {
			layout.caret.Style(style.TextColor(style.Palette.Danger))
		}
	})
}

// Fit a suffix of the previews, then put the caret after its actual end, not
// at the end of the width reserved for text. The button owns the full hit area.
type toolGroupHeaderLayout struct {
	previews                [toolGroupPreviewLimit]ui.Element
	sizes                   [toolGroupPreviewLimit]ui.Size
	n                       int
	caret, trimmed, status  ui.Element
	trimmedSize, statusSize ui.Size
}

// The folded header's button is this high, which its previews are measured in.
const toolGroupHeaderHeight = 24

// The header fills the fixed-height button; it never asks for intrinsic size.
func (*toolGroupHeaderLayout) ContentSize() (float32, float32) { return 0, 0 }

func (l *toolGroupHeaderLayout) Place(w, h float32) {
	room := max(0, w-sizeCaretGroupCard)
	if l.trimmed.Valid() {
		w, h := l.trimmed.MeasureWithin(room, toolGroupHeaderHeight)
		l.trimmedSize = ui.Size{Width: w, Height: h}
		room = max(0, room-w-gapTight)
	}
	if l.status.Valid() {
		w, h := l.status.MeasureWithin(room, toolGroupHeaderHeight)
		l.statusSize = ui.Size{Width: w, Height: h}
		room = max(0, room-w-gapTight)
	}
	// Keep natural widths until the descriptions actually overflow.
	first := l.fit(room, room)
	if first > 0 && l.n > 1 {
		first = l.fit(room, room*0.45)
	}
	for _, preview := range l.previews[:first] {
		preview.Place(w, 0, 0, 0)
	}
	x, gap := float32(0), float32(0)
	// Use the constraints under which fit accepted each child: measuring
	// again at full width lets the first long purpose clip everything after it.
	for i := first; i < l.n; i++ {
		preview := l.previews[i]
		size := l.sizes[i]
		x += gap
		preview.Place(x, (h-size.Height)/2, size.Width, size.Height)
		x += size.Width
		gap = gapInline
	}
	l.caret.Place(x, (h-sizeCaretGroupCard)/2, sizeCaretGroupCard, sizeCaretGroupCard)
	x += sizeCaretGroupCard
	if l.trimmed.Valid() {
		size := l.trimmedSize
		l.trimmed.Place(x+gapTight, (h-size.Height)/2, size.Width, size.Height)
		x += gapTight + size.Width
	}
	if l.status.Valid() {
		size := l.statusSize
		l.status.Place(x+gapTight, (h-size.Height)/2, size.Width, size.Height)
	}
}

// Prefer the most recent calls on overflow. Place the retained suffix in call order.
func (l *toolGroupHeaderLayout) fit(room, limit float32) int {
	for i := l.n - 1; i >= 0; i-- {
		pw, ph := l.previews[i].MeasureWithin(limit, toolGroupHeaderHeight)
		if pw <= 0 || pw > room {
			return i + 1
		}
		l.sizes[i] = ui.Size{Width: pw, Height: ph}
		room -= pw + gapInline
	}
	return 0
}
