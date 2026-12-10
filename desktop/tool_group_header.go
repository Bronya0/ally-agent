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
	var indices [toolGroupPreviewLimit]int
	n := 0
	for i := summary.latestReady; i >= 0 && n < len(indices); i-- {
		if m := messages[i]; toolGroupPreviewReady(m, toolState(m)) {
			indices[n] = i
			n++
		}
	}
	if n != 0 {
		// Native inline boxes wrap as units. MaxLines hides the overflow, and
		// a single unusually wide label cannot crowd out all the other previews.
		width := style.Percent(100)
		if n > 1 {
			width = style.Percent(45)
		}
		accent := a.currentPalette().accent
		ui.RichText(func() {
			for j, i := range indices[:n] {
				if j > 0 {
					ui.Text("   ")
				}
				m := messages[i]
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
				ui.Row().Key(i).Style(style.MaxWidth(width), style.MinWidth(0), style.Gap(gapTight)).Children(func() {
					disclosureIcon(groupToolIcons[category], accent)
					text := ui.Text(purpose).Style(style.FontSize(fsTool), style.TextColor(ink), style.LineHeight(1.4), style.SingleLine(true), style.MinWidth(0))
					uikit.Tooltip(text, purpose)
				})
			}
		}).Style(style.FontSize(fsTool), style.MaxLines(1), style.MinWidth(0))
	}
	ui.Textf(locales.Text("%d 个工具"), summary.count).Style(style.FontSize(fsTiny), style.TextColor(ink), style.NoWrap(true), style.NoShrink(true))
	if summary.allTrimmed {
		neutralChip(locales.Text(fastCompactChip)).Style(style.NoShrink(true))
	}
	caret := "chevron"
	if open {
		caret = "chevrondown"
	}
	iconGlyph(caret, sizeCaretGroupCard).Style(style.TextColor(ink), style.NoShrink(true))
}
