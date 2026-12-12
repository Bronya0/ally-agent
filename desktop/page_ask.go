// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/google/uuid"
)

// The pending request owns the drafts, so switching questions or conversations
// doesn't reset input and the next request never reuses the previous answers.
type askForm struct {
	id, callID    string
	questions     []askQuestionDraft
	index         *ui.Signal[int]
	submitting    *ui.Signal[bool]
	loadingImages *ui.Signal[int]
	imageSequence int
}

type askQuestionDraft struct {
	backend.AskQuestion
	checked []*ui.Signal[bool]
	custom  *ui.Signal[string]
	images  *ui.Signal[[]askImage]
}

type askImage struct {
	input  backend.AttachmentInput
	bitmap *ui.Bitmap
}

func newAskForm(id, callID string, questions []backend.AskQuestion) *askForm {
	ask := &askForm{
		id: id, callID: callID, questions: make([]askQuestionDraft, len(questions)),
		index: ui.NewSignal(0), submitting: ui.NewSignal(false), loadingImages: ui.NewSignal(0),
	}
	for i, question := range questions {
		q := &ask.questions[i]
		q.AskQuestion = question
		q.custom = ui.NewSignal("")
		q.images = ui.NewSignalFunc[[]askImage](nil, nil)
		q.checked = make([]*ui.Signal[bool], len(q.Options))
		for j := range q.checked {
			q.checked[j] = ui.NewSignal(false)
		}
	}
	return ask
}

func (t *conversation) askValue() *ui.Signal[*askForm] {
	if t.ask == nil {
		t.ask = ui.NewSignal[*askForm](nil)
	}
	return t.ask
}

func (ask *askForm) answered() int {
	count := 0
	for _, q := range ask.questions {
		if strings.TrimSpace(q.custom.Get()) != "" || len(q.images.Get()) > 0 || slices.ContainsFunc(q.checked, func(on *ui.Signal[bool]) bool { return on.Get() }) {
			count++
		}
	}
	return count
}

func (ask *askForm) response(sessionID string) backend.AskSubmitRequest {
	req := backend.AskSubmitRequest{AskID: ask.id, SessionID: sessionID}
	for _, q := range ask.questions {
		answer := backend.AskSubmittedAnswer{QuestionID: q.ID, CustomText: strings.TrimSpace(q.custom.Peek())}
		for i, option := range q.Options {
			if q.checked[i].Peek() {
				answer.SelectedOptionIDs = append(answer.SelectedOptionIDs, option.ID)
			}
		}
		for _, image := range q.images.Peek() {
			answer.Images = append(answer.Images, image.input.DataURL)
			answer.ImageNames = append(answer.ImageNames, image.input.Name)
		}
		req.Answers = append(req.Answers, answer)
	}
	return req
}

// askRowView draws the waiting form as the last row of the transcript, so it
// scrolls with the conversation instead of taking over the composer area.
func (a *desktop) askRowView(t *conversation) {
	ask := t.askValue().Peek()
	if ask == nil {
		return
	}
	a.askComposer(t, ask, func(req backend.AskSubmitRequest) { a.submitAsk(t, ask, req) })
}

func (a *desktop) askComposer(t *conversation, ask *askForm, submit func(backend.AskSubmitRequest)) {
	c := ui.Current()
	count := len(ask.questions)
	answered := ui.NewMemo(ask.answered)
	disabled := func() bool { return ask.submitting.Get() || ask.loadingImages.Get() > 0 || answered.Get() < count }
	panel := ui.Column().Key(ask.id).Style(style.NoShrink(true), style.Padding(14), style.Gap(gapSection), style.BorderWidth(1), style.BorderColor(style.Palette.Border), style.Background(a.currentPalette().panel), style.Radius(radiusCard), style.Margin(0, 0, 8))
	panel.Children(func() {
		ui.Row().Style(style.Align(style.Center), style.Gap(gapField)).Children(func() {
			statusDot("warn")
			ui.Text(locales.Text("Ally 需要你的输入")).Style(style.FontWeight(style.Bold), style.FontSize(fsBody))
			neutralChip(fmt.Sprintf(locales.Text("%d 个问题"), count))
			ui.Spacer()
			ui.Text(func() string { return fmt.Sprintf(locales.Text("%d/%d 已回答"), answered.Get(), count) }).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()))
		})
		ui.Row().Style(style.Gap(gapInline), style.Align(style.Center)).Children(func() {
			iconAction("ask-prev", locales.Text("上一题"), "chevron", 22, func() { ask.index.Update(func(i int) int { return max(0, i-1) }) }).
				Disabled(func() bool { return ask.index.Get() == 0 })
			for n := range ask.questions {
				choiceChipOn(ui.ButtonBase().Checked(func() bool { return ask.index.Get() == n }), fmt.Sprintf("ask-tab-%d", n), fmt.Sprint(n+1), style.Palette.Accent, false).
					OnClick(func() { ask.index.Set(n) })
			}
			iconAction("ask-next", locales.Text("下一题"), "chevron", 22, func() { ask.index.Update(func(i int) int { return min(count-1, i+1) }) }).
				Disabled(func() bool { return ask.index.Get() == count-1 })
		})
		// Keep the submit row within reach even when the question has long options.
		ui.ScrollView().Style(style.MaxHeight(func() float32 { return c.Size().Get().Height * 0.6 }), style.Width(style.Fill)).Children(func() {
			ui.DynamicOn(ask.index.Get, func(i int) { a.askQuestion(t, ask, &ask.questions[i]) })
		})
		ui.Row().Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {
			ui.Spacer()
			flat(locales.Text("取消运行")).OnClick(func() { a.cancelConversation(t) })
			primary(locales.Text("提交回答")).Disabled(disabled).OnClick(func() {
				if !disabled() {
					ask.submitting.Set(true)
					submit(ask.response(t.ID))
				}
			})
		})
	})
}

func (a *desktop) askQuestion(t *conversation, ask *askForm, q *askQuestionDraft) {
	c := ui.Current()
	ui.Column().Key(q.ID).Style(style.Gap(gapInline), style.Width(style.Fill)).Children(func() {
		ui.Text(q.Question).Style(style.FontSize(fsBody), style.FontWeight(style.Bold))
		for i, opt := range q.Options {
			checked := q.checked[i]
			card := ui.Column().Key(opt.ID).Style(style.Width(style.Fill), style.Padding(8, 10), style.Gap(gapTight), style.Radius(radiusSmall), style.BorderWidth(1), style.BorderColor(surfaceBorder()), style.Cursor(style.CursorPointer), style.Hover(style.Background(style.Palette.SurfaceHover)))
			card.OnClick(func() { checked.Update(func(on bool) bool { return !on }) }).Children(func() {
				ui.Row().Style(style.Align(style.Center), style.Gap(gapInline)).Children(func() {
					ui.Checkbox(checked, opt.Label).Style(style.FontSize(fsBody))
					if opt.Recommended {
						accentChip(locales.Text("推荐"))
					}
				})
				if opt.Description != "" {
					ui.Text(opt.Description).Style(style.PaddingStart(22), style.FontSize(fsTiny), style.TextColor(a.secondaryInk()))
				}
			})
		}
		hint := locales.Text("自定义回复")
		input := ui.TextArea(q.custom).Placeholder(hint)
		uikit.InputChrome(input.Key("custom").Label(hint)).Style(style.Height(70))
		paste := func() bool {
			taken, name := a.pasteAskImage(c, t, ask, q)
			if name != "" {
				start, end := input.TextSelection()
				input.ReplaceText(start, end, pasteImageText(q.custom.Peek(), start, end, name))
			}
			return taken
		}
		input.OnPaste(func(string) bool { return paste() }).OnTextKey(func(k ui.TextKey) bool {
			return k.Key == ui.KeyV && k.Mods == ui.Cmd && paste()
		})
		ui.Row().Style(style.Gap(gapInline), style.Wrap(true)).Children(func() {
			ui.For(q.images, func(item askImage) string { return item.input.ID }, func(item askImage) {
				ui.Row().Style(style.Align(style.Center), style.Gap(gapInline)).Children(func() {
					if item.bitmap != nil {
						ui.Image(item.bitmap).Fit(ui.Contain).Style(style.Width(36), style.Height(32), style.NoShrink(true))
					}
					ui.Text(item.input.Name).Style(style.FontSize(fsSmall))
					dangerIconAction("ask-remove-"+item.input.ID, locales.Text("移除图片"), "close", 20, func() {
						q.images.Update(func(images []askImage) []askImage {
							return slices.DeleteFunc(slices.Clone(images), func(img askImage) bool { return img.input.ID == item.input.ID })
						})
					})
				})
			})
		})
	})
}

func (a *desktop) submitAsk(t *conversation, ask *askForm, req backend.AskSubmitRequest) {
	a.job(func() error {
		err := a.core.SubmitAskResponse(req)
		a.win.Update(func() {
			if t.ask.Peek() != ask {
				return
			}
			if err == nil {
				t.ask.Set(nil)
				t.publishChatRows()
			} else {
				ask.submitting.Set(false)
			}
		})
		return err
	})
}

func (a *desktop) pasteAskImage(services *ui.Context, t *conversation, ask *askForm, q *askQuestionDraft) (bool, string) {
	data := clipboardImage(services)
	if len(data) == 0 {
		return false, ""
	}
	count := ask.loadingImages.Peek()
	for _, question := range ask.questions {
		count += len(question.images.Peek())
	}
	if count >= maxAttachments {
		a.notify(locales.Text("每条消息最多添加 8 个附件"))
		return true, ""
	}
	ask.loadingImages.Update(func(n int) int { return n + 1 })
	ask.imageSequence++
	name := fmt.Sprintf("img-%d.png", ask.imageSequence)
	post := services.Post
	if a.win != nil {
		post = a.win.Update
	}
	go func() {
		input := backend.AttachmentInput{ID: uuid.NewString(), Name: name, Type: "image/png", Kind: "image", Size: int64(len(data))}
		prepared := prepareImageData(preparedAttachment{input: input}, data)
		post(func() {
			if t.ask.Peek() != ask || a.closing {
				return
			}
			ask.loadingImages.Update(func(n int) int { return n - 1 })
			if prepared.input.Error != "" {
				a.notify(prepared.input.Error)
				return
			}
			item := askImage{input: prepared.input}
			if prepared.preview != nil {
				item.bitmap = ui.NewBitmap(prepared.preview)
			}
			q.images.Update(func(images []askImage) []askImage { return append(slices.Clone(images), item) })
		})
	}()
	return true, name
}
