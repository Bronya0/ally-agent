// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"

	"ally-dev/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Keep a bounded set of native previews even for very long tool groups.
const toolGroupPreviewLimit = 8

func toolGroupPreviewReady(m map[string]any, state string) bool {
	return !boolOf(m, "argsStreaming") || (state != "running" && state != "pending")
}

// toolGroupSummary describes one folded group by positions in its member
// list: latestReady is the newest member whose preview arguments arrived.
type toolGroupSummary struct {
	count, latestReady int
	status             string
	mixed, allTrimmed  bool
}

// The transcript fragment is rebuilt on tool events, not on layout. Read the
// current group in one pass instead of replaying a second log of those events.
func summarizeToolGroup(t *conversation, members []int) toolGroupSummary {
	summary := toolGroupSummary{latestReady: -1, status: "pending", allTrimmed: true}
	var running, pending, read, command bool
	for pos, index := range members {
		m := t.Messages[index]
		state := toolState(m)
		summary.status = state
		running = running || state == "running"
		pending = pending || state == "pending"
		if toolGroupPreviewReady(m, state) {
			summary.latestReady = pos
		}
		summary.count++
		summary.allTrimmed = summary.allTrimmed && boolOf(m, "fastCompacted")
		if isFoldableCommand(m) {
			command = true
		} else {
			read = true
		}
	}
	if running {
		summary.status = "running"
	} else if pending {
		summary.status = "pending"
	}
	summary.mixed = read && command
	return summary
}

// A folded header fits its previews when it is built, from the width the row
// measured last time, and shows exactly those. Nothing is hidden or removed
// while the row lays out: doing that marked the row dirty again mid-layout, so
// a header that was full flickered as every tool event rebuilt it.
func (a *desktop) toolGroupHeaderContent(t *conversation, members []int, summary toolGroupSummary, entries []toolGroupEntry, open bool) {
	toolStatusGutter(summary.status)
	room := t.uiState().toolGroupRoom
	ink := a.secondaryInk()
	accent := a.currentPalette().accent
	caret := "chevron"
	if open {
		caret = "chevrondown"
	}
	ui.DynamicOn(func() int { return int(room.Get() + 0.5) }, func(int) {
		layout := &toolGroupHeaderLayout{room: room}
		ui.Box().Style(style.Width(style.Fill), style.MinWidth(0), style.AlignSelf(style.Stretch), style.Overflow(style.Clip)).Placer(layout).Children(func() {
			for pos := summary.latestReady; pos >= 0 && layout.n < len(layout.previews); pos-- {
				m := t.Messages[members[pos]]
				if !toolGroupPreviewReady(m, toolState(m)) {
					continue
				}
				category := toolGroupCategory(readGrepGroupName(m))
				purpose := ""
				if pos < len(entries) {
					purpose = entries[pos].purpose
				}
				if purpose == "" {
					purpose = toolPurpose(m, nil)
					if purpose == "" {
						purpose = toolPurpose(m, parseToolArgs(str(m, "args")))
					}
				}
				if purpose == "" {
					purpose = locales.Text(groupPurposeFallbacks[category])
				}
				if strings.ContainsAny(purpose, "\r\n\u2028\u2029") {
					purpose = strings.Join(strings.Fields(purpose), " ")
				}
				layout.previews[layout.n] = ui.Row().Key(pos).Style(style.MinWidth(0), style.Gap(gapTight)).Children(func() {
					disclosureIcon(groupToolIcons[category], accent)
					ui.Text(purpose).Style(style.FontSize(fsTool), style.TextColor(ink), style.LineHeight(1.4), style.SingleLine(true), style.MinWidth(0))
				})
				layout.n++
			}
			layout.caret = iconGlyph(caret, sizeCaretGroupCard).Style(style.TextColor(ink))
			if summary.allTrimmed {
				layout.trimmed = neutralChip(locales.Text(fastCompactChip))
			}
			layout.fit()
		})
	})
}

// Fit a prefix of the previews, then put the caret after its actual end, not
// at the end of the width reserved for text. The button owns the full hit area.
type toolGroupHeaderLayout struct {
	room           *ui.Signal[float32]
	previews       [toolGroupPreviewLimit]ui.Element
	n              int
	caret, trimmed ui.Element
}

// Before the row is laid out: the width is unknown yet, so assume a wide one.
const toolGroupHeaderFirstRoom = 900

// The folded header's button is this high, which its previews are measured in.
const toolGroupHeaderHeight = 24

// The header fills the fixed-height button; it never asks for intrinsic size.
func (*toolGroupHeaderLayout) ContentSize() (float32, float32) { return 0, 0 }

// fit keeps the previews that fit the width measured last time and drops the
// rest from the tree, so laying the header out never changes its structure.
func (l *toolGroupHeaderLayout) fit() {
	room := l.room.Peek()
	if room <= 0 {
		room = toolGroupHeaderFirstRoom
	}
	room = max(0, room-sizeCaretGroupCard)
	if l.trimmed.Valid() {
		w, _ := l.trimmed.MeasureWithin(room, toolGroupHeaderHeight)
		room = max(0, room-w-gapTight)
	}
	limit := room
	if l.n > 1 {
		limit *= 0.45 // A long description must not take the whole row.
	}
	x, gap := float32(0), float32(0)
	shown := 0
	for _, preview := range l.previews[:l.n] {
		pw, _ := preview.MeasureWithin(limit, toolGroupHeaderHeight)
		if pw <= 0 || x+gap+pw > room {
			break
		}
		x += pw + gap
		gap = gapInline
		shown++
	}
	for i := shown; i < l.n; i++ {
		l.previews[i].Remove()
	}
	l.n = shown
}

func (l *toolGroupHeaderLayout) Place(w, h float32) {
	if l.room != nil && (l.room.Peek() < w-0.5 || l.room.Peek() > w+0.5) {
		l.room.Set(w)
	}
	x, gap := float32(0), float32(0)
	for _, preview := range l.previews[:l.n] {
		pw, ph := preview.MeasureWithin(w, h)
		if pw <= 0 {
			continue
		}
		x += gap
		preview.Place(x, (h-ph)/2, pw, ph)
		x += pw
		gap = gapInline
	}
	l.caret.Place(x, (h-sizeCaretGroupCard)/2, sizeCaretGroupCard, sizeCaretGroupCard)
	if l.trimmed.Valid() {
		chipW, chipH := l.trimmed.MeasureWithin(w, h)
		l.trimmed.Place(x+sizeCaretGroupCard+gapTight, (h-chipH)/2, chipW, chipH)
	}
}
