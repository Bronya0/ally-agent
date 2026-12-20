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

// chatMessages is the conversation viewport: history, composer status panels,
// and the floating jump-to-bottom controls.
func (a *desktop) chatMessages(t *conversation, _ float32) {
	st := t.uiState()
	feed := t.chatTimeline()
	home := ui.NewMemo(t.homeComposer)
	grow := func() float32 {
		if home.Get() {
			return 0
		}
		return 1
	}
	ui.Column().Key(t.ID+"-chat-viewport").Style(style.Grow(grow), style.MinHeight(0), style.Width(style.Fill)).Children(func() {
		ui.Show(st.Search.Open.Get, func() {
			ui.Column().Style(style.Width(style.Fill), style.MaxWidth(chatMaxWidth), style.AlignSelf(style.Center), style.NoShrink(true), style.Padding(0, 20, 8)).Children(func() { a.chatSearchBar(t) })
		})
		list := feed.Mount(func(row chatRow, _ ui.ListRow) { a.chatRowView(t, row) })
		list.Key(t.ID + "-messages").Label(locales.Text("聊天滚动区域"))
		list.Style(style.Grow(grow), style.MinHeight(0), style.Width(style.Fill), style.Gap(10),
			style.Dynamic(func() style.Attr {
				if home.Get() {
					return style.Of(style.Height(0), style.Padding(0), style.Overflow(style.Clip))
				}
				return style.Padding(18, 20, 14)
			})).AccessHidden(home.Get)
		if st.PendingPrompt {
			if row := t.rowOfMessage(st.PendingPromptIdx); row >= 0 {
				list.HoldPlace()
				list.ScrollTo(row, style.Start)
				st.PendingPrompt = false
			}
		}
		ui.Show(func() bool { return !home.Get() && !list.AtEnd() }, func() {
			ui.Column().Style(style.Position(style.Absolute), style.Right(18), style.Bottom(12), style.Gap(gapTight)).Children(func() {
				iconAction("chat-jump-up", locales.Text("跳到上一条提问"), "arrowup", 28, func() { a.jumpToPreviousPrompt(t) })
				iconAction("chat-jump-down", locales.Text("回到最新"), "arrowdown", 28, feed.FollowLatest)
			})
		})
		ui.Column().Key(t.ID+"-plan-slot").Style(style.Width(style.Fill), style.MaxWidth(chatMaxWidth), style.AlignSelf(style.Center), style.NoShrink(true), style.Padding(0, 20)).Children(func() {
			a.planPanel(t)
			a.subagentPanel(t)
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
		if row.epoch != t.historyEpoch || row.message == askRow || row.message == welcomeRow {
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
		if tone == "subagent" {
			ink := a.secondaryInk()
			ui.Row().Style(style.Align(style.Center), style.Gap(gapField)).Children(func() {
				iconGlyph("chat", 14).Style(style.NoShrink(true), style.TextColor(ink))
				ui.Text(str(m, "content")).Style(style.FontSize(fsSmall), style.TextColor(ink), style.MinWidth(0), style.Grow(1), style.SingleLine(true)).TooltipTruncated()
			})
			return
		}
		if tone == "" {
			tone = "warn"
		}
		notice(tone, str(m, "content"), a.secondaryInk())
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
		activity := t.activityValue()
		actions := ui.Row().Key("actions").Label(locales.Text("用户消息操作")).Style(style.Height(26), style.Gap(gapTight), style.NoShrink(true))
		// IgnoreInput keeps an unseen button out of the pointer's way while a
		// screen reader can still reach it, which Disabled takes away.
		uikit.HoverFade(actions, opacity).Children(func() {
			mutedIconAction("copy", locales.Text("复制提问"), "copy", 26, func() {
				services.WriteClipboard(content)
				services.Toast(locales.Text("已复制"))
			}).IgnoreInput(func() bool { return !show() }).Style(style.NoShrink(true))
			dangerIconAction("delete", locales.Text("删除该提问及之后"), "trash", 26, func() {
				a.requestDeleteUserMessage(t, i)
			}).IgnoreInput(func() bool { return !show() }).Disabled(func() bool { return activity.Get().busy }).Style(style.NoShrink(true))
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
	content, conclusions, collapsed := backend.TrimmedTurnBlock(rawDisplayContent(m))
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

		if completed, err := time.Parse(time.RFC3339, stat.CompletedAt); err == nil {
			uikit.Tooltip(ui.Text(completed.Format("15:04")).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk())), stat.CompletedAt)
		} else if stat.LegacyTime != "" {
			ui.Text(stat.LegacyTime).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()))
		}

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
	request := backend.TruncateSessionHistoryRequest{SessionID: t.ID, ExpectedContent: str(t.Messages[index], "content")}
	for _, message := range t.Messages[:index] {
		if str(message, "role") == "user" {
			request.UserMessageIndex++
		}
	}
	// Full compaction can hide a model-only prefix of unknown length.
	// For repeated questions only the suffix is unambiguous.
	if boolOf(t.Messages[0], transcriptSummaryFlag) {
		for _, message := range t.Messages[index:] {
			if str(message, "role") == "user" {
				request.UserTurnsFromEnd++
			}
		}
	}
	a.deletePrompt = &deletePromptState{
		Open:         openedSurface(),
		Conversation: t,
		MessageIndex: index,
		History:      historyKey{len(t.Messages), t.historyRev},
		Request:      request,
	}
}

func (a *desktop) deleteUserMessageDialog() {
	d := a.deletePrompt
	if d == nil || !d.Open.Peek() {
		a.deletePrompt = nil
		return
	}
	// A retained dialog does not rerun its builder on dismissal. Release
	// both the owner and the mounted callbacks, including on Escape.
	ui.Watch(d.Open.Get, func(open, _ bool) {
		if !open && a.deletePrompt == d {
			a.deletePrompt = nil
			a.touchUI("delete-prompt")
		}
	})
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
	request := d.Request
	if t == nil || t.Busy || t.deletingHistory || a.sessionDeleting[t.ID] || (t.UI != nil && t.UI.CompactBusy) ||
		t.ID != request.SessionID || d.History != (historyKey{len(t.Messages), t.historyRev}) ||
		index < 0 || index >= len(t.Messages) || str(t.Messages[index], "role") != "user" || str(t.Messages[index], "content") != request.ExpectedContent {
		a.notify(locales.Text("对话已变化，请重新选择要删除的提问。"))
		return
	}
	t.deletingHistory = true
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
	// The detached reports are from the older, compacted transcript. A cut
	// at a still-visible prompt must not discard those earlier reports.
	detached := t.uiState().agents.detachedRows(t.Messages)
	t.Messages = append([]map[string]any(nil), t.Messages[:index]...)
	resetTranscriptAfterDelete(t, index)
	t.uiState().agents.restore(t.Messages, detached, false)
	a.refreshRewrittenSearch(t)
	return true
}

// resetTranscriptAfterDelete clears view state bound to the deleted tail.
// Round entries below the cut still describe the remaining messages, so only
// the removed indices are dropped; followLatest is required because deleting
// the first row of the visible page would otherwise leave VisibleStart past
// the shortened transcript and collapse the history window.
func resetTranscriptAfterDelete(t *conversation, index int) {
	releaseCommandDetails(t)
	resetTranscriptTail(t, index)
	followLatest(t)
}

// A retry also replaces a suffix, but should not force a reader back to the end.
func resetTranscriptTail(t *conversation, index int) {
	t.historyEpoch++
	t.resetTranscriptLookup()
	t.markHistory()
	releaseStaleStream(t)

	// The history epoch changed, so recycled rows deliberately skip cleanup.
	// Old Markdown options and expansion flags must not follow reused indices.
	t.MD = nil
	st := t.uiState()
	for i := range st.PromptOpen {
		if i >= index {
			delete(st.PromptOpen, i)
		}
	}
	rounds := st.Round
	for k := range rounds {
		if k >= index {
			delete(rounds, k)
		}
	}
}

// ---- Welcome -------------------------------------------------------------

func (a *desktop) homeChatTitle() {
	row := ui.Row().Key("home-chat-title").Style(style.MinWidth(0), style.Align(style.Center), style.Justify(style.Center))
	size := row.Size()
	row.Style(style.Dynamic(func() style.Attr {
		// Keep the headline centered on wide panes; on narrow ones give it
		// the spare space between the mascot and the smaller tools button.
		width := size.Get().Width
		if a.welcomeAvatarHidden.Get() {
			return style.Padding(0, 68, gapField, 68)
		}
		left := min(float32(124), max(float32(68), width*0.29))
		right := left
		if width < 520 {
			right = 68
		}
		return style.Padding(0, right, gapField, left)
	})).Children(func() {
		ui.Text(locales.Text("Ally 今天有什么能帮你的？")).Style(style.MinWidth(0), style.FontWeight(600),
			style.FontSize(func() float32 {
				if size.Get().Width < 520 {
					return 20
				}
				return fsDisplay
			}), style.TextAlign(style.Center))
		ui.Row().Style(style.Position(style.Absolute), style.Right(20), style.Top(0), style.Bottom(gapField),
			style.Align(style.Center)).Children(a.welcomeCapabilities)
	})
}

func welcomeGreeting(hour int) string {
	switch {
	case hour < 6:
		return locales.Text("夜深了")
	case hour < 12:
		return locales.Text("上午好")
	case hour < 14:
		return locales.Text("中午好")
	case hour < 18:
		return locales.Text("下午好")
	default:
		return locales.Text("晚上好")
	}
}

func (a *desktop) welcomeView(t *conversation) {
	ui.Row().Key("welcome").Style(style.Width(style.Fill), style.MinWidth(0),
		style.Gap(gapSection), style.Align(style.Center)).Children(func() {
		ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Gap(gapField), style.Align(style.Center)).Children(func() {
			ui.Show(func() bool { return !a.welcomeAvatarHidden.Get() }, func() { a.welcomeAvatar(40) })
			ui.Text(welcomeGreeting(time.Now().Hour())).Style(style.FontSize(fsDialogTitle), style.FontWeight(600), style.SingleLine(true))
			a.viewRegion("welcome-summary", func() { a.welcomeWorkspace(t) })
		})
		a.welcomeCapabilities()
	})
}

func (a *desktop) welcomeAvatar(size float32) ui.Element {
	img := ui.ButtonBase().Key("welcome-avatar").Label(locales.Text("欢迎页头像")).
		Style(style.Width(size), style.Height(size), style.NoShrink(true), style.Radius(radiusCard),
			style.Cursor(style.CursorPointer))
	img.Children(func() { a.avatarDrawing() })
	hint := locales.Text("点击头像：切换樱花特效")
	if !a.prefs.Pet.Enabled {
		hint = locales.Text("点击头像：摸摸头并切换樱花特效")
	}
	if a.versionLabel != "" {
		hint += "\n" + a.versionLabel
	}
	uikit.Tooltip(img, hint)
	img.OnClick(func() {
		a.togglePetals()
		if !a.prefs.Pet.Enabled {
			a.patAvatar(time.Now())
		}
	})
	return img
}

func (a *desktop) welcomeWorkspace(t *conversation) {
	name := ui.Text(sessionTabLabel(t)).Style(style.MinWidth(0), style.FontSize(fsSmall),
		style.TextColor(a.secondaryInk()), style.SingleLine(true))
	details := sessionTabTip(t)
	if t.Model != "" {
		details += "\n" + locales.Text("模型") + ": " + strings.ReplaceAll(t.Model, " / ", " · ")
	}
	bash := a.config.GitBashPath
	if bash == "" {
		bash = locales.Text("自动检测")
	}
	uikit.Tooltip(name, details+"\nBash: "+bash)
}

func (a *desktop) welcomeCapabilities() {
	open := ui.NewSignal(false)
	anchor, text := uikit.Button("welcome-capabilities", locales.Text("工具"), uikit.ButtonGhost, true, nil)
	text.Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()))
	anchor.Style(style.AlignSelf(style.Center), style.Padding(0, gapField), style.Gap(gapTight), style.Radius(radiusControl)).
		Children(func() {
			iconGlyph("chevrondown", sizeCaretInline).Style(style.TextColor(a.secondaryInk()))
		})
	anchor.OnClick(func() { open.Set(!open.Peek()) })
	ui.Watch(anchor.InView(ui.InViewOptions{}).Get, func(in, prev bool) {
		if !in && prev {
			open.Set(false)
		}
	})
	ui.PopoverBase(anchor, open, func(panel ui.Element) {
		uikit.MenuPanel(panel.Style(style.Direction(style.Vertical), uikit.PopupTransition()), uikit.MenuOptions{
			Width: 288, MaxHeight: 360, MaxHeightPercent: 60,
		})
		section := ui.NewSignal("")
		a.viewRegion("welcome-summary", func() {
			for _, item := range []struct {
				id, title, count, action, page string
			}{
				{"mcp", locales.Text("MCP 工具池"), a.mcpPoolLabel(), locales.Text("管理 MCP 服务"), "mcp"},
				{"skills", locales.Text("技能"), fmt.Sprintf(locales.Text("%d 个可用"), len(a.enabledSkillNames())), locales.Text("管理技能"), "skills"},
				{"tools", locales.Text("内置工具"), fmt.Sprintf(locales.Text("%d 个可用"), a.builtinToolCount), locales.Text("管理内置工具"), "settings"},
			} {
				ui.Column().Key("welcome-metric-" + item.id).Style(style.Width(style.Fill)).Children(func() {
					expanded := func() bool { return section.Get() == item.id }
					row := uikit.MenuItemOn(ui.ButtonBase().Key("section"), item.title, uikit.MenuItemOptions{Trailing: item.count}, a.secondaryInk())
					row.OnClick(func() {
						if expanded() {
							section.Set("")
						} else {
							section.Set(item.id)
						}
					}).Children(func() {
						ui.DynamicOn(expanded, func(shown bool) {
							icon := "chevron"
							if shown {
								icon = "chevrondown"
							}
							iconGlyph(icon, sizeCaretInline).Style(style.TextColor(a.secondaryInk()))
						})
					})
					ui.Show(expanded, func() {
						ui.ScrollView().Style(style.MaxHeight(144)).Children(func() {
							ui.Column().Style(style.Padding(gapTight, padCard, gapInline), style.Gap(gapTight)).Children(func() {
								a.welcomeCapabilityItems(item.id)
							})
						})
						popoverItem("manage", item.action, "", false, func() {
							open.Set(false)
							a.changePage(item.page)
							if item.id == "tools" {
								a.focusBuiltinToolsSettings()
							}
						}, a.secondaryInk())
					})
				})
			}
		})
	}, ui.Placement{Side: ui.SideTop, Align: style.End, Offset: gapTight})
}

func (a *desktop) welcomeCapabilityItems(kind string) {
	switch kind {
	case "mcp":
		a.mcpPoolTools()
	case "skills":
		names := a.enabledSkillNames()
		if len(names) == 0 {
			fieldNote(locales.Text("当前没有可用技能"), a.secondaryInk())
		}
		for _, name := range names {
			ui.Text(name).Style(style.FontSize(fsSmall))
		}
	case "tools":
		shown := false
		for _, tool := range a.toolInventory {
			if tool.Source != "built-in" {
				continue
			}
			shown = true
			name := tool.Name
			if !tool.Enabled {
				name += locales.Text("（已停用）")
			}
			ui.Text(name).Style(style.FontSize(fsSmall))
		}
		if !shown {
			fieldNote(locales.Text("暂无工具"), a.secondaryInk())
		}
	}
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

type planPanelData struct {
	steps         []backend.PlanStep
	done, current int
}

func (st *chatUI) setPlan(steps []backend.PlanStep) {
	if slices.Equal(st.plan.peek().steps, steps) {
		return
	}
	next := planPanelData{steps: steps, current: -1}
	for i, step := range steps {
		if planStepDone(step.Status) {
			next.done++
		} else if next.current < 0 {
			next.current = i
		}
	}
	st.planOpen.Set(len(steps) == 0 || next.current >= 0)
	st.plan.set(next)
}

func chatStatusPanelLayout() style.Attr {
	return style.Of(style.Width(style.Fill), style.MinWidth(0), style.NoShrink(true), ui.Animate(&ui.Transition{Animation: ui.Smooth}))
}

// Keep the panel content mounted while its height transitions, including on close.
func chatStatusPanelBody(open func() bool, build func()) {
	closed := func() bool { return !open() }
	ui.Column().Style(chatStatusPanelLayout(), style.Collapse(closed)).AccessHidden(closed).Children(build)
}

func chatStatusPanelChevron(open func() bool) {
	turn := ui.AnimateTo(func() float32 {
		if open() {
			return 0
		}
		return -90
	}, ui.Animation{Duration: uikit.DisclosureDuration, Ease: ui.EaseOut})
	iconGlyph("chevrondown", sizeCaretBlock).Style(style.NoShrink(true), style.Rotate(turn.Get))
}

func (a *desktop) planPanel(t *conversation) {
	st := t.uiState()
	empty := func() bool { return len(st.plan.get().steps) == 0 }
	layout := chatStatusPanelLayout()
	// Keep both boxes mounted so the plan can animate in and its steps can
	// update while either box is moving.
	ui.Column().Key("plan-"+t.ID).Style(
		layout, style.Collapse(empty), style.Overflow(style.ClipY),
		style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Radius(radiusCard), style.Background(style.Palette.Surface),
	).AccessHidden(empty).Children(func() {
		a.planPanelHeader(st)
		chatStatusPanelBody(st.planOpen.Get, func() {
			ui.ScrollView().Style(style.MaxHeight(150), style.Gap(gapInline), style.Padding(0, 6, 4)).Children(func() {
				st.plan.show(func(plan planPanelData) {
					// Toggling the panel leaves the reader's scroll position alone.
					follow := st.planOpen.Peek()
					for i, step := range plan.steps {
						row := a.planStepRow(i, step)
						if follow && i == plan.current {
							row.ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true})
						}
					}
				})
			})
		})
	})
}

func (a *desktop) planPanelHeader(st *chatUI) {
	ink := a.secondaryInk()
	ui.CollapsibleBase(st.planOpen.signal()).Trigger.Style(
		style.Width(style.Fill), style.Height(30), style.Padding(0, 10), style.Cursor(style.CursorPointer),
	).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(gapField)).Children(func() {
			ui.Text("plan").Style(style.FontSize(fsSmall), style.FontWeight(style.Bold), style.TextColor(ink))
			ui.Text(func() string {
				plan := st.plan.get()
				return fmt.Sprintf("%d/%d", plan.done, len(plan.steps))
			}).Style(style.FontSize(fsTiny), style.TextColor(ink))
			ui.Spacer()

			chatStatusPanelChevron(st.planOpen.Get)
		})
	})
}

func (a *desktop) planStepRow(index int, step backend.PlanStep) ui.Element {
	finished := planStepDone(step.Status)
	ink := a.secondaryInk()
	titleColor := style.Palette.Text
	if finished {
		titleColor = ink
	}
	return ui.Row().Key(step.Title).Style(style.Align(style.Center), style.Padding(2, 8), style.Gap(gapField)).Children(func() {
		a.planMark(step.Status)
		ui.Textf("%d.", index+1).Style(style.FontSize(fsTiny), style.TextColor(ink))
		ui.RichText(func() {
			ui.Text(step.Title).Style(style.FontSize(fsSmall), style.TextColor(titleColor), style.Strikethrough(finished), style.DecorationColor(titleColor))
		})
	})
}

func planStepDone(status string) bool {
	return status == "done" || status == "completed"
}

// planMark is the step bullet. Every state occupies the same 9px square: the
// glyphs ○ and ● have different ink sizes at one font size, so a pending step
// read as a much bigger circle than a running one.
func (a *desktop) planMark(status string) ui.Element {
	switch {
	case planStepDone(status):
		return iconGlyph("check", 9).Style(style.NoShrink(true), style.TextColor(style.Palette.Success))
	case status == "in_progress":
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
	return boolOf(m, "cancelled") || boolOf(m, "canceled") || str(m, "errorCode") == "E_CANCELLED"
}
func cancelledResult(ink ...style.Color) {
	ui.Text(locales.Text("用户已取消")).Style(style.FontSize(fsSmall), style.TextColor(uikit.SecondaryInk(ink))).Selectable()
}
