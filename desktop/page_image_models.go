// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"strings"

	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *desktop) imageModelsSection() {
	// Leaving the models page clears this state so the next visit rereads the
	// config; the image tab must rebuild it here or the section renders nothing.
	a.ensureImageModels()
	s := a.imageModels
	if s == nil {
		return
	}
	card("image-defaults", func() {
		ui.Row().Style(style.Gap(gapSection), style.Align(style.Center), style.Wrap(true)).Children(func() {
			uikit.InlineField("image-enabled", locales.Text("使用生图工具"), func() ui.Element {
				return uikit.Switch(&s.config.Enabled, "").Disabled(s.busy).OnChange(a.applyImageConfig)
			})
			defaultModel := func(key, label string, selection *string, edit bool) {
				uikit.InlineField(key, label, func() ui.Element {
					return imageModelSelect(selection, s.options(edit), a.secondaryInk()).
						Style(style.Width(220), style.MaxWidth(style.Percent(100))).Disabled(s.busy).OnChange(func() {
						s.chooseDefault(*selection, edit)
						a.applyImageConfig()
					})
				})
			}
			defaultModel("image-default-generate", locales.Text("默认生图模型"), &s.generate, false)
			defaultModel("image-default-edit", locales.Text("默认编辑模型"), &s.edit, true)
			flat(locales.Text("测试")).Style(style.AlignSelf(style.Center), style.NoShrink(true)).Disabled(func() bool { return s.busy.Get() || s.config.GenerateModel == nil }).OnClick(func() {
				if s.config.GenerateModel != nil {
					s.openTest(*s.config.GenerateModel)
				}
			})
		})
		fieldNote(locales.Text("供所有会话共用，原图与每次编辑结果保存在本地。MiniMax 仅支持文生图；工具列表变更在新会话生效。"), a.secondaryInk())
	})
	models := a.filteredImageModels(s)

	if len(s.config.Models) == 0 {
		emptyState(locales.Text("尚未配置生图模型"), locales.Text("点击“添加”创建第一个生图模型。"), a.secondaryInk())
	} else if len(models) == 0 {
		emptyState(locales.Text("没有匹配的模型"), locales.Text("清空上方搜索框可查看全部模型。"), a.secondaryInk())
	} else {
		for _, m := range models {
			m := m
			rowCard("image-model-"+imageIdentityKey(m.ProviderName, m.Model), func() {
				ui.Row().Style(style.Gap(gapInline), style.Align(style.Center), style.Wrap(true)).Children(func() {
					ui.Text(m.Model).Style(style.FontSize(fsBody), style.FontWeight(style.Bold))
					neutralChip(imageProtocolLabel(m.Protocol))
					if imageLabel(s.config.GenerateModel) == modelLabel(m.ProviderName, m.Model) {
						accentChip(locales.Text("默认生图模型"))
					}
					if imageLabel(s.config.EditModel) == modelLabel(m.ProviderName, m.Model) {
						accentChip(locales.Text("默认编辑模型"))
					}
					ui.Spacer()
					cardFlat(locales.Text("编辑")).Disabled(s.busy).OnClick(func() {
						for i, item := range s.config.Models {
							if imageIdentityKey(item.ProviderName, item.Model) == imageIdentityKey(m.ProviderName, m.Model) {
								s.openForm(i)
								break
							}
						}
					})
					cardFlat(locales.Text("测试")).Disabled(s.busy).OnClick(func() {
						s.openTest(*imageIdentity(m))
					})
					cardDanger(locales.Text("删除")).Disabled(s.busy).OnClick(func() {
						a.deleteImageModel(m)
					})
				})
				fieldNote(m.ProviderName+"  ·  "+m.BaseURL, a.secondaryInk())
			})
		}
	}
}

func (a *desktop) filteredImageModels(s *imageModelsState) []backend.ImageModelConfig {
	query := strings.ToLower(strings.TrimSpace(a.modelSearch.Peek()))
	var out []backend.ImageModelConfig
	for _, m := range s.config.Models {
		if query != "" {
			haystack := strings.ToLower(m.ProviderName + " " + m.Model + " " + m.BaseURL + " " + m.Protocol + " " + imageProtocolLabel(m.Protocol))
			if !strings.Contains(haystack, query) {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

func imageProtocolLabel(protocol string) string {
	switch protocol {
	case "xai-images":
		return "xAI"
	case "minimax-images":
		return "MiniMax"
	}
	return "OpenAI"
}

func (a *desktop) imageModelDialog() {
	a.ensureImageModels()
	s := a.imageModels
	uikit.Dialog(s.formOpen, widthModal, func(panel ui.Element) {
		title := locales.Text("编辑生图模型")
		if s.editing < 0 {
			title = locales.Text("添加生图模型")
		}
		close := func() { s.formOpen.Set(false) }
		formPanel(panel, 620, title, "", close, func() { a.imageModelFields(s) }, func() {
			flat(locales.Text("取消")).OnClick(close)
			primary(locales.Text("保存")).Disabled(s.busy).OnClick(a.saveImageModelDraft)
		})
	})
}

func (a *desktop) imageModelFields(s *imageModelsState) {
	fieldRowRequired("image-provider", locales.Text("供应商名称"), &s.draft.ProviderName)
	ui.Column().Style(style.Gap(gapTight)).Children(func() {
		fieldLabelRequired("Model")
		uikit.Input(&s.draft.Model).Placeholder("gpt-image-2 / grok-imagine-image / image-01").Key("image-model-id").Label("Model").Style(style.Width(style.Fill)).OnChange(func() {
			if inferred := inferImageProtocolView(s.draft.Model); s.draft.Protocol == "" && inferred != "" {
				s.draft.Protocol = inferred
				a.touchUI("image-protocol-choice")
			}
		})
	})
	a.viewRegion("image-protocol-choice", func() {
		ui.Column().Style(style.Gap(gapTight)).Children(func() {
			fieldLabelRequired(locales.Text("生图协议"))
			// Values stay the three the backend validates; the labels say which
			// service each one talks to, as the model cards already do.
			protocols := []uikit.Option{
				{Value: "openai-images", Label: "OpenAI Images"},
				{Value: "xai-images", Label: "xAI Images"},
				{Value: "minimax-images", Label: "MiniMax Images"},
			}
			uikit.SelectField(&s.draft.Protocol, protocols, a.secondaryInk()).Key("image-protocol").Label(locales.Text("生图协议")).Style(style.Width(style.Fill)).OnChange(func() {
				switch s.draft.Protocol {
				case "openai-images":
					s.draft.BaseURL = "https://api.openai.com/v1"
				case "xai-images":
					s.draft.BaseURL = "https://api.x.ai/v1"
				case "minimax-images":
					s.draft.BaseURL = "https://api.minimax.io/v1"
				}
				a.touchUI("image-endpoint")
			})
		})
	})
	a.viewRegion("image-endpoint", func() { fieldRowRequired("image-base-url", "Base URL", &s.draft.BaseURL) })
	fieldLabel("API Keys")

	a.viewRegion("image-model-keys", func() {
		for i := range s.draftKeys {
			i := i
			ui.Row().Key(fmt.Sprintf("image-key-%d-%d", s.keyEpoch, i)).Style(style.Gap(gapTight), style.Align(style.Center)).Children(func() {

				ui.Text(fmt.Sprint(i+1)).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()), style.Width(14))
				uikit.PasswordInputInk("password", fmt.Sprintf(locales.Text("图片 API Key %d"), i+1), &s.draftKeys[i], a.secondaryInk()).Style(style.Grow(1))
				if len(s.draftKeys) > 1 {
					dangerIconAction("image-remove-key-"+fmt.Sprint(i), locales.Text("移除密钥"), "close", 22, func() {
						s.draftKeys = append(s.draftKeys[:i], s.draftKeys[i+1:]...)
						s.keyEpoch++
						a.touchUI("image-model-keys")
					})
				}
			})
		}
	})
	flat(locales.Text("＋ 添加 Key")).OnClick(func() {
		s.draftKeys = append(s.draftKeys, "")
		a.touchUI("image-model-keys")
	})
	fieldNote(locales.Text("可留空（本地推理无需鉴权）。多个 Key 按顺序故障切换，只在尚未开始输出时切换。"), a.secondaryInk())
	advanced, commitAdvanced := uikit.Bind(&s.advancedOpen)
	ui.Column().Key("image-advanced-group").Style(style.Width(style.Fill)).Children(func() {
		liveDisclosure("image-advanced", locales.Text("高级设置"), disclosureFlat, advanced).Style(style.AlignSelf(style.Start)).OnClick(func() {
			advanced.Set(!advanced.Peek())
			commitAdvanced()
		})
		uikit.Reveal(advanced, func() {

			ui.Column().Style(style.Width(style.Fill), style.Gap(16)).Style(style.Padding(16, 0, 0)).Children(func() {
				fieldLabel(locales.Text("自定义请求头（JSON）"))
				textArea("image-headers", locales.Text("自定义请求头"), `{"X-Header": "value"}`, &s.headers, 80)
			})
		}).Key("image-advanced-details")

	})
}

func inferImageProtocolView(model string) string {
	name := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.HasPrefix(name, "gpt-image-"), name == "chatgpt-image-latest":
		return "openai-images"
	case strings.HasPrefix(name, "grok-imagine-image"):
		return "xai-images"
	case name == "image-01", name == "image-01-live":
		return "minimax-images"
	}
	return ""
}

func (a *desktop) saveImageModelDraft() {
	s := a.imageModels
	if s == nil || s.busy.Peek() {
		return
	}
	next := cloneImages(&s.config)
	model, err := normalizeImageDraft(s.draft, s.draftKeys, s.headers)
	if err == nil {
		err = replaceImageModel(&next, s.editing, &model)
	}
	if err != nil {
		a.notifyError(err.Error())
		return
	}
	a.commitImageConfig(next, true, locales.Text("图片模型配置已保存"))
}

func (a *desktop) deleteImageModel(m backend.ImageModelConfig) {
	key := imageIdentityKey(m.ProviderName, m.Model)
	a.confirmAction(locales.Text("删除图片模型"), modelLabel(m.ProviderName, m.Model), nil, func() {
		s := a.imageModels
		if s == nil || s.busy.Peek() {
			return
		}
		for i, item := range s.config.Models {
			if imageIdentityKey(item.ProviderName, item.Model) == key {
				next := cloneImages(&s.config)
				_ = replaceImageModel(&next, i, nil)
				a.commitImageConfig(next, false, locales.Text("图片模型配置已保存"))
				return
			}
		}
	})
}

func (a *desktop) imageModelTestDialog() {
	a.ensureImageModels()
	s := a.imageModels
	// Native DialogFor uses the current test as both identity and open state.
	// Dismissal drops the input images and results from the page state.
	ui.DialogFor(s.test, func(t *imageModelTest, panel ui.Element) {
		panel.Label(locales.Text("测试")).Style(style.Width(widthModalWide), style.MaxWidth(style.Percent(92)))
		modalBody(func() {
			modalTitle(locales.Text("测试"), modelLabel(t.model.ProviderName, t.model.Model))
			prompt := ui.TextArea(t.prompt).Placeholder(locales.Text("描述要生成或编辑的图片…"))
			uikit.InputChrome(prompt.Element).Key("test-prompt").Label(locales.Text("提示词")).Style(style.Width(style.Fill), style.Height(100), style.NoShrink(true))
			a.imageModelTestContent(s, t)
		})
	})
}

func (a *desktop) imageModelTestContent(s *imageModelsState, t *imageModelTest) {
	canEdit := false
	for _, m := range s.config.Models {
		if imageIdentityKey(m.ProviderName, m.Model) == imageIdentityKey(t.model.ProviderName, t.model.Model) {
			canEdit = m.Protocol != "minimax-images"
			break
		}
	}
	ui.Row().Style(style.Gap(gapField), style.Align(style.Center), style.Wrap(true)).Children(func() {
		flat(locales.Text("添加参考图")).Disabled(func() bool { return t.busy.Get() || !canEdit || len(t.inputs.get()) >= 5 }).OnClick(func() { a.chooseImageTestInputs(s, t) })

		localizedSelect(&t.ratio, []string{"", "1:1", "3:2", "2:3"}, a.secondaryInk()).Label(locales.Text("比例")).Style(style.Width(120)).Disabled(t.busy.Get)
		if canEdit {
			fieldNote(locales.Text("有参考图时使用图生图。最多 5 张 PNG/JPEG/WebP，合计 20 MiB。"), a.secondaryInk())
		} else {
			fieldNote(locales.Text("此模型仅支持文生图。"), a.secondaryInk())
		}
	})

	ui.Show(func() bool { return len(t.inputs.get()) > 0 }, func() {
		ui.Row().Style(style.Gap(gapField), style.Wrap(true)).Children(func() {
			ui.For(t.inputs.get, func(in imageTestInput) uint64 { return in.id }, func(in imageTestInput) {
				ui.Column().Style(style.Width(96), style.Gap(gapTight)).Children(func() {
					if in.preview != nil {
						ui.Image(in.preview).Fit(ui.Contain).Style(style.Width(88), style.Height(88))
					}
					dangerButton(locales.Text("删除")).Disabled(t.busy.Get).OnClick(func() { t.removeInput(in.id) })
				})
			})
		})
	})
	ui.Dynamic(func() { inlineError("test-err", t.err.Get()) })
	ui.Row().Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {
		fieldNote(locales.Text("仅显示本次打开期间的结果，原图自动保存在本地。"), a.secondaryInk())
		ui.Spacer()
		ui.DynamicOn(func() bool { return len(t.inputs.get()) > 0 }, func(hasInputs bool) {
			label := locales.Text("文生图")
			if hasInputs {
				label = locales.Text("图生图")
			}
			busyButtonWhen(label, btnPrimary, t.busy.Get, func() bool { return s.busy.Get() || strings.TrimSpace(t.prompt.Get()) == "" }).OnClick(func() { a.runImageModelTest(s, t) })
		})
	})

	ui.For(t.results.get, func(r imageTestResult) string { return r.meta.Ref }, func(result imageTestResult) {
		card("test-result-"+result.meta.Ref, func() {
			ui.Text(result.meta.Prompt).Style(style.FontSize(fsSmall))
			fieldNote(fmt.Sprintf("%s · %d × %d", fmtTime(result.meta.CreatedAt), result.meta.Width, result.meta.Height), a.secondaryInk())
			if result.preview != nil {
				ui.Image(result.preview).Fit(ui.Contain).Style(style.Width(260), style.Height(260), style.Radius(radiusSmall))
			}
			ref := result.meta.Ref
			cardFlat(locales.Text("下载原图")).OnClick(func() {
				a.job(func() error {
					path, err := a.core.ExportGeneratedImage(ref)
					if err == nil && path != "" {
						a.win.Update(func() { a.notify(locales.Text("已导出：") + path) })
					}
					return err
				})
			})
		})
	})
}
