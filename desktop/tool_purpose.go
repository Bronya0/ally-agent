// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"strings"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var groupToolIcons = [5]string{"book", "search", "list", "terminal", "code"}
var groupPurposeFallbacks = [5]string{"读取文件", "搜索内容", "列出目录", "执行命令", "PTC"}

func toolGroupCategory(name string) int {
	switch name {
	case "grep":
		return 1
	case "list":
		return 2
	case "command":
		return 3
	case "run_code":
		return 4
	default:
		return 0
	}
}

func toolPurpose(m, args map[string]any) string {
	if purpose := str(m, "purpose"); purpose != "" {
		return purpose
	}
	field := str(m, "purposeField")
	if field == "" {
		// Old MCP business parameters must not become presentation metadata.
		if strings.HasPrefix(str(m, "name"), "mcp") || str(m, "mcpServer") != "" {
			return ""
		}
		field = "purpose"
		if isFoldablePTC(m) {
			field = "description"
		}
	}
	if purpose := strings.TrimSpace(str(args, field)); purpose != "" {
		return purpose
	}
	if isFoldablePTC(m) && boolOf(m, "fastCompacted") {
		return strings.TrimSpace(str(m, "title"))
	}
	return ""
}

func (a *desktop) toolPurposeText(key, purpose string) {
	// SingleLine clips to available width; the complete text stays on hover.

	text := ui.Text(purpose).Key(key).Style(s.FontSize(fsTool), s.TextColor(a.secondaryInk()), s.SingleLine(true), s.MinWidth(0), s.Grow(1), s.Shrink(1))
	uikit.Tooltip(text, purpose)
}

func (a *desktop) toolPurposeDisclosure(key, prefix, name, purpose, state string, number int, open bool) ui.Element {
	button := uikit.ActivityBranchHeader(key+"-row", locales.Text("工具目的 ")+key, toolTreeInset, 0, gapTight)
	button.Children(func() {

		uikit.BranchMarker(prefix, monoFamily, a.secondaryInk())
		if name != "run_code" {
			disclosureIcon(groupToolIcons[toolGroupCategory(name)], a.secondaryInk())
		}
		ui.Text(fmt.Sprintf("%d.", number)).Style(s.FontSize(fsTool), s.TextColor(a.secondaryInk()), s.NoShrink(true))
		a.toolPurposeText(key+"-text", purpose)
		if state == "running" || state == "pending" || state == "error" || state == "cancelled" {
			toolStatusIcon(state)
		}
		caret := "chevron"
		if open {
			caret = "chevrondown"
		}

		iconGlyph(caret, sizeCaretRow).Style(s.NoShrink(true), s.TextColor(a.secondaryInk()))
	})
	return button
}

func (a *desktop) toolGroupReadEntry(t *conversation, entry toolGroupEntry, prefix string) {
	key := toolCardKey(t, entry.index, entry.message)
	open := t.uiState().ToolOpen[key]
	title := entry.purpose
	if title == "" {
		title = entry.title
		if entry.summary != "" {
			title += " (" + entry.summary + ")"
		}
	}
	if title == "" {
		title = entry.verb
	}
	a.toolPurposeDisclosure(key, prefix, entry.name, title, entry.state, entry.number, open).OnClick(func() {
		t.uiState().ToolOpen[key] = !open
		a.holdTranscriptPlace()
		t.refreshTranscriptStructure(entry.index)
	})
	if !open {
		return
	}
	ui.Column().Key(key+"-read-details").Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(0, 8, 0, 38), s.Gap(2)).Children(func() {
		if boolOf(entry.message, "fastCompacted") {
			toolGroupCompactedChip(entry.message)
		}
		result := toolResult(entry.message)
		if entry.name == "run_code" {
			// The existing expanded PTC card already owns its script, output,
			// and nested receipts. Reuse it inside the shared tool group.
			a.toolBody(t, entry.index, entry.name, entry.args, result, entry.message)
			return
		}
		files := list(result, "files")
		missing := list(result, "missing")
		if len(files) == 0 && len(missing) == 0 {
			files = list(entry.args, "files")
		}

		for i, raw := range files {
			file, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			text := str(file, "path")
			if summary := toolGroupReadSummary(file); summary != "" {
				text += " (" + summary + ")"
			}
			if err := str(file, "error"); err != "" {
				text += ": " + err
			}

			uikit.Tooltip(ui.Text(text).Key(fmt.Sprintf("%s-file-%d", key, i)).Style(s.FontSize(fsTool), s.TextColor(a.secondaryInk()), s.Width(s.Fill), s.MinWidth(0), s.SingleLine(true)), text)
		}
		for i, raw := range missing {
			file, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			text := str(file, "path")
			if err := str(file, "error"); err != "" {
				text += ": " + err
			}

			uikit.ErrorText(text).Key(fmt.Sprintf("%s-missing-%d", key, i)).Style(s.FontSize(fsTool)).Style(s.Width(s.Fill)).Style(s.MinWidth(0))
		}
		if len(files) == 0 && entry.title != "" {
			a.toolPurposeText(key+"-target", entry.title)
		}
		if entry.detail != "" {
			uikit.ErrorText(entry.detail).Style(s.FontSize(fsTool)).Style(s.Width(s.Fill)).Style(s.MinWidth(0))
		}
	})
}
