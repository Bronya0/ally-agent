// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/internal/tools/git"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func toolWarning(text string, ink ...s.Color) {
	uikit.CompactNotice(uikit.NoticeWarn, text, ink...)
}

type gitDiffLine struct {
	text    string
	number  int
	markers int
	changed bool
	hunk    bool
}

// gitPatchState delegates complete single-file patches to the native editor.
// Staged and unstaged sections may be concatenated for one path; a combined
// merge diff, multiple sections, or a truncated patch cannot be shown faithfully
// by SetPatch. Keep the raw-row renderer for these.
func gitPatchState(file backend.GitDiffFile) (*editor.DiffState, string) {
	if file.Binary || file.Truncated {
		return nil, ""
	}
	patch, first, ok := completeDiffPatch(file.Diff)
	if !ok {
		return nil, ""
	}
	if patch.OldName == "" && patch.NewName == "" {
		patch.NewName = file.Path
	}
	state := nativePatchState(patch)
	// Keep the rename/mode metadata the existing viewer showed, including
	// new and deleted file modes. Only the native editor owns the hunk body.
	var meta []string
	if first > 0 {
		for _, line := range parseGitUnifiedDiff(file.Diff[:first-1]) {
			meta = append(meta, line.text)
		}
	}
	return state, strings.Join(meta, "\n")
}

// completeDiffPatch validates that no hunk content will be silently dropped.
func completeDiffPatch(source string) (editor.FilePatch, int, bool) {
	patches, err := editor.ParsePatch(source)
	if err != nil || len(patches) != 1 || patches[0].Binary || len(patches[0].Hunks) == 0 {
		return editor.FilePatch{}, 0, false
	}
	patch := patches[0]
	// ParsePatch ignores unfamiliar lines outside a hunk. Require every line
	// from the first hunk to be covered, so extra or combined hunks cannot vanish.
	body, first := strings.TrimSuffix(source, "\n"), -1
	if strings.HasPrefix(body, "@@ ") {
		first = 0
	} else if i := strings.Index(body, "\n@@ "); i >= 0 {
		first = i + 1
	}
	if first < 0 || strings.Contains(body[:first], "@@@ ") ||
		strings.HasPrefix(body, "diff --cc ") || strings.HasPrefix(body, "diff --combined ") {
		return editor.FilePatch{}, 0, false
	}
	n := 0
	for _, h := range patch.Hunks {
		if h.OldStart < 0 || h.NewStart < 0 || h.OldLines < 0 || h.NewLines < 0 {
			return editor.FilePatch{}, 0, false
		}
		for _, line := range h.Lines {
			if strings.HasPrefix(line, "\\") && strings.TrimSuffix(line, "\r") != "\\ No newline at end of file" {
				return editor.FilePatch{}, 0, false
			}
		}
		n += len(h.Lines) + 1
	}
	if n != strings.Count(body[first:], "\n")+1 {
		return editor.FilePatch{}, 0, false
	}
	return patch, first, true
}

func nativePatchState(patch editor.FilePatch) *editor.DiffState {
	state := &editor.DiffState{
		Layout: editor.DiffUnified, Indicators: editor.DiffClassic,
		Font: editor.Font{Family: monoFamily, Size: fsSmall},
	}
	state.SetPatch(patch)
	return state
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
	lines := parseGitUnifiedDiff(diff)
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
			if len(lines) > n {
				transcriptAction("git-diff-more", "Show more").OnClick(func() { limit.Set(n + gitDiffInitialLines) })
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

// findDocument returns the pane that owns Find and Find Next. Previews
// without a search implementation leave both shortcuts to the transcript.
func (a *desktop) findDocument() *workspaceFile {
	if !a.editorSelected() {
		return nil
	}
	scope := editorScopeForTab(a.current())
	a.viewRevision(editorGroupRegion(scope, a.editorGroupIndex(scope))).Get()
	file := a.activeFile()
	if (editorShown(file) && file.Editor != nil) || markdownFindAvailable(file) {
		return file
	}
	return nil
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
			f := a.findDocument()
			switch {
			case f == nil:
				a.openChatSearch(a.current())
			case editorShown(f):
				f.Editor.Run(editor.Find)
			default:
				scope := editorScopeForTab(a.current())
				a.openMarkdownFind(scope, a.editorGroupIndex(scope), f)
			}
		})
	// Keep one Escape registration: source editors own the key; the
	// selected Markdown find bar or transcript handles it elsewhere.
	markdownFindTarget := func() *markdownPreviewFind {
		t := a.current()
		if t == nil || !a.editorSelected() {
			return nil
		}
		scope := editorScopeForTab(t)
		group := a.editorGroupIndex(scope)
		a.viewRevision(editorGroupRegion(scope, group)).Get()
		file := a.activeFile()
		if !markdownFindAvailable(file) {
			return nil
		}
		return a.fileMarkdownFind(scope, group, file)
	}
	ui.Show(func() bool {
		if a.route != nil {
			a.route.Get()
		}
		a.watchEditorSelection()
		st := markdownFindTarget()
		return !a.editorSelected() || (st != nil && st.open.Get())
	}, func() {
		ui.Shortcut(0, ui.KeyEscape, func() {
			// Holding Escape is one interruption, not confirmation of the next layer.
			if ui.Current().ShortcutRepeated() {
				return
			}
			if a.editorSelected() {
				if st := markdownFindTarget(); st != nil && st.open.Peek() {
					st.open.Set(false)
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
		st.Round[i] = &roundStat{CompletedAt: completed, LegacyTime: str(msg, "completedAtText"), DurationMS: int64(num(raw, "durationMs")), ModelDurationMS: int64(num(raw, "modelDurationMs")), Steps: roundStepCount(raw), InputTokens: int(num(raw, "inputTokens")), OutputTokens: int(num(raw, "outputTokens")), CacheHit: int(num(raw, "cacheHit")), CacheMiss: int(num(raw, "cacheMiss")), Done: true, AtReply: boolOf(raw, "atReply")}
	}
}

// Old snapshots have no step count; don't turn an unknown count into zero.
func roundStepCount(raw map[string]any) *int {
	if raw["steps"] == nil {
		return nil
	}
	n := int(num(raw, "steps"))
	return &n
}
