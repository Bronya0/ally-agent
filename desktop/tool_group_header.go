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
	if open {
		ink = a.toolCallIconInk(name, state)
	}
	toolIcon(name, ink)
}

func (a *desktop) toolGroupHeader(t *conversation, key, label string, members []int, summary toolGroupSummary, entries []toolGroupEntry, open bool) ui.Element {
	// Keep the standalone action until another preview actually has content.
	// The button still toggles the whole group, including pending calls.
	if summary.latestReady <= 0 {
		index := members[0]
		first := t.Messages[index]
		name, state := readGrepGroupName(first), toolState(first)
		purpose := toolPurpose(first, nil)
		if purpose == "" && summary.latestReady == 0 {
			purpose = locales.Text(groupPurposeFallbacks[toolGroupCategory(name)])
		}
		return a.toolPurposeDisclosure(key, "", name, purpose, state, t.uiState().toolShine(index, state), nil, 1, open).
			Group().Label(label).Description(toolStatusLabel(summary.status))
	}
	row := ui.ButtonBase().Group().Key(key+"-header").Label(label).Description(toolStatusLabel(summary.status)).Style(style.Width(style.Fill), style.MinWidth(0), style.Height(24), style.Justify(style.Start), style.Cursor(style.CursorPointer))
	return row.Children(func() {
		a.toolGroupHeaderContent(t, members, summary, entries, open)
	})
}

// A folded header fits its previews when it is built, from the width the row
// measured last time, and shows exactly those. Nothing is hidden or removed
// while the row lays out: doing that marked the row dirty again mid-layout, so
// a header that was full flickered as every tool event rebuilt it.
func (a *desktop) toolGroupHeaderContent(t *conversation, members []int, summary toolGroupSummary, entries []toolGroupEntry, open bool) {
	ink := a.secondaryInk()
	if summary.ptcCount > 0 {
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
	size := content.Size()
	content.Children(func() {
		// Size publishes after layout. Updating a signal from Place would
		// rebuild these children while MyGo was still arranging the old ones.
		st := t.uiState()
		ui.DynamicOn(func() int {
			width := int(size.Get().Width + 0.5)
			if width > 0 {
				st.toolGroupWidth = width
				return width
			}
			return st.toolGroupWidth
		}, func(width int) {
			*layout = toolGroupHeaderLayout{}
			for pos := summary.latestReady; pos >= 0 && layout.n < len(layout.previews); pos-- {
				m := t.Messages[members[pos]]
				state := toolState(m)
				if !toolGroupPreviewReady(m, state) {
					continue
				}
				category := toolGroupCategory(readGrepGroupName(m))
				purpose := ""
				if pos < len(entries) {
					purpose = entries[pos].purpose
				}
				if purpose == "" {
					purpose = toolPurpose(m, nil)
				}
				if purpose == "" {
					purpose = locales.Text(groupPurposeFallbacks[category])
				}
				if strings.ContainsAny(purpose, "\r\n\u2028\u2029") {
					purpose = strings.Join(strings.Fields(purpose), " ")
				}
				layout.failed[layout.n] = state == "error"
				layout.previews[layout.n] = ui.Row().Key(pos).Style(style.MinWidth(0), style.Gap(gapTight)).Children(func() {
					if !isFoldablePTC(m) || state == "error" {
						a.groupHeaderIcon(readGrepGroupName(m), state, open)
					}
					ui.Text(fmt.Sprintf("%d.", pos+1)).Style(style.FontSize(fsTool), style.TextColor(ink), style.NoShrink(true))
					var shine uikit.ActivityShine
					if !open {
						shine = t.uiState().toolShine(members[pos], state)
					}
					uikit.ActivityLiveText(purpose, ink, shine, style.Of(style.FontSize(fsTool), style.LineHeight(1.4), style.SingleLine(true), style.MinWidth(0)))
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
			layout.fit(float32(width))
			// No extra badge: the existing caret indicates a hidden failure
			// only when none of the visible previews already marks one.
			if !open && summary.hasError && !layout.visibleFailure() {
				layout.caret.Style(style.TextColor(style.Palette.Danger))
			}
		})
	})
}

// Fit a prefix of the previews, then put the caret after its actual end, not
// at the end of the width reserved for text. The button owns the full hit area.
type toolGroupHeaderLayout struct {
	previews                [toolGroupPreviewLimit]ui.Element
	sizes                   [toolGroupPreviewLimit]ui.Size
	failed                  [toolGroupPreviewLimit]bool
	n                       int
	caret, trimmed, status  ui.Element
	trimmedSize, statusSize ui.Size
}

func (l *toolGroupHeaderLayout) visibleFailure() bool {
	for _, failed := range l.failed[:l.n] {
		if failed {
			return true
		}
	}
	return false
}

// Before the row is laid out: the width is unknown yet, so assume a wide one.
const toolGroupHeaderFirstRoom = 900

// The folded header's button is this high, which its previews are measured in.
const toolGroupHeaderHeight = 24

// The header fills the fixed-height button; it never asks for intrinsic size.
func (*toolGroupHeaderLayout) ContentSize() (float32, float32) { return 0, 0 }

// fit keeps the previews that fit the width measured last time and drops the
// rest from the tree, so laying the header out never changes its structure.
func (l *toolGroupHeaderLayout) fit(room float32) {
	if room <= 0 {
		room = toolGroupHeaderFirstRoom
	}
	room = max(0, room-sizeCaretGroupCard)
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
	limit := room
	if l.n > 1 {
		limit *= 0.45 // A long description must not take the whole row.
	}
	x, gap := float32(0), float32(0)
	shown := 0
	for i, preview := range l.previews[:l.n] {
		pw, ph := preview.MeasureWithin(limit, toolGroupHeaderHeight)
		if pw <= 0 || x+gap+pw > room {
			break
		}
		l.sizes[i] = ui.Size{Width: pw, Height: ph}
		x += pw + gap
		gap = gapInline
		shown++
	}
	for i := shown; i < l.n; i++ {
		l.previews[i].Remove()
	}
	l.n = shown
}

func (l *toolGroupHeaderLayout) Place(_, h float32) {
	x, gap := float32(0), float32(0)
	// Use the constraints under which fit accepted each child: measuring
	// again at full width lets the first long purpose clip everything after it.
	for i, preview := range l.previews[:l.n] {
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
