// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"context"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// composerHint is what an empty composer shows. MyGo paints it in the theme's
// TextMuted, which this app now sets to the faint placeholder tone: an empty
// box says where to type without competing with the conversation above it.
const composerHint = "输入消息，Enter 发送，Ctrl+Enter 换行，Esc 中断，/ 选择指令，@ 引用文件"
const maxRecentModels = 5

// The model menu holds its sections, search and footer still: only the rows
// below them scroll, so the scrollbar sits on the list and not on the surface.
const (
	modelMenuMaxHeight = 520
	modelMenuChrome    = 300
)

// homeComposer deliberately ignores drafts, attachment loading, and input/menu
// focus. Only posted history or an active run leaves the centered start view.
func (t *conversation) homeComposer() bool {
	state := t.activityValue().Get()
	return !state.busy && !state.compact && state.retry == nil && t.chatTimeline().Empty()
}

const (
	homeComposerMaxHeight float32 = 276
	homeComposerRadius    float32 = 14
	composerSideInset             = 20
)

// Keep the empty-home layout roomy only when the user expands the window.
func (a *desktop) homeComposerSize() ui.Size {
	if a.windowExpanded.Get() {
		return ui.Size{Width: 900, Height: 140}
	}
	return ui.Size{Width: 800, Height: 80}
}

// composer is the input area: menus, attachments, run status, the editor and
// the info bar with model, reasoning, workspace and context controls.
func (a *desktop) composer(t *conversation) {
	c := ui.Current()
	st := t.uiState()
	p := a.currentPalette()
	home := ui.NewMemo(t.homeComposer)
	windowSize := c.Size()
	box := ui.Column().Key("composer").Style(style.NoShrink(true), style.Gap(gapInline)).Style(style.Padding(6, composerSideInset, 8))
	box.Children(func() {
		activity := t.activityValue()
		statusOpen := func() bool { return activity.Get().showStatus() }
		// Match the transcript's spring as the status disappears and the round footer arrives.
		ui.Column().Key(t.ID+"-composer-status").Style(
			style.Width(style.Fill), style.MinWidth(0), style.NoShrink(true), style.Overflow(style.ClipY),
			style.Height(func() float32 {
				if statusOpen() {
					return composerStatusRowHeight + gapInline
				}
				return 0
			}),
			style.Margin(0, 0, -gapInline),
			ui.Animate(&ui.Transition{Animation: ui.Smooth, Size: true}),
		).AccessHidden(func() bool { return !statusOpen() }).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(0, 0, gapInline)).Children(func() { a.composerStatusRow(t) })
		})
		pendingAttachments := func(inCard bool) {
			ui.DynamicOn(func() int {
				if home.Get() != inCard {
					return 0
				}
				return activity.Get().attachments
			}, func(n int) {
				if n == 0 {
					return
				}
				if inCard {
					// Keep long, wrapped batches from displacing the whole composer.
					ui.ScrollView().Key("home-pending-attachments").Style(style.Width(style.Fill), style.MinWidth(0),
						style.MaxHeight(120), style.NoShrink(true)).Children(func() { a.pendingAttachmentRow(t) })
					return
				}
				a.pendingAttachmentRow(t)
			})
		}
		pendingAttachments(false)
		if a.prefs.VoiceInputEnabled {
			a.viewRegion("voice-status", a.voiceStatusRow)
		}

		var input *ui.TextAreaElement
		card := ui.Column().Key("composer-card").Style(style.Gap(gapInline), uikit.ColorTransition(), style.Dynamic(func() style.Attr {
			if home.Get() {
				return style.Of(style.Padding(0, gapInline, gapInline), style.Radius(homeComposerRadius),
					style.Background(style.Palette.Surface), style.BorderWidth(1), style.BorderColor(style.Palette.Border),
					style.FocusWithin(style.BorderColor(p.line.Mix(p.accent, 0.32))))
			}
			return style.Attr{}
		}))
		card.Children(func() {
			inputRow := ui.Row().Key("composer-input-row").Style(style.Gap(gapField), style.Align(style.End))
			inputRow.Children(func() {
				draft := t.draftValue()
				input = ui.TextAreaBase(draft).Placeholder(func() string {
					if home.Get() {
						return locales.Text("输入消息")
					}
					return locales.Text(composerHint)
				}).Lines(1, 24)
				input.Key(t.ID+"-draft").Label(locales.Text("消息输入框")).FocusBind(a.focusValue(), t.ID).
					Style(style.Padding(ui.Untrack(c.Theme).Space(1.5), ui.Untrack(c.Theme).Space(2.5)),
						style.FontSize(fsBody), style.TextColor(style.Palette.Text), style.MinWidth(0), style.Grow(1), uikit.ColorTransition(),
						style.Dynamic(func() style.Attr {
							if home.Get() {
								height := a.homeComposerSize().Height
								return style.Of(style.MinHeight(height),
									style.MaxHeight(max(height, min(homeComposerMaxHeight, windowSize.Get().Height*0.42))),
									style.Padding(gapSection, padCard), style.Background(style.Transparent), style.BorderWidth(0))
							}
							return style.Of(style.MinHeight(58), style.MaxHeight(576), style.Radius(radiusControl), style.Background(p.bg),
								style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Focused(style.BorderColor(p.line.Mix(p.accent, 0.35))))
						})).Disabled(a.closing)
				uikit.Tooltip(input.Element, func() string {
					if home.Get() && draft.Get() == "" {
						return locales.Text(composerHint)
					}
					return ""
				})
				over := ui.NewSignal(false)
				input.OnFileDrop(func(paths []string) { a.dropAttachments(t, paths) }).OnFileDragOver(over.Set).
					Style(style.Dynamic(func() style.Attr {
						if over.Get() {
							return style.Of(style.BorderWidth(1), style.BorderColor(p.accent))
						}
						return style.Attr{}
					}))
				if st.caretChange == nil {
					st.caretChange = ui.NewSignal(uint64(0))
				}
				ui.Watch(st.caretChange.Get, func(_, _ uint64) {
					if st.RestoreCaret {
						input.SetTextSelection(st.DraftCaret, st.DraftCaret)
						st.RestoreCaret = false
					}
				})
				a.composerKeys(t, input)
			})
			a.commandMenu(t, inputRow)
			a.mentionMenu(t, inputRow)
			pendingAttachments(true)
			ui.Show(func() bool { return activity.Get().attachmentLoading }, func() { a.composerSendRow(t) })
			a.composerInfoBar(t)
		})
		if a.core != nil && t.Workspace != "" {
			ui.Show(home.Get, func() {
				// The editable card only follows its own height. Loading or
				// hiding suggestions doesn't change where the user is typing.
				ui.Column().Key("composer-opening-prompts").Style(style.Position(style.Absolute),
					style.Top(style.Percent(100)), style.Left(composerSideInset), style.Right(composerSideInset)).Children(func() {
					a.workspacePrompts(t, a.core.WorkspaceOpeningSuggestions, func(text string) {
						// IME preedit can still be live while the bound draft is empty.
						if input != nil && !input.Composing() && a.send(t, text) {
							a.focusValue().Set(t.ID)
						}
					})
				})
			})
		}
	})
}

func (a *desktop) cancelConversation(t *conversation) {
	if t == nil {
		return
	}
	st := t.uiState()
	defer a.publishComposerPickers(t)
	defer t.publishActivity()

	if st.CmdOpen.Peek() || st.Mention.Open.Peek() || st.SessionsOpen.Peek() {
		st.CmdOpen.Set(false)
		t.closeMentionSearch()
		st.SessionsOpen.Set(false)
		return
	}
	if t.Busy {
		t.Status = ""
		if t.RunID == "" {
			t.CancelRequested = true
		} else {
			id := t.RunID
			a.job(func() error { return a.core.InterruptDesktopRun(id) })
		}
	} else if st.CompactBusy {
		st.CompactNote = locales.Text("正在取消压缩…")
		sid := t.ID
		a.job(func() error { return a.core.CancelCompaction(sid) })
	}
}

// Window shutdown must still cancel the entire run; a pending Escape
// uses the same two-layer backend entry point as an admitted chat.
func (a *desktop) dispatchPendingConversationCancel(t *conversation) bool {
	if !t.CancelRequested || t.RunID == "" {
		return false
	}
	id, hard := t.RunID, t.hardCancelRequested
	t.CancelRequested, t.hardCancelRequested = false, false
	a.job(func() error {
		if hard {
			return a.core.CancelRun(id)
		}
		return a.core.InterruptDesktopRun(id)
	})
	return true
}

func (a *desktop) composerKeys(t *conversation, input *ui.TextAreaElement) {
	c := ui.Current()
	st := t.uiState()

	services := c

	pasteImage := func() bool {
		taken, name := a.pasteImageFromClipboard(services, t)
		if taken && name != "" {
			start, end := input.TextSelection()
			input.ReplaceText(start, end, pasteImageText(t.draftValue().Peek(), start, end, name))
		}
		return taken
	}
	input.OnPaste(func(string) bool { return pasteImage() })
	input.OnChange(func() {
		t.Draft = t.draftValue().Peek()
		if st.HistoryIndex >= 0 {
			history := inputHistory(t)
			if st.HistoryIndex >= len(history) || t.Draft != history[st.HistoryIndex] {
				st.HistoryIndex = -1
			}
		}
		a.updateComposerMenus(t)
	})
	input.OnTextKey(func(k ui.TextKey) bool {
		defer a.publishComposerPickers(t)
		selectionStart, selectionEnd := input.TextSelection()
		composing := input.Composing()
		// Even an empty native text editor consumes word-navigation arrows.
		// Use the live editor text, not the possibly stale bound draft, and
		// handle the tab shortcut before the editor takes it.
		if !composing && k.Mods == ui.Cmd && (k.Key == ui.KeyLeft || k.Key == ui.KeyRight) && a.workspaceTabArrowsAvailable(t, k.Text()) {
			delta := 1
			if k.Key == ui.KeyLeft {
				delta = -1
			}
			a.activateWorkspaceTab((a.active + len(a.tabs) + delta) % len(a.tabs))
			a.focusValue().Set(a.current().ID)
			return true
		}
		if k.Key == ui.KeyEnter && k.Mods&ui.Ctrl != 0 && !composing {
			runes := []rune(k.Text())
			start := max(0, min(len(runes), selectionStart))
			end := max(start, min(len(runes), selectionEnd))
			k.SetText(string(runes[:start]) + "\n" + string(runes[end:]))
			st.moveDraftCaret(start + 1)
			return true
		}
		if k.Key == ui.KeyV && k.Mods == ui.Cmd && !composing {
			// Windows and Linux report the paste as a key; macOS as the command
			// taken by OnPaste above.
			if pasteImage() {
				return true
			}
		}
		// Menu navigation takes the arrow keys before the editor moves the caret.
		if st.CmdOpen.Peek() {
			switch k.Key {
			case ui.KeyUp:
				if n := len(a.filteredCommands(t)); n > 0 {
					st.CmdIndex = (st.CmdIndex + n - 1) % n
				}
				return true
			case ui.KeyDown:
				if n := len(a.filteredCommands(t)); n > 0 {
					st.CmdIndex = (st.CmdIndex + 1) % n
				}
				return true
			case ui.KeyTab:
				a.completeCommand(t)
				return true
			case ui.KeyEnter:
				if cmd := a.selectedCommand(t); cmd != nil {
					a.runCommand(t, cmd)
					return true
				}
			case ui.KeyEscape:
				st.CmdOpen.Set(false)
				return true
			case ui.KeyBackspace:
				if strings.TrimSpace(t.Draft) == "/" {
					st.CmdOpen.Set(false)
				}
			}
		}
		if st.Mention.Open.Peek() {
			switch k.Key {
			case ui.KeyUp:
				if st.Mention.Index > 0 {
					st.Mention.Index--
				}
				return true
			case ui.KeyDown:
				if st.Mention.Index < len(st.Mention.Entries)-1 {
					st.Mention.Index++
				}
				return true
			case ui.KeyTab, ui.KeyEnter:
				// A pending lookup still owns Enter. Only a completed lookup
				// without a match can fall through to sending the draft.
				if st.Mention.Loading || a.applyMention(t) {
					return true
				}
			case ui.KeyEscape:
				t.closeMentionSearch()
				return true
			}
		}
		// The history picker owns the arrows while it is open: without this the
		// editor moved the caret and the draft history behind the panel, and a row
		// could only ever be opened with the mouse.
		if st.SessionsOpen.Peek() {
			sessions, _ := a.workspaceSessions(t.Workspace)
			switch k.Key {
			case ui.KeyUp:
				if st.SessionsIndex > 0 {
					st.SessionsIndex--
				}
				return true
			case ui.KeyDown:
				if st.SessionsIndex < len(sessions)-1 {
					st.SessionsIndex++
				}
				return true
			case ui.KeyEnter:
				if st.SessionsIndex >= 0 && st.SessionsIndex < len(sessions) {
					st.SessionsOpen.Set(false)
					a.chooseSession(sessions[st.SessionsIndex].ID)
					return true
				}
			case ui.KeyEscape:
				st.SessionsOpen.Set(false)
				return true
			}
		}
		if !composing && k.Mods == 0 && (k.Key == ui.KeyUp || k.Key == ui.KeyDown) {
			if text, ok := navigateInputHistory(t, k.Text(), k.Key == ui.KeyUp); ok {
				k.SetText(text)
				// Recalling history puts the caret after the recalled text, so
				// typing continues it instead of prepending to it.
				st.moveDraftCaret(utf8.RuneCountInString(text))
				return true
			}
		}
		if k.Key == ui.KeyEnter && k.Mods&ui.Shift == 0 && !composing {
			if st.CmdOpen.Peek() && a.selectedCommand(t) != nil {
				return false
			}
			// A built-in command typed by hand runs here rather than going to the
			// model: only the menu path ever executed one, so "/sessions" and Enter
			// used to arrive as plain text. It is taken at this entry point only, so
			// the same words coming from a suggestion button stay a message, and a
			// skill is left alone since the backend reads its arguments.
			if cmd := a.builtinCommandFor(t, k.Text()); cmd != nil {
				a.runCommand(t, cmd)
				k.SetText("")
				st.CmdOpen.Set(false)
				t.closeMentionSearch()
				return true
			}
			if a.send(t, k.Text()) {
				k.SetText("")
				st.CmdOpen.Set(false)
				t.closeMentionSearch()
			}
			return true
		}
		return false
	})
}

// updateComposerMenus derives the slash-command and @-mention menus from the
// draft. Both are closed while another menu owns the input.
func (a *desktop) updateComposerMenus(t *conversation) {
	defer a.publishComposerPickers(t)
	st := t.uiState()
	if st.SessionsOpen.Peek() {
		st.CmdOpen.Set(false)
		t.closeMentionSearch()
		return
	}
	draft := t.Draft
	trimmed := strings.TrimLeft(draft, " ")
	if strings.HasPrefix(trimmed, "/") && !strings.Contains(trimmed, " ") {
		st.CmdOpen.Set(true)
		st.CmdIndex = 0
	} else {
		st.CmdOpen.Set(false)
	}
	if st.CmdOpen.Peek() || st.SessionsOpen.Peek() {
		t.closeMentionSearch()
		return
	}
	if query, ok := mentionQuery(draft); ok {
		st.Mention.Open.Set(true)
		a.searchMentions(t, query)
	} else {
		t.closeMentionSearch()
	}
}

func mentionQuery(draft string) (string, bool) {
	at := strings.LastIndex(draft, "@")
	if at < 0 {
		return "", false
	}
	if at > 0 {
		prev := rune(draft[at-1])
		if !strings.ContainsRune(" \t\n([{,;:", prev) {
			return "", false
		}
	}
	tail := draft[at+1:]
	if strings.Contains(tail, "\n") || utf8.RuneCountInString(tail) > 180 {
		return "", false
	}
	// Completion ends with a space. Keep subsequent prose out of the
	// lookup, while allowing spaces inside a quoted path.
	if quoted, ok := strings.CutPrefix(tail, "\""); ok {
		return quoted, !strings.Contains(quoted, "\"")
	}
	return tail, !strings.ContainsAny(tail, " \t")
}

// closeMentionSearch closes the @ menu and cancels any in-flight search.
func (t *conversation) closeMentionSearch() {
	st := t.uiState()
	st.Mention.Open.Set(false)
	if st.Mention.Cancel != nil {
		st.Mention.Cancel()
		st.Mention.Cancel = nil
		st.Mention.Seq++
		st.Mention.Loading = false
	}
}

func (a *desktop) searchMentions(t *conversation, query string) {
	st := t.uiState()
	if st.Mention.Cancel != nil {
		st.Mention.Cancel()
	}
	st.Mention.Seq++
	seq := st.Mention.Seq
	workspace := t.Workspace
	st.Mention.Loading = true
	st.Mention.Entries, st.Mention.Index, st.Mention.Meta = nil, 0, ""
	ctx, cancel := context.WithCancel(context.Background())
	st.Mention.Cancel = cancel
	time.AfterFunc(90*time.Millisecond, func() {
		a.win.Update(func() {
			if st.Mention.Seq != seq || a.closing || ctx.Err() != nil {
				cancel()
				return
			}
			go func() {
				defer cancel()
				result, err := a.core.SearchWorkspacePathsContext(ctx, backend.WorkspacePathSearchRequest{Workspace: workspace, Query: query, Limit: 30})
				if ctx.Err() != nil {
					return
				}
				a.win.Update(func() {
					if st.Mention.Seq != seq {
						return
					}
					defer a.publishComposerPickers(t)
					st.Mention.Loading = false
					st.Mention.Cancel = nil
					if err != nil {
						st.Mention.Meta = err.Error()
						st.Mention.Entries = nil
						return
					}
					st.Mention.Entries = result.Entries
					st.Mention.Index = 0
					count := fmt.Sprintf("%d", result.Count)
					if result.Truncated {
						count += "+"
					}
					meta := fmt.Sprintf(locales.Text("%v 项"), count)
					if result.Source != "" {
						meta += " · " + result.Source
					}
					if dur := fmtDur(result.BuildDuration); dur != "" {
						meta += " · " + dur
					}
					st.Mention.Meta = meta
				})
			}()
		})
	})
}

func (a *desktop) applyMention(t *conversation) bool {
	defer a.publishComposerPickers(t)
	st := t.uiState()
	if st.Mention.Index < 0 || st.Mention.Index >= len(st.Mention.Entries) {
		return false
	}
	entry := st.Mention.Entries[st.Mention.Index]
	path := entry.Path
	if entry.Dir {
		path += "/"
	}
	replacement := "@" + path
	if strings.ContainsAny(path, " \"\t@") {
		replacement = "@\"" + path + "\""
	}
	at := strings.LastIndex(t.Draft, "@")
	if at < 0 {
		return false
	}
	t.setDraft(t.Draft[:at] + replacement + " ")
	st.moveDraftCaret(utf8.RuneCountInString(t.Draft))
	t.closeMentionSearch()
	return true
}

// ---- Menus ---------------------------------------------------------------

type slashCommand struct {
	Label  string
	Desc   string
	Skill  string
	Action func()
}

func (a *desktop) builtinCommands(t *conversation) []slashCommand {
	return []slashCommand{
		{"new", locales.Text("新建会话，清空上下文"), "", func() { a.newSession() }},
		{"skills", locales.Text("查看可用技能"), "", func() { a.changePage("skills") }},
		{"sessions", locales.Text("查看/切换历史会话"), "", func() { a.openSessionsMenu(t) }},
		{"init", locales.Text("分析项目并生成 AGENTS.md"), "", func() { a.send(t, locales.Text("请分析这个项目，生成或更新 AGENTS.md。")) }},
		{"note", locales.Text("保存长期记忆"), "", func() { a.send(t, projectMemoryPrompt) }},
		{"lesson", locales.Text("总结易踩坑并更新 LESSONS.md"), "", func() {
			a.send(t, locales.Text("请总结这次对话中值得复用的教训，维护 LESSONS.md 索引和 .ally/lessons/ 中对应的正文。"))
		}},
		{"review", locales.Text("审查当前改动"), "", func() {
			a.send(t, locales.Text("请审查当前工作区最近的改动，指出真实缺陷与回归风险。"))
		}},
		{"compact", locales.Text("压缩上下文（调用模型总结）"), "", func() { a.compact(t, false) }},
		{"compact-fast", locales.Text("本地裁剪上下文，不调模型"), "", func() { a.compact(t, true) }},
		{"push", locales.Text("提交并推送"), "", func() { a.send(t, locales.Text("请检查改动并提交，然后推送到远端。")) }},
	}
}

func (a *desktop) allCommands(t *conversation) []slashCommand {
	cmds := a.builtinCommands(t)
	// Resolve each skill's description once: the slash menu is rebuilt on every
	// keystroke, and a per-name scan of a.skills made this O(skills²).
	descByName := make(map[string]string, len(a.skills))
	for _, s := range a.skills {
		if _, ok := descByName[s.Name]; ok {
			continue
		}
		desc := s.Description
		if desc == "" {
			desc = s.WhenToUse
		}
		descByName[s.Name] = desc
	}
	for _, name := range a.enabledSkillNames() {
		cmds = append(cmds, slashCommand{Label: name, Desc: descByName[name], Skill: name})
	}
	return cmds
}

func (a *desktop) filteredCommands(t *conversation) []slashCommand {
	token := strings.TrimPrefix(strings.TrimSpace(t.Draft), "/")
	token = strings.SplitN(token, " ", 2)[0]
	var out []slashCommand
	for _, cmd := range a.allCommands(t) {
		if token == "" || strings.HasPrefix(strings.ToLower(cmd.Label), strings.ToLower(token)) {
			out = append(out, cmd)
		}
	}
	return out
}

func (a *desktop) selectedCommand(t *conversation) *slashCommand {
	st := t.uiState()
	items := a.filteredCommands(t)
	if st.CmdIndex < 0 || st.CmdIndex >= len(items) {
		return nil
	}
	return &items[st.CmdIndex]
}

func (a *desktop) completeCommand(t *conversation) {
	defer a.publishComposerPickers(t)
	cmd := a.selectedCommand(t)
	if cmd == nil {
		return
	}
	st := t.uiState()
	t.setDraft("/" + cmd.Label)
	if cmd.Skill != "" {
		// A skill takes arguments, so completion leaves the space that starts them
		// and hands the input back: typing a letter must not become /skillargs.
		t.setDraft(t.Draft + " ")
		st.CmdOpen.Set(false)
	} else {
		// A built-in command runs as it stands: keep it whole and the menu open, so
		// Enter or a click executes exactly what was completed.
		st.CmdOpen.Set(true)
	}
	st.moveDraftCaret(utf8.RuneCountInString(t.Draft))
	st.CmdIndex = 0
}

// builtinCommandFor reports the built-in command a draft names exactly, so Enter
// runs it rather than sending it as a message. A skill is not one: the backend
// reads "/skill args" from the message, so it has to be sent.
func (a *desktop) builtinCommandFor(t *conversation, text string) *slashCommand {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return nil
	}
	fields := strings.Fields(strings.TrimPrefix(text, "/"))
	if len(fields) != 1 {
		return nil
	}
	cmds := a.builtinCommands(t)
	for i := range cmds {
		if cmds[i].Skill == "" && strings.EqualFold(cmds[i].Label, fields[0]) {
			return &cmds[i]
		}
	}
	return nil
}

func (a *desktop) runCommand(t *conversation, cmd *slashCommand) {
	defer a.publishComposerPickers(t)
	st := t.uiState()
	st.CmdOpen.Set(false)
	t.setDraft("")
	if cmd.Action != nil {
		cmd.Action()
		return
	}
	if cmd.Skill != "" {
		a.send(t, "/"+cmd.Skill+" ")
	}
}

func commandListKey(cmd slashCommand) string {
	if cmd.Skill != "" {
		return "skill:" + cmd.Skill
	}
	return "builtin:" + cmd.Label
}

func (a *desktop) commandMenu(t *conversation, anchor ui.Element) {
	st := t.uiState()
	a.composerPopover(anchor, &st.CmdOpen, locales.Text("指令面板"), 360, t.pickerValue(), func(panel ui.Element) {

		items := a.filteredCommands(t)
		builtin, skills := 0, 0
		for _, item := range items {
			if item.Skill != "" {
				skills++
			} else {
				builtin++
			}
		}
		p := a.currentPalette()

		ui.Row().Style(style.Padding(gapInline, padCard), style.Gap(gapField)).Children(func() {

			ui.Textf(locales.Text("指令 %d · 技能 %d"), builtin, skills).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()))
			ui.Spacer()
			fieldNote(locales.Text("↑↓ 选择 · Enter 执行 · Tab 补全"), a.secondaryInk())
		})
		if len(items) == 0 {
			ui.Column().Style(style.Padding(0, 4, 4)).Children(func() {
				fieldNote(locales.Text("无匹配指令"), a.secondaryInk())
			})
			return
		}
		idx := st.CmdIndex
		if idx < 0 || idx >= len(items) {
			idx = 0
		}
		sel := ui.NewSignal(commandListKey(items[idx]))
		list := ui.List(items, commandListKey, func(item slashCommand, row ui.ListRow) {
			row.Element().OnClick(func() {
				a.runCommand(t, &item)
			})
			ui.Text("/"+item.Label).Style(style.Font(monoFamily), style.FontSize(fsSmall), style.TextColor(p.accent))
			ui.Text(item.Desc).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()), style.Grow(1), style.MinWidth(0), style.SingleLine(true))
		}).Select(sel).KeepFocus().
			RowHeight(26).
			SelectionColor(selectionFill(p.accent)).
			RowStyle(style.Of(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(gapField), style.Padding(0, 10), style.Radius(radiusSmall), style.Hover(style.Background(style.Palette.SurfaceHover)))).
			RowLabel(func(item slashCommand) string { return "/" + item.Label }).
			Label(locales.Text("指令列表")).
			Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill))
		list.Key("commands-list")
		ui.Effect(func() { list.ScrollTo(idx, 0) })
	})
}

func (a *desktop) mentionMenu(t *conversation, anchor ui.Element) {
	st := t.uiState()
	a.composerPopover(anchor, &st.Mention.Open, locales.Text("文件引用面板"), 240, t.pickerValue(), func(panel ui.Element) {

		ui.Row().Style(style.Padding(gapInline, padCard)).Children(func() {

			ui.Text(locales.Text("@ 文件和目录")).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()))
			ui.Spacer()

			ui.Text(st.Mention.Meta).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()))
		})
		entries := st.Mention.Entries
		if len(entries) == 0 {
			ui.Column().Style(style.Padding(0, 4, 4)).Children(func() {
				if st.Mention.Loading {
					busyRow(locales.Text("正在搜索…"), a.secondaryInk())
				} else {
					fieldNote(locales.Text("没有匹配路径"), a.secondaryInk())
				}
			})
			return
		}
		idx := st.Mention.Index
		if idx < 0 || idx >= len(entries) {
			idx = 0
		}
		p := a.currentPalette()
		sel := ui.NewSignal(entries[idx].Path)
		list := ui.List(entries, func(entry backend.WorkspacePathEntry) string { return entry.Path }, func(entry backend.WorkspacePathEntry, row ui.ListRow) {
			i := row.Index()
			row.Element().OnClick(func() {
				st.Mention.Index = i
				a.applyMention(t)
			})
			mark := "."
			if entry.Dir {
				mark = "/"
			}
			ui.Text(mark).Style(style.Font(monoFamily), style.FontSize(fsSmall), style.TextColor(a.secondaryInk()))
			ui.Text(entry.Path).Style(style.Font(monoFamily), style.FontSize(fsSmall), style.SingleLine(true))
		}).Select(sel).KeepFocus().
			RowHeight(24).
			SelectionColor(selectionFill(p.accent)).
			RowStyle(style.Of(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(gapField), style.Padding(0, 10), style.Radius(radiusSmall), style.Hover(style.Background(style.Palette.SurfaceHover)))).
			RowLabel(func(entry backend.WorkspacePathEntry) string { return entry.Path }).
			Label(locales.Text("文件引用列表")).
			Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill))
		list.Key("mentions-list")
		ui.Effect(func() { list.ScrollTo(idx, 0) })
	}, func() { t.closeMentionSearch() })
}

// openSessionsMenu opens the history picker with a row already selected. Both
// entries (the /sessions command and the info-bar button) come through here, so
// the list never opens with nothing highlighted: the current session when the
// list holds it, otherwise the newest one.
func (a *desktop) openSessionsMenu(t *conversation) {
	defer a.publishComposerPickers(t)
	st := t.uiState()
	st.CmdOpen.Set(false)
	t.closeMentionSearch()
	st.SessionsOpen.Set(true)
	st.SessionsIndex = 0
	sessions, _ := a.workspaceSessions(t.Workspace)
	for i, s := range sessions {
		if s.ID == t.ID {
			st.SessionsIndex = i
			break
		}
	}
	// The arrows and Enter for this panel arrive through the composer input, so
	// opening the panel from its button hands the keyboard back to it.
	a.focusValue().Set(t.ID)
}

func (a *desktop) toggleSessionsMenu(t *conversation) {
	defer a.publishComposerPickers(t)
	if t.uiState().SessionsOpen.Peek() {
		t.uiState().SessionsOpen.Set(false)
		return
	}
	a.openSessionsMenu(t)
}

// chooseSession switches to the picked session and hands the keyboard back to
// its composer, so the next keystroke is a message instead of dead input.
func (a *desktop) chooseSession(id string) {
	a.openSession(id)
	a.focusValue().Set(id)
}

func (a *desktop) sessionsMenu(t *conversation, anchor ui.Element) {
	st := t.uiState()
	a.composerPopover(anchor, &st.SessionsOpen, locales.Text("历史会话面板"), 360, t.pickerValue(), func(panel ui.Element) {

		sessions, total := a.workspaceSessions(t.Workspace)
		// A background index refresh can shrink the list under an open panel; keeping
		// the index in range keeps exactly one row selected.
		st.SessionsIndex = max(0, min(st.SessionsIndex, len(sessions)-1))
		p := a.currentPalette()

		ui.Row().Style(style.Padding(gapInline, padCard), style.Align(style.Center)).Children(func() {

			ui.Textf(locales.Text("会话 (%d)"), total).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()))
			ui.Spacer()
			fieldNote(locales.Text("↑↓ 选择 · Enter 打开"), a.secondaryInk())
			iconAction("sess-close", locales.Text("关闭"), "close", 20, func() { st.SessionsOpen.Set(false) })
		})
		if len(sessions) == 0 {
			ui.Column().Style(style.Padding(0, 4, 4)).Children(func() {
				fieldNote(locales.Text("当前工作区暂无历史会话"), a.secondaryInk())
				other := 0
				for _, s := range a.sessions {
					if !sameWorkspace(s.Workspace, t.Workspace) {
						other++
					}
				}
				if other > 0 {
					fieldNote(fmt.Sprintf(locales.Text("其他工作区还有 %d 个（切换工作区后可见）"), other), a.secondaryInk())
				}
			})
			return
		}
		idx := st.SessionsIndex
		sel := ui.NewSignal(sessions[idx].ID)
		list := ui.List(sessions, func(s backend.SessionIndexEntry) string { return s.ID }, func(s backend.SessionIndexEntry, row ui.ListRow) {
			i := row.Index()
			busy := sessionBusyID(a, s.ID) != ""
			selected := i == st.SessionsIndex
			row.Element().Style(style.Cursor(style.CursorPointer))
			// The rail reserves its width on every row, so selecting a row cannot
			// shift the columns beside it.
			rail := ui.Box().Style(style.Width(3), style.Height(13), style.NoShrink(true), style.Radius(2))
			if selected {

				rail.Style(style.Background(p.accent))
			}
			// 序号/时间/条数是固定列：标题变长时只能标题让位，不能把它们挤成省略号。

			ui.Text(fmt.Sprint(i+1)).Style(style.Font(monoFamily), style.FontSize(fsTiny), style.TextColor(a.secondaryInk()), style.NoShrink(true))

			ui.Text(fmtTime(s.UpdatedAt)).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()), style.NoShrink(true))

			ui.Textf(locales.Text("%d条"), s.MessageCount).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()), style.NoShrink(true))
			title := s.Title
			if title == "" {
				title = locales.Text("会话")
			}
			// 不预先按字数截：行到底能给多宽由布局算，工具行同一套写法。
			label := ui.Text(title).Style(style.FontSize(fsSmall), style.SingleLine(true), style.MinWidth(0), style.Shrink(1))
			if selected {

				label.Style(style.TextColor(p.accent)).Style(style.FontWeight(600))
			}
			uikit.Tooltip(label, title)
			if s.ID == t.ID {
				accentChip(locales.Text("当前"))
			}
			if busy {

				ui.Box().Style(style.Width(5), style.Height(5), style.NoShrink(true), style.Radius(3), style.Background(p.accent))
			}
			ui.Spacer()
			iconAction("sess-rename-"+s.ID, locales.Text("重命名会话"), "edit", 18, func() {
				a.openSessionRename(s.ID, title)
			}).Disabled(busy)
			iconAction("sess-del-"+s.ID, locales.Text("删除会话"), "close", 18, func() {
				a.deleteSession(s.ID, title)
			}).Disabled(busy)

			row.Element().OnClick(func() {
				st.SessionsOpen.Set(false)
				a.chooseSession(s.ID)
			})
		}).Select(sel).KeepFocus().
			RowHeight(28).
			SelectionColor(selectionFill(p.accent)).
			RowStyle(style.Of(style.Direction(style.Horizontal), style.Align(style.Center), style.Gap(gapField), style.Padding(0, padRow), style.Radius(radiusSmall), style.Hover(style.Background(style.Palette.SurfaceHover)))).
			RowLabel(func(s backend.SessionIndexEntry) string {
				if s.Title != "" {
					return s.Title
				}
				return locales.Text("会话")
			}).
			Label(locales.Text("历史会话列表")).
			Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill))
		list.Key("sessions-list")
		ui.Effect(func() { list.ScrollTo(idx, 0) })
	})
}

// ---- Status, attachments, info bar --------------------------------------

const composerStatusRowHeight = 18

func (a *desktop) composerStatusRow(t *conversation) {
	type statusMode struct {
		busy, compact, parentInterrupted bool
		retry                            *retryInfo
	}
	value := t.activityValue()
	ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Height(composerStatusRowHeight), style.Gap(gapField), style.Align(style.Center)).Children(func() {
		ui.DynamicOn(func() statusMode {
			v := value.Get()
			return statusMode{busy: v.busy && !v.waitingChildren, compact: v.compact, parentInterrupted: v.busy && v.parentInterrupted, retry: v.retry}
		}, func(mode statusMode) {
			switch {
			case mode.retry != nil:
				a.retryBanner(mode.retry)
			case mode.compact:
				ui.Spinner().Style(style.Width(13), style.Height(13))
				ui.Text(func() string {
					if v := value.Get().compactNote; v != "" {
						return v
					}
					return locales.Text("正在压缩对话上下文…")
				}).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()), style.SingleLine(true), style.MinWidth(0))
			case mode.parentInterrupted:
				ui.Text(locales.Text("主代理已中断，再按 Esc 停止子代理")).Style(
					style.FontSize(fsSmall), style.TextColor(a.secondaryInk()), style.MinWidth(0), style.SingleLine(true),
				)
			case mode.busy:
				a.runSpinner()
			}
			tokenCount := func() int {
				v := value.Get()
				if mode.compact {
					return v.compactTokens
				}
				return v.thinkingTokens
			}
			ui.Show(func() bool { return mode.retry == nil && (mode.busy || mode.compact) && tokenCount() > 0 }, func() {
				ui.Text(func() string { return "Thinking " + fmtK(tokenCount()) + " tokens" }).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()), style.SingleLine(true))
			})
		})
	})
}

// thinkingTokensLine draws the one "Thinking N tokens" line shared by the
// compacting and busy states, so both keep a single font size.
func (a *desktop) thinkingTokensLine(count int) {
	if count <= 0 {
		return
	}

	ui.Textf("Thinking %s tokens", fmtK(count)).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()), style.SingleLine(true))
}

// runSpinner draws a continuous, staggered wave in a fixed 15x16 box.
// Only painting is scheduled; messages and layout are not rebuilt per frame.
func (a *desktop) runSpinner() {
	statusWave(a.secondaryInk())
}

func statusWave(color style.Color) {
	var path ui.Path
	reduced := uikit.StillMotion()
	ui.Box().Style(style.Width(15), style.Height(16)).Draw(func(p *ui.Painter, r ui.Rect) {
		if !reduced {
			p.AnimationFrameRate(30)
		}
		elapsed := time.Duration(p.Now().UnixNano() % int64(uikit.ThinkingCycle))
		for i := 0; i < 3; i++ {
			height := float32(9)
			if !reduced {
				height = thinkingBarHeight(elapsed, i)
			}
			drawThinkingBar(p, &path, ui.Rect{X: r.X + float32(i)*6, Y: r.Y + (16-height)/2, W: 3, H: height}, color)
		}
	})
}

// Paths retain subpixel coverage; Fill snaps edges to whole device pixels,
// making these small, slowly moving bars appear to stop and jump.
func drawThinkingBar(p *ui.Painter, path *ui.Path, r ui.Rect, color style.Color) {
	x, y, right, bottom := r.X, r.Y, r.X+r.W, r.Y+r.H
	const radius = float32(1)
	const k = float32(0.55228475) // Cubic approximation of a quarter circle.
	path.Reset()
	path.MoveTo(x+radius, y).LineTo(right-radius, y).
		CubeTo(right-radius+k*radius, y, right, y+radius-k*radius, right, y+radius).
		LineTo(right, bottom-radius).
		CubeTo(right, bottom-radius+k*radius, right-radius+k*radius, bottom, right-radius, bottom).
		LineTo(x+radius, bottom).
		CubeTo(x+radius-k*radius, bottom, x, bottom-radius+k*radius, x, bottom-radius).
		LineTo(x, y+radius).
		CubeTo(x, y+radius-k*radius, x+radius-k*radius, y, x+radius, y).Close()
	p.FillPath(path, color)
}

func thinkingBarHeight(elapsed time.Duration, index int) float32 {
	const cycle = uikit.ThinkingCycle
	phase := float64((elapsed+time.Duration(2-index)*uikit.ThinkingStagger)%cycle) / float64(cycle)
	return 9 + 7*float32(0.5-0.5*math.Cos(phase*2*math.Pi))
}

func (a *desktop) retryBanner(info *retryInfo) {
	p := a.currentPalette()
	statusWave(style.Palette.Warning)
	errText := info.Error
	if info.HTTPStatus >= 400 && info.HTTPStatus <= 599 {
		errText = fmt.Sprintf("%d %s", info.HTTPStatus, errText)
	}
	msg := fmt.Sprintf(locales.Text("重试中 %d/%d：%s"), info.Attempt, info.MaxAttempts, errText)
	uikit.Tooltip(ui.Text(msg).Style(style.FontSize(fsTiny), style.TextColor(style.Palette.Warning), style.Basis(0), style.Grow(1), style.MinWidth(0), style.SingleLine(true)), msg)

	if info.TotalKeys > 1 {

		ui.Textf(locales.Text("第 %d/%d 个 Key 失败"), info.KeyIndex+1, info.TotalKeys).Style(style.FontSize(fsTiny), style.TextColor(p.muted), style.NoShrink(true))
	}
}

const composerBarGap float32 = 2

func (a *desktop) composerInfoBar(t *conversation) {
	// The meter never scrolls with the tools. Keep the same mounted input
	// and toolbar when resizing; the lane scrolls only if its controls don't fit.
	footer := ui.Row().Key("composer-footer").Style(style.Width(style.Fill), style.MinWidth(0),
		style.NoShrink(true), style.Gap(composerBarGap), style.Align(style.Start))
	footer.Children(func() {
		lane := ui.ScrollView().Key("composer-tools").Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX),
			style.Basis(0), style.Grow(1), style.MinWidth(0), style.MinHeight(uikit.ButtonHeightSmall), style.Align(style.Center)).
			Scrollbars(false)
		size := lane.Size()
		width := func() float32 { return size.Get().Width }
		lane.Children(func() {
			// ScrollX measures its content at natural width. Give the inner
			// row at least the viewport width so spare space pushes the
			// badges right without preventing genuine overflow from scrolling.
			ui.Row().Style(style.MinWidth(width), style.NoShrink(true), style.Gap(composerBarGap),
				style.Justify(style.SpaceBetween), style.Align(style.Center)).Children(func() {
				group := style.Of(style.NoShrink(true), style.Gap(composerBarGap), style.Align(style.Center))
				actions, badges := ui.Row().Style(group), ui.Row().Style(group)
				badgeSize := badges.Size()
				actions.Children(func() {
					a.composerInfoBarActions(t, func() float32 { return width() - badgeSize.Get().Width - composerBarGap })
				})
				badges.Children(func() {
					ui.DynamicOn(t.footerValue().Get, func(uint64) { a.composerInfoBarBadges(t, width) })
				})
			})
		})
		a.contextUsage(t)
	})
	// The history list remains pane-wide, but opens immediately above the
	// toolbar that contains the history button, not above the text area.
	a.sessionsMenu(t, footer)
}

func (a *desktop) composerInfoBarActions(t *conversation, available func() float32) {
	group := style.Of(style.NoShrink(true), style.Gap(composerBarGap), style.Align(style.Center))
	prefix, model, suffix := ui.Row().Style(group), ui.Row().Style(group), ui.Row().Style(group)
	prefix.Children(func() {
		addButton("composer-new", locales.Text("新建会话"), "plus", 26, func() { a.newSession() })
		iconAction("composer-sessions", locales.Text("查看和切换历史会话"), "menu", 26, func() {
			a.toggleSessionsMenu(t)
		}).KeepFocus().Style(style.TextColor(a.currentPalette().muted))
		ui.Show(t.homeComposer, a.welcomeCapabilities)
	})
	suffix.Children(func() {
		ui.DynamicOn(t.footerValue().Get, func(uint64) {
			a.reasoningSelector(t)
			a.workspaceButton(t)
			a.extraRootsButton(t)
		})
		mutedIconAction("composer-terminal", locales.Text("在终端中打开工作区"), "terminal", 26, func() {
			req := backend.WorkspacePathRequest{Workspace: t.Workspace}
			a.job(func() error { return a.core.OpenWorkspaceTerminalAt(req) })
		})
	})
	left, right := prefix.Size(), suffix.Size()
	model.Children(func() {
		// Measure only fixed siblings, never the model itself. In a split,
		// reserve a usable model trigger and let the lane scroll the rest.
		a.modelSelector(t).Style(style.MaxWidth(func() float32 {
			return max(96, available()-left.Get().Width-right.Get().Width-2*composerBarGap)
		}))
	})
}

func (a *desktop) composerInfoBarBadges(t *conversation, width func() float32) {
	ui.DynamicOn(func() taskCounts { return a.tasksF.data.signal().Get().counts() }, func(counts taskCounts) {
		ink := a.secondaryInk()
		tone := func(count int, active style.Color) style.Color {
			if count == 0 {
				return ink
			}
			return active
		}
		footerBadge("footer-services", "S", fmt.Sprint(counts.services), tone(counts.services, style.Hex("#6486d8")), fmt.Sprintf(locales.Text("后台服务 · 运行中 %d"), counts.services), func() {
			a.tasksF.tab.Set(0)
			a.taskPopup.Set(true)
			a.loadTaskCenter()
		}, ink)
		footerBadge("footer-scheduled", "C", fmt.Sprint(counts.scheduled), tone(counts.scheduled, style.Hex("#b49143")), fmt.Sprintf(locales.Text("定时任务 · 运行中 %d"), counts.scheduled), func() {
			a.tasksF.tab.Set(1)
			a.taskPopup.Set(true)
			a.loadTaskCenter()
		}, ink)
	})
	a.viewRegion("ssh-grants", func() { a.sshChip(t) })
	a.gitButton(t, width)
}

func (a *desktop) modelSelector(t *conversation) ui.Element {
	type selection struct{ main, child string }
	selectionNow := func() selection {
		m := selection{main: a.modelLabelWithSource(t.Model, t.ModelRef)}
		if t.SubagentModel != nil {
			id := t.SubagentModel.Model
			m.child = a.modelLabelWithSource(modelLabel(id.ProviderName, id.Model), &id)
		}
		return m
	}
	current := ui.NewSignal(selectionNow())
	open := ui.NewSignal(false)
	refresh := func() { current.Set(selectionNow()) }
	footer := t.footerValue()
	// Context and Git refresh this footer asynchronously. Follow the value
	// without rebuilding the trigger that owns the menu and its search input.
	ui.Watch(footer.Get, func(_, _ uint64) {
		refresh()
		if t.Busy {
			open.Set(false)
		}
	})
	busy := func() bool { footer.Get(); return t.Busy }
	return uikit.MenuButtonSignal(open, uikit.MenuOptions{Width: 340, MaxHeight: modelMenuMaxHeight, NoScroll: true}, func(b ui.Element) {
		ink := a.secondaryInk()
		label := func() string { return current.Get().main }
		b.Label(label).Disabled(busy).DimDisabled(false).Style(style.Height(28), style.Padding(1, 6), style.Gap(7), style.Radius(3), style.Shrink(1), style.MinWidth(0),
			style.TextColor(ink), style.Background(style.Transparent), style.Hover(style.Background(style.Palette.SurfaceHover)),
			style.Cursor(style.CursorPointer), style.When(busy, style.Cursor(style.CursorDefault))).Children(func() {
			ui.Text(label).Style(style.FontSize(fsBody), style.MinWidth(0), style.Shrink(1), style.SingleLine(true)).Unselectable()
			ui.Show(func() bool { return current.Get().child != "" }, func() {
				ui.Text("↳").Style(style.FontSize(fsSmall), style.TextColor(style.Palette.Accent), style.NoShrink(true))
			})
		})
		uikit.Tooltip(b, func() string {
			m := current.Get()
			tip := locales.Text("切换模型") + " · " + m.main
			if m.child != "" {
				tip = locales.Text("主代理") + " · " + m.main + "\n" + locales.Text("子代理") + " · " + m.child
			}
			if busy() {
				locked := locales.Text("运行中锁定：本轮结束后切换才生效")
				if m.child != "" {
					locked += "\n" + tip
				}
				return locked
			}
			return tip
		})
	}, func(m *ui.MenuParts) {
		// Per-popup state: reopening resets to the main agent and clears the
		// filter. Filling the filter never remounts the input or the menu itself.
		section := ui.NewSignal(0)
		query := ui.NewSignal("")
		models := a.config.Models
		var catalog modelMenuCatalog
		catalog.refresh(models)
		entries := catalog.entries
		menuFixedGroup().Children(func() {
			m.Group(func(group ui.Element) {
				group.Label(locales.Text("切换模型")).Style(style.Gap(gapInline), style.Padding(0, 0, gapInline, 0))
				for i, part := range [...]struct{ mark, name string }{{"◆", locales.Text("主代理")}, {"↳", locales.Text("子代理")}} {
					item := uikit.MenuItem(m, i, part.mark+"  "+part.name, uikit.MenuItemOptions{}, a.secondaryInk()).
						KeepOpen().Label(part.name).Checked(func() bool { return section.Get() == i }).OnClick(func() { section.Set(i) })
					item.Style(style.Basis(0), style.Grow(1), style.MinWidth(0), style.Checked(style.Background(uikit.SelectedFill(ui.Untrack(ui.Current().Theme).Accent)), style.TextColor(style.Palette.Accent)))
				}
			})
			ui.Show(func() bool { return section.Get() == 1 }, func() {
				ui.Dynamic(func() {
					current.Get()
					selected := subagentModelOption(t.SubagentModel, entries)
					a.subagentModelMenuHeader(m, t, selected, refresh)
				})
			})
			// MenuBase consumes letter and digit keys for type-ahead. Keep the
			// field in its own input layer so Windows still delivers typed text.
			slot := ui.Box().Style(style.Width(style.Fill), style.Height(uikit.ControlHeight), style.NoShrink(true))
			ui.AttachTo(slot, ui.Placement{Side: ui.SideBottom, Offset: -uikit.ControlHeight, MatchWidth: true}, func(panel ui.Element) {
				prompt := locales.Text("搜索模型或供应商")
				field := ui.TextInput(query).Placeholder(prompt)
				uikit.InputChrome(field.Element).Key("model-menu-search").Label(prompt).Style(style.Height(uikit.ControlHeight), style.Width(style.Fill))
			})
			ui.Dynamic(func() {
				subagent := section.Get() == 1
				selected, recent := a.modelMenuSelection(t, subagent, entries)
				needle := strings.ToLower(strings.TrimSpace(query.Get()))
				first := true
				for _, identity := range recent {
					for i, e := range entries {
						if !entryMatchesRecent(e, identity) || (needle != "" && !strings.Contains(e.search, needle)) {
							continue
						}
						if first {
							ui.Text(locales.Text("最近使用")).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()), style.Padding(gapInline, padCard))
							first = false
						}
						a.modelMenuItem(m, t, subagent, models[i], e, "recent-"+e.key, models[i].ProviderName, selected, refresh)
						break
					}
				}
				if !first {
					divider()
				}
			})
		})
		menuScrollingRows(100, modelMenuMaxHeight, modelMenuChrome).Children(func() {
			ui.Dynamic(func() {
				subagent := section.Get() == 1
				selected, recent := a.modelMenuSelection(t, subagent, entries)
				needle := strings.ToLower(strings.TrimSpace(query.Get()))
				groups := map[string][]int{}
				rank := map[string]int{}
				for i, e := range entries {
					if needle == "" || strings.Contains(e.search, needle) {
						groups[e.provider] = append(groups[e.provider], i)
					}
					for pos, id := range recent {
						if entryMatchesRecent(e, id) {
							if old, ok := rank[e.provider]; !ok || pos < old {
								rank[e.provider] = pos
							}
						}
					}
				}
				for _, e := range entries {
					if e.key == selected {
						rank[e.provider] = -1
						break
					}
				}
				names := make([]string, 0, len(groups))
				for provider := range groups {
					names = append(names, provider)
				}
				sort.Slice(names, func(i, j int) bool {
					ri, yes := rank[names[i]]
					rj, other := rank[names[j]]
					if yes && other && ri != rj {
						return ri < rj
					}
					if yes != other {
						return yes
					}
					return strings.ToLower(names[i]) < strings.ToLower(names[j])
				})
				for _, name := range names {
					indices := groups[name]
					sort.SliceStable(indices, func(i, j int) bool { return entries[indices[i]].lowerModel < entries[indices[j]].lowerModel })
					child := m.Submenu()
					uikit.MenuRow(child.Trigger.Key(name), name, false).Style(style.Gap(gapField)).Children(func() {
						ink := style.Palette.Text
						for _, i := range indices {
							if entries[i].key == selected {
								ink = style.Palette.Accent
								break
							}
						}
						ui.Text(name).Style(style.FontSize(fsSmall), style.SingleLine(true), style.Grow(1), style.TextColor(ink))
						ui.Textf("%d", len(indices)).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()))
						iconGlyph("chevron", sizeCaretInline).Style(style.TextColor(a.secondaryInk()))
					})
					child.Popup(func(panel ui.Element) {
						uikit.MenuPanel(panel.Style(uikit.PopupTransition()), uikit.MenuOptions{Width: 260, MaxHeight: 360})
						for _, i := range indices {
							e := entries[i]
							a.modelMenuItem(child, t, subagent, models[i], e, e.key, "", selected, refresh)
						}
					})
				}
				if len(names) == 0 {
					fieldNote(locales.Text("没有匹配的模型"), a.secondaryInk())
				}
			})
		})
		menuFixedGroup().Children(func() {
			divider()
			uikit.MenuItem(m, "manage", locales.Text("管理模型"), uikit.MenuItemOptions{}, a.secondaryInk()).OnClick(func() { a.changePage("models") })
		})
	}).Key("composer-model").Style(style.Shrink(1))
}

func subagentModelOption(model *backend.SubagentModelSelection, entries []modelMenuEntry) string {
	if model != nil {
		for _, e := range entries {
			if sameModelIdentity(e.identity, model.Model) {
				return e.option
			}
		}
	}
	return ""
}

func (a *desktop) modelMenuSelection(t *conversation, subagent bool, entries []modelMenuEntry) (string, []string) {
	selected, recent := modelSelectionKey(t, false, entries), a.prefs.RecentModels
	if subagent {
		selected, recent = modelSelectionKey(t, true, entries), a.prefs.RecentSubagentModels
	}
	if !subagent && len(recent) == 0 && a.config.LastUsedModel != nil {
		if key := modelKeyForIdentity(entries, *a.config.LastUsedModel); key != "" {
			recent = []string{key}
		}
	}
	if len(recent) == 0 && selected != "" {
		recent = []string{selected}
	}
	return selected, recent[:min(len(recent), maxRecentModels)]
}

// modelSelectionKey 返回当前选中模型的稳定标识；没有来源身份的旧会话只在标签唯一命中时高亮。
func modelSelectionKey(t *conversation, subagent bool, entries []modelMenuEntry) string {
	if subagent {
		if t.SubagentModel == nil {
			return ""
		}
		return modelKeyForIdentity(entries, t.SubagentModel.Model)
	}
	if t.ModelRef != nil {
		return modelKeyForIdentity(entries, *t.ModelRef)
	}
	key := ""
	for _, e := range entries {
		if e.option != t.Model {
			continue
		}
		if key != "" {
			return ""
		}
		key = e.key
	}
	return key
}

func modelKeyForIdentity(entries []modelMenuEntry, id backend.ModelIdentity) string {
	for _, e := range entries {
		if sameModelIdentity(e.identity, id) {
			return e.key
		}
	}
	return ""
}

func entryMatchesRecent(e modelMenuEntry, value string) bool {
	return value != "" && (e.key == value || e.option == value)
}

func (a *desktop) modelMenuItem(m *ui.MenuParts, t *conversation, subagent bool, model backend.ModelConfig, entry modelMenuEntry, key, trailing, selected string, refresh func()) {
	if entry.dup && entry.source != "" {
		if trailing != "" {
			trailing += " · "
		}
		trailing += entry.source
	}
	if model.OAuthAccountID != "" {
		if trailing != "" {
			trailing += " · "
		}
		trailing += model.OAuthAccountID
	}
	item := uikit.MenuItem(m, key, entry.name, uikit.MenuItemOptions{Choice: true, Selected: entry.key == selected, Trailing: trailing}, a.secondaryInk())
	if trailing != "" {
		item.Label(entry.name + " " + trailing)
	}
	item.OnClick(func() {
		if subagent {
			a.selectSubagentModel(t, model)
		} else {
			a.selectChatModel(t, model)
		}
		refresh()
	})
}

// Cache only menu metadata, not credentials or model configs. Refresh compares
// the fields that affect labels and identity, including the OAuth account.
type modelMenuEntry struct {
	identity                            backend.ModelIdentity
	displayName, name, option, provider string
	key, source, lowerModel, search     string
	dup                                 bool
}

type modelMenuCatalog struct{ entries []modelMenuEntry }

func (catalog *modelMenuCatalog) refresh(models []backend.ModelConfig) {
	changed := len(catalog.entries) != len(models)
	if !changed {
		for i, model := range models {
			if catalog.entries[i].identity != modelIdentity(model) || catalog.entries[i].displayName != model.DisplayName || catalog.entries[i].key != modelKey(model) {
				changed = true
				break
			}
		}
	}
	if !changed {
		return
	}
	counts := make(map[string]int, len(models))
	for _, model := range models {
		counts[modelOption(model)]++
	}
	catalog.entries = make([]modelMenuEntry, len(models))
	for i, model := range models {
		name := model.DisplayName
		if name == "" {
			name = model.Model
		}
		option := modelOption(model)
		catalog.entries[i] = modelMenuEntry{identity: modelIdentity(model), displayName: model.DisplayName, name: name,
			option: option, key: modelKey(model), source: modelSourceLabel(model), dup: counts[option] > 1,
			provider: providerGroupName(model), lowerModel: strings.ToLower(model.Model),
			search: strings.ToLower(model.ProviderName + " " + model.DisplayName + " " + model.Model + " " + model.BaseURL)}
	}
}

func providerGroupName(model backend.ModelConfig) string {
	provider := strings.TrimSpace(model.ProviderName)
	if provider == "" {
		provider = customProviderName
	}
	return provider
}

func (a *desktop) selectChatModel(t *conversation, model backend.ModelConfig) {
	t.Model = modelOption(model)
	t.ModelRef = modelIdentityPtr(model)
	t.Reasoning = model.ReasoningEffort
	if t.Reasoning == "" {
		t.Reasoning = "auto"
	}
	t.publishFooter()
	id := modelIdentity(model)
	a.config.LastUsedModel = &id
	a.touchUI("welcome-summary")
	a.prefs.RecentModels = rememberRecentModel(a.prefs.RecentModels, modelKey(model))
	a.savePrefs()
	if a.core == nil || a.win == nil {
		return
	}
	a.modelSelectionRevision++
	revision := a.modelSelectionRevision
	previous, done := a.configWriteSlot()
	go func() {
		defer close(done)
		waitConfigWrite(previous)
		err := a.core.SelectNativeModel(id)
		selected := &id
		if err != nil {
			if cfg, cfgErr := a.core.GetConfig(); cfgErr == nil {
				selected = cfg.LastUsedModel
			}
		}
		a.win.Update(func() {
			if revision != a.modelSelectionRevision {
				return
			}
			a.config.LastUsedModel = selected
			a.touchUI("model-results")
			if err != nil {
				a.notifyError(err.Error())
			}
		})
	}()
}

// 旧偏好使用显示标签。同名来源无法区分时跳过，保留其余记录的顺序。
func normalizeRecentModels(models []backend.ModelConfig, recent []string) []string {
	if len(recent) == 0 {
		return nil
	}
	keys := make(map[string]string, len(models))
	for _, m := range models {
		label := modelOption(m)
		if _, exists := keys[label]; exists {
			keys[label] = ""
		} else {
			keys[label] = modelKey(m)
		}
	}
	for _, m := range models {
		key := modelKey(m)
		keys[key] = key
	}
	seen := map[string]bool{}
	var result []string
	for _, old := range recent {
		if key := keys[old]; key != "" && !seen[key] {
			result = append(result, key)
			seen[key] = true
			if len(result) == maxRecentModels {
				break
			}
		}
	}
	return result
}

func rememberRecentModel(previous []string, option string) []string {
	recent := []string{option}
	for _, old := range previous {
		if len(recent) == maxRecentModels {
			break
		}
		if old != option {
			recent = append(recent, old)
		}
	}
	return recent
}

// reasoningSelector is the info bar's thinking-level trigger: compact while a
// run is off, locked while one is on, and its choices are MyGo's drawn menu.
// Picking a level edits the model entry itself, so the choice survives a
// restart: a session snapshot carries no model fields, and a fresh
// conversation re-reads the model config.
func (a *desktop) reasoningSelector(t *conversation) {
	if t.Reasoning == "" {
		t.Reasoning = "auto"
	}

	btn := uikit.CompactMenu(&t.Reasoning, reasoningLevels, t.Busy, func(level string) {
		a.rememberReasoning(t, level)
	}).Key("composer-reasoning").
		Label(locales.Text("思考强度"))
	tip := locales.Text("思考强度（需模型支持，不支持的模型请保持 auto）")
	if t.Busy {
		tip = locales.Text("运行中锁定：本轮结束后切换才生效")
	}
	uikit.Tooltip(btn, tip)
}

// rememberReasoning stores the picked level on the model entry the Tab uses.
// The info bar edits that model's default instead of a per-session override:
// keeping it in the Tab alone lost the choice on every restart and reset it
// again whenever the Tab switched models.
//
// The pick is replayed on the config as it is on disk, not on the copy this
// window holds: a tool toggle or a model save may be halfway through, and
// writing this window's copy would throw that one away.
func (a *desktop) rememberReasoning(t *conversation, level string) {
	if a.core == nil || a.win == nil || t.Model == "" {
		t.Reasoning = level
		return
	}
	t.Reasoning = level
	ref := modelIdentityCopy(t.ModelRef)
	label := t.Model
	previous, done := a.configWriteSlot()
	go func() {
		defer close(done)
		waitConfigWrite(previous)
		fresh, status, err := a.writeReasoning(ref, label, level)
		a.win.Update(func() {
			if err != nil {
				// The entry keeps the level it had, so the Tab may not show one the
				// next restart would not read back.
				if conversationModelIs(t, ref, label) && t.Reasoning == level {
					t.Reasoning = persistedReasoning(a.config, ref, label)
					t.publishFooter()
				}
				a.notifyError(err.Error())
				return
			}
			a.config = fresh
			switch status {
			case reasoningMissing:
				if conversationModelIs(t, ref, label) {
					t.Reasoning = persistedReasoning(fresh, ref, label)
					t.publishFooter()
				}
				a.notify(locales.Text("这个模型已不在模型配置里，思考强度没改"))
			case reasoningSaved:
				a.notifySuccess(locales.Text("思考强度已改为 ") + level)
			}
		})
	}()
}

// reasoningWrite is what replaying a pick on disk did.
type reasoningWrite int

const (
	reasoningSaved     reasoningWrite = iota // the entry now carries the level
	reasoningUnchanged                       // it already did: nothing to write
	reasoningMissing                         // the Tab points at a model the config lost
)

// writeReasoning replays one thinking-level pick against the config on disk and
// returns the config afterwards, so every save that landed before it survives.
func (a *desktop) writeReasoning(ref *backend.ModelIdentity, label, level string) (backend.ConfigState, reasoningWrite, error) {
	cfg, err := a.core.GetConfig()
	if err != nil {
		return backend.ConfigState{}, reasoningSaved, err
	}
	entry, ok := modelEntryForRef(cfg, ref, label)
	if !ok {
		return cfg, reasoningMissing, nil
	}
	id := modelIdentity(entry)
	found, changed, err := a.core.SetNativeModelReasoning(id, level)
	if err != nil {
		return backend.ConfigState{}, reasoningSaved, err
	}
	fresh, err := a.core.GetConfig()
	if !found {
		return fresh, reasoningMissing, err
	}
	if !changed {
		return fresh, reasoningUnchanged, err
	}
	return fresh, reasoningSaved, err
}

// modelReasoning is the level the model entry behind ref holds, "auto" when it
// has none, and whether that entry is there at all.
func modelReasoning(cfg backend.ConfigState, ref *backend.ModelIdentity, label string) (string, bool) {
	entry, ok := modelEntryForRef(cfg, ref, label)
	if !ok {
		return "auto", false
	}
	if entry.ReasoningEffort == "" {
		return "auto", true
	}
	return entry.ReasoningEffort, true
}

// persistedReasoning is the level the model entry behind ref holds, "auto"
// when it has none or is gone.
func persistedReasoning(cfg backend.ConfigState, ref *backend.ModelIdentity, label string) string {
	level, _ := modelReasoning(cfg, ref, label)
	return level
}

// workspaceButton is the workspace entry of the info bar: the folder glyph on
// its own, the same 26px box and 16px glyph as the icons beside it, with the
// workspace and its path in the tip. The name already shows in the header tab.
func (a *desktop) workspaceButton(t *conversation) {
	tip := locales.Text("在文件管理器中打开工作区：") + t.Workspace
	if t.Workspace == "" {
		tip = locales.Text("尚未选择工作区")
	}
	mutedIconAction("composer-workspace", tip, "folderopen", 26, func() {
		if t.Workspace != "" {
			a.job(func() error { return a.core.OpenPathInFileManager(t.Workspace) })
		}
	})
}

// extraRootsButton mirrors main's extra-roots entry: a glyph button with the
// number of attached roots beside it, in the accent colour once any is set.
func (a *desktop) extraRootsButton(t *conversation) {
	if t.Workspace == "" {
		return
	}
	p := a.currentPalette()
	roots := t.ExtraRoots
	count := len(roots)
	tip := locales.Text("附加目录：会话级附加工作区，添加后允许写入其他工作区。")
	if count > 0 {
		tip = fmt.Sprintf(locales.Text("附加目录（%d 个）：添加后允许写入其他工作区。"), count)
	}
	st := t.uiState()

	uikit.MenuButton(&st.ExtraRootsOpen, uikit.MenuOptions{
		Width: 300, MaxHeight: 320, MaxHeightPercent: 75, NoScroll: true, Label: locales.Text("附加工作区菜单"),
		Placement: ui.Placement{Side: ui.SideTop, Offset: 6},
	}, func(b ui.Element) {

		b = uikit.Tooltip(b.Style(style.Height(26)).Style(style.MinWidth(26)).Style(style.Padding(0, 3)).Style(style.Gap(2)).Style(style.Radius(radiusSmall)).Style(style.Align(style.Center), style.Justify(style.Center)).Label(locales.Text("附加目录")), tip).Style(style.Cursor(style.CursorPointer))
		color, fill := p.muted, style.Transparent
		if count > 0 || st.ExtraRootsOpen {
			color = p.accent
		}

		b.Style(style.Hover(style.Background(p.hover)))
		color = fadeColor(b, "icon-ink", color)

		b.Style(style.Background(fadeColor(b, "fill", fill))).Style(style.TextColor(color)).Children(func() {

			iconGlyph("grid", 16).Style(style.TextColor(color))

			if count > 0 {

				ui.Text(fmt.Sprint(count)).Style(style.FontSize(fsTiny), style.TextColor(color))
			}
		})
	}, func(m *ui.MenuParts) {
		rows := menuScrollingRows(75, 320, 55)
		rows.Children(func() {
			if len(roots) == 0 {
				muted(locales.Text("尚未添加附加工作区"), fsSmall, a.secondaryInk()).Style(style.Padding(8, 10))
			}
			for _, root := range roots {
				root := root
				uikit.MenuItem(m, root, "📁 "+filepath.Base(root), uikit.MenuItemOptions{Subtitle: root + locales.Text(" · 点击移除")}, a.secondaryInk()).OnClick(func() { a.removeExtraRoot(t, root) })
			}
		})
		// Adding a directory must stay reachable however many roots are listed.
		add := menuFixedGroup()
		add.Children(func() {
			divider()
			uikit.MenuItem(m, "add-root", locales.Text("＋ 添加目录"), uikit.MenuItemOptions{}, a.secondaryInk()).OnClick(func() { a.addExtraRoot(t) })
		})
	}).Key("composer-extra-roots")

}

func (a *desktop) addExtraRoot(t *conversation) {
	go func() {
		p, err := a.core.SelectDirectory("")
		if err != nil {
			a.fail(err)
			return
		}
		if p == "" {
			return
		}
		a.win.Update(func() {
			// A directory picker can outlive its tab or a session deletion.
			if a.openSessions[t.ID] != t && !slices.Contains(a.tabs, t) {
				return
			}
			if sameWorkspace(p, t.Workspace) {
				a.notify(locales.Text("该目录就是当前主工作区"))
				return
			}
			for _, existing := range t.ExtraRoots {
				if sameWorkspace(existing, p) {
					a.notify(locales.Text("该目录已在附加工作区中"))
					return
				}
			}
			roots := append(slices.Clone(t.ExtraRoots), p)
			if err := a.setExtraRoots(t, roots); err != nil {
				a.notifyError(err.Error())
			}
		})
	}()
}

func (a *desktop) removeExtraRoot(t *conversation, root string) {
	var kept []string
	for _, item := range t.ExtraRoots {
		if !sameWorkspace(item, root) {
			kept = append(kept, item)
		}
	}
	if err := a.setExtraRoots(t, kept); err != nil {
		a.notifyError(err.Error())
	}
}

// Publish immediately for the active fence, then queue the durable update.
func (a *desktop) setExtraRoots(t *conversation, roots []string) error {
	if a.sessionDeleting[t.ID] || a.closing {
		return nil
	}
	if err := a.core.SetSessionExtraRoots(t.ID, roots); err != nil {
		return err
	}
	t.ExtraRoots = slices.Clone(roots)
	t.publishFooter()
	if t.SnapshotQueued || t.Busy || (t.UI != nil && t.UI.CompactBusy) {
		// An existing session needs only a metadata patch, even if its
		// current transcript cannot be saved or is still streaming.
		a.persistSessionExtraRoots(t)
	} else {
		a.persist(t)
	}
	return nil
}

func (a *desktop) sshChip(t *conversation) {
	if t.Workspace == "" {
		return
	}
	count := len(a.sshAllowed[t.Workspace])
	footerBadge("footer-ssh", "SSH", fmt.Sprint(count), style.Hex("#3b9f70"), locales.Text("SSH 授权"), func() {
		a.sshF.AuthOpen.Set(true)
		a.touchUI("ssh-auth")
		a.loadSSHAuth(t.Workspace)
	}, a.secondaryInk())
}

func (a *desktop) gitButton(t *conversation, width func() float32) {
	st := t.uiState()
	if !st.GitLoaded {
		muted("…", fsTiny, a.secondaryInk())
		return
	}
	git := st.Git
	if !git.IsRepo && !git.IsMultiRepo {
		return
	}
	label := git.Branch
	if git.IsMultiRepo {
		label = fmt.Sprintf("%d repos", len(git.Repos))
	}
	if label == "" {
		label = "git"
	}
	tip := locales.Text("查看 Git 改动") + " · " + label
	trigger := func(b ui.Element) {
		b = uikit.Tooltip(b.Style(style.Height(22), style.MinWidth(0), style.MaxWidth(width)).Style(style.Padding(1, 7)).Style(style.Radius(11)).Style(style.Background(style.Palette.Surface)).Style(style.Cursor(style.CursorPointer)).Label(tip), tip)
		b.Children(func() {
			ui.Row().Style(style.Gap(gapTight), style.Align(style.Center), style.MinWidth(0), style.Shrink(1)).Children(func() {
				ui.Text(label).Style(style.FontSize(fsTiny), style.TextColor(style.Palette.Accent), style.MaxWidth(104), style.MinWidth(0), style.Shrink(1), style.SingleLine(true))
				for _, part := range []struct {
					value  int
					symbol string
					color  style.Color
				}{{git.Ahead, "↑", a.secondaryInk()}, {git.Behind, "↓", a.secondaryInk()}, {git.Added, "+", style.Palette.Success}, {git.Modified, "~", style.Palette.Warning}, {git.Deleted, "-", style.Palette.Danger}} {
					if part.value > 0 {

						ui.Textf("%s%d", part.symbol, part.value).Style(style.FontSize(fsTiny), style.TextColor(part.color), style.NoWrap(true), style.NoShrink(true))
					}
				}
			})
		})
	}
	openRepo := func(path string) {
		a.filesF.GitRepo = path
		a.gitDiffChoice().Set("")
		a.filesF.GitOpen.Set(true)
		a.loadGitDiff(t, path)
	}

	if !git.IsMultiRepo {
		b := ui.ButtonBase().Key("footer-git")
		trigger(b)
		b.OnClick(func() { openRepo("") })
		return
	}

	uikit.MenuButton(nil, uikit.MenuOptions{Width: 320, MaxHeight: 260, Instant: true}, trigger, func(m *ui.MenuParts) {
		for _, repo := range git.Repos {
			repo := repo
			gitRepoMenuItem(m.Item().Key(repo.Path), repo, a.secondaryInk()).OnClick(func() { openRepo(repo.Path) })
		}
	}).Key("footer-git-repositories").Style(style.MinWidth(0), style.MaxWidth(width))

}

func gitRepoMenuItem(item ui.Element, repo backend.GitRepoItem, ink ...style.Color) ui.Element {
	label := repo.Name + "/" + repo.Branch
	row := uikit.MenuRow(item, label, false).Style(style.Padding(5, 10))
	row.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(gapTight), style.Align(style.Center)).Children(func() {
			ui.Text(repo.Name).Style(style.FontSize(fsBody), style.TextColor(style.Palette.Text), style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
			gitRepoStatusTag("ahead", "↑", repo.Ahead, uikit.Info)
			gitRepoStatusTag("behind", "↓", repo.Behind, uikit.Warning)
			gitRepoStatusTag("added", "+", repo.Added, uikit.Success)
			gitRepoStatusTag("modified", "~", repo.Modified, uikit.Warning)
			gitRepoStatusTag("deleted", "−", repo.Deleted, uikit.Error)
			ui.Spacer()
			ui.Text(repo.Branch).Style(style.FontSize(fsSmall), style.TextColor(style.Palette.Accent), style.SingleLine(true), style.Shrink(1), style.MinWidth(0))
		})
	})
	return row
}

func gitRepoStatusTag(key, symbol string, count int, tone uikit.Tone) {
	if count <= 0 {
		return
	}

	gitRepoStatusChip(fmt.Sprintf("%s%d", symbol, count), tone)
}

func gitRepoStatusChip(label string, tone uikit.Tone) {
	color := uikit.ToneColor(tone)

	ui.Row().Style(style.Height(18), style.Padding(0, 5), style.Align(style.Center), style.Radius(radiusSmall), style.Background(color.Alpha(0.08))).Children(func() {
		ui.Text(label).Style(style.FontSize(fsTiny), style.TextColor(color), style.SingleLine(true))
	})
}

// Leave room for both schema rows and expanded prompt parts before scrolling.
const contextBreakdownHeight float32 = 420

var contextUsageNormal = style.LightDark(style.Hex("#287b4d"), style.Hex("#69a982"))

type contextMeter struct {
	label string
	color style.Color
}

func (a *desktop) contextMeter(t *conversation) contextMeter {
	st := t.uiState()
	window := 0
	if model, ok := modelEntryForRef(a.config, t.ModelRef, t.Model); ok {
		window = model.ContextWindow
	}
	used := st.Breakdown.Total
	if used == 0 {
		used = t.ContextTokens
	}
	label := "…"
	if st.FooterLoaded || used > 0 {
		label = fmt.Sprintf("%s %s", pctOf(used, window), fmtK(used))
	}
	color := contextUsageNormal
	ratio := 0.0
	if window > 0 {
		ratio = float64(used) / float64(window)
	}
	switch {
	case ratio > 0.75:
		color = style.Palette.Danger
	case ratio > 0.3:
		color = style.Palette.Warning
	}
	return contextMeter{label, color}
}

func (a *desktop) contextUsage(t *conversation) {
	st := t.uiState()
	footer := t.footerValue()
	meter := ui.NewMemo(func() contextMeter { footer.Get(); return a.contextMeter(t) })
	label := locales.Text("上下文占用（点击查看明细）")
	btn := ui.ButtonBase().Key("context-meter").Label(label).Style(style.Height(uikit.ButtonHeightSmall), style.Padding(1, 6),
		style.NoShrink(true), style.Radius(radiusSmall), style.Cursor(style.CursorPointer), style.Hover(style.Background(style.Palette.SurfaceHover)), uikit.ColorTransition())
	btn.Children(func() {
		ui.Text(func() string { return meter.Get().label }).Style(style.FontSize(fsBody), style.SingleLine(true),
			style.TextColor(func() style.Color { return meter.Get().color })).Unselectable()
	})
	uikit.Tooltip(btn, label)
	open := st.ContextOpen.signal()
	btn.OnClick(func() {
		show := !open.Peek()
		st.ContextOpen.Set(show)
		if show && !st.FooterLoaded && !st.FooterBusy {
			a.refreshSessionFooter(t)
		}
	})
	ui.PopoverBase(btn, open, func(panel ui.Element) {
		uikit.MenuPanel(panel, uikit.MenuOptions{Width: 300, MaxHeight: contextBreakdownHeight + 120, MaxHeightPercent: 85})
		panel.Style(style.Direction(style.Vertical), uikit.PopupTransition()).Label(locales.Text("上下文占用明细"))
		ui.Text(locales.Text("上下文构成")).Style(style.FontSize(fsSection), style.FontWeight(style.Bold), style.Padding(gapInline, padCard))
		scroll := ui.NewScrollState()
		// Footer refreshes replace the data, not the trigger or the open panel.
		ui.DynamicOn(footer.Get, func(uint64) {
			if !st.FooterLoaded {
				busyRow(locales.Text("正在加载…"), a.secondaryInk())
				return
			}
			a.contextUsageDetails(t, scroll)
		})
	}, ui.Placement{Side: ui.SideTop, Align: style.End, Offset: 6})
}

func (a *desktop) contextUsageDetails(t *conversation, scroll *ui.ScrollState) {
	st := t.uiState()
	b := st.Breakdown
	// Keep actions outside the bounded scroll for the breakdown.
	ui.ScrollView().TrackScroll(scroll).Style(style.MaxHeight(contextBreakdownHeight)).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(4, 10), style.Gap(gapInline)).Children(func() {
			// The prompt's own sections are detail, and the message kinds below are
			// the rows that actually grow, so the sections start folded behind the
			// total they add up to.
			ui.Column().Key("context-prompt-group").Style(style.Width(style.Fill)).Children(func() {
				promptOpen := ui.NewSignal(st.PromptPartsOpen)
				contextPartFold("system-prompt", locales.Text("预加载上下文"), b.SystemPrompt, promptOpen, func(open bool) { st.PromptPartsOpen = open }, a.secondaryInk())
				uikit.Reveal(promptOpen, func() {

					ui.Column().Style(style.Width(style.Fill), style.Gap(gapInline)).Style(style.Padding(gapInline, 0, 0)).Children(func() {
						for _, part := range b.SystemPromptParts {
							if part.Tokens > 0 {
								contextPart("  · "+locales.Text(part.Label), part.Tokens, a.secondaryInk())
							}
						}
					})
				}).Key("context-prompt-parts")

			})
			a.contextToolSchemas(st)
			contextPart(locales.Text("MCP 工具池"), b.MCPCatalog, a.secondaryInk())
			a.contextWorkspaceHandoff(st)
			contextPart(locales.Text("用户提问"), b.UserMessages, a.secondaryInk())
			contextPart(locales.Text("AI 回复"), b.AssistantMsgs, a.secondaryInk())
			a.contextToolUsage(st)
			if b.Reasoning > 0 {
				contextPart(locales.Text("思考内容"), b.Reasoning, a.secondaryInk())
			}

			ui.Textf(locales.Text("累计输入 %s / 输出 %s"), tokenUnits(st.Usage.InputTokens), tokenUnits(st.Usage.OutputTokens)).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()))
		})
	})
	divider()

	ui.Column().Style(style.Width(style.Fill), style.NoShrink(true), style.Gap(gapField)).Style(style.Padding(4, 10, 6)).Children(func() {
		// Two rows of two buttons.
		ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Gap(gapField)).Children(func() {
			contextCompactButton("context-compact", locales.Text("压缩上下文"), true, t.Busy || st.CompactBusy, locales.Text("压缩对话上下文，用摘要替换历史消息"), func() {
				st.ContextOpen.Set(false)
				a.compact(t, false)
			}, a.secondaryInk())
			contextCompactButton("context-fast-compact", locales.Text("压缩上下文(快速)"), true, t.Busy || st.CompactBusy, locales.Text("保留最近一轮完整任务，旧工具只留目的与结果元信息，移除旧推理，不调用模型"), func() {
				st.ContextOpen.Set(false)
				a.compact(t, true)
			}, a.secondaryInk())
		})
		ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Gap(gapField)).Children(func() {
			contextCompactButton("context-lessons", locales.Text("压缩教训"), false, t.Busy, locales.Text("压缩并总结项目经验教训"), func() {
				st.ContextOpen.Set(false)
				a.send(t, locales.Text("请精简 LESSONS.md 索引，按需合并 .ally/lessons/ 中重复的教训正文。"))
			}, a.secondaryInk())
			contextCompactButton("context-graph", locales.Text("更新图谱"), false, t.Busy, locales.Text("更新 CODEGRAPH.md 导航"), func() {
				st.ContextOpen.Set(false)
				a.send(t, locales.Text("请更新 CODEGRAPH.md，让导航与当前代码一致。"))
			}, a.secondaryInk())
		})
	})
}

func contextCompactButton(key, label string, primary, disabled bool, tip string, action func(), ink ...style.Color) {
	// 对齐 main 的 .context-compact-btn：透明底 + 1px 边框，字号 12，前两个主操作走
	// 主题高亮色；圆角与边框透明度跟其它按钮同一套 token。

	if disabled {
		tip += "\n" + locales.Text("请等待当前任务完成")
	}
	b := uikit.Tooltip(ui.ButtonBase().Key(key).Style(style.Grow(1), style.Basis(0), style.MinWidth(0), style.Height(28), style.Padding(2, 4), style.Radius(radiusControl), style.BorderWidth(1), style.BorderColor(surfaceBorder()), style.Align(style.Center), style.Justify(style.Center)).Label(label), tip).Style(style.Cursor(style.CursorPointer)).Disabled(disabled)
	color := uikit.SecondaryInk(ink)
	if primary {
		color = style.Palette.Accent
	}
	fill := style.Transparent
	if disabled {
		b.Style(ui.LiveOpacity(0.45))
	} else {
		b.Style(style.Hover(style.Background(style.Palette.SurfaceHover), style.TextColor(style.Palette.Text)))
	}
	b.Style(style.Background(fill), style.TextColor(color))
	b.OnClick(func() {
		if disabled {
			return
		}
		action()
	})
	b.Children(func() {
		ui.Text(label).Style(style.FontSize(fsTiny), style.TextColor(color), style.SingleLine(true), style.MinWidth(0), style.TextAlign(style.Center))
	})
}

func contextPart(name string, tokens int, ink ...style.Color) {
	ui.Row().Style(style.Width(style.Fill)).Children(func() {
		ui.Text(name).Style(style.FontSize(fsSmall), style.TextColor(uikit.SecondaryInk(ink)))
		ui.Spacer()
		ui.Text(tokenUnits(tokens)).Style(style.FontSize(fsSmall))
	})
}

// contextPartFold is a breakdown row whose sections fold away: the total stays on
// the parent line, so a closed group hides detail and no number. It follows the
// model menu's group row — a keyed ButtonBase whose chevron sits at the trailing
// edge, after the value — and the chevron is chosen per state instead of rotated,
// so both keep the same optical weight. The chevron's gutter is what the row's own
// number gives up, which is why only this line sits short of the column below it.
func contextPartFold(key, name string, tokens int, open *ui.Signal[bool], changed func(bool), ink ...style.Color) {
	// The 1px of vertical padding is the hover band: without it the fill hugs the
	// glyphs. Horizontal padding stays 0 so the name keeps the column's left edge.
	row := ui.ButtonBase().Key(key).Style(style.Width(style.Fill), style.Padding(1, 0), style.Radius(radiusSmall), style.Justify(style.Start), style.Cursor(style.CursorPointer)).Label(name)
	row.Style(style.Background(style.Transparent), style.Hover(style.Background(style.Palette.SurfaceHover))).OnClick(func() { open.Set(!open.Peek()); changed(open.Peek()) })
	mut := uikit.SecondaryInk(ink)
	row.Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(gapInline), style.Align(style.Center)).Children(func() {
			ui.Text(name).Style(style.FontSize(fsSmall), style.TextColor(mut), style.SingleLine(true))
			ui.Spacer()
			ui.Text(tokenUnits(tokens)).Style(style.FontSize(fsSmall))
			iconGlyph("chevron", sizeCaretInline).Style(style.TextColor(mut), style.NoShrink(true), style.Rotate(func() float32 {
				if open.Get() {
					return 90
				}
				return 0
			}))
		})
	})
}

func (a *desktop) compact(t *conversation, fast bool) {
	st := t.uiState()
	if a.closing || t.Busy || st.CompactBusy || st.compactResultWait || t.deletingHistory || a.sessionDeleting[t.ID] {
		return
	}
	st.CompactBusy, st.compactResultWait = true, true
	a.refreshNativeTray()
	st.CompactThinking = 0
	// The summarising model is the Tab's, exactly as a chat request would use it:
	// the backend cannot read Tab state, and a session restored from disk has no
	// frozen model of its own yet.
	cfg := a.config
	if fast {
		st.CompactNote = locales.Text("正在整理旧工具记录与推理，保留最近一轮完整任务…")
	} else {
		st.CompactNote = locales.Text("正在压缩对话上下文…")
		if resolved, ok := a.chatConfig(t); ok {
			cfg = resolved
		}
	}
	t.publishActivity()
	sid := t.ID
	go func() {
		var result map[string]any
		var err error
		if fast {
			result, err = a.core.FastCompactSession(sid)
		} else {
			result, err = a.core.CompactSession(sid, "", cfg)
		}
		a.win.Update(func() {
			if err != nil {
				st.CompactBusy, st.compactResultWait = false, false
				a.refreshNativeTray()
				st.CompactThinking = 0
				st.CompactNote = ""
				t.publishActivity()
				a.notify(locales.Text("压缩失败：") + err.Error())
				a.refreshSessionFooter(t)
				return
			}
			a.finishCompact(t, result, fast)
		})
	}()
}

// finishCompact applies the backend's rewrite to the transcript and reports it.
// Both tiers end here, so the toast and the context footer never disagree with
// what the history now contains.
func (a *desktop) finishCompact(t *conversation, result map[string]any, fast bool) {
	defer a.refreshNativeTray()
	st := t.uiState()
	st.CompactBusy, st.compactResultWait = false, false
	st.CompactThinking = 0
	st.CompactNote = ""
	defer t.publishActivity()
	if fast && !boolOf(result, "changed") {
		dropCompactPreview(t)
		a.notify(fastCompactNoop(result))
	} else {
		a.applyCompactionResult(t, result)
		a.notify(compactionToast(result))
	}
	// A compaction replaces the transcript: open it on what it left.
	followLatest(t)
	a.persist(t)
	a.refreshSessionFooter(t)
}

// composerSendRow carries the transient run hints under the input. The send
// button itself lives next to the input so it stays anchored to the cursor.
func (a *desktop) composerSendRow(t *conversation) {
	ui.Row().Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {
		ui.Spacer()

		if t.AttachmentLoading {
			ui.Spinner().Style(style.Width(13), style.Height(13))
			muted(locales.Text("正在处理附件…"), fsTiny, a.secondaryInk())
		}
	})
}

func navigateInputHistory(t *conversation, draft string, up bool) (string, bool) {
	st := t.uiState()
	history := inputHistory(t)
	if st.HistoryIndex >= len(history) {
		st.HistoryIndex = -1 // History can shrink while a recalled draft is still open.
	}
	if len(history) == 0 {
		return draft, false
	}
	if up {
		if st.HistoryIndex < 0 {
			if strings.TrimSpace(draft) != "" {
				return draft, false
			}
			st.HistoryDraft = draft
			st.HistoryIndex = len(history)
		}
		if st.HistoryIndex > 0 {
			st.HistoryIndex--
		}
		return history[st.HistoryIndex], true
	}
	if st.HistoryIndex < 0 {
		return draft, false
	}
	st.HistoryIndex++
	if st.HistoryIndex >= len(history) {
		st.HistoryIndex = -1
		return st.HistoryDraft, true
	}
	return history[st.HistoryIndex], true
}

func inputHistory(t *conversation) []string {
	history := append([]string(nil), t.uiState().WorkspaceHistory...)
	for _, m := range t.Messages {
		if str(m, "role") == "user" {
			if text := str(m, "content"); strings.TrimSpace(text) != "" {
				history = append(history, text)
			}
		}
	}
	var unique []string
	seen := map[string]bool{}
	for n := len(history) - 1; n >= 0; n-- {
		if !seen[history[n]] {
			unique = append(unique, history[n])
			seen[history[n]] = true
		}
	}
	for i, j := 0, len(unique)-1; i < j; i, j = i+1, j-1 {
		unique[i], unique[j] = unique[j], unique[i]
	}
	return unique
}

func (a *desktop) focusValue() *ui.Signal[string] {
	if a.focus == nil {
		a.focus = ui.NewSignal("")
	}
	return a.focus
}

func (t *conversation) draftValue() *ui.Signal[string] {
	st := t.uiState()
	if st.DraftValue == nil {
		st.DraftValue = ui.NewSignal(t.Draft)
	}
	return st.DraftValue
}

func (t *conversation) setDraft(text string) {
	t.Draft = text
	if t.UI != nil && t.UI.DraftValue != nil {
		t.UI.DraftValue.Set(text)
	}
}

// This small snapshot is independent of the transcript and native text edit.
type chatActivity struct {
	busy, waitingChildren, parentInterrupted, compact, attachmentLoading bool
	retry                                                                *retryInfo
	compactNote                                                          string
	thinkingTokens, compactTokens, attachments                           int
}

func (s chatActivity) showStatus() bool {
	return (s.busy && (!s.waitingChildren || s.parentInterrupted)) || s.compact || s.retry != nil
}

func (t *conversation) activitySnapshot() chatActivity {
	st := t.uiState()
	return chatActivity{
		busy: t.Busy, waitingChildren: st.WaitingChildren, parentInterrupted: st.ParentInterrupted, compact: st.CompactBusy,
		attachmentLoading: t.AttachmentLoading, retry: st.Retry, compactNote: st.CompactNote,
		thinkingTokens: (st.ThinkingBytes + 3) / 4, compactTokens: compactThinkingTokens(st), attachments: len(t.PendingAttachments),
	}
}

func (t *conversation) activityValue() *ui.Signal[chatActivity] {
	st := t.uiState()
	if st.activity == nil {
		st.activity = ui.NewSignal(t.activitySnapshot())
	}
	return st.activity
}

func (t *conversation) publishActivity() {
	if t != nil && t.UI != nil && t.UI.activity != nil {
		t.UI.activity.Set(t.activitySnapshot())
	}
}

func (t *conversation) footerValue() *ui.Signal[uint64] {
	st := t.uiState()
	if st.footer == nil {
		st.footer = ui.NewSignal(uint64(0))
	}
	return st.footer
}

func (t *conversation) publishFooter() {
	if t != nil && t.UI != nil && t.UI.footer != nil {
		t.UI.footer.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (t *conversation) pickerValue() *ui.Signal[uint64] {
	st := t.uiState()
	if st.pickers == nil {
		st.pickers = ui.NewSignal(uint64(0))
	}
	return st.pickers
}

func (a *desktop) publishComposerPickers(t *conversation) {
	st := t.uiState()

	if st.pickers != nil && (st.CmdOpen.Peek() || st.Mention.Open.Peek() || st.SessionsOpen.Peek()) {
		st.pickers.Update(func(n uint64) uint64 { return n + 1 })
	}
}

func (st *chatUI) moveDraftCaret(at int) {
	st.DraftCaret, st.RestoreCaret = at, true
	if st.caretChange != nil {
		st.caretChange.Update(func(v uint64) uint64 { return v + 1 })
	}
}
