// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"strings"

	"ally-dev/desktop/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/tidwall/gjson"
)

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

// Legacy reads without purpose may retain a path; never show arguments
// while they are still streaming.
func activityReadSummary(kind string, m, result map[string]any) string {
	args := toolCardArgs(kind, m, false)
	title := toolArgSummary(kind, args)
	summary := toolGroupResultSummary(kind, result)
	if isReadKind(kind) {
		files := list(result, "files")
		if len(files) == 1 {
			if f, ok := files[0].(map[string]any); ok {
				if title == "" {
					title = str(f, "path")
				}
				summary = toolGroupReadSummary(f)
			}
		} else if len(files) > 1 && title == "" {
			title = fmt.Sprintf("%d files", len(files))
		}
	}
	if title == "" {
		title = str(m, "title")
	}
	if title != "" && summary != "" {
		return title + " (" + summary + ")"
	}
	return title
}

func (a *desktop) activityReadDetail(t *conversation, index int, key, kind string, m, result map[string]any, state string) {
	args := toolCardArgs(kind, m, true)
	if kind == "run_code" {
		a.toolBody(t, index, kind, args, result, m)
		return
	}
	files := list(result, "files")
	missing := list(result, "missing")
	if len(files) == 0 && len(missing) == 0 {
		files = list(args, "files")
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
	if len(files) == 0 {
		if title := toolArgSummary(kind, args); title != "" {
			toolReadDetail(key+"-target", title, a.secondaryInk())
		}
	}
	if state == "error" {
		detail := str(result, "error")
		if detail == "" {
			detail = str(m, "error")
		}
		if detail != "" {
			uikit.ErrorText(detail, a.secondaryInk())
		}
	}
}
