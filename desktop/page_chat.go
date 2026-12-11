// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/chatview"
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// chatMessages is the conversation viewport: history, welcome card, plan
// panel and the floating jump-to-bottom controls.
func (a *desktop) chatMessages(t *conversation, _ float32) {
	st := t.uiState()
	feed := t.chatTimeline()
	ui.Column().Key(t.ID+"-chat-viewport").Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
		ui.Show(st.Search.Open.Get, func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(chatMaxWidth), style.AlignSelf(style.Center), style.NoShrink(true), style.Padding(0, 20, 8)).Children(func() { a.chatSearchBar(t) })
		})
		list := feed.Mount(func(row chatRow, _ ui.ListRow) { a.chatRowView(t, row) })
		list.Key(t.ID + "-messages").Label(locales.Text("聊天滚动区域"))
		list.Style(style.Grow(1), style.MinHeight(0), style.Width(style.Fill), style.Padding(18, 20, 14), style.Gap(10))
		if st.PendingPrompt {
			if row := t.rowOfMessage(st.PendingPromptIdx); row >= 0 {
				list.HoldPlace()
				list.ScrollTo(row, style.Start)
				st.PendingPrompt = false
			}
		}
		ui.Show(func() bool { return !list.AtEnd() }, func() {
			ui.Column().Style(style.Position(style.Absolute), style.Right(18), style.Bottom(12), style.Gap(gapTight)).Children(func() {
				iconAction("chat-jump-up", locales.Text("跳到上一条提问"), "arrowup", 28, func() { a.jumpToPreviousPrompt(t) })
				iconAction("chat-jump-down", locales.Text("回到最新"), "arrowdown", 28, feed.FollowLatest)
			})
		})
		if st.plan == nil {
			st.plan = ui.NewSignal(int64(0))
		}
		ui.DynamicOn(st.plan.Get, func(int64) {
			if len(a.plans[t.ID]) > 0 {
				ui.Column().Style(style.Width(style.Fill), style.MaxWidth(chatMaxWidth), style.AlignSelf(style.Center), style.NoShrink(true), style.Padding(0, 20)).Children(func() { a.planPanel(t) })
			}
		})
	})
}

// jumpToPreviousPrompt uses the collection's visible range and the existing
// ordered prompt index. It doesn't keep a handle for each historical prompt.
func (a *desktop) jumpToPreviousPrompt(t *conversation) {
	list := t.mountedChatList()
	if list == nil {
		return
	}
	first, _ := list.Visible()
	rows := t.chatRows()
	if first < 0 || first >= len(rows) {
		return
	}
	prompts := t.cachedTranscriptRows().users
	i, _ := slices.BinarySearch(prompts, rows[first].message)
	if i > 0 {
		list.ScrollTo(t.rowOfMessage(prompts[i-1]), style.Start)
	}
}

// chatRowView draws one row of the transcript list: the welcome card, or a
// message with the statistics of the round it ends. The list spaces, scrolls
// and recycles the rows, so a row is only capped and centred like the composer.
func (a *desktop) chatRowView(t *conversation, row chatRow) {
	st := t.uiState()
	ui.OnCleanup(func() {
		if row.epoch != t.historyEpoch || row.message == askRow {
			return
		}
		if row.message == welcomeRow {
			a.welcomeMCP.Set(false)
			a.welcomeSkills.Set(false)
			a.welcomeTools.Set(false)
			return
		}
		delete(t.MD, row.message)
		st.Search.releaseRow(row.message)
		if len(st.CommandDetails) > 0 {
			t.releaseCommandDetailsForRow(row.message)
		}
	})
	ui.Column().Style(style.Width(style.Fill), style.MaxWidth(chatContentMaxWidth), style.AlignSelf(style.Center)).Children(func() {
		if row.message == welcomeRow {
			a.welcomeView(t)
			return
		}
		if row.message == askRow {
			a.askRowView(t)
			return
		}
		render := func() {
			if row.epoch == t.historyEpoch && row.message >= 0 && row.message < len(t.Messages) {
				a.messageRow(t, row.message, t.cachedTranscriptRows())
			}
		}
		if row.message < len(t.Messages) {
			m := t.Messages[row.message]
			if isToolRecord(m) || str(m, "role") == "subagent" || str(m, "role") == "user" {
				st.Timeline.Fragment(row, render)
				return
			}
		}
		render()
	})
}

func (a *desktop) messageRow(t *conversation, i int, rows *transcriptRows) {
	m := t.Messages[i]
	kind := rows.kindAt(i)
	if kind == rowSkipped {
		// Nothing draws here: rowKindAt decided it, and the container stays
		// unbuilt because an empty one still costs the column its gap.
		a.roundStatsIfAny(t, i, nil)
		return
	}
	role := str(m, "role")
	row := ui.Column().Key(t.transcriptKey("message", i)).Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(10))
	showStats := hoverOrFocus(row)
	row.Children(func() {
		switch kind {
		case rowReadGroup, rowCommandGroup:
			a.toolActivityGroupCard(t, i)
		case rowSSHCommandGroup:
			a.sshCommandTree(t, i, rows)
		default:
			a.messageBody(t, i, m, role)
		}
		a.roundStatsIfAny(t, i, showStats)
	})
}

// messageBody draws the message itself; its row, grouping and statistics belong
// to messageRow. Precedence is by role first, exactly as the transcript always
// resolved it: a tool record only draws as a card when no role claims it.
func (a *desktop) messageBody(t *conversation, i int, m map[string]any, role string) {
	switch role {
	case "user":
		a.userMessage(t, i, m)
	case "assistant":
		if _, ok := m["welcome"]; ok {
			a.welcomeView(t)
			return
		}
		a.assistantMessage(t, i, m)
	case "notice":
		tone := str(m, "tone")
		if tone == "" {
			tone = "warn"
		}
		notice(tone, str(m, "content"), a.secondaryInk())
	case "subagent":
		a.subagentRow(t, i, m, "")
	default:
		if isToolRecord(m) {
			a.toolCard(t, i, m)
			return
		}
		if content := str(m, "content"); content != "" {
			markdown.View(content, a.markdownOptions(t, i)).Style(style.Width(style.Fill))
		}
	}
}

func (a *desktop) markdownOptions(t *conversation, i int) *markdown.Options {
	options := a.readingMarkdownOptions(t.transcriptKey("preview", i))
	a.configureReadingMarkdown(options)
	if t.MD == nil {
		t.MD = map[int]*markdown.Options{}
	}
	t.MD[i] = options
	if t.uiState().Search.Open.Peek() && a.chatSearchMessageMatch(t, i) {
		s := &t.uiState().Search
		anchor := ui.NewSignal("")
		if s.linkAnchors == nil {
			s.linkAnchors = make(map[int]*ui.Signal[string])
		}
		s.linkAnchors[i] = anchor
		ui.OnCleanup(func() {
			if s.linkAnchors[i] == anchor {
				delete(s.linkAnchors, i)
			}
		})
		options.Anchor = anchor.Get
		options.Block = a.chatSearchBlock(t, i)
		options.CodeBlock = a.chatSearchCodeHook(t, i, nil)
	}
	return options
}

func (a *desktop) userMessage(t *conversation, i int, m map[string]any) {
	c := ui.Current()
	content := str(m, "content")
	p := a.currentPalette()

	services := c
	message := ui.Column().Key(t.transcriptKey("user-bubble", i)).Label(locales.Text("用户消息区域")).Style(style.AlignSelf(style.End), style.Align(style.End), style.MaxWidth(style.Percent(85)), style.MinWidth(0), style.Gap(gapTight))
	message.Children(func() {
		background := p.accent.Alpha(0.10)
		if p.dark {
			background = userBubbleDark
		}

		ui.Column().Key("bubble").Label(locales.Text("用户消息")).Selectable().CopyData(markdown.CopyData).Style(style.MinWidth(0), style.MaxWidth(style.Percent(100)), style.Padding(10, 16), style.Radius(16), style.Background(background)).Children(func() {
			ui.Column().Style(style.MinWidth(0), style.Gap(gapInline)).Children(func() {

				if str(m, "skill") != "" || str(m, "skillArgs") != "" {
					ui.Row().Style(style.Align(style.Center), style.Gap(gapInline)).Children(func() {
						if skill := str(m, "skill"); skill != "" {
							accentChip("/" + skill)
						}
						if args := str(m, "skillArgs"); args != "" && args != content {

							ui.Text(args).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()))
						}
					})
				}
				a.collapsiblePrompt(t, i, content)
				a.messageAttachments(t, m)
			})
		})
		// Keep the action row in the hover area and reserve its space so moving
		// from the bubble to a button neither hides it nor shifts the transcript.

		show := hoverOrFocus(message)
		opacity := func() float32 {
			if show() {
				return 1
			}
			return 0
		}
		actions := ui.Row().Key("actions").Label(locales.Text("用户消息操作")).Style(style.Height(26), style.Gap(gapTight), style.NoShrink(true))
		// IgnoreInput keeps an unseen button out of the pointer's way while a
		// screen reader can still reach it, which Disabled takes away.
		uikit.HoverFade(actions, opacity).Children(func() {
			mutedIconAction("copy", locales.Text("复制提问"), "copy", 26, func() {
				services.WriteClipboard(content)
			}).IgnoreInput(func() bool { return !show() }).Style(style.NoShrink(true))
			dangerIconAction("delete", locales.Text("删除该提问及之后"), "trash", 26, func() {
				a.requestDeleteUserMessage(t, i)
			}).IgnoreInput(func() bool { return !show() }).Disabled(t.Busy).Style(style.NoShrink(true))
		})
	})
}

// collapsiblePrompt keeps very long questions readable: the first lines show,
// the rest expands on demand.
func (a *desktop) collapsiblePrompt(t *conversation, i int, content string) {
	v := ui.Column().Key(t.transcriptKey("prompt", i)).Style(style.Gap(gapInline))
	// The counts and the collapsed preview change only with the content, so a
	// pasted log is cut, split and joined once per message instead of on every
	// frame the bubble is visible.
	counts := new(promptCounts).get(content)
	lines, runes, long := counts.lines, counts.runes, counts.long
	st := t.uiState()
	shown := content
	if long && !st.PromptOpen[i] {
		shown = counts.head
	}
	v.Children(func() {
		// Share selection with the bubble instead of installing a separate
		// Markdown selection scope.
		options := a.markdownOptions(t, i)
		options.ShareSelection = true
		markdown.View(shown, options).Style(style.Width(style.Fill))
		if long {
			labelText := fmt.Sprintf(locales.Text("展开完整提问（%d 行，%d 字）"), lines, runes)
			if st.PromptOpen[i] {
				labelText = locales.Text("收起提问")
			}
			button(nil, labelText, btnSecondary, false, "chat").Style(style.AlignSelf(style.Start)).OnClick(func() {
				st.PromptOpen[i] = !st.PromptOpen[i]
				st.Timeline.Refresh(t.chatRowAt(i))
				a.holdTranscriptPlace()
			})
		}
	})
}

// promptCounts is how long a question reads: its lines, its runes and the
// preview it collapses to. All three follow the content, so they are derived
// once and kept beside the prompt until that content changes.
type promptCounts struct {
	content string
	lines   int
	runes   int
	head    string
	long    bool
	ready   bool
}

func (p *promptCounts) get(content string) promptCounts {
	if !p.ready || p.content != content {
		lines := strings.Count(content, "\n") + 1
		runes := utf8.RuneCountInString(content)
		// Cutting walks rune boundaries instead of converting the whole prompt.
		head, truncated := cutRunes(content, 400)
		long := truncated || lines > 6
		if long {
			if truncated {
				head += "…"
			}
			if ls := strings.Split(head, "\n"); len(ls) > 6 {
				head = strings.Join(ls[:6], "\n") + "\n…"
			}
		}
		p.content, p.lines, p.runes, p.head, p.long, p.ready = content, lines, runes, head, long, true
	}
	return *p
}

// Display deltas as they arrive; pacing each word requests extra frames
// even when the layout and input have nothing else to do.
var transcriptStreamReveal = markdown.Reveal{Unit: markdown.AtOnce}

func (a *desktop) assistantMessage(t *conversation, i int, m map[string]any) {
	_, conclusions, collapsed := backend.TrimmedTurnBlock(rawDisplayContent(m))
	content := messageDisplayContent(m)
	attachmentCount := messageAttachmentCount(m)
	if content == "" && attachmentCount == 0 && !collapsed {
		return
	}
	if attachmentCount > 0 {
		a.messageAttachments(t, m)
	}
	if content == "" {
		a.trimmedTurnRow(t, i, conclusions)
		return
	}
	isError := m["error"] != nil
	if isError {
		if userCancelledMessage(m) {
			cancelledResult(a.secondaryInk())
			return
		}
		notice("error", content, a.secondaryInk())
		return
	}
	st := t.uiState()
	var source *ui.Signal[chatview.Body]
	if st.Stream != nil && st.Stream.row == i && st.Timeline != nil {
		source = st.Timeline.Stream(t.chatRowAt(i), chatview.Body{Markdown: content})
	}
	ui.DynamicOn(func() uint64 { return st.Search.messageRevision(i) }, func(uint64) {
		options := a.markdownOptions(t, i)
		if source != nil {
			options.Reveal = &transcriptStreamReveal
			markdown.Stream(func() string { return source.Get().Markdown }, func() bool { return source.Get().Done }, options).
				Style(style.Width(style.Fill)).Key(t.transcriptKey("md", i))
		} else {
			markdown.View(content, options).Style(style.Width(style.Fill)).Key(t.transcriptKey("md", i))
		}
	})
	if collapsed {
		a.trimmedTurnRow(t, i, conclusions)
	}
	if suggestions, ok := m["suggestions"].([]any); ok && len(suggestions) > 0 {
		ui.Row().Style(style.Gap(gapInline), style.Wrap(true)).Children(func() {
			for _, s := range suggestions {
				text := fmt.Sprint(s)

				suggestionButton(short(text, 40), a.secondaryInk()).OnClick(func() {
					a.send(t, text)
				})
			}
		})
	}
}

// trimmedTurnRow draws what micro_compact left of a collapsed turn: one muted
// line where the tool calls sat, with the conclusions in a tooltip. The calls
// themselves are gone from the history, so without this row the transcript
// would show nothing at all about the work that turn did.
func (a *desktop) trimmedTurnRow(t *conversation, i int, conclusions []string) {
	ui.Row().Key(t.transcriptKey("trimmed-turn", i)).Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(gapInline), style.Align(style.Center)).Children(func() {
		ui.Text(fmt.Sprintf(locales.Text("已清理 %d 条工具调用"), len(conclusions))).
			Style(style.FontSize(fsTool), style.TextColor(a.secondaryInk()), style.NoShrink(true))
		if len(conclusions) == 0 {
			return
		}
		detail := strings.Join(conclusions, "\n")
		uikit.Tooltip(
			ui.Text(short(conclusions[0], 120)).Style(style.FontSize(fsTool), style.TextColor(a.secondaryInk()), style.SingleLine(true), style.MinWidth(0), style.Shrink(1)),
			detail,
		)
	})
}

func (a *desktop) roundStatsIfAny(t *conversation, i int, show func() bool) {
	st := t.uiState()
	type footer struct {
		index int
		stat  *roundStat
	}
	ui.DynamicOn(func() footer {
		st.roundPlacement.Get()
		if idx, ok := st.RoundAt[i]; ok {
			return footer{index: idx, stat: st.Round[idx]}
		}
		return footer{}
	}, func(f footer) {
		if f.stat != nil {
			a.roundStatsRow(t, f.index, f.stat, show)
		}
	})
}

func (a *desktop) roundStatsRow(t *conversation, i int, stat *roundStat, show func() bool) {
	c := ui.Current()
	modelSeconds := float64(stat.ModelDurationMS) / 1000
	row := ui.Row().Key(t.transcriptKey("round-stats", i)).Style(style.Width(style.Fill), style.Height(heightRow+2), style.Gap(gapInline+1), style.Align(style.Center))
	// Fade in without changing the message's height or removing the anchor
	// when the pointer leaves the message for an open menu.
	if show == nil {
		show = hoverOrFocus(row)
	}
	uikit.HoverFade(row, func() float32 {
		if show() {
			return 1
		}
		return 0
	})
	row.Children(func() {

		uikit.Tooltip(ui.Text(fmtDur(stat.DurationMS)).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk())), locales.Text("本轮耗时"))

		if hit := stat.CacheHit + stat.CacheMiss; hit > 0 {

			uikit.Tooltip(ui.Textf("cache %.1f%%", float64(stat.CacheHit)*100/float64(hit)).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk())), fmt.Sprintf("cache hit %d / miss %d", stat.CacheHit, stat.CacheMiss))
		}

		if stat.InputTokens > 0 || stat.OutputTokens > 0 {

			uikit.Tooltip(ui.Textf("↑%s ↓%s", fmtK(stat.InputTokens), fmtK(stat.OutputTokens)).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk())), fmt.Sprintf("input %d / output %d tokens", stat.InputTokens, stat.OutputTokens))
		}

		if modelSeconds > 0 && stat.OutputTokens > 0 {

			uikit.Tooltip(ui.Textf("%d token/s", int(float64(stat.OutputTokens)/modelSeconds)).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk())), locales.Text("累计模型请求耗时内的平均输出速度，包含首 token 等待，不含工具执行时间"))
		}

		services := c
		iconMenu(t.roundKey("export", i), locales.Text("导出"), "download", 22, 180, func(m *ui.MenuParts) {
			uikit.MenuItem(m, "answer", locales.Text("导出回答"), uikit.MenuItemOptions{}, a.secondaryInk()).OnClick(func() {
				a.exportText("ally-response.md", messageDisplayContent(t.Messages[i]))
			})
			uikit.MenuItem(m, "session", locales.Text("导出会话"), uikit.MenuItemOptions{}, a.secondaryInk()).OnClick(func() {
				a.exportText("ally-session.md", sessionMarkdown(t))
			})
			uikit.MenuItem(m, "context", locales.Text("导出上下文"), uikit.MenuItemOptions{}, a.secondaryInk()).OnClick(func() {
				a.exportContext(t)
			})
		}, a.secondaryInk())
		mutedIconAction(t.roundKey("copy-summary", i), locales.Text("复制总结"), "copy", 22, func() {
			services.WriteClipboard(messageDisplayContent(t.Messages[i]))
			c.Toast(locales.Text("已复制最终总结"))
		})
		iconMenu(t.roundKey("quick", i), locales.Text("快捷消息"), "list", 22, 180, func(m *ui.MenuParts) {
			for _, item := range quickMessages {
				item := item
				uikit.MenuItem(m, item.label, locales.Text(item.label), uikit.MenuItemOptions{}, a.secondaryInk()).OnClick(func() {
					a.send(t, locales.Text(item.prompt))
				})
			}
		}, a.secondaryInk())
		mutedIconAction(t.roundKey("document-conclusions", i), locales.Text("记录项目结论"), "book", 22, func() {
			a.send(t, locales.Text(projectConclusionsPrompt))
		})
	})
}

var quickMessages = []struct{ label, prompt string }{
	{"继续", "继续"},
	{"说人话", "请说人话：去掉套话和术语，直接讲结论和原因。"},
	{"提交并推送", "请检查改动并提交，然后推送到远端。"},
	{"代码审查", "请审查当前工作区最近的改动，指出真实缺陷与回归风险。"},
	{"保持代码整洁", "请把这轮改动收拾整洁：删掉调试残留、死代码和多余注释，统一命名与结构，不要顺手改无关代码。"},
	{"记录教训", "请总结这一轮中值得复用的教训，维护 LESSONS.md 索引和 .ally/lessons/ 中对应的正文。"},
	{"记录项目结论", projectConclusionsPrompt},
}

const projectConclusionsPrompt = "请回顾本轮对话，筛选重大或具有长期参考价值的已确认结论，例如部署环境和方式、测试方式、联调手段、今日主干测试任务。先查看项目现有文档和组织方式，将适用内容补充到合适的项目文档中；必要时新建文档，并在合适的现有入口添加指向具体文档或章节的引用，方便以后查找。区分长期有效的信息与有日期的阶段性任务，不要把猜测写成事实，不要记录凭据或其他秘密。若没有值得记录的内容，请说明，无需创建文档。完成后列出更新的文件及引用位置。"

const projectMemoryPrompt = "请把这次对话里值得长期记住的项目事实、约定与踩坑写进项目记忆（~/.ally_agent/memories/project-knowledge/），只写可复用的事实。"

func (a *desktop) exportText(name, content string) {
	a.job(func() error {
		path, err := a.core.ExportTextFile(name, content, "Markdown", "*.md")
		if err == nil && path != "" {
			a.win.Update(func() { a.notify(locales.Text("已导出：") + path) })
		}
		return err
	})
}

// exportContext saves the context array a request would send, so the model's
// view (system prompt, tool results, reasoning) can be inspected as JSON.
func (a *desktop) exportContext(t *conversation) {
	cfg, _ := a.chatConfig(t)
	// The export never carries credentials into a message, and the file is
	// meant to be shareable, so leave them out of what the backend sees.
	cfg.APIKey, cfg.APIKeys = "", nil
	a.job(func() error {
		content, err := a.core.ExportSessionContext(t.ID, cfg)
		if err != nil {
			return err
		}
		path, err := a.core.ExportTextFile("ally-context.json", content, "JSON", "*.json")
		if err == nil && path != "" {
			a.win.Update(func() { a.notify(locales.Text("已导出：") + path) })
		}
		return err
	})
}

func sessionMarkdown(t *conversation) string {
	var b strings.Builder
	b.WriteString("# " + t.Title + "\n\n")
	for _, m := range t.Messages {
		role := str(m, "role")
		content := messageDisplayContent(m)
		if content == "" {
			continue
		}
		switch role {
		case "user":
			b.WriteString(locales.Text("## 你\n\n") + content + "\n\n")
		case "assistant":
			b.WriteString("## Ally\n\n" + content + "\n\n")
		}
	}
	return b.String()
}

func (a *desktop) requestDeleteUserMessage(t *conversation, index int) {
	defer a.touchUI("delete-prompt")
	if t == nil || t.Busy || t.deletingHistory || index < 0 || index >= len(t.Messages) || str(t.Messages[index], "role") != "user" {
		return
	}
	content := str(t.Messages[index], "content")
	ordinal := 0
	for i := 0; i < index && i < len(t.Messages); i++ {
		if str(t.Messages[i], "role") == "user" {
			ordinal++
		}
	}
	a.deletePrompt = &deletePromptState{
		Open:         openedSurface(),
		Conversation: t,
		MessageIndex: index,
		UserIndex:    ordinal,
		Content:      content,
	}
}

func (a *desktop) deleteUserMessageDialog() {
	d := a.deletePrompt
	if d == nil {
		return
	}
	// All dismissal paths release the conversation the confirmation targeted.
	defer func() {
		if !d.Open.Peek() && a.deletePrompt == d {
			a.deletePrompt = nil
		}
	}()
	if !d.Open.Peek() {
		return
	}
	a.modalCard(&d.Open, widthModalSmall, func() {
		modalTitle(locales.Text("删除该提问及之后？"), "")

		ui.Text(locales.Text("将删除此提问及之后的所有对话，并同步清理模型上下文。此操作不可恢复。")).
			Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()), style.LineHeight(1.5)).Selectable()
		modalActions(func() {
			flat(locales.Text("取消")).OnClick(func() { d.Open.Set(false) })
			dangerButton(locales.Text("删除")).OnClick(func() { a.confirmDeleteUserMessage(d) })
		})
	})
}

func (a *desktop) confirmDeleteUserMessage(d *deletePromptState) {
	if d == nil || !d.Open.Peek() {
		return
	}
	d.Open.Set(false)
	t := d.Conversation
	index := d.MessageIndex
	if t == nil || t.Busy || t.deletingHistory || a.sessionDeleting[t.ID] || (t.UI != nil && t.UI.CompactBusy) || index < 0 || index >= len(t.Messages) || str(t.Messages[index], "content") != d.Content {
		a.notify(locales.Text("对话已变化，请重新选择要删除的提问。"))
		return
	}
	t.deletingHistory = true
	request := backend.TruncateSessionHistoryRequest{SessionID: t.ID, UserMessageIndex: d.UserIndex, ExpectedContent: d.Content}
	previous, done := a.persistTail, make(chan struct{})
	a.persistTail = done
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		_, err := a.core.TruncateSessionHistory(request)
		a.win.Update(func() {
			if a.finishChatHistoryDeletion(t, index, err) {
				a.persist(t)
				a.refreshSessionFooter(t)
			}
		})
	}()
}

func (a *desktop) finishChatHistoryDeletion(t *conversation, index int, err error) bool {
	t.deletingHistory = false
	if err != nil {
		a.notifyError(err.Error())
		return false
	}
	if index > len(t.Messages) {
		return false
	}
	invalidateChatSearch(t)
	t.Messages = append([]map[string]any(nil), t.Messages[:index]...)
	resetTranscriptAfterDelete(t, index)
	return true
}

// resetTranscriptAfterDelete clears view state bound to the deleted tail.
// Round entries below the cut still describe the remaining messages, so only
// the removed indices are dropped; followLatest is required because deleting
// the first row of the visible page would otherwise leave VisibleStart past
// the shortened transcript and collapse the history window.
func resetTranscriptAfterDelete(t *conversation, index int) {
	t.historyEpoch++
	defer t.publishChatRows()
	t.resetTranscriptLookup()
	t.markHistory()
	releaseStaleStream(t)

	releaseCommandDetails(t)
	rounds := t.uiState().Round
	for k := range rounds {
		if k >= index {
			delete(rounds, k)
		}
	}
	followLatest(t)
}

// ---- Welcome -------------------------------------------------------------

func (a *desktop) welcomeView(t *conversation) {
	now := time.Now()
	greeting := locales.Text("上午好")
	switch {
	case now.Hour() < 6:
		greeting = locales.Text("夜深了")
	case now.Hour() < 12:
		greeting = locales.Text("上午好")
	case now.Hour() < 14:
		greeting = locales.Text("中午好")
	case now.Hour() < 18:
		greeting = locales.Text("下午好")
	default:
		greeting = locales.Text("晚上好")
	}

	ui.Column().Key("welcome").Style(style.Padding(36, 0, 12)).Style(style.Gap(gapPage)).Children(func() {
		ui.Row().Style(style.Gap(22), style.Align(style.Start)).Children(func() {
			ui.Column().Style(style.Width(170), style.Align(style.Center), style.Gap(gapSection)).Children(func() {
				img := ui.Column().Key("welcome-avatar").Style(style.Width(150), style.Height(150), style.Align(style.Center), style.Justify(style.Center)).Label(locales.Text("欢迎页头像"))
				img.Children(func() { a.avatarDrawing() })
				hint := locales.Text("点击头像：切换樱花特效")
				if !a.prefs.Pet.Enabled {
					hint = locales.Text("点击头像：摸摸头并切换樱花特效")
				}

				uikit.Tooltip(img.Style(style.Cursor(style.CursorPointer)), hint)
				img.OnClick(func() {
					a.togglePetals()
					if !a.prefs.Pet.Enabled {
						a.patAvatar(time.Now())
					}
				})

				ui.Text(a.versionLabel).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()))
			})
			ui.Column().Style(style.Grow(1), style.BorderWidth(1), style.BorderColor(surfaceBorder()), style.Radius(radiusCard)).Children(func() {
				a.viewRegion("welcome-summary", func() {
					rows := [][4]string{
						{locales.Text("工作区"), workspaceLabel(t.Workspace), "Bash", a.config.GitBashPath},
						{locales.Text("模型"), strings.ReplaceAll(t.Model, " / ", " · "), locales.Text("MCP 工具池"), a.mcpPoolLabel()},
						{locales.Text("技能"), fmt.Sprintf(locales.Text("%d 个可用"), len(a.enabledSkillNames())), locales.Text("内置工具"), fmt.Sprintf(locales.Text("%d 个可用"), a.builtinToolCount)},
					}
					if rows[0][3] == "" {
						rows[0][3] = locales.Text("自动检测")
					}

					for i, row := range rows {
						ui.Row().Key(fmt.Sprintf("welcome-row-%d", i)).Style(style.MinHeight(40), style.BorderColor(style.Palette.Border), style.Align(style.Center), style.BorderWidth(0, 0, 1, 0)).Children(func() {
							for j := 0; j < 2; j++ {
								labelWidth := float32(64)
								if j == 1 {
									labelWidth = 112
								}
								ui.Box().Style(style.Width(labelWidth), style.MinHeight(40), style.Padding(10, 8), style.BorderColor(style.Palette.Border), style.BorderWidth(0, 1, 0, 0)).Children(func() {
									ui.Text(row[j*2]).Style(style.FontSize(fsSmall), style.FontWeight(style.Bold))
								})
								value := row[j*2+1]
								cell := ui.Box().Style(style.MinHeight(40), style.Padding(10, 8), style.BorderColor(style.Palette.Border), style.Overflow(style.Clip), style.BorderWidth(0, 1, 0, 0))
								if j == 0 {

									cell.Style(style.Grow(1.4)).Style(style.Basis(0))
								} else {

									cell.Style(style.Grow(1)).Style(style.Basis(0))
								}
								var open *surfaceState
								switch {
								case i == 1 && j == 1:
									open = &a.welcomeMCP
								case i == 2 && j == 0:
									open = &a.welcomeSkills
								case i == 2 && j == 1:
									open = &a.welcomeTools
								}
								if open != nil {

									cell.Style(style.Cursor(style.CursorPointer))

									cell.OnClick(func() {
										next := !open.Peek()
										for _, other := range []*surfaceState{&a.welcomeMCP, &a.welcomeSkills, &a.welcomeTools} {
											if other != open {
												other.Set(false)
											}
										}
										open.Set(next)
									})
								}

								cell.Children(func() {
									e := uikit.Tooltip(ui.Text(value).Style(style.FontSize(fsSmall), style.SingleLine(true)), value)
									if i == 2 || (i == 1 && j == 1) {
										e.Style(style.TextColor(style.Palette.Accent))
									}
								})
								if open != nil {
									a.welcomePopover(t, cell, open, i, j)
								}
							}
						})
					}
				})
			})
		})
		ui.Textf(locales.Text("今天是 %d月%d日 %s，现在是 %02d:%02d。%s，我们把注意力放回眼前，先解决最重要的一件事。"),
			now.Month(), now.Day(), []string{locales.Text("周日"), locales.Text("周一"), locales.Text("周二"), locales.Text("周三"), locales.Text("周四"), locales.Text("周五"), locales.Text("周六")}[now.Weekday()], now.Hour(), now.Minute(), greeting).
			Style(style.FontSize(15), style.FontWeight(style.Bold), style.LineHeight(1.8))
	})
}

func (a *desktop) welcomePopover(t *conversation, anchor ui.Element, open *surfaceState, row, col int) {
	ui.Watch(anchor.InView(ui.InViewOptions{}).Get, func(in, prev bool) {
		if !in && prev {
			open.Set(false)
		}
	})
	a.popoverPanel(anchor, open, 320, func() {
		title := locales.Text("MCP 工具池")
		if row == 2 && col == 0 {
			title = locales.Text("可用技能")
		} else if row == 2 {
			title = locales.Text("内置工具")
		}
		ui.Text(title).Style(style.FontSize(fsSection), style.FontWeight(style.Bold), style.Padding(gapInline, padCard))
		ui.ScrollView().Style(style.MaxHeight(260)).Children(func() {
			ui.Column().Style(style.Gap(3), style.Padding(4, 10)).Children(func() {
				switch {
				case row == 1:
					a.mcpPoolTools()
				case col == 0:
					names := a.enabledSkillNames()
					if len(names) == 0 {
						fieldNote(locales.Text("当前没有可用技能"), a.secondaryInk())
					}

					for _, name := range names {
						ui.Text(name).Style(style.FontSize(fsSmall))
					}
				default:
					shown := false

					for _, tool := range a.toolInventory {
						if tool.Source != "built-in" {
							continue
						}
						shown = true
						suffix := ""
						if !tool.Enabled {
							suffix = locales.Text("（已停用）")
						}
						ui.Text(tool.Name + suffix).Style(style.FontSize(fsSmall))
					}
					if !shown {
						fieldNote(locales.Text("暂无工具"), a.secondaryInk())
					}
				}
			})
		})
		divider()
		label, page := locales.Text("管理 MCP 服务"), "mcp"
		if row == 2 && col == 0 {
			label, page = locales.Text("管理技能"), "skills"
		} else if row == 2 {
			label, page = locales.Text("管理内置工具"), "settings"
		}
		popoverItem(fmt.Sprintf("welcome-manage-%d-%d", row, col), label, "", false, func() {
			open.Set(false)
			a.changePage(page)
			if row == 2 && col == 1 {
				a.focusBuiltinToolsSettings()
			}
		}, a.secondaryInk())
	})
}

func (a *desktop) enabledSkillNames() []string {
	var names []string
	for _, s := range a.skills {
		if !a.skillDisabled(s.Name) {
			names = append(names, s.Name)
		}
	}
	return names
}

func mcpStatusText(status string) string {
	switch status {
	case "connected":
		return locales.Text("已连接")
	case "connecting":
		return locales.Text("连接中")
	case "failed", "error":
		return locales.Text("连接失败")
	case "disabled":
		return locales.Text("已停用")
	}
	return locales.Text("未连接")
}

// ---- Plan panel ----------------------------------------------------------

func (a *desktop) planPanel(t *conversation) {
	steps := a.plans[t.ID]
	if len(steps) == 0 {
		return
	}
	st := t.uiState()
	done := 0
	for _, s := range steps {
		if s.Status == "done" {
			done++
		}
	}
	// The disclosure is MyGo's CollapsibleBase: it owns opening and closing and
	// the expanded state assistive technology reads, so this only supplies the
	// look of the header and the step list.
	//
	// The open state lives in the conversation, not in this build: the panel is
	// rebuilt on every plan update, and a signal made here would start over at
	// the persisted value, so a click or a finished plan would snap instead of
	// animating.
	open := planOpenSignal(st)
	ui.Column().Key("plan-"+t.ID).Style(style.Width(style.Fill), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Radius(radiusCard), style.Background(style.Palette.Surface)).Children(func() {

		parts := ui.CollapsibleBase(open)

		parts.Trigger.Style(style.Width(style.Fill)).Style(style.Height(30)).Style(style.Padding(0, 10)).Style(style.Cursor(style.CursorPointer)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(gapField)).Children(func() {

				ui.Text("plan").Style(style.FontSize(fsSmall), style.FontWeight(style.Bold), style.TextColor(a.secondaryInk()))

				ui.Textf("%d/%d", done, len(steps)).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()))
				ui.Spacer()

				// The arrow turns with the panel over the same duration, the way
				// MyGo's own disclosure arrow does, instead of flipping. The tween
				// is an element local: an Animated outlives neither its owner nor
				// a rebuild, and one kept in the conversation would freeze
				// half-turned once its scope is gone.
				turn := *new(func() *ui.Animated {
					return ui.AnimateTo(func() float32 {
						if open.Get() {
							return 1
						}
						return 0
					}, ui.Animation{Duration: uikit.DisclosureDuration, Ease: ui.EaseOut})
				}())
				iconGlyph("chevrondown", sizeCaretBlock).Key("plan-chevron-" + t.ID).Style(style.Rotate(func() float32 {
					return -90 * (1 - turn.Get())
				}))
			})
		})
		// Reveal is the disclosure motion the rest of the app uses: the room
		// grows and shrinks with the content. A popup transition belongs on
		// floating layers, and on an inline panel it leaves the height reserved
		// at once, so everything below jumps.
		uikit.Reveal(open, func() {
			scroll := ui.ScrollView().Key("plan-scroll-"+t.ID).Style(style.MaxHeight(150), style.Gap(gapInline)).Style(style.Padding(0, 6, 4))

			lastScrolledRevision := new(func() int64 { return -1 }())
			revision := a.planRev[t.ID]
			autoScroll := open.Peek() && *lastScrolledRevision != revision
			if autoScroll {
				*lastScrolledRevision = revision
			}
			target := len(steps) - 1
			for n, step := range steps {
				if step.Status != "done" && step.Status != "completed" {
					target = n
					break
				}
			}
			// Follow the current step only when the plan itself changes. Revealing
			// it every frame, or again each time the panel reopens, would fight the
			// user's own scrolling.
			scroll.Children(func() {

				for n, step := range steps {
					row := ui.Row().Key(fmt.Sprintf("plan-step-%d", n)).Style(style.Align(style.Center), style.Padding(2, 8), style.Gap(gapField))
					if autoScroll && n == target {

						row.ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true})
					}
					row.Children(func() {
						a.planMark(step.Status)

						ui.Textf("%d.", n+1).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()))
						// Finished steps read as struck through, the way main's
						// .plan-item.done .plan-title does.
						finished := step.Status == "done"
						titleColor := style.Palette.Text
						if finished {
							titleColor = a.secondaryInk()
						}
						ui.RichText(func() {
							ui.Text(step.Title).Style(style.FontSize(fsSmall), style.TextColor(titleColor), style.Strikethrough(finished), style.DecorationColor(titleColor))
						})
					})
				}
			})
		}).Key("plan-reveal-" + t.ID)
		parts.Trigger.OnChange(func() { st.PlanCollapsed = !open.Peek() })
	})
}

// planOpenSignal is the panel's disclosure state, made once per conversation
// from the persisted flag.
func planOpenSignal(st *chatUI) *ui.Signal[bool] {
	if st.planOpen == nil {
		st.planOpen = ui.NewSignal(!st.PlanCollapsed)
	}
	return st.planOpen
}

// setPlanCollapsed keeps the persisted flag and the disclosure signal in step,
// so a plan that starts or finishes animates instead of snapping.
func setPlanCollapsed(st *chatUI, collapsed bool) {
	st.PlanCollapsed = collapsed
	if st.planOpen != nil {
		st.planOpen.Set(!collapsed)
	}
}

// planMark is the step bullet. Every state occupies the same 9px square: the
// glyphs ○ and ● have different ink sizes at one font size, so a pending step
// read as a much bigger circle than a running one.
func (a *desktop) planMark(status string) ui.Element {
	switch status {
	case "done":
		return iconGlyph("check", 9).Style(style.NoShrink(true), style.TextColor(style.Palette.Success))
	case "in_progress":
		return ui.Box().Style(style.Width(9), style.Height(9), style.NoShrink(true), style.Radius(5), style.Background(style.Palette.Accent))
	}

	return ui.Box().Style(style.Width(9), style.Height(9), style.NoShrink(true), style.Radius(5), style.BorderWidth(1), style.BorderColor(a.secondaryInk()))
}

func containsString(items []string, v string) bool {
	for _, item := range items {
		if item == v {
			return true
		}
	}
	return false
}

// Welcome detection shares the append-aware transcript index.
func hasWelcomeMessage(t *conversation) bool {
	return t.cachedTranscriptRows().welcome
}

type roundIndexKey struct {
	rev   uint64
	count int
}

// Rendering reads explicit cancellation markers.
func userCancelledMessage(m map[string]any) bool {
	for _, key := range []string{"status", "stopReason", "reason"} {
		switch strings.ToLower(strings.TrimSpace(str(m, key))) {
		case "cancelled", "canceled", "user_cancelled", "user_canceled":
			return true
		}
	}
	if boolOf(m, "cancelled") || boolOf(m, "canceled") || str(m, "errorCode") == "E_CANCELLED" {
		return true
	}
	return false
}
func cancelledResult(ink ...style.Color) {
	ui.Text(locales.Text("用户已取消")).Style(style.FontSize(fsSmall), style.TextColor(uikit.SecondaryInk(ink))).Selectable()
}
