// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/internal/tools/git"
	"strconv"
	"strings"
	"time"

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
	markers int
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
	oldLine, newLine, parents := 0, 0, 0
	inHunk := false
	lines := strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n")
	out := make([]gitDiffLine, 0, len(lines))
	for _, line := range lines {
		if git.IsDiffSectionHeader(line) {
			inHunk = false
			oldLine, newLine, parents = 0, 0, 0
			continue
		}
		if strings.HasPrefix(line, "@@") {
			inHunk = true
			parents, newLine = git.CombinedHunkStart(line)
			fields := strings.Fields(line)
			if parents == 0 && len(fields) >= 3 {
				oldLine, _ = strconv.Atoi(strings.Split(strings.TrimPrefix(fields[1], "-"), ",")[0])
				newLine, _ = strconv.Atoi(strings.Split(strings.TrimPrefix(fields[2], "+"), ",")[0])
			}
			out = append(out, gitDiffLine{text: line, hunk: true})
			continue
		}
		if !inHunk && (strings.HasPrefix(line, "diff ") || strings.HasPrefix(line, "index ") || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "+++")) {
			continue
		}
		if parents > 0 {
			added, removed, ok := git.CombinedLineChanges(line, parents)
			row := gitDiffLine{text: line}
			if ok {
				row.markers, row.changed = parents, added || removed
				if !removed {
					row.number = newLine
					newLine++
				}
			}
			out = append(out, row)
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

// gitDiffInitialLines shows this much of a file's diff before asking to show
// more: a 96KB diff can hold thousands of lines, and this panel builds every
// row it shows.
const gitDiffInitialLines = 400

func gitUnifiedDiff(diff string, ink ...s.Color) {
	memo := new(gitUnifiedDiffMemo)
	lines := memo.get(diff)
	maxNumber := 0
	for _, line := range lines {
		maxNumber = max(maxNumber, line.number)
	}
	numberWidth := ui.ShapeText(strconv.Itoa(maxNumber), s.Of(s.Font(monoFamily), s.FontSize(fsSmall)), 0).Width
	limit := ui.NewSignal(gitDiffInitialLines)
	ui.Column().Key("git-unified-diff").Style(s.Width(s.Fill), s.MinWidth(0), s.Grow(1), s.MinHeight(0)).Children(func() {
		// Long lines stay on one row and scroll sideways, as the edit card does:
		// wrapping a diff hides the shape of the change behind its width.
		scroll := ui.ScrollView().Key("git-unified-diff-scroll").Label("Git diff").Style(s.Width(s.Fill), s.MinWidth(0), s.Grow(1), s.MinHeight(0), s.NoShrink(true), s.Overflow(s.ScrollBoth), s.Padding(0, 0, 6, 0))
		viewport := scroll.Size()
		scroll.Children(func() {
			// Horizontal scrolling leaves width unbounded. Fill the viewport at minimum.
			content := ui.Column().Style(s.MinWidth(func() float32 { return viewport.Get().Width }), s.NoShrink(true))
			content.Children(func() {
				ui.DynamicOn(limit.Get, func(n int) {
					for _, line := range lines[:min(len(lines), n)] {
						if line.hunk {
							ui.Text(line.text).Style(s.NoShrink(true), s.NoWrap(true), s.Padding(4, 8), s.Font(monoFamily), s.FontSize(fsSmall), s.TextColor(uikit.SecondaryInk(ink))).Selectable()
							continue
						}
						if n := line.markers; n > 0 {
							// Parent columns are gutter metadata, not selectable source.
							diffLineWithMarkers(line.text[:n], line.text[n:], line.changed, line.number, numberWidth, true, ink...)
						} else {
							diffLineLayout(line.text, line.changed, line.number, numberWidth, true, ink...)
						}
					}
				})
			})
		})
		ui.DynamicOn(limit.Get, func(n int) {
			if remaining := len(lines) - n; remaining > 0 {
				transcriptAction("git-diff-more", "Show more "+strconv.Itoa(remaining)+" lines").OnClick(func() { limit.Set(n + gitDiffInitialLines) })
			}
		})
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

func (a *desktop) editorSelected() bool {
	t := a.current()
	if t == nil || a.page != "chat" || !a.explorer || a.mermaidFullscreen != nil {
		return false
	}
	state := a.editorStates[editorScopeForTab(t).key()]
	return (state == nil || !state.ChatOnly) && a.hasEditorFiles(editorScopeForTab(t))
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
			if f := a.activeFile(); a.editorSelected() {
				if editorShown(f) && f.Editor != nil {
					f.Editor.Run(editor.Find)
					return
				}
				if markdownFindAvailable(f) {
					scope := editorScopeForTab(a.current())
					a.openMarkdownFind(scope, a.editorGroupIndex(scope), f)
					return
				}
			}
			a.openChatSearch(a.current())
		})
	// Keep one Escape registration: source editors own the key; the
	// selected Markdown find bar or transcript handles it elsewhere.
	markdownFindTarget := func() (editorScope, int, *workspaceFile, *markdownPreviewFind) {
		t := a.current()
		if t == nil || !a.editorSelected() {
			return editorScope{}, 0, nil, nil
		}
		scope := editorScopeForTab(t)
		group := a.editorGroupIndex(scope)
		a.viewRevision(editorGroupRegion(scope, group)).Get()
		pane := a.editorState(scope).Groups[group]
		if pane == nil {
			return editorScope{}, 0, nil, nil
		}
		file := a.editorDocument(scope, pane.Active)
		if !markdownFindAvailable(file) {
			return editorScope{}, 0, nil, nil
		}
		return scope, group, file, a.fileMarkdownFind(scope, group, file)
	}
	ui.Show(func() bool {
		if a.route != nil {
			a.route.Get()
		}
		a.watchEditorSelection()
		_, _, _, st := markdownFindTarget()
		return !a.editorSelected() || (st != nil && st.open.Get())
	}, func() {
		ui.Shortcut(0, ui.KeyEscape, func() {
			// Holding Escape is one interruption, not confirmation of the next layer.
			if ui.Current().ShortcutRepeated() {
				return
			}
			if a.editorSelected() {
				if scope, group, file, st := markdownFindTarget(); st != nil && st.open.Peek() {
					a.closeMarkdownFind(scope, group, file, st)
				}
				return
			}
			if a.mermaidFullscreen != nil {
				a.mermaidFullscreen = nil
				a.publishRoute()
				return
			}
			if a.page != "chat" {
				return
			}
			if t := a.current(); t != nil && t.uiState().Search.Open.Peek() {
				a.closeChatSearch(t)
				return
			}
			a.cancelConversation(a.current())
		})
	})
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
			} else if num(msg, "roundDoneAt") > 0 || str(msg, "completedAtText") != "" {
				raw = map[string]any{}
			} else {
				continue
			}
		}
		completed := str(raw, "completedAt")
		if ms := int64(num(msg, "roundDoneAt")); completed == "" && ms > 0 {
			completed = time.UnixMilli(ms).Format(time.RFC3339)
		}
		st.Round[i] = &roundStat{CompletedAt: completed, LegacyTime: str(msg, "completedAtText"), DurationMS: int64(num(raw, "durationMs")), ModelDurationMS: int64(num(raw, "modelDurationMs")), InputTokens: int(num(raw, "inputTokens")), OutputTokens: int(num(raw, "outputTokens")), CacheHit: int(num(raw, "cacheHit")), CacheMiss: int(num(raw, "cacheMiss")), Done: true, AtReply: boolOf(raw, "atReply")}
	}
}
