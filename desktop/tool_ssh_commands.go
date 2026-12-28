// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"encoding/json"
	"fmt"
	"strings"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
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
	return state == "running" || state == "pending"
}

func sshCommandAlias(m map[string]any) string {
	// Partial arguments can contain only a prefix of the node name.
	if sshCommandAwaitingArgs(m) {
		return ""
	}
	var args struct {
		Alias  string `json:"alias"`
		Target string `json:"target"` // historical spelling
	}
	if raw := str(m, "args"); raw != "" && json.Unmarshal([]byte(raw), &args) == nil {
		if args.Alias != "" {
			return args.Alias
		}
		return args.Target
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

func sshCommandTitle(state string) string {
	if state == "pending" || state == "running" {
		return "SSH Running"
	}
	return "SSH Ran"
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
		title := sshCommandTitle(state)
		label := title
		if group.alias != "" {
			label += " · " + group.alias
		}
		header := uikit.ActivityHeader(key+"-header", label, true).Description(toolStatusLabel(state))
		header.Children(func() {
			disclosureIcon("ssh", headerInk)
			ui.Text(title).Style(s.FontSize(fsTool), s.TextColor(a.toolTitleInk()), s.LineHeight(1.4), s.NoShrink(true), s.NoWrap(true))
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
			ui.Column().Key(key+"-branches").Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(0, 0, 0, toolTreeInset), s.Gap(gapTight)).Children(func() {
				for i := index; i < group.end; i++ {
					if _, ok := rows.sshCommands[i]; ok {
						prefix := "├─"
						if i == group.end-1 {
							prefix = "└─"
						}
						a.sshCommandBranch(t, i, prefix, "")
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
		summary = new(textMemo).get(commandText(), func(text string) string {
			line, _, multiline := strings.Cut(text, "\n")
			cut, truncated := cutRunes(strings.TrimSuffix(line, "\r"), 120)
			if multiline || truncated {
				return cut + "…"
			}
			return cut
		})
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
		ui.Column().Key(key+"-body").Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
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
					uikit.ActivityTitle(sshCommandTitle(state), a.toolTitleInk())
				} else {
					toolIcon("remote_run_command", callInk)
				}
				attrs := s.Of(s.Basis(0), s.Grow(1), s.MinWidth(0), s.FontSize(fsTool), s.LineHeight(1.4))
				if purpose == "" {
					attrs = s.Of(attrs, s.Font(monoFamily), s.FontSize(fsSmall), s.SingleLine(true))
				}
				if prefix == "" {
					attrs = s.Of(attrs, s.SingleLine(true))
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
				if reason := str(m, "trimmedReason"); reason != "" {
					fieldNote(locales.Text("已清理")+" · "+reason, ink)
					return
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
