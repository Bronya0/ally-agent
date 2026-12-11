// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func toolWarning(text string, ink ...s.Color) {
	c := ui.Current()
	if strings.TrimSpace(text) == "" {
		return
	}
	full := strings.TrimSpace(text)
	line := strings.Join(strings.Fields(full), " ")
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(5, 10), s.Radius(radiusSmall), s.Background(s.RGBA(217, 164, 65, 0.06))).Children(func() {

		uikit.Tooltip(ui.Text(line).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontSize(fsSmall), s.TextColor(func() s.Color {
			t := c.Theme()
			return t.Warning.Mix(uikit.SecondaryInkOf(t, ink...), 0.5)
		})), full)
	})
}

type gitDiffLine struct {
	text    string
	number  int
	changed bool
	hunk    bool
}

type gitUnifiedDiffMemo struct {
	source string
	ready  bool
	lines  []gitDiffLine
}

func (m *gitUnifiedDiffMemo) get(diff string) []gitDiffLine {
	if !m.ready || m.source != diff {
		m.source, m.ready = diff, true
		m.lines = parseGitUnifiedDiff(diff)

	}
	return m.lines
}

func parseGitUnifiedDiff(diff string) []gitDiffLine {
	oldLine, newLine := 0, 0
	inHunk := false
	lines := strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n")
	out := make([]gitDiffLine, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(line, "@@") {
			inHunk = true
			fields := strings.Fields(line)
			if len(fields) >= 3 {
				oldLine, _ = strconv.Atoi(strings.Split(strings.TrimPrefix(fields[1], "-"), ",")[0])
				newLine, _ = strconv.Atoi(strings.Split(strings.TrimPrefix(fields[2], "+"), ",")[0])
			}
			out = append(out, gitDiffLine{text: line, hunk: true})
			continue
		}
		if !inHunk && (strings.HasPrefix(line, "diff ") || strings.HasPrefix(line, "index ") || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "+++")) {
			continue
		}
		number, changed := newLine, false
		switch {
		case strings.HasPrefix(line, "-"):
			number = oldLine
			oldLine++
			changed = true
		case strings.HasPrefix(line, "+"):
			newLine++
			changed = true
		case strings.HasPrefix(line, " "):
			oldLine++
			newLine++
		default:
			number = 0
		}
		out = append(out, gitDiffLine{text: line, number: number, changed: changed})
	}
	return out
}

func gitUnifiedDiff(diff string, ink ...s.Color) {
	holder := ui.Column().Key("git-unified-diff").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.MinWidth(0))
	memo := new(gitUnifiedDiffMemo)
	lines := memo.get(diff)
	holder.Children(func() {

		ui.List(indexRows(len(lines)), func(i int) int { return i }, func(i int, _ ui.ListRow) {
			line := lines[i]

			if line.hunk {
				ui.Text(line.text).Style(s.Width(s.Fill), s.Padding(4, 8), s.Font(monoFamily), s.FontSize(fsSmall), s.TextColor(uikit.SecondaryInk(ink))).Selectable()
				return
			}
			diffLine(line.text, line.changed, line.number, ink...)
		}).Key("git-diff-lines").
			Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.MinWidth(0)).Label("Git diff")
	})
}

func (a *desktop) activateWorkspaceTab(index int) {
	defer a.publishRoute()
	if index < 0 || index >= len(a.tabs) || a.closing {
		return
	}
	if a.page == "settings" {
		a.commitSettingsOnLeave()
	}
	if a.page == "models" {
		a.cancelOAuthWhenLeaving()
	}
	a.page = "chat"
	a.activateTab(index)
	a.refreshFiles()
	a.refreshSessionFooter(a.tabs[index])
	a.refreshGit(a.tabs[index])
}

// workspaceTabArrowsAvailable is shared by window shortcuts and the composer
// key hook, which runs before the text editor consumes navigation keys.
func (a *desktop) workspaceTabArrowsAvailable(t *conversation, draft string) bool {
	if !a.ready || a.closing || a.page != "chat" || t == nil || t != a.current() || draft != "" {
		return false
	}
	file := a.activeFile()
	return file == nil || file.Editor == nil || !file.Editor.Focused()
}

func (a *desktop) globalShortcuts() {
	if !a.ready || a.closing {
		return
	}
	ui.
		Shortcut(ui.Ctrl|ui.Shift, ui.KeyF12, a.exportMemoryDiagnostics)
	ui.Shortcut(ui.Cmd, ui.KeyN, a.newSession)
	ui.Shortcut(ui.Cmd, ui.KeyT, func() {
		root := a.config.Workspace
		if t := a.current(); t != nil && !tempWorkspace(t.Workspace) {
			root = t.Workspace
		}
		a.newConversation(root)
	})
	ui.
		// Cmd+W closes the tab in front. A running tab is never torn down: that press
		// does nothing, as it always did. With one tab left there is nothing to close,
		// so the window goes through its own close path, which keeps the tray
		// preference and the unsaved-file check in the way.
		Shortcut(ui.Cmd, ui.KeyW, func() {
			switch {
			case len(a.tabs) > 1:
				if t := a.current(); t != nil && !t.Busy {
					a.closeWorkspaceTab(a.active)
				}
			case a.win != nil:
				a.win.Close()
			}
		})
	ui.
		// Find in the transcript, as Ctrl+F finds in an editor. While the file panel
		// shows an editor, that editor owns the key: its bar is built over the code,
		// where the transcript search would open behind the document unseen.
		Shortcut(ui.Cmd, ui.KeyF, func() {
			if a.page != "chat" {
				return
			}
			if f := a.activeFile(); a.explorer && editorShown(f) && f.Editor != nil {
				f.Editor.Run(editor.Find)
				return
			}
			a.openChatSearch(a.current())
		})
	// Escape belongs to the visible editor when it is the selected single-pane
	// target; registering it globally would swallow editor actions such as closing
	// its find bar. In chat, close transcript search first, then cancel the run.
	escapeToEditor := false
	if t := a.current(); t != nil && a.page == "chat" && a.explorer {
		state := a.editorStates[workspaceKey(t.Workspace)]
		escapeToEditor = state != nil && a.hasEditorFiles(t.Workspace) && !state.ChatOnly
	}
	if !escapeToEditor {
		ui.
			// Escape closes the find bar, and cancels the run otherwise. It has to be one
			// registration: the window keeps only the first handler of a chord, so a
			// separate Escape here would swallow the cancel.
			Shortcut(0, ui.KeyEscape, func() {
				if a.mermaidFullscreen != nil {
					a.mermaidFullscreen = nil
					a.publishRoute()
					return
				}
				if t := a.current(); t != nil && a.page == "chat" && t.uiState().Search.Open.Peek() {
					a.closeChatSearch(t)
					return
				}
				a.cancelConversation(a.current())
			})
	}
	ui.Shortcut(ui.Ctrl, ui.KeyTab, func() {
		if len(a.tabs) > 0 {
			a.activateWorkspaceTab((a.active + 1) % len(a.tabs))
		}
	})
	ui.Shortcut(ui.Ctrl|ui.Shift, ui.KeyTab, func() {
		if len(a.tabs) > 0 {
			a.activateWorkspaceTab((a.active + len(a.tabs) - 1) % len(a.tabs))
		}
	})
	if current := a.current(); current != nil && a.workspaceTabArrowsAvailable(current, current.Draft) {
		ui.Shortcut(ui.Cmd, ui.KeyLeft, func() { a.activateWorkspaceTab((a.active + len(a.tabs) - 1) % len(a.tabs)) })
		ui.Shortcut(ui.Cmd, ui.KeyRight, func() { a.activateWorkspaceTab((a.active + 1) % len(a.tabs)) })
	}
	for i, key := range []ui.Key{ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key9} {
		ui.Shortcut(ui.Alt, key, func() { a.activateWorkspaceTab(i) })
	}
}

func restoreRoundStats(t *conversation) {
	st := t.uiState()
	for i, msg := range t.Messages {
		raw, ok := msg["roundStats"].(map[string]any)
		if !ok {
			if num(msg, "roundDurationMs") > 0 || str(msg, "roundDurationText") != "" {
				raw = map[string]any{"durationMs": num(msg, "roundDurationMs"), "inputTokens": num(msg, "runInputTokens"), "outputTokens": num(msg, "runOutputTokens"), "cacheHit": num(msg, "cacheHit"), "cacheMiss": num(msg, "cacheMiss")}
			} else if num(msg, "roundDoneAt") > 0 {
				raw = map[string]any{}
			} else {
				continue
			}
		}
		st.Round[i] = &roundStat{DurationMS: int64(num(raw, "durationMs")), ModelDurationMS: int64(num(raw, "modelDurationMs")), InputTokens: int(num(raw, "inputTokens")), OutputTokens: int(num(raw, "outputTokens")), CacheHit: int(num(raw, "cacheHit")), CacheMiss: int(num(raw, "cacheMiss")), Done: true}
	}
}
