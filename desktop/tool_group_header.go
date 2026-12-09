// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const toolGroupCaretGap float32 = 2

// toolGroupHeader uses the width MyGo gives the header, not the previous
// frame's bounds. Its native children and preview cursor live only as long
// as this mounted header.
type toolGroupHeader struct {
	content, chip, caret ui.Element
	app                  *desktop
	messages             []map[string]any
	entries              []toolGroupEntry
	next                 int
	previews             []ui.Element
}

func (a *desktop) toolGroupHeaderContent(messages []map[string]any, latest int, entries []toolGroupEntry, open, trimmed bool) {
	h := &toolGroupHeader{app: a, messages: messages, entries: entries, next: latest}
	h.content = ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).Placer(h).Children(func() {
		if trimmed {
			h.chip = neutralChip(locales.Text(fastCompactChip))
		}
		caret := "chevron"
		if open {
			caret = "chevrondown"
		}
		h.caret = iconGlyph(caret, sizeCaretGroupCard).Style(style.TextColor(a.secondaryInk()))
	})
}

// The header fills its row; its size does not depend on the previews.
func (*toolGroupHeader) ContentSize() (float32, float32) { return 0, 0 }

func (h *toolGroupHeader) Place(width, height float32) {
	const unbounded = 1e30
	caretW, caretH := h.caret.MeasureWithin(unbounded, height)
	chipW, chipH := h.chip.MeasureWithin(unbounded, height)
	room := width - caretW
	tailGap := toolGroupCaretGap
	showChip := chipW > 0 && chipW+toolGroupCaretGap <= room
	if showChip {
		room -= chipW + toolGroupCaretGap
		tailGap = gapTight
	}

	// Fit a newest-first prefix without shrinking any preview.
	var x float32
	shown := 0
	for x+tailGap < room {
		if shown == len(h.previews) && !h.mountNextPreview() {
			break
		}
		preview := h.previews[shown]
		w, _ := preview.MeasureWithin(unbounded, height)
		left := x
		if shown != 0 {
			left += gapSection
		}
		if left+w+tailGap > room {
			break
		}
		preview.Hidden(false).Place(left, 0, w, height)
		x = left + w
		shown++
	}
	// Keep measurements on resize, without laying out hidden slots or their gaps.
	for _, preview := range h.previews[shown:] {
		preview.Hidden(true)
	}
	if shown != 0 {
		x += tailGap
	}
	if h.chip.Valid() {
		h.chip.Hidden(!showChip)
		if showChip {
			h.chip.Place(x, (height-chipH)/2, chipW, chipH)
			x += chipW + toolGroupCaretGap
		}
	}
	h.caret.Place(x, (height-caretH)/2, min(width, caretW), caretH)
}

func (h *toolGroupHeader) mountNextPreview() bool {
	for h.next >= 0 {
		i := h.next
		h.next--
		m := h.messages[i]
		state := toolState(m)
		if !toolGroupPreviewReady(m, state) {
			continue
		}
		category := toolGroupCategory(readGrepGroupName(m))
		label := ""
		if i < len(h.entries) {
			label = h.entries[i].purpose
		} else if label = toolPurpose(m, nil); label == "" {
			label = toolPurpose(m, parseToolArgs(str(m, "args")))
		}
		if label == "" && state != "running" && state != "pending" {
			label = locales.Text(groupPurposeFallbacks[category])
		}
		if strings.ContainsAny(label, "\r\n\u2028\u2029") {
			label = strings.Join(strings.Fields(label), " ")
		}
		h.content.Children(func() {
			preview := ui.Row().Key(i).Style(style.Gap(gapTight)).Children(func() {
				disclosureIcon(groupToolIcons[category], h.app.currentPalette().accent)
				if label != "" {
					text := ui.Text(label).Style(style.FontSize(fsTool), style.TextColor(h.app.secondaryInk()), style.LineHeight(1.4), style.NoWrap(true), style.NoShrink(true))
					uikit.Tooltip(text, label)
				}
			})
			h.previews = append(h.previews, preview)
		})
		return true
	}
	return false
}
