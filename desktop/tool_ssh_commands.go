// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/tidwall/gjson"
)

type commandRunGroup struct {
	count int
	end   int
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

func (g commandRunGroup) status(rows *transcriptRows, index int) (state string, hasError bool) {
	state = "success"
	for i := index; i < g.end; i++ {
		if _, ok := rows.commandGroups[i]; !ok {
			continue
		}
		m := rows.t.Messages[i]
		callState := activityTreeCallState(m, toolResult(m))
		state = aggregateToolState(state, callState)
		hasError = hasError || callState == "error"
	}
	return state, hasError
}

const commandBranchHeight float32 = 22
const commandTreeMaxHeight = 8*commandBranchHeight + 7*uikit.ActivityTreeGap

func commandRunTitle(kind string) (title, icon string) {
	switch kind {
	case "remote_run_command":
		return "SSH Ran", "ssh"
	case "command":
		return "Ran", "terminal"
	case "run_code":
		return "PTC", toolIconName(kind)
	case "grep":
		return "Grep", toolIconName(kind)
	case "list":
		return "List", toolIconName(kind)
	default:
		return "Read", toolIconName(kind)
	}
}

func commandRunDetailKey(t *conversation, index int, m map[string]any) string {
	key := toolCardKey(t, index, m)
	if readGrepGroupName(m) == "remote_run_command" {
		return "ssh-command-" + key
	}
	return key
}

func (a *desktop) commandRunTree(t *conversation, index int, rows *transcriptRows, motion *uikit.ActivityTreeMotion) {
	group := rows.commandGroups[index]
	if group.count == 1 {
		a.commandRunBranch(t, index, "", s.Attr{})
		return
	}
	slide, added := motion.Promote()
	key := fmt.Sprintf("%s-explore-%d", t.ID, index)
	label := locales.Text("工具分组 ") + key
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
		header := uikit.ActivityHeader(key+"-header", label, true).Style(added).Description(toolStatusLabel(state))
		header.Children(func() {
			disclosureIcon("search", headerInk)
			ui.Text("Explore").Style(s.FontSize(fsTool), s.TextColor(a.toolTitleInk()), s.LineHeight(1.4), s.NoShrink(true), s.NoWrap(true))
			if state != "running" {
				a.toolStatusIndicator(state)
			}
		})

		header.OnClick(func() {
			collapsed.Set(!collapsed.Peek())
			st := t.uiState()
			st.ToolOpen[key+"-closed"] = collapsed.Peek()
			if collapsed.Peek() {
				st.releasePanelScroll(key)
				for i := index; i < group.end; i++ {
					if _, ok := rows.commandGroups[i]; ok {
						child := commandRunDetailKey(t, i, t.Messages[i])
						delete(st.ToolOpen, child)
						delete(st.CommandDetails, child)
					}
				}
			}
			a.holdTranscriptPlace()
		})
		ui.Show(func() bool { return !collapsed.Get() }, func() {
			ui.ScrollView().Key(key+"-entries").TrackScroll(t.uiState().commandPanelScroll(key, group.count)).
				Style(s.Width(s.Fill), s.MinWidth(0), s.MaxHeight(commandTreeMaxHeight), s.NoShrink(true), slide).Children(func() {
				ui.Column().Key(key+"-branches").Style(uikit.ActivityTreeStyle(), s.Padding(0, 0, 0, toolTreeInset)).Children(func() {
					var enter s.Attr
					for i := index; i < group.end; i++ {
						if _, ok := rows.commandGroups[i]; ok {
							a.commandRunBranch(t, i, uikit.BranchPrefix(i == group.end-1), enter)
							enter = added
						}
					}
				})
			})
		})
	})
}

func (a *desktop) commandRunBranch(t *conversation, index int, prefix string, enter s.Attr) {
	m := t.Messages[index]
	kind := readGrepGroupName(m)
	local := kind == "command"
	remote := kind == "remote_run_command"
	command := isCommandKind(kind)
	key := commandRunDetailKey(t, index, m)
	title, icon := commandRunTitle(kind)
	ink := a.secondaryInk()
	row := ui.Row().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(gapTight), enter)
	commandText := func() string {
		if cmd := toolArgSummary(kind, toolCardArgs(kind, m, false)); cmd != "" {
			return cmd
		}
		return str(m, "title")
	}
	purpose := toolPurpose(m, nil)
	open := ui.NewSignal(t.uiState().ToolOpen[key])
	result := toolResult(m)
	state := activityTreeCallState(m, result)
	callInk := branchIconInk(ink, state == "error")
	if remote && state != "error" {
		callInk = a.toolTitleInk()
	}
	alias := ""
	if remote {
		alias = sshCommandAlias(m)
	}
	if purpose == "" && !command && kind != "run_code" && state != "running" && state != "pending" {
		purpose = activityReadSummary(kind, m, result)
	}
	label := locales.Text("工具目的 ") + key
	if command {
		label = locales.Text("命令结果 ") + toolCardKey(t, index, m)
	}
	row.Children(func() {
		if prefix != "" {
			uikit.BranchMarker(prefix, monoFamily, ink).Style(s.AlignSelf(s.Start), s.Padding(2, 0))
		}
		ui.Column().Key(key+"-body").Style(s.Grow(1), s.MinWidth(0), s.Gap(uikit.ActivityTreeGap)).Children(func() {
			button := ui.ButtonBase().Key(key+"-details").Label(label).Description(toolStatusLabel(state)).
				Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(1, 0), s.Gap(gapInline), s.Align(s.Center), s.Justify(s.Start), s.Cursor(s.CursorPointer))
			if prefix != "" {
				button.Style(s.Height(commandBranchHeight))
			}
			button.Children(func() {
				if prefix == "" {
					disclosureIcon(icon, func() s.Color {
						if state == "error" {
							return s.Palette.Danger
						}
						return a.toolTitleInk()
					})
					uikit.ActivityTitle(title, a.toolTitleInk())
				} else {
					toolIcon(kind, callInk)
				}
				attrs := s.Of(uikit.ActivityDetailStyle(), s.SingleLine(true), s.Shrink(1))
				if prefix == "" {
					attrs = s.Of(attrs, s.FontSize(fsTool), s.LineHeight(1.4))
				}
				// Keep title and remote identity together; time and result state
				// remain on the far right. Only the purpose receives the sweep.
				ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Align(s.Center), s.Gap(gapInline)).Children(func() {
					uikit.ActivityLiveText(purpose, ink, t.uiState().toolShine(index, state), attrs).Key(key + "-summary").TooltipTruncated()
					if alias != "" {
						address := "· SSH " + alias
						if prefix == "" {
							address = "· " + alias
						}
						ui.Text(address).Style(s.FontSize(fsTool-2), s.TextColor(ink), s.LineHeight(1.4), s.SingleLine(true), s.MinWidth(0), s.MaxWidth(s.Percent(35)), s.NoShrink(true)).TooltipTruncated()
					}
				})
				if boolOf(m, "fastCompacted") {
					toolGroupCompactedChip(m)
				}
				a.commandRunOutcome(kind, m, result, state)
			})

			button.OnClick(func() {
				open.Set(!open.Peek())
				st := t.uiState()
				st.ToolOpen[key] = open.Peek()
				if local {
					if open.Peek() && state != "pending" && state != "running" {
						a.loadCommandDetail(t, index, key)
					} else if !open.Peek() {
						delete(st.CommandDetails, key)
					}
				}
				a.holdTranscriptPlace()
				if local {
					t.refreshTranscriptStructure(index)
				}
			})
			ui.Show(open, func() {
				if !command {
					a.activityReadDetail(t, index, key, kind, m, result, state)
					return
				}
				if command := commandText(); command != "" {
					toolCodeWindowHeight(key+"-source", command, true, "command.sh", 100, true, ink)
				}
				if local {
					a.commandDetailView(t, index, key, toolCardArgs(kind, m, true), m)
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

func (a *desktop) commandRunOutcome(kind string, m, result map[string]any, state string) {
	issue := ""
	if state == "success" || state == "error" {
		issue = sshCommandIssue(result)
	}
	if issue != "" {
		ui.Text(issue).Style(s.Font(monoFamily), s.FontSize(fsSmall), s.TextColor(a.secondaryInk()), s.NoShrink(true), s.NoWrap(true))
	}
	if boolOf(result, "promotedToService") {
		neutralChip(locales.Text("已转后台服务"))
	}
	renderToolElapsed(kind, m, result, state, false, a.secondaryInk())
	if issue == "" && state != "success" {
		a.toolStatusIndicator(state)
	}
}

func activityTreeCallState(m, result map[string]any) string {
	state := toolState(m)
	if state != "success" {
		return state
	}
	kind := readGrepGroupName(m)
	if isCommandKind(kind) && sshCommandIssue(result) != "" {
		return "error"
	}
	if isReadKind(kind) {
		if len(list(result, "missing")) > 0 {
			return "error"
		}
		for _, raw := range list(result, "files") {
			if file, ok := raw.(map[string]any); ok && str(file, "error") != "" {
				return "error"
			}
		}
	}
	return state
}
