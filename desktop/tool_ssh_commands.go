// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"ally-dev/desktop/uikit"
	"ally-dev/locales"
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

func (a *desktop) sshCommandTree(c *ui.Context, t *conversation, index int, rows *transcriptRows) {
	group := rows.sshCommands[index]
	key := "ssh-tree-" + toolCardKey(t, index, t.Messages[index])
	ink := a.secondaryInk()
	tree := ui.Column(c.Key(key)).FillWidth().MinWidth(0).Gap(gapTight)
	collapsed := memoAt[bool](tree, "collapsed")
	statusMemo := memoAt[memoOf[toolGroupSummaryKey, string]](tree, "status")
	state := statusMemo.get(toolGroupSummaryKey{historyKey{len(t.Messages), t.historyRev}, t.toolRev, index, group.end}, func(toolGroupSummaryKey) string {
		return group.status(rows, index)
	})
	tree.Children(func() {
		title := fmt.Sprintf("SSH Ran %d commands", group.count)
		if group.count == 1 {
			title = "SSH Ran 1 command"
		}
		label := title
		if group.alias != "" {
			label += " · " + group.alias
		}
		header := ui.ButtonBase(c.Key(key + "-header")).Label(label).FillWidth().MinWidth(0).
			Height(24).Gap(gapTight).AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer)
		header.Children(func() {
			toolStatusGutter(c, state)
			accent := a.currentPalette().accent
			ui.Text(c, title).FontSize(fsTool).TextColor(accent).LineHeight(1.4).Shrink(0).NoWrap()
			if group.alias != "" {
				alias := ui.Text(c, group.alias).FontSize(fsTool - 2).TextColor(ink).LineHeight(1.4).
					SingleLine().MinWidth(0).MaxWidthPercent(24).Shrink(1)
				uikit.Tooltip(c, alias, group.alias)
			}
			caret := "chevrondown"
			if *collapsed {
				caret = "chevron"
			}
			iconGlyph(c, caret, sizeCaretRow).Shrink(0).TextColor(ink).PassThrough()
		})
		if header.Clicked() {
			*collapsed = !*collapsed
			a.holdTranscriptPlace()
		}
		if *collapsed {
			return
		}
		ui.Column(c.Key(key+"-branches")).FillWidth().MinWidth(0).Padding(0, 0, 0, 6).Gap(gapTight).Children(func() {
			for i := index; i < group.end; i++ {
				if _, ok := rows.sshCommands[i]; ok {
					a.sshCommandBranch(c, t, i, i == group.end-1)
				}
			}
		})
	})
}

func (a *desktop) sshCommandBranch(c *ui.Context, t *conversation, index int, last bool) {
	m := t.Messages[index]
	key := "ssh-command-" + toolCardKey(t, index, m)
	ink := a.secondaryInk()
	row := ui.Row(c.Key(key)).FillWidth().MinWidth(0).Gap(gapTight)
	args := memoAt[argsMemo](row, "parsed-args").get(str(m, "args"), parseToolArgs)
	command := toolArgSummary("remote_run_command", args)
	if command == "" {
		command = str(m, "title")
	}
	preview := memoAt[textMemo](row, "command-preview").get(command, func(text string) string {
		line, _, multiline := strings.Cut(text, "\n")
		cut, truncated := cutRunes(strings.TrimSuffix(line, "\r"), 120)
		if multiline || truncated {
			return cut + "…"
		}
		return cut
	})
	if preview == "" {
		preview = locales.Text("命令")
	}
	open := memoAt[bool](row, "open")
	state, result := toolState(m), toolResult(m)
	row.Children(func() {
		branch := "├─"
		if last {
			branch = "└─"
		}
		ui.Text(c, branch).Font(monoFamily).FontSize(fsSmall).TextColor(ink).AlignSelf(ui.Start).Padding(2, 0).Shrink(0)
		ui.Column(c.Key(key + "-body")).Grow(1).MinWidth(0).Gap(3).Children(func() {
			button := ui.ButtonBase(c.Key(key+"-details")).Label(locales.Text("命令结果 ")+toolCardKey(t, index, m)).
				FillWidth().MinWidth(0).Padding(1, 0).Gap(gapInline).AlignItems(ui.Center).Justify(ui.Start).Cursor(ui.CursorPointer)
			button.Children(func() {
				ui.Row(c.Key(key + "-summary")).Basis(0).Grow(1).MinWidth(0).Gap(gapInline).AlignItems(ui.Baseline).Children(func() {
					if purpose := toolPurpose(m, args); purpose != "" {
						ui.Text(c, purpose).FontSize(fsTool).LineHeight(1.4).MinWidth(0).MaxWidthPercent(70).Shrink(0)
					}
					ui.Text(c, preview).Font(monoFamily).FontSize(fsSmall).TextColor(ink).LineHeight(1.4).Shrink(1).MinWidth(0).SingleLine()
				})
				a.sshCommandOutcome(c, m, result, state)
				caret := "chevron"
				if *open {
					caret = "chevrondown"
				}
				iconGlyph(c, caret, sizeCaretRow).Shrink(0).TextColor(ink)
			})
			if button.Clicked() {
				*open = !*open
				a.holdTranscriptPlace()
			}
			if *open {
				if command != "" {
					toolCodeWindowHeight(c, key+"-source", command, true, "command.sh", 100, true, ink)
				}
				if reason := str(m, "trimmedReason"); reason != "" {
					fieldNote(c, locales.Text("已清理")+" · "+reason, ink)
					return
				}
				if state == "running" || state == "pending" {
					return
				}
				if state == "cancelled" {
					cancelledResult(c, ink)
				}
				if warning := str(result, "outputWarning"); warning != "" {
					toolWarning(c, warning, ink)
				}
				if state == "error" {
					for _, reason := range [...]string{str(result, "error"), str(m, "error"), str(m, "body")} {
						if reason != "" {
							fieldNote(c, reason, c.Theme().Danger)
							break
						}
					}
				}
				a.toolBody(c, t, index, "remote_run_command", args, result, m)
				for _, warning := range list(result, "warnings") {
					toolWarning(c, fmt.Sprint(warning), ink)
				}
			}
		})
	})
}

func (a *desktop) sshCommandOutcome(c *ui.Context, m, result map[string]any, state string) {
	ink := a.secondaryInk()
	exit := "exit —"
	switch {
	case boolOf(result, "remoteExitUnconfirmed"):
		exit = locales.Text("远端退出未确认")
		ink = c.Theme().Danger
	case str(result, "exitSignal") != "":
		exit = "signal " + str(result, "exitSignal")
		ink = c.Theme().Danger
	case result["exitCode"] != nil:
		exit = fmt.Sprintf("exit %v", result["exitCode"])
		if num(result, "exitCode") != 0 {
			ink = c.Theme().Danger
		}
	}
	if boolOf(result, "timedOut") {
		neutralChip(c, locales.Text("超时"))
	}
	ui.Text(c, exit).Font(monoFamily).FontSize(fsSmall).TextColor(ink).Shrink(0).NoWrap()
	ms := toolDuration(m, result)
	if started, ok := m["startedAt"].(time.Time); ok && state == "running" {
		ms = max(int64(1), c.Now().Sub(started).Milliseconds())
		c.After(time.Second)
	}
	duration := fmtDur(ms)
	if duration == "" {
		duration = "—"
		if result["durationMs"] != nil || result["elapsedMs"] != nil || m["durationMs"] != nil {
			duration = "0ms"
		}
	}
	ui.Text(c, duration).Font(monoFamily).FontSize(fsSmall).TextColor(a.secondaryInk()).Shrink(0).NoWrap()
	toolStatusIcon(c, state)
}
