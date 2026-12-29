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
	streaming := boolOf(m, "argsStreaming")
	var purpose string
	if args != nil && !streaming {
		purpose = str(args, field)
	} else {
		// Expanded details can decode a partial string. For the header, check
		// just the raw field, not the still-incomplete surrounding object.
		v := gjson.Get(str(m, "args"), gjson.Escape(field))
		if v.Type == gjson.String && (!streaming || gjson.Valid(v.Raw)) {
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

func toolReadDetail(key, text string, ink s.Color) {
	ui.Text(text).Key(key).Style(uikit.ActivityDetailStyle(), s.TextColor(ink), s.Width(s.Fill), s.SingleLine(true)).TooltipTruncated()
}

func (a *desktop) toolPurposeDisclosure(key, prefix, name, purpose, state string, shine uikit.ActivityShine, timing func(), number int, open bool) ui.Element {
	inset, trailing, gap := toolTreeInset, float32(0), float32(gapTight)
	if prefix == "" {
		inset = 0
		if name == "command" {
			trailing, gap = 8, gapInline
		}
	}
	button := uikit.ActivityBranchHeader(key+"-row", locales.Text("工具目的 ")+key, inset, trailing, gap).Description(toolStatusLabel(state))
	button.Children(func() {
		ink := a.secondaryInk()
		attrs := uikit.ActivityDetailStyle()
		if prefix == "" {
			attrs = s.Of(s.FontSize(fsTool), s.MinWidth(0))
			toolIcon(name, a.toolCallIconInk(name, state))
			verb := toolTable[name].label
			if verb == "" {
				verb = "Read"
			}
			uikit.ActivityTitle(verb, a.toolTitleInk())
		} else {
			uikit.BranchMarker(prefix, monoFamily, ink)
			toolIcon(name, branchIconInk(ink, state == "error"))
			ui.Text(fmt.Sprintf("%d.", number)).Style(attrs, s.TextColor(ink), s.NoShrink(true))
		}
		uikit.ActivityLiveText(purpose, ink, shine, s.Of(attrs, s.SingleLine(true), s.Grow(1), s.Shrink(1))).Key(key + "-text").TooltipTruncated()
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
	var button ui.Element
	if prefix == "" && entry.purpose != "" {
		button = a.singlePurposeHeader(t, entry, key, locales.Text("工具目的 ")+key, open)
	} else {
		button = a.toolPurposeDisclosure(key, prefix, entry.name, title, entry.state, t.uiState().toolShine(entry.index, entry.state), func() {
			renderToolElapsed(entry.name, entry.message, toolResult(entry.message), entry.state, false, a.secondaryInk())
		}, entry.number, open)
	}
	button.OnClick(func() {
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
	ui.Column().Key(key+"-read-details").Style(uikit.ActivityTreeStyle(), s.Padding(0, 8, 0, inset)).Children(func() {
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

			toolReadDetail(fmt.Sprintf("%s-file-%d", key, i), text, a.secondaryInk())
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

			uikit.ErrorText(text, a.secondaryInk()).Key(fmt.Sprintf("%s-missing-%d", key, i))
		}
		if len(files) == 0 && entry.title != "" {
			toolReadDetail(key+"-target", entry.title, a.secondaryInk())
		}
		if entry.detail != "" {
			uikit.ErrorText(entry.detail, a.secondaryInk())
		}
	})
}
