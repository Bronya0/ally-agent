// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Keep a bounded set of native previews even for very long tool groups.
const toolGroupPreviewLimit = 8

func toolGroupPreviewReady(m map[string]any, state string) bool {
	return !boolOf(m, "argsStreaming") || (state != "running" && state != "pending")
}

type toolGroupSummary struct {
	count, latestReady int
	status             string
	mixed, allTrimmed  bool
}

// The transcript fragment is rebuilt on tool events, not on layout. Read the
// current group in one pass instead of replaying a second log of those events.
func summarizeToolGroup(messages []map[string]any) toolGroupSummary {
	summary := toolGroupSummary{latestReady: -1, status: "pending", allTrimmed: true}
	var running, pending, read, command bool
	for i, m := range messages {
		if !isFoldableToolGroupItem(m) {
			break
		}
		state := toolState(m)
		summary.status = state
		running = running || state == "running"
		pending = pending || state == "pending"
		if toolGroupPreviewReady(m, state) {
			summary.latestReady = i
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

func (a *desktop) toolGroupHeaderContent(messages []map[string]any, summary toolGroupSummary, entries []toolGroupEntry, open bool) {
	toolStatusGutter(summary.status)
	ink := a.secondaryInk()
	accent := a.currentPalette().accent
	layout := &toolGroupHeaderLayout{}
	ui.Box().Style(style.Width(style.Fill), style.MinWidth(0), style.AlignSelf(style.Stretch)).Placer(layout).Children(func() {
		for i := summary.latestReady; i >= 0 && layout.n < len(layout.previews); i-- {
			m := messages[i]
			if !toolGroupPreviewReady(m, toolState(m)) {
				continue
			}
			category := toolGroupCategory(readGrepGroupName(m))
			purpose := ""
			if i < len(entries) {
				purpose = entries[i].purpose
			} else if purpose = toolPurpose(m, nil); purpose == "" {
				purpose = toolPurpose(m, parseToolArgs(str(m, "args")))
			}
			if purpose == "" {
				purpose = locales.Text(groupPurposeFallbacks[category])
			}
			if strings.ContainsAny(purpose, "\r\n\u2028\u2029") {
				purpose = strings.Join(strings.Fields(purpose), " ")
			}
			layout.previews[layout.n] = ui.Row().Key(i).Style(style.MinWidth(0), style.Gap(gapTight)).Children(func() {
				disclosureIcon(groupToolIcons[category], accent)
				text := ui.Text(purpose).Style(style.FontSize(fsTool), style.TextColor(ink), style.LineHeight(1.4), style.SingleLine(true), style.MinWidth(0))
				uikit.Tooltip(text, purpose)
			})
			layout.n++
		}
		caret := "chevron"
		if open {
			caret = "chevrondown"
		}
		layout.caret = iconGlyph(caret, sizeCaretGroupCard).Style(style.TextColor(ink))
		if summary.allTrimmed {
			layout.trimmed = neutralChip(locales.Text(fastCompactChip))
		}
	})
}

// Fit a prefix of the previews, then put the caret after its actual end, not
// at the end of the width reserved for text. The button owns the full hit area.
type toolGroupHeaderLayout struct {
	previews       [toolGroupPreviewLimit]ui.Element
	n              int
	caret, trimmed ui.Element
}

// The header fills the fixed-height button; it never asks for intrinsic size.
func (*toolGroupHeaderLayout) ContentSize() (float32, float32) { return 0, 0 }

func (l *toolGroupHeaderLayout) Place(w, h float32) {
	room := max(0, w-sizeCaretGroupCard)
	var chipW, chipH float32
	if l.trimmed.Valid() {
		chipW, chipH = l.trimmed.MeasureWithin(room, h)
		room = max(0, room-chipW-gapTight)
	}
	limit := room
	if l.n > 1 {
		limit *= 0.45 // A long description must not take the whole row.
	}
	x, gap := float32(0), float32(0)
	shown := 0
	for _, preview := range l.previews[:l.n] {
		pw, ph := preview.MeasureWithin(limit, h)
		if pw <= 0 || x+gap+pw > room {
			break
		}
		x += gap
		preview.Hidden(false)
		preview.Place(x, (h-ph)/2, pw, ph)
		x += pw
		gap = gapInline
		shown++
	}
	for _, preview := range l.previews[shown:l.n] {
		preview.Hidden(true)
	}
	l.caret.Place(x, (h-sizeCaretGroupCard)/2, sizeCaretGroupCard, sizeCaretGroupCard)
	if l.trimmed.Valid() {
		l.trimmed.Place(x+sizeCaretGroupCard+gapTight, (h-chipH)/2, chipW, chipH)
	}
}
