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

type sshCommandGroup struct {
	alias string
	count int
	end   int
}

func sshCommandAwaitingArgs(m map[string]any) bool {
	if !boolOf(m, "argsStreaming") {
		return false
	}
	state := toolState(m)
	return (state == "running" || state == "pending") && (sshCommandAlias(m) == "" || toolPurpose(m, nil) == "")
}

func sshCommandAlias(m map[string]any) string {
	raw := str(m, "args")
	for _, field := range []string{"alias", "target"} {
		v := gjson.Get(raw, field)
		if v.Type == gjson.String && gjson.Valid(v.Raw) && v.Str != "" {
			return v.Str
		}
	}
	return ""
}

func (g sshCommandGroup) status(rows *transcriptRows, index int) (state string, hasError bool) {
	state = "success"
	for i := index; i < g.end; i++ {
		if _, ok := rows.sshCommands[i]; !ok {
			continue
		}
		m := rows.t.Messages[i]
		callState := toolState(m)
		state = aggregateToolState(state, callState)
		hasError = hasError || callState == "error" || callState == "success" && sshCommandIssue(toolResult(m)) != ""
	}
	return state, hasError
}

func (a *desktop) sshCommandTree(t *conversation, index int, rows *transcriptRows) {
	group := rows.sshCommands[index]
	if group.count == 1 {
		a.sshCommandBranch(t, index, "", group.alias)
		return
	}
	key := "ssh-tree-" + toolCardKey(t, index, t.Messages[index])
	ink := a.secondaryInk()
	tree := ui.Column().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(gapTight))
	collapsed := ui.NewSignal(t.uiState().ToolOpen[key+"-closed"])
	state, hasError := group.status(rows, index)
	headerInk := func() s.Color {
		if collapsed.Get() && hasError {
			return s.Palette.Danger
		}
		return a.toolTitleInk()
	}
	tree.Children(func() {
		label := "SSH Ran"
		if group.alias != "" {
			label += " · " + group.alias
		}
		header := uikit.ActivityHeader(key+"-header", label, true).Description(toolStatusLabel(state))
		header.Children(func() {
			disclosureIcon("ssh", headerInk)
			ui.Text("SSH Ran").Style(s.FontSize(fsTool), s.TextColor(a.toolTitleInk()), s.LineHeight(1.4), s.NoShrink(true), s.NoWrap(true))
			if state != "running" {
				a.toolStatusIndicator(state)
			}
			if group.alias != "" {
				ui.Spacer()
				alias := ui.Text(group.alias).Style(s.FontSize(fsTool-2), s.TextColor(ink), s.LineHeight(1.4), s.SingleLine(true), s.MinWidth(0), s.MaxWidth(s.Percent(24)), s.Shrink(1))
				alias.TooltipTruncated()
			}
		})

		header.OnClick(func() {
			collapsed.Set(!collapsed.Peek())
			t.uiState().ToolOpen[key+"-closed"] = collapsed.Peek()
			a.holdTranscriptPlace()
		})
		ui.Show(func() bool { return !collapsed.Get() }, func() {
			ui.Column().Key(key+"-branches").Style(uikit.ActivityTreeStyle(), s.Padding(0, 0, 0, toolTreeInset)).Children(func() {
				for i := index; i < group.end; i++ {
					if _, ok := rows.sshCommands[i]; ok {
						a.sshCommandBranch(t, i, uikit.BranchPrefix(i == group.end-1), "")
					}
				}
			})
		})
	})
}

func (a *desktop) sshCommandBranch(t *conversation, index int, prefix, alias string) {
	m := t.Messages[index]
	key := "ssh-command-" + toolCardKey(t, index, m)
	ink := a.secondaryInk()
	row := ui.Row().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(gapTight))
	commandText := func() string {
		if cmd := toolArgSummary("remote_run_command", toolCardArgs("remote_run_command", m, false)); cmd != "" {
			return cmd
		}
		return str(m, "title")
	}
	purpose := toolPurpose(m, nil)
	summary := purpose
	if purpose == "" {
		summary = new(textMemo).get(commandText(), sshCommandPreview)
		if summary == "" {
			summary = locales.Text("命令")
		}
	}
	open := ui.NewSignal(t.uiState().ToolOpen[key])
	state, result := toolState(m), toolResult(m)
	callInk := branchIconInk(ink, state == "error" || state == "success" && sshCommandIssue(result) != "")
	row.Children(func() {
		if prefix != "" {
			uikit.BranchMarker(prefix, monoFamily, ink).Style(s.AlignSelf(s.Start), s.Padding(2, 0))
		}
		ui.Column().Key(key+"-body").Style(s.Grow(1), s.MinWidth(0), s.Gap(uikit.ActivityTreeGap)).Children(func() {
			button := ui.ButtonBase().Key(key+"-details").Label(locales.Text("命令结果 ")+toolCardKey(t, index, m)).Description(toolStatusLabel(state)).
				Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(1, 0), s.Gap(gapInline), s.Align(s.Center), s.Justify(s.Start), s.Cursor(s.CursorPointer))
			button.Children(func() {
				if prefix == "" {
					disclosureIcon("ssh", func() s.Color {
						if state == "error" || state == "success" && sshCommandIssue(result) != "" {
							return s.Palette.Danger
						}
						return a.toolTitleInk()
					})
					uikit.ActivityTitle("SSH Ran", a.toolTitleInk())
				} else {
					toolIcon("remote_run_command", callInk)
				}
				attrs := s.Of(s.Basis(0), s.Grow(1), uikit.ActivityDetailStyle())
				if purpose == "" {
					attrs = s.Of(attrs, s.Font(monoFamily), s.SingleLine(true))
				} else if prefix == "" {
					attrs = s.Of(attrs, s.FontSize(fsTool), s.SingleLine(true))
				}
				if prefix == "" {
					attrs = s.Of(attrs, s.LineHeight(1.4))
				}
				uikit.ActivityLiveText(summary, ink, t.uiState().toolShine(index, state), attrs).Key(key + "-summary").TooltipTruncated()
				a.sshCommandOutcome(m, result, state)
				if alias != "" {
					ui.Text(alias).Style(s.FontSize(fsTool-2), s.TextColor(ink), s.LineHeight(1.4), s.SingleLine(true), s.MinWidth(0), s.MaxWidth(s.Percent(24)), s.Shrink(1)).TooltipTruncated()
				}
			})

			button.OnClick(func() {
				open.Set(!open.Peek())
				t.uiState().ToolOpen[key] = open.Peek()
				a.holdTranscriptPlace()
			})
			ui.Show(open, func() {
				if command := commandText(); command != "" {
					toolCodeWindowHeight(key+"-source", command, true, "command.sh", 100, true, ink)
				}
				if state == "running" || state == "pending" {
					return
				}
				if warning := str(result, "outputWarning"); state != "cancelled" && warning != "" {
					toolWarning(warning, ink)
				}
				if state == "error" {
					for _, reason := range [...]string{str(result, "error"), str(m, "error"), str(m, "body")} {
						if reason != "" {
							uikit.ErrorText(reason, ink)
							break
						}
					}
				}
				a.toolBody(t, index, "remote_run_command", nil, result, m)
				for _, warning := range list(result, "warnings") {
					toolWarning(fmt.Sprint(warning), ink)
				}
			})
		})
	})
}

func sshCommandPreview(text string) string {
	line, _, multiline := strings.Cut(text, "\n")
	line = strings.TrimSuffix(line, "\r")
	if multiline {
		return line + "…"
	}
	return line
}

func sshCommandIssue(result map[string]any) string {
	switch signal := str(result, "exitSignal"); {
	case boolOf(result, "timedOut"):
		return locales.Text("超时")
	case boolOf(result, "remoteExitUnconfirmed"):
		return locales.Text("远端退出未确认")
	case signal != "":
		return "signal " + signal
	case num(result, "exitCode") != 0:
		return fmt.Sprintf("exit %v", result["exitCode"])
	default:
		return ""
	}
}

func (a *desktop) sshCommandOutcome(m, result map[string]any, state string) {
	issue := ""
	if state == "success" || state == "error" {
		issue = sshCommandIssue(result)
	}
	if issue != "" {
		ui.Text(issue).Style(s.Font(monoFamily), s.FontSize(fsSmall), s.TextColor(a.secondaryInk()), s.NoShrink(true), s.NoWrap(true))
	}
	renderToolElapsed("remote_run_command", m, result, state, false, a.secondaryInk())
	if issue == "" && state != "success" {
		a.toolStatusIndicator(state)
	}
}
