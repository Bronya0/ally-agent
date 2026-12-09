// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const customProviderPreset = "Custom"

type modelNumberPreset struct {
	label string
	value int
}

var modelMaxTokenPresets = []modelNumberPreset{
	{label: "32K", value: 32_000},
	{label: "64K", value: 64_000},
	{label: "128K", value: 128_000},
	{label: "256K", value: 256_000},
	{label: "384K", value: 384_000},
}

var modelContextWindowPresets = []modelNumberPreset{
	{label: "64K", value: 64_000},
	{label: "128K", value: 128_000},
	{label: "200K", value: 200_000},
	{label: "256K", value: 256_000},
	{label: "400K", value: 400_000},
	{label: "500K", value: 500_000},
	{label: "1M", value: 1_000_000},
}

func modelNumberCombobox(id, label string, input *string, value *float64, presets []modelNumberPreset, max int, ink style.Color) error {
	options := make([]string, 0, len(presets))
	for _, preset := range presets {
		options = append(options, preset.label)
	}
	status := uikit.FieldNormal
	if _, err := parseModelNumberInput(*input, max, label); err != nil {
		status = uikit.FieldError
	}

	uikit.ComboboxFieldStatus(*input, options, label, locales.Text("输入数字或选择常用值"), status, func(value string) { *input = value }, ink).Key(id).Style(style.Width(style.Fill))
	parsed, err := parseModelNumberInput(*input, max, label)
	if err != nil {
		return err
	}
	*value = float64(parsed)
	return nil
}

func applyCatalogModel(a *desktop, model modelCatalogModel) {
	a.modelDraft.Model = model.ID
	if model.Name != "" && !strings.EqualFold(model.Name, model.ID) {
		a.modelDraft.DisplayName = model.Name
	} else {
		a.modelDraft.DisplayName = ""
	}
	if model.MaxTokens > 0 {
		a.modelDraft.MaxTokens = model.MaxTokens
		a.modelMaxTokens = float64(model.MaxTokens)
		a.modelForm.MaxTokensInput = modelNumberInputText(model.MaxTokens, modelMaxTokenPresets)
	}
	if model.ContextWindow > 0 {
		a.modelDraft.ContextWindow = model.ContextWindow
		a.modelContextWindow = float64(model.ContextWindow)
		a.modelForm.ContextInput = modelNumberInputText(model.ContextWindow, modelContextWindowPresets)
	}
	if model.ReasoningTag != "" {
		a.modelDraft.ReasoningTag = model.ReasoningTag
	} else if a.modelDraft.ReasoningTag == "" {
		a.modelDraft.ReasoningTag = "reasoning_content"
	}
	a.modelDraft.VisionCapable = model.VisionCapable
}

const (
	modelTabChat = iota
	modelTabImage
	modelTabVoice
)

func (a *desktop) modelTabSelection() *ui.Signal[int] {
	if a.modelTab == nil {
		a.modelTab = ui.NewSignal(modelTabChat)
	}
	return a.modelTab
}

func (a *desktop) activeModelTab() int {
	if a.modelTab == nil {
		return modelTabChat
	}
	return a.modelTab.Peek()
}

// modelsPageBody keeps the toolbar, primary tabs and editor owners outside
// list/config refreshes. Only a change of tab mounts another editor set.
func (a *desktop) modelsPageBody() {
	tab := a.modelTabSelection()
	ui.Row().Style(style.Gap(gapField), style.Align(style.Center), style.Wrap(true)).Children(func() {
		uikit.Input(&a.modelSearch).Placeholder(locales.Text("搜索")).Key("model-search").Label(locales.Text("搜索模型")).Style(style.Width(200)).OnChange(func() { a.touchUI("model-results") })
		ui.Spacer()
		flat(locales.Text("导入")).OnClick(a.importModels)
		a.viewRegion("models", func() {
			flat(locales.Text("导出")).Disabled(len(a.config.Models) == 0 && (a.config.ImageGeneration == nil || len(a.config.ImageGeneration.Models) == 0) && len(a.config.VoiceModels) == 0).
				OnClick(a.exportModels)
		})
		primary(locales.Text("添加")).OnClick(a.addModel)
	})
	a.scrollTabStrip("models-tabs", func(gesture *uikit.TabGesture) {
		uikit.TabsSignal(tab, uikit.TabOptions{Style: uikit.DefaultTabStyle, Gesture: gesture},
			locales.Text("对话模型"), locales.Text("图片模型"), locales.Text("语音模型")).Key("tabs").OnChange(func() {
			if tab.Peek() != modelTabVoice {
				a.cancelVoiceRecording()
			}
			if tab.Peek() == modelTabChat {
				a.openChatModelEditorIfNeeded()
			} else {
				a.cancelOAuthWhenLeaving()
			}
		})
	})
	ui.DynamicOn(tab.Get, a.modelResults)
	ui.DynamicOn(tab.Get, func(tab int) {
		switch tab {
		case modelTabVoice:
			a.voiceModelsDialog()
			a.voiceRecorderDialog()
		case modelTabImage:
			a.imageModelDialog()
			a.imageModelTestDialog()
		default:
			a.chatModelDialog()
		}
	})
}

func (a *desktop) addModel() {
	switch a.activeModelTab() {
	case modelTabVoice:
		a.ensureVoiceModels()
		if !a.voiceModels.busy {
			a.voiceModels.open(-1)
		}
	case modelTabImage:
		a.ensureImageModels()
		if !a.imageModels.busy.Peek() {
			a.imageModels.openForm(-1)
		}
	default:
		if a.modelSaving {
			return
		}
		a.editModel(-1)
		a.setSurface(&a.modelForm.Open, true)
	}
}

func (a *desktop) modelResults(tab int) {
	var list indexedMemo[chatModelListKey, chatModelList]
	ui.Dynamic(func() {
		a.viewRevision("models").Get()
		a.viewRevision("model-results").Get()
		var chatModels chatModelList
		provider := ""
		if tab == modelTabChat {
			recent := a.prefs.RecentModels
			if len(recent) == 0 && a.config.LastUsedModel != nil {
				for _, model := range a.config.Models {
					if sameModelIdentity(modelIdentity(model), *a.config.LastUsedModel) {
						recent = []string{modelOption(model)}
						break
					}
				}
			}
			chatModels = list.get(len(a.config.Models), a.modelSearch+"\x00"+strings.Join(recent, "\x00"),
				func(i int) chatModelListKey { return chatModelListKeyFor(a.config.Models[i]) },
				func() chatModelList { return buildChatModelList(a.config.Models, a.modelSearch, recent) })
			provider = a.chatModelProviderTabs(chatModels.providers)
		}
		a.pageScroller(pagePane{section: provider, query: a.modelSearch, tab: tab}).Children(func() {
			ui.Column().Style(style.Gap(gapInline)).Children(func() {
				switch tab {
				case modelTabImage:
					a.imageModelsSection()
				case modelTabVoice:
					a.voiceModelsSection()
				default:
					a.chatModelsSection(a.config.Models, chatModels.indices, provider)
				}
			})
		})
	})
}

func (a *desktop) openChatModelEditorIfNeeded() {
	if a.modelForm.Open && a.modelDraft.AuthType == "chatgpt_oauth" && a.oauth != nil {
		a.loadOAuthAccounts()
	}
}

func (a *desktop) chatModelProviderTabs(order []string) string {
	if len(order) == 0 {
		return a.modelProvider
	}
	providerIndex := 0
	for i, name := range order {
		if name == a.modelProvider {
			providerIndex = i
		}
	}
	// The search box filters the list, so the provider the user picked can drop out of
	// order. Falling back to the first match here is display only: writing it back into
	// a.modelProvider would silently replace the user's choice for good, and clearing the
	// search could not restore it. Only a real tab click owns the selection.
	a.scrollSubTabs("models-providers", &providerIndex, func() {
		a.modelProvider = order[providerIndex]
		a.touchUI("model-results")
	}, order...)
	return order[providerIndex]
}

func (a *desktop) chatModelsSection(models []backend.ModelConfig, indices []int, provider string) {
	if len(indices) == 0 {
		emptyState(locales.Text("没有匹配的模型"), locales.Text("点击“添加”创建第一个模型。"), a.secondaryInk())
		return
	}

	// The list is already sorted. Only the selected provider is drawn, so
	// avoid copying every provider's models into groups on each frame.
	for _, index := range indices {
		m := models[index]
		name := m.ProviderName
		if name == "" {
			name = customProviderName
		}
		if name != provider {
			continue
		}
		rowCard("chat-model-"+modelOption(m), func() {
			ui.Row().Style(style.Gap(gapInline), style.Align(style.Center), style.Wrap(true)).Children(func() {
				ui.Text(modelTitle(m)).Style(style.FontSize(fsBody), style.FontWeight(style.Bold))
				neutralChip(apiFormatLabel(m.APIFormat))
				if m.DisplayName != "" && m.DisplayName != m.Model {
					neutralChip(m.Model)
				}
				ui.Spacer()
				cardFlatBusy(locales.Text("测试"), a.modelForm.EntryTestBusy[modelOption(m)]).Disabled(a.modelSaving).OnClick(func() { a.testSavedModel(m) })
				if backend.IsDeepSeekOfficialEndpoint(m.BaseURL) {
					id := modelIdentity(m)
					cardFlatBusy(locales.Text("余额"), a.modelForm.EntryBalanceBusy[id]).Disabled(a.modelSaving).OnClick(func() { a.queryModelBalance(m) })
				}
				cardFlat(locales.Text("复制")).Disabled(a.modelSaving).OnClick(func() { a.cloneModel(index) })
				cardFlat(locales.Text("编辑")).Disabled(a.modelSaving).OnClick(func() {
					for i, item := range a.config.Models {
						if sameModelIdentity(modelIdentity(item), modelIdentity(m)) {
							a.editModel(i)
							break
						}
					}
					a.setSurface(&a.modelForm.Open, true)
				})
				cardDanger(locales.Text("删除")).Disabled(a.modelSaving).OnClick(func() { a.deleteModel(m) })
			})
			ui.Row().Style(style.Gap(gapSection)).Children(func() {
				fieldNote(fmt.Sprintf("max %s · context %s", dashZero(m.MaxTokens), dashZero(m.ContextWindow)), a.secondaryInk())
			})
			base := m.BaseURL
			if base == "" {
				base = locales.Text("未配置 Base URL")
			}
			fieldNote(base, a.secondaryInk())
			if balance := a.modelForm.EntryBalance[modelIdentity(m)]; balance != "" {
				fieldNote(locales.Text("余额")+" "+balance, a.secondaryInk())
			}
		})
	}
}

func dashZero(v int) string {
	if v <= 0 {
		return "-"
	}
	return fmt.Sprint(v)
}

func apiFormatLabel(format string) string {
	switch format {
	case backend.APIFormatOpenAIResponses:
		return "OpenAI Responses"
	case backend.APIFormatAnthropicMessages:
		return "Anthropic Messages"
	}
	return "OpenAI Chat Completions"
}

// apiFormats is the one list of interface formats: the editor's options, the
// labels its cards show and the values it saves all come from here, so a stored
// value is never an alias the option list cannot display.
var apiFormats = []string{backend.APIFormatOpenAIChat, backend.APIFormatOpenAIResponses, backend.APIFormatAnthropicMessages}

func apiFormatSelect(value *string, ink ...style.Color) ui.Element {
	items := make([]uikit.Option, len(apiFormats))
	for i, format := range apiFormats {
		items[i] = uikit.Option{Value: format, Label: apiFormatLabel(format)}
	}
	return uikit.SelectField(value, items, ink...)
}

type chatModelListKey struct{ provider, display, model, base, option string }

func chatModelListKeyFor(m backend.ModelConfig) chatModelListKey {
	return chatModelListKey{m.ProviderName, m.DisplayName, m.Model, m.BaseURL, modelOption(m)}
}

type chatModelList struct {
	indices   []int
	providers []string
}

func buildChatModelList(models []backend.ModelConfig, search string, recent []string) chatModelList {
	query := strings.ToLower(strings.TrimSpace(search))
	var out chatModelList
	for i, m := range models {
		if query != "" {
			haystack := strings.ToLower(m.ProviderName + " " + m.DisplayName + " " + m.Model + " " + m.BaseURL)
			if !strings.Contains(haystack, query) {
				continue
			}
		}
		out.indices = append(out.indices, i)
	}
	sort.SliceStable(out.indices, func(i, j int) bool { return models[out.indices[i]].Model < models[out.indices[j]].Model })
	seen := map[string]bool{}
	for _, option := range recent {
		for _, i := range out.indices {
			if modelOption(models[i]) != option {
				continue
			}
			provider := models[i].ProviderName
			if provider == "" {
				provider = customProviderName
			}
			if !seen[provider] {
				seen[provider] = true
				out.providers = append(out.providers, provider)
			}
			break
		}
	}
	for _, i := range out.indices {
		provider := models[i].ProviderName
		if provider == "" {
			provider = customProviderName
		}
		if !seen[provider] {
			seen[provider] = true
			out.providers = append(out.providers, provider)
		}
	}
	return out
}

// ---- Chat model editor ---------------------------------------------------

func (a *desktop) chatModelDialog() {
	visible := a.surfaceSignal(&a.modelForm.Open, a.closeChatModelEditor)
	uikit.Dialog(visible, widthModal, func(panel ui.Element) {
		title := locales.Text("编辑模型")
		if a.modelEdit < 0 {
			title = locales.Text("添加模型")
		}
		if a.modelForm.CloneMode {
			title = locales.Text("复制模型")
		}
		formPanel(panel, 740, title, "", a.closeChatModelEditor,
			func() { a.viewRegion("model-editor", a.chatModelFields) },
			func() { a.viewRegion("model-editor-actions", a.chatModelActions) })
	})
}

func (a *desktop) chatModelFields() {
	c := ui.Current()
	fieldLabel(locales.Text("认证方式"))
	auth := a.modelDraft.AuthType
	authOptions := []uikit.Option{{Value: "api_key", Label: locales.Text("API Key 认证")}, {Value: "chatgpt_oauth", Label: locales.Text("ChatGPT 登录")}}

	uikit.SelectField(&auth, authOptions, a.secondaryInk()).Key("model-auth").Label(locales.Text("认证方式")).Style(style.Width(style.Fill)).OnChange(func() {
		a.changeModelAuth(auth)
	})
	if a.modelForm.CloneMode {
		fieldNote(fmt.Sprintf(locales.Text("从「%s」复制；API Key 需重新填写，Model ID 不能与原条目相同。"), a.modelForm.CloneSource), a.secondaryInk())
	}

	if a.modelDraft.AuthType == "chatgpt_oauth" {
		a.oauthPanel()
		options := []string{}
		if a.oauth != nil {
			for _, m := range a.oauth.models {
				options = append(options, m.Slug)
			}
		}
		if a.modelDraft.Model != "" && !containsString(options, a.modelDraft.Model) {
			options = append(options, a.modelDraft.Model)
		}
		ui.Box().Key("oauth-model-fields").Style(style.Columns(style.Tracks(style.Fr(1), style.Fr(1))), style.Width(style.Fill), style.Gap(gapSection)).Children(func() {
			ui.Column().Style(style.Gap(gapTight)).Children(func() {
				fieldLabel(locales.Text("供应商名称"))
				uikit.Input(&a.modelDraft.ProviderName).Key("oauth-provider").Label(locales.Text("供应商名称")).Style(style.Width(style.Fill)).Disabled(true)
			})
			ui.Column().Style(style.Gap(gapTight)).Children(func() {
				fieldLabelRequired(locales.Text("ChatGPT 模型"))
				uikit.Select(&a.modelDraft.Model, options, a.secondaryInk()).Key("oauth-model").Label(locales.Text("ChatGPT 模型")).Style(style.Width(style.Fill)).Disabled(a.modelSaving).OnChange(func() {
					if a.oauth != nil {
						for _, m := range a.oauth.models {
							if m.Slug == a.modelDraft.Model {
								a.modelDraft.DisplayName = m.DisplayName
								break
							}
						}
					}
				})
			})
			ui.Column().Style(style.Gap(gapTight)).Children(func() {
				fieldLabel(locales.Text("思考强度"))

				localizedSelect(&a.modelDraft.ReasoningEffort, reasoningLevels, a.secondaryInk()).Label(locales.Text("思考强度")).Style(style.Width(style.Fill))
			})
			ui.Column().Style(style.Gap(gapTight)).Children(func() {
				fieldLabel(locales.Text("上下文窗口"))
				if err := modelNumberCombobox("oauth-context-window", locales.Text("上下文窗口"), &a.modelForm.ContextInput, &a.modelContextWindow, modelContextWindowPresets, 10_000_000, a.secondaryInk()); err != nil {
					inlineError("oauth-context-window-error", err.Error())
				}
			})
		})
	} else {
		fieldLabel(locales.Text("供应商快速配置"))
		names := catalogProviderOptions()
		uikit.ComboboxField(a.modelProviderPreset, names, locales.Text("供应商快速配置"), "", func(chosen string) {
			a.modelProviderPreset = chosen
			a.invalidateModelFetch()
			if provider := findCatalogProviderByName(chosen); provider != nil {
				a.modelDraft.ProviderName = provider.Name
				a.modelDraft.BaseURL = provider.BaseURL
				a.modelDraft.APIFormat = provider.APIFormat
				model := findCatalogModel(provider, a.modelDraft.Model)
				if model == nil && len(provider.Models) > 0 {
					model = &provider.Models[0]
				}
				if model != nil {
					a.modelProviderModel = catalogModelLabel(*model)
					applyCatalogModel(a, *model)
				}
			} else {
				a.modelProviderModel = ""
			}
		}, a.secondaryInk()).Key("model-provider-preset").Style(style.Width(style.Fill))
		if provider := findCatalogProviderByName(a.modelProviderPreset); provider != nil {
			modelOptions := make([]string, 0, len(provider.Models))
			for _, model := range provider.Models {
				modelOptions = append(modelOptions, catalogModelLabel(model))
			}
			ui.Row().Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {
				uikit.ComboboxField(a.modelProviderModel, modelOptions, locales.Text("供应商模型"), "", func(chosenModel string) {
					a.modelProviderModel = chosenModel
					if model := findCatalogModel(provider, chosenModel); model != nil {
						applyCatalogModel(a, *model)
					} else {
						a.modelDraft.Model = chosenModel
						a.modelDraft.DisplayName = ""
					}
				}, a.secondaryInk()).Key("model-provider-model").Style(style.Grow(1))
				if provider.Doc != "" {

					services := c
					flat(locales.Text("查看供应商文档")).OnClick(func() { services.OpenURL(provider.Doc) })
				}
			})
			fieldNote(fmt.Sprintf(locales.Text("已从内置目录填入 %s 的接口地址、格式和模型参数；API Key 仍需自行填写。"), provider.Name), a.secondaryInk())
		}
		ui.Box().Key("model-main-fields").Style(style.Columns(style.Tracks(style.Fr(1), style.Fr(1))), style.Width(style.Fill), style.Gap(gapSection)).Children(func() {
			fieldRow("provider-name", locales.Text("供应商名称"), &a.modelDraft.ProviderName, false)
			ui.Column().Style(style.Gap(gapTight)).Children(func() {
				fieldLabel(locales.Text("接口格式"))

				apiFormatSelect(&a.modelDraft.APIFormat, a.secondaryInk()).Label(locales.Text("接口格式")).Style(style.Width(style.Fill)).
					OnChange(func() { a.touchUI("model-editor") })
			})
			ui.Column().Style(style.Gap(gapTight)).Children(func() {
				fieldLabelRequired("Model")
				ui.Row().Style(style.Gap(gapField)).Children(func() {
					// One searchable field that lists the models fetched from the provider
					// and still accepts a hand-typed id.
					uikit.ComboboxField(a.modelDraft.Model, a.modelDraftOptions(), "Model ID", modelIDPlaceholder(a.modelDraft.APIFormat), func(value string) { a.modelDraft.Model = value }, a.secondaryInk()).Key("model-id").Style(style.Grow(1))
					flatBusy(locales.Text("拉取模型"), a.modelForm.FetchBusy, a.modelForm.FetchBusy || a.modelSaving).OnClick(func() { a.fetchModelList() })
				})
				if a.modelForm.FetchNote != "" {
					inlineError("model-fetch-note", a.modelForm.FetchNote)
				}
			})
			fieldRowRequired("base-url", "Base URL", &a.modelDraft.BaseURL)
		})
		fieldLabel("API Keys")
		a.viewRegion("chat-model-keys", func() {
			for i := range a.modelKeys {
				i := i
				ui.Row().Key(fmt.Sprintf("chat-key-%d-%d", a.modelForm.KeyEpoch, i)).Style(style.Gap(gapTight), style.Align(style.Center)).Children(func() {

					ui.Text(fmt.Sprint(i+1)).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()), style.Width(14))
					uikit.PasswordInputInk("password", fmt.Sprintf("API Key %d", i+1), &a.modelKeys[i], a.secondaryInk()).Style(style.Grow(1))
					if len(a.modelKeys) > 1 {
						dangerIconAction("remove-key-"+fmt.Sprint(i), locales.Text("移除密钥"), "close", 22, func() {
							a.modelKeys = append(a.modelKeys[:i], a.modelKeys[i+1:]...)
							a.modelForm.KeyEpoch++
							a.touchUI("chat-model-keys")
						})
					}
				})
			}
		})
		flat(locales.Text("＋ 添加 Key")).OnClick(func() {
			a.modelKeys = append(a.modelKeys, "")
			a.touchUI("chat-model-keys")
		})
		fieldNote(locales.Text("可留空（本地推理无需鉴权）。多个 Key 按顺序故障切换，只在尚未开始输出时切换。"), a.secondaryInk())
		ui.Box().Key("model-parameters").Style(style.Columns(style.Tracks(style.Fr(1), style.Fr(1))), style.Width(style.Fill), style.Gap(gapSection)).Children(func() {
			ui.Column().Style(style.Gap(gapTight)).Children(func() {
				fieldLabel("Max Tokens")
				if err := modelNumberCombobox("max-tokens", "Max Tokens", &a.modelForm.MaxTokensInput, &a.modelMaxTokens, modelMaxTokenPresets, 2_000_000, a.secondaryInk()); err != nil {
					inlineError("max-tokens-error", err.Error())
				}
			})
			ui.Column().Style(style.Gap(gapTight)).Children(func() {
				fieldLabel(locales.Text("推理标签"))
				uikit.ComboboxField(a.modelDraft.ReasoningTag, []string{"reasoning_content", "reasoning", "think", "thinking", "thought", "reason"}, locales.Text("推理标签"), "", func(value string) { a.modelDraft.ReasoningTag = value }, a.secondaryInk()).Key("reasoning-tag").Style(style.Width(style.Fill))
			})
		})
		if a.modelDraft.APIFormat == backend.APIFormatOpenAIChat || a.modelDraft.APIFormat == backend.APIFormatOpenAIResponses {
			fieldLabel(locales.Text("Token 参数"))
			options := []uikit.Option{{Value: "auto", Label: "auto"}, {Value: "omit", Label: locales.Text("由上游决定（不发送输出上限）")}}
			if a.modelDraft.APIFormat == backend.APIFormatOpenAIChat {
				options = append(options, uikit.Option{Value: "max_tokens", Label: "max_tokens"}, uikit.Option{Value: "max_completion_tokens", Label: "max_completion_tokens"})
			} else if a.modelDraft.TokenParam == "max_tokens" || a.modelDraft.TokenParam == "max_completion_tokens" {
				options = append(options, uikit.Option{Value: a.modelDraft.TokenParam, Label: a.modelDraft.TokenParam})
			}
			uikit.SelectField(&a.modelDraft.TokenParam, options, a.secondaryInk()).Key("token-param").Label(locales.Text("Token 参数")).Style(style.Width(style.Fill))
		}
		ui.Box().Key("model-effort-context").Style(style.Columns(style.Tracks(style.Fr(1), style.Fr(1))), style.Width(style.Fill), style.Gap(gapSection)).Children(func() {
			ui.Column().Style(style.Gap(gapTight)).Children(func() {
				fieldLabel(locales.Text("思考强度"))

				localizedSelect(&a.modelDraft.ReasoningEffort, reasoningLevels, a.secondaryInk()).Label(locales.Text("思考强度")).Style(style.Width(style.Fill))
			})
			ui.Column().Style(style.Gap(gapTight)).Children(func() {
				fieldLabel(locales.Text("上下文窗口"))
				if err := modelNumberCombobox("context-window", locales.Text("上下文窗口"), &a.modelForm.ContextInput, &a.modelContextWindow, modelContextWindowPresets, 10_000_000, a.secondaryInk()); err != nil {
					inlineError("context-window-error", err.Error())
				}
			})
		})
		advanced, commitAdvanced := uikit.Bind(&a.modelForm.AdvancedOpen)
		ui.Column().Key("model-advanced-group").Style(style.Width(style.Fill)).Children(func() {
			liveDisclosure("model-advanced", locales.Text("高级设置"), disclosureFlat, advanced).Style(style.AlignSelf(style.Start)).OnClick(func() {
				advanced.Set(!advanced.Peek())
				commitAdvanced()
			})
			uikit.Reveal(advanced, func() {

				ui.Column().Style(style.Width(style.Fill), style.Gap(16)).Style(style.Padding(16, 0, 0)).Children(func() {
					fieldLabel(locales.Text("自定义请求头（JSON）"))
					textArea("custom-headers", locales.Text("自定义请求头"), `{"X-Header": "value"}`, &a.modelHeaders, 90)
					fieldNote(locales.Text("随该模型每个 API 请求发送，可覆盖 Authorization / User-Agent；传输层头会被忽略。"), a.secondaryInk())
				})
			}).Key("model-advanced-details")

		})
	}
}

func (a *desktop) chatModelActions() {
	flatBusy(locales.Text("测试连接"), a.modelForm.TestBusy, a.modelForm.TestBusy || a.modelSaving).OnClick(func() { a.testModelDraft() })
	flat(locales.Text("取消")).OnClick(a.closeChatModelEditor)
	label := locales.Text("保存修改")
	if a.modelEdit < 0 {
		label = locales.Text("添加")
	}
	primaryBusy(label, a.modelSaving, a.modelSaving || a.modelForm.TestBusy).OnClick(a.saveModelDraft)
}

// modelDraftOptions is what the Model dropdown can offer: the models returned
// by the last 拉取模型 call first, then the ones already configured against the
// same endpoint, so an existing id stays pickable before any fetch happens.
func (a *desktop) modelDraftOptions() []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(a.modelForm.Fetched)+len(a.config.Models)+1)
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, name := range a.modelForm.Fetched {
		add(name)
	}
	for _, model := range a.config.Models {
		if model.AuthType == "chatgpt_oauth" || !sameModelEndpoint(model, a.modelDraft) {
			continue
		}
		add(model.Model)
	}
	add(a.modelDraft.Model)
	return out
}

// sameModelEndpoint reports whether two drafts point at the same API base; an
// empty Base URL falls back to the provider name.
func sameModelEndpoint(model, draft backend.ModelConfig) bool {
	trim := func(s string) string { return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(s), "/")) }
	if base, ref := trim(model.BaseURL), trim(draft.BaseURL); base != "" && ref != "" {
		return base == ref
	}
	return strings.EqualFold(strings.TrimSpace(model.ProviderName), strings.TrimSpace(draft.ProviderName))
}

func modelIDPlaceholder(format string) string {
	switch format {
	case backend.APIFormatOpenAIResponses:
		return "gpt-4.1-mini"
	case backend.APIFormatAnthropicMessages:
		return "claude-sonnet-5"
	}
	return "deepseek-v4-flash"
}

func (a *desktop) fetchModelList() {
	if a.modelForm.FetchBusy || a.modelSaving {
		return
	}
	key := ""
	if len(a.modelKeys) > 0 {
		key = strings.TrimSpace(a.modelKeys[0])
	}
	headers := map[string]string{}
	if strings.TrimSpace(a.modelHeaders) != "" {
		if err := json.Unmarshal([]byte(a.modelHeaders), &headers); err != nil {
			a.modelForm.FetchNote = locales.Text("拉取模型列表失败：自定义请求头必须是 JSON 对象")
			a.touchUI("model-editor")
			return
		}
	}
	a.modelForm.FetchBusy = true
	a.modelForm.FetchNote = locales.Text("拉取中…")
	a.touchUI("model-editor")
	a.modelForm.FetchSeq++
	seq := a.modelForm.FetchSeq
	base, format, auth, provider := a.modelDraft.BaseURL, a.modelDraft.APIFormat, a.modelDraft.AuthType, a.modelDraft.ProviderName
	rawHeaders := a.modelHeaders
	go func() {
		models, err := a.core.FetchModelList(base, key, headers)
		a.updateRegions([]string{"model-editor"}, func() {
			if a.modelForm.FetchSeq != seq {
				return
			}
			a.modelForm.FetchBusy = false
			currentKey := ""
			if len(a.modelKeys) > 0 {
				currentKey = strings.TrimSpace(a.modelKeys[0])
			}
			if !a.modelForm.Open || a.modelDraft.BaseURL != base || a.modelDraft.APIFormat != format || a.modelDraft.AuthType != auth || a.modelDraft.ProviderName != provider || currentKey != key || a.modelHeaders != rawHeaders {
				a.modelForm.FetchNote = ""
				return
			}
			if err != nil {
				a.modelForm.FetchNote = locales.Text("拉取模型列表失败：") + err.Error()
				return
			}
			if len(models) == 0 {
				a.modelForm.FetchNote = locales.Text("接口未返回任何模型")
				return
			}
			a.modelForm.FetchNote = fmt.Sprintf(locales.Text("已获取 %d 个模型，可在 Model 下拉中选择。"), len(models))
			a.modelForm.Fetched = models
		})
	}()
}

func (a *desktop) invalidateModelFetch() {
	a.modelForm.FetchSeq++
	a.modelForm.FetchBusy = false
	a.modelForm.FetchNote = ""
	a.modelForm.Fetched = nil
}

func (a *desktop) testModelDraft() {
	if a.modelForm.TestBusy || a.modelSaving {
		return
	}
	m, err := a.preparedModelDraft()
	if err != nil {
		a.notifyError(err.Error())
		return
	}
	a.modelForm.TestBusy = true
	a.touchUI("model-editor-actions")
	a.runModelTest(m, "model-editor-actions", func() { a.modelForm.TestBusy = false })
}

// testSavedModel runs the editor's connection test for a model already in the
// list. The entry brings its own keys and headers, so nothing in the editor
// draft takes part.
func (a *desktop) testSavedModel(m backend.ModelConfig) {
	key := modelOption(m)
	if a.modelSaving || a.modelForm.EntryTestBusy[key] {
		return
	}
	if a.modelForm.EntryTestBusy == nil {
		a.modelForm.EntryTestBusy = map[string]bool{}
	}
	a.modelForm.EntryTestBusy[key] = true
	a.touchUI("models")
	a.runModelTest(m, "models", func() { delete(a.modelForm.EntryTestBusy, key) })
}

// runModelTest tests one connection off the UI thread and reports the outcome
// once, after done clears the caller's running flag. The model is named in the
// notice: a test started from the list shows no form to say which row it was.
func (a *desktop) runModelTest(m backend.ModelConfig, region string, done func()) {
	name := modelOption(m)
	go func() {
		err := a.core.TestModelConnection(m)
		a.updateRegions([]string{region}, func() {
			done()
			if err != nil {
				a.notifyError(name + " · " + locales.Text("连接失败：") + err.Error())
				return
			}
			a.notifySuccess(name + " · " + locales.Text("连接成功"))
		})
	}()
}

// queryModelBalance reads the DeepSeek account balance behind one saved model.
// Only the button starts it: no polling, no refresh on page open, and the
// amount stays until this row is edited or deleted.
func (a *desktop) queryModelBalance(m backend.ModelConfig) {
	id := modelIdentity(m)
	if a.modelSaving || a.modelForm.EntryBalanceBusy[id] {
		return
	}
	if a.modelForm.EntryBalanceBusy == nil {
		a.modelForm.EntryBalanceBusy = map[backend.ModelIdentity]bool{}
	}
	a.modelForm.EntryBalanceBusy[id] = true
	a.touchUI("models")
	name := modelOption(m)
	go func() {
		balances, err := a.core.QueryModelBalance(m)
		a.updateRegions([]string{"models"}, func() {
			delete(a.modelForm.EntryBalanceBusy, id)
			if err != nil {
				a.notifyError(name + " · " + locales.Text("查询余额失败：") + err.Error())
				return
			}
			if a.modelForm.EntryBalance == nil {
				a.modelForm.EntryBalance = map[backend.ModelIdentity]string{}
			}
			a.modelForm.EntryBalance[id] = formatModelBalance(balances)
		})
	}()
}

// invalidateModelBalance drops a row's amount, which is what saving or
// deleting that model has to do: the amount belongs to the previous key.
func (a *desktop) invalidateModelBalance(id backend.ModelIdentity) {
	delete(a.modelForm.EntryBalance, id)
	delete(a.modelForm.EntryBalanceBusy, id)
}

// formatModelBalance turns the currency lines into what the card shows.
func formatModelBalance(balances []backend.ModelBalance) string {
	parts := make([]string, 0, len(balances))
	for _, b := range balances {
		parts = append(parts, strings.TrimSpace(b.Total+" "+b.Currency))
	}
	return strings.Join(parts, " · ")
}

// ---- Import / export ----------------------------------------------------

func (a *desktop) importModels() {
	if a.activeModelTab() == modelTabVoice {
		a.importVoiceModels()
		return
	}
	image := a.activeModelTab() == modelTabImage
	go func() {
		path, err := a.core.SelectJSONFile(locales.Text("导入模型配置"))
		if err != nil || path == "" {
			if err != nil {
				a.fail(err)
			}
			return
		}
		data, err := a.core.ReadLocalTextFile(path)
		if err != nil {
			a.fail(err)
			return
		}
		var payload struct {
			Kind          string                 `json:"kind"`
			Models        []json.RawMessage      `json:"models"`
			ImageGenerate *backend.ModelIdentity `json:"generateModel"`
			ImageEdit     *backend.ModelIdentity `json:"editModel"`
		}
		if err := json.Unmarshal([]byte(data), &payload); err != nil {
			a.updateRegions([]string{"models"}, func() { a.notify(locales.Text("无法导入，请选择有效的模型配置文件。")) })
			return
		}
		if image {
			if payload.Kind != "" && payload.Kind != "ally-image-models" {
				a.updateRegions([]string{"models"}, func() {
					a.notify(locales.Text("这是对话模型配置文件，请切换到「对话模型」分类导入。"))
				})
				return
			}
			var models []backend.ImageModelConfig
			raw, _ := json.Marshal(payload.Models)
			if err := json.Unmarshal(raw, &models); err != nil {
				a.updateRegions([]string{"models"}, func() { a.notify(locales.Text("无法导入，请选择有效的 Ally 生图模型配置文件。")) })
				return
			}
			a.updateRegions([]string{"models"}, func() {
				a.ensureImageModels()
				added, updated := 0, 0
				for _, m := range models {
					replaced := false
					for i := range a.imageModels.config.Models {
						if imageIdentityKey(a.imageModels.config.Models[i].ProviderName, a.imageModels.config.Models[i].Model) == imageIdentityKey(m.ProviderName, m.Model) {
							a.imageModels.config.Models[i] = m
							replaced = true
							updated++
							break
						}
					}
					if !replaced {
						a.imageModels.config.Models = append(a.imageModels.config.Models, m)
						added++
					}
				}
				a.applyImageConfig()
				a.notifySuccess(fmt.Sprintf(locales.Text("导入完成：新增 %d 个，更新 %d 个"), added, updated))
			})
			return
		}
		if payload.Kind != "" && payload.Kind != "ally-chat-models" {
			a.updateRegions([]string{"models"}, func() {
				a.notify(locales.Text("这是生图模型配置文件，请切换到「图片模型」分类导入。"))
			})
			return
		}
		var models []backend.ModelConfig
		raw, _ := json.Marshal(payload.Models)
		if err := json.Unmarshal(raw, &models); err != nil {
			a.updateRegions([]string{"models"}, func() { a.notify(locales.Text("无法导入，请选择有效的 Ally 对话模型配置文件。")) })
			return
		}
		for i := range models {
			models[i] = backend.NormalizeImportedModel(models[i])
		}

		a.updateRegions([]string{"models"}, func() {
			previous, done := a.configWriteSlot()
			go func() {
				defer close(done)
				waitConfigWrite(previous)
				added, updated, err := a.core.ImportNativeModels(models)
				a.writeFailures.record("config", err)
				var fresh backend.ConfigState
				if err == nil {
					fresh, err = a.core.GetConfig()
				}
				a.updateRegions([]string{"models"}, func() {
					if err != nil {
						a.notifyError(err.Error())
						return
					}
					a.config = fresh
					a.notifySuccess(fmt.Sprintf(locales.Text("导入完成：新增 %d 个，更新 %d 个"), added, updated))
				})
			}()
		})
	}()
}

func (a *desktop) exportModels() {
	if a.activeModelTab() == modelTabVoice {
		a.exportVoiceModels()
		return
	}
	image := a.activeModelTab() == modelTabImage
	var kind string
	var models any
	if image {
		a.ensureImageModels()
		kind = "ally-image-models"
		models = a.imageModels.config.Models
	} else {
		kind = "ally-chat-models"
		models = a.config.Models
	}
	payload := map[string]any{"kind": kind, "formatVersion": 1, "models": models}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		a.notifyError(err.Error())
		return
	}
	name := "ally-chat-models.json"
	if image {
		name = "ally-image-models.json"
	}
	a.exportText(name, string(data))
}
