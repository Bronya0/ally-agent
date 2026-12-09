// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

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

func (g sshCommandGroup) status(rows *transcriptRows, index int) string {
	state := toolState(rows.t.Messages[g.end-1])
	if state == "running" {
		return state
	}
	for i := index; i < g.end-1; i++ {
		if _, ok := rows.sshCommands[i]; !ok {
			continue
		}
		switch toolState(rows.t.Messages[i]) {
		case "running":
			return "running"
		case "pending":
			state = "pending"
		}
	}
	return state
}

func (a *desktop) sshCommandTree(t *conversation, index int, rows *transcriptRows) {
	group := rows.sshCommands[index]
	key := "ssh-tree-" + toolCardKey(t, index, t.Messages[index])
	ink := a.secondaryInk()
	tree := ui.Column().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(gapTight))
	collapsed := ui.NewSignal(t.uiState().ToolOpen[key+"-closed"])
	statusMemo := new(memoOf[toolGroupSummaryKey, string])
	state := statusMemo.get(toolGroupSummaryKey{historyKey{len(t.Messages), t.historyRev}, t.toolRev, index, group.end}, func(toolGroupSummaryKey) string {
		return group.status(rows, index)
	})
	tree.Children(func() {
		const prefix = "SSH Ran "
		countText := "1 command"
		if group.count != 1 {
			countText = fmt.Sprintf("%d commands", group.count)
		}
		label := prefix + countText
		if group.alias != "" {
			label += " · " + group.alias
		}
		header := ui.ButtonBase().Key(key+"-header").Label(label).Style(s.Width(s.Fill), s.MinWidth(0), s.Height(24), s.Gap(gapTight), s.Align(s.Center), s.Justify(s.Start), s.Cursor(s.CursorPointer))
		header.Children(func() {
			toolStatusGutter(state)
			ui.RichText(func() {
				ui.Text(prefix).Style(s.TextColor(a.currentPalette().accent))
				ui.Text(countText).Style(s.TextColor(ink))
			}).Style(s.FontSize(fsTool), s.LineHeight(1.4), s.NoShrink(true), s.NoWrap(true))

			if group.alias != "" {

				alias := ui.Text(group.alias).Style(s.FontSize(fsTool-2), s.TextColor(ink), s.LineHeight(1.4), s.SingleLine(true), s.MinWidth(0), s.MaxWidth(s.Percent(
					24)), s.Shrink(1))
				uikit.Tooltip(alias, group.alias)
			}
		})

		header.OnClick(func() {
			collapsed.Set(!collapsed.Peek())
			t.uiState().ToolOpen[key+"-closed"] = collapsed.Peek()
			a.holdTranscriptPlace()
		})
		ui.Show(func() bool { return !collapsed.Get() }, func() {
			ui.Column().Key(key+"-branches").Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(0, 0, 0, 6), s.Gap(gapTight)).Children(func() {
				for i := index; i < group.end; i++ {
					if _, ok := rows.sshCommands[i]; ok {
						a.sshCommandBranch(t, i, i == group.end-1)
					}
				}
			})
		})
	})
}

func (a *desktop) sshCommandBranch(t *conversation, index int, last bool) {
	m := t.Messages[index]
	key := "ssh-command-" + toolCardKey(t, index, m)
	ink := a.secondaryInk()
	row := ui.Row().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(gapTight))
	args := new(argsMemo).get(str(m, "args"), parseToolArgs)
	command := toolArgSummary("remote_run_command", args)
	if command == "" {
		command = str(m, "title")
	}
	purpose := toolPurpose(m, args)
	summary := purpose
	if purpose == "" {
		summary = new(textMemo).get(command, func(text string) string {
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
	row.Children(func() {
		branch := "├─"
		if last {
			branch = "└─"
		}

		ui.Text(branch).Style(s.Font(monoFamily), s.FontSize(fsSmall), s.TextColor(ink), s.AlignSelf(s.Start), s.Padding(2, 0), s.NoShrink(true))
		ui.Column().Key(key+"-body").Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
			button := ui.ButtonBase().Key(key+"-details").Label(locales.Text("命令结果 ")+toolCardKey(t, index, m)).
				Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(1, 0), s.Gap(gapInline), s.Align(s.Center), s.Justify(s.Start), s.Cursor(s.CursorPointer))
			button.Children(func() {

				label := ui.Text(summary).Key(key+"-summary").Style(s.Basis(0), s.Grow(1), s.MinWidth(0), s.FontSize(fsTool), s.TextColor(ink), s.LineHeight(1.4))
				if purpose == "" {

					label.Style(s.Font(monoFamily)).Style(s.FontSize(fsSmall)).Style(s.SingleLine(true))
				}
				a.sshCommandOutcome(m, result, state)
			})

			button.OnClick(func() {
				open.Set(!open.Peek())
				t.uiState().ToolOpen[key] = open.Peek()
				a.holdTranscriptPlace()
			})
			ui.Show(open, func() {
				if command != "" {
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
							fieldNote(reason, s.Palette.Danger)
							break
						}
					}
				}
				a.toolBody(t, index, "remote_run_command", args, result, m)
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
		ui.Text(issue).Style(s.Font(monoFamily), s.FontSize(fsSmall), s.TextColor(s.Palette.Danger), s.NoShrink(true), s.NoWrap(true))
	}
	ms := toolDuration(m, result)
	if started, ok := m["startedAt"].(time.Time); ok && state == "running" {
		now := secondClock()
		ui.Text(func() string { return fmtDur(max(1, now().Sub(started).Milliseconds())) }).Style(s.Font(monoFamily), s.FontSize(fsSmall), s.TextColor(a.secondaryInk()))
		toolStatusIcon(state)
		return
	}
	duration := fmtDur(ms)
	if duration == "" {
		duration = "—"
		if result["durationMs"] != nil || result["elapsedMs"] != nil || m["durationMs"] != nil {
			duration = "0ms"
		}
	}

	ui.Text(duration).Style(s.Font(monoFamily), s.FontSize(fsSmall), s.TextColor(a.secondaryInk()), s.NoShrink(true), s.NoWrap(true))
	if issue == "" && state != "success" {
		toolStatusIcon(state)
	}
}
