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

func (a *desktop) groupHeaderIcon(name, state string, open bool) ui.Element {
	ink := a.secondaryInk()
	if open || state == "error" {
		ink = a.toolCallIconInk(name, state)
	}
	return disclosureIcon(toolIconName(name), ink)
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

// One native paragraph owns ellipsis for the whole preview, newest first.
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
	// Observe the fixed header, not the paragraph's own intrinsic width.
	// LayoutWidth publishes in the same frame, including after a resize.
	width := uikit.LayoutWidth()
	ui.DynamicOn(width, func(width float32) {
		uikit.ActivityLiveRichText(func(text func(string, uikit.ActivityShine) ui.Element) {
			remaining := width
			for pos := max(0, summary.latestReady); pos >= 0; pos-- {
				m := t.Messages[members[pos]]
				state := toolState(m)
				if summary.latestReady >= 0 && !toolGroupPreviewReady(m, state) {
					continue
				}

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

				if !isFoldablePTC(m) || !ptcHead || state == "error" {
					// Inline objects otherwise rest their bottom on the text baseline.
					a.groupHeaderIcon(readGrepGroupName(m), state, open).Baseline(compactToolIconSize - 3)
				}
				ui.Text(fmt.Sprintf("%d.", pos+1)).Style(style.Margin(0, gapTight, 0, gapTight))
				var shine uikit.ActivityShine
				if !open {
					shine = t.uiState().toolShine(members[pos], state)
				}
				text(purpose, shine).Style(style.Margin(0, gapInline, 0, 0))
				if pos == 0 || remaining <= 0 {
					break
				}
				// Deliberately undercount: ignore icon and number widths, and use
				// the whole header width rather than subtracting its accessories.
				// Once purposes alone fill it, all omitted calls are offscreen.
				remaining -= ui.Current().ShapeText(purpose, style.FontSize(fsTool), 0).Width + 2*gapTight + gapInline
				if remaining <= 0 {
					break
				}
			}
		}).Style(style.FontSize(fsTool), style.TextColor(ink), style.LineHeight(1.4), style.SingleLine(true), style.MinWidth(0), style.Shrink(1)).TooltipTruncated()
	})
	arrow := iconGlyph(caret, sizeCaretGroupCard).Style(style.TextColor(ink), style.NoShrink(true))
	if !open && summary.hasError {
		arrow.Style(style.TextColor(style.Palette.Danger))
	}
	if summary.allTrimmed {
		neutralChip(fastCompactChip).Style(style.NoShrink(true))
	}
	// A group is a summary, not an executing step.
	if summary.status != "running" {
		a.toolStatusIndicator(summary.status).Style(style.NoShrink(true))
	}
}
