// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"strings"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/tidwall/gjson"
)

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
	// Folded groups and large cards can read a single header field without
	// decoding scripts, file arrays or micro_compact reasons.
	purpose := str(args, field)
	if args == nil {
		if v := gjson.Get(str(m, "args"), gjson.Escape(field)); v.Type == gjson.String {
			purpose = v.Str
		}
	}
	if purpose := strings.TrimSpace(purpose); purpose != "" {
		return purpose
	}
	if isFoldablePTC(m) && boolOf(m, "fastCompacted") {
		return strings.TrimSpace(str(m, "title"))
	}
	return ""
}

func (a *desktop) toolPurposeText(key, purpose string, ink s.Color) ui.Element {
	// SingleLine clips to available width; the complete text stays on hover.

	text := ui.Text(purpose).Key(key).Style(s.FontSize(fsTool), s.TextColor(ink), s.SingleLine(true), s.MinWidth(0), s.Grow(1), s.Shrink(1))
	text.TooltipTruncated()
	return text
}

func (a *desktop) toolPurposeDisclosure(key, prefix, name, purpose, state string, shine uikit.ActivityShine, timing func(), number int, open bool) ui.Element {
	inset := toolTreeInset
	if prefix == "" {
		inset = 0
	}
	button := uikit.ActivityBranchHeader(key+"-row", locales.Text("工具目的 ")+key, inset, 0, gapTight).Description(toolStatusLabel(state))
	button.Children(func() {
		ink := a.secondaryInk()
		if prefix == "" {
			toolIcon(name, a.toolCallIconInk(name, state))
			verb := toolTable[name].label
			if verb == "" {
				verb = "Read"
			}
			uikit.ActivityTitle(verb, a.toolTitleInk())
		} else {
			uikit.BranchMarker(prefix, monoFamily, ink)
			toolIcon(name, branchIconInk(ink, state == "error"))
			ui.Text(fmt.Sprintf("%d.", number)).Style(s.FontSize(fsTool), s.TextColor(ink), s.NoShrink(true))
		}
		uikit.ActivityLiveText(purpose, ink, shine, s.Of(s.FontSize(fsTool), s.SingleLine(true), s.MinWidth(0), s.Grow(1), s.Shrink(1))).Key(key + "-text").TooltipTruncated()
		if timing != nil {
			timing()
		}
		a.toolStatusIndicator(state)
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
	if title == "" && prefix != "" {
		title = entry.verb
	}
	a.toolPurposeDisclosure(key, prefix, entry.name, title, entry.state, t.uiState().toolShine(entry.index, entry.state), func() {
		renderToolElapsed(entry.name, entry.message, toolResult(entry.message), entry.state, false, a.secondaryInk())
	}, entry.number, open).OnClick(func() {
		t.uiState().ToolOpen[key] = !open
		a.holdTranscriptPlace()
		t.refreshTranscriptStructure(entry.index)
	})
	if !open {
		return
	}
	inset := float32(38)
	if prefix == "" {
		inset = 0
	}
	ui.Column().Key(key+"-read-details").Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(0, 8, 0, inset), s.Gap(2)).Children(func() {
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

			ui.Text(text).Key(fmt.Sprintf("%s-file-%d", key, i)).Style(s.FontSize(fsTool), s.TextColor(a.secondaryInk()), s.Width(s.Fill), s.MinWidth(0), s.SingleLine(true)).TooltipTruncated()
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

			uikit.ErrorText(text, a.secondaryInk()).Key(fmt.Sprintf("%s-missing-%d", key, i)).Style(s.FontSize(fsTool)).Style(s.Width(s.Fill)).Style(s.MinWidth(0))
		}
		if len(files) == 0 && entry.title != "" {
			a.toolPurposeText(key+"-target", entry.title, a.secondaryInk())
		}
		if entry.detail != "" {
			uikit.ErrorText(entry.detail, a.secondaryInk()).Style(s.FontSize(fsTool)).Style(s.Width(s.Fill)).Style(s.MinWidth(0))
		}
	})
}
