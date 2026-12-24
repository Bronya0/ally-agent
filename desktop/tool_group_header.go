// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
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
	ptcCount           int
	status             string
	mixed, allTrimmed  bool
}

// The transcript fragment is rebuilt on tool events, not on layout. Read the
// current group in one pass instead of replaying a second log of those events.
func summarizeToolGroup(t *conversation, members []int) toolGroupSummary {
	summary := toolGroupSummary{latestReady: -1, status: "pending", allTrimmed: true}
	var running, pending, read, command, ptcError, ptcCancelled bool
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
		switch {
		case isFoldablePTC(m):
			summary.ptcCount++
			ptcError = ptcError || state == "error"
			ptcCancelled = ptcCancelled || state == "cancelled"
		case isFoldableCommand(m):
			command = true
		default:
			read = true
		}
	}
	if running {
		summary.status = "running"
	} else if pending {
		summary.status = "pending"
	} else if ptcError {
		summary.status = "error"
	} else if ptcCancelled && summary.status != "error" {
		summary.status = "cancelled"
	}
	summary.mixed = read && command || summary.ptcCount > 0 && (read || command)
	return summary
}

// A folded header fits its previews when it is built, from the width the row
// measured last time, and shows exactly those. Nothing is hidden or removed
// while the row lays out: doing that marked the row dirty again mid-layout, so
// a header that was full flickered as every tool event rebuilt it.
func (a *desktop) toolGroupHeaderContent(t *conversation, members []int, summary toolGroupSummary, entries []toolGroupEntry, open bool) {
	toolStatusGutter(summary.status)
	ink := a.secondaryInk()
	if summary.ptcCount > 0 {
		ui.Text("PTC").Style(style.FontSize(fsTool), style.TextColor(ink), style.NoShrink(true), style.Margin(0, gapInline, 0, 0))
	}
	accent := a.currentPalette().accent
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
					if !isFoldablePTC(m) {
						disclosureIcon(groupToolIcons[category], accent)
					}
					ui.Text(fmt.Sprintf("%d.", pos+1)).Style(style.FontSize(fsTool), style.TextColor(ink), style.NoShrink(true))
					ui.Text(purpose).Style(style.FontSize(fsTool), style.TextColor(ink), style.LineHeight(1.4), style.SingleLine(true), style.MinWidth(0))
				})
				layout.n++
			}
			layout.caret = iconGlyph(caret, sizeCaretGroupCard).Style(style.TextColor(ink))
			if summary.allTrimmed {
				layout.trimmed = neutralChip(locales.Text(fastCompactChip))
			}
			layout.fit(float32(width))
		})
	})
}

// Fit a prefix of the previews, then put the caret after its actual end, not
// at the end of the width reserved for text. The button owns the full hit area.
type toolGroupHeaderLayout struct {
	previews       [toolGroupPreviewLimit]ui.Element
	sizes          [toolGroupPreviewLimit]ui.Size
	n              int
	caret, trimmed ui.Element
	trimmedSize    ui.Size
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
	if l.trimmed.Valid() {
		size := l.trimmedSize
		l.trimmed.Place(x+sizeCaretGroupCard+gapTight, (h-size.Height)/2, size.Width, size.Height)
	}
}
