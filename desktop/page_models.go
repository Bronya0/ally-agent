// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"encoding/json"
	"fmt"
	"slices"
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

// modelsPageBody is the model management surface: search/import/export/add,
// two tabs, and provider-grouped card lists.
func (a *desktop) modelsPageBody() {
	var list *indexedMemo[chatModelListKey, chatModelList]
	if a.modelTab == "" {
		a.modelTab = "对话模型"
	}
	wantTab := 0
	if a.modelTab == "语音模型" {
		wantTab = 2
	} else if a.modelTab == "图片模型" {
		wantTab = 1
	}
	if a.modelTabIdx != wantTab {
		a.modelTabIdx = wantTab
	}
	ui.Row().Style(style.Gap(gapField), style.Align(style.Center), style.Wrap(true)).Children(func() {

		uikit.Input(&a.modelSearch).Placeholder(locales.Text("搜索")).Key("model-search").Label(locales.Text("搜索模型")).Style(style.Width(200)).OnChange(func() { a.touchUI("model-results") })
		list = new(indexedMemo[chatModelListKey, chatModelList])
		ui.Spacer()
		flat(locales.Text("导入")).OnClick(func() { a.importModels() })
		flat(locales.Text("导出")).Disabled(len(a.config.Models) == 0 && (a.config.ImageGeneration == nil || len(a.config.ImageGeneration.Models) == 0) && len(a.config.VoiceModels) == 0).
			OnClick(func() { a.exportModels() })
		primary(locales.Text("添加")).OnClick(func() {
			if a.modelTab == "语音模型" {
				a.ensureVoiceModels()
				a.voiceModels.open(-1)
				return
			}
			if a.modelTab == "图片模型" {
				a.ensureImageModels()
				a.imageModels.openForm(-1)
				return
			}
			a.editModel(-1)
			a.setSurface(&a.modelForm.Open, true)
			a.touchUI("models")
		})
	})
	tabIndex := &a.modelTabIdx
	a.scrollTabs("models-tabs", tabIndex, func() {
		if a.modelTab == "语音模型" && *tabIndex != 2 {
			a.cancelVoiceRecording()
		}
		if *tabIndex == 2 {
			a.cancelOAuthWhenLeaving()
			a.ensureVoiceModels()
			a.modelTab = "语音模型"
		} else if *tabIndex == 1 {
			a.cancelOAuthWhenLeaving()
			a.ensureImageModels()
			a.modelTab = "图片模型"
		} else {
			a.modelTab = "对话模型"
			a.openChatModelEditorIfNeeded()
		}
		a.touchUI("models")
	}, locales.Text("对话模型"), locales.Text("图片模型"), locales.Text("语音模型"))
	a.viewRegion("model-results", func() {
		var chatModels chatModelList
		provider := ""
		if a.modelTab == "对话模型" {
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
		} else {
			*list = indexedMemo[chatModelListKey, chatModelList]{}
		}
		ui.ScrollView().Style(style.Grow(1), style.MinHeight(0)).Children(func() {
			ui.Column().Style(style.Gap(gapInline)).Children(func() {
				if a.modelTab == "语音模型" {
					a.voiceModelsSection()
				} else if a.modelTab == "图片模型" {
					a.imageModelsSection()
				} else {
					a.chatModelsSection(a.config.Models, chatModels.indices, provider)
				}
			})
		})
	})
	if a.modelTab == "语音模型" {
		a.voiceModelsDialog()
		a.voiceRecorderDialog()
	} else if a.modelTab == "图片模型" {
		a.imageModelDialog()
		a.imageModelTestDialog()
	} else {
		a.chatModelDialog()
	}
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
					a.touchUI("models")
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
	c := ui.Current()
	open := a.modelForm.Open
	if !open {
		return
	}
	if a.modelDraft.AuthType == "" {
		a.modelDraft.AuthType = "api_key"
	}
	title := locales.Text("编辑模型")
	if a.modelEdit < 0 {
		title = locales.Text("添加模型")
	}
	if a.modelForm.CloneMode {
		title = locales.Text("复制模型")
	}
	a.formDialog(&a.modelForm.Open, widthModal, 740, title, "", func() {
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
						OnChange(func() { a.touchUI("models") })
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
	}, func() {
		flatBusy(locales.Text("测试连接"), a.modelForm.TestBusy, a.modelForm.TestBusy || a.modelSaving).OnClick(func() { a.testModelDraft() })
		flat(locales.Text("取消")).OnClick(func() { a.closeChatModelEditor() })
		primaryBusy(map[bool]string{true: locales.Text("添加"), false: locales.Text("保存修改")}[a.modelEdit < 0], a.modelSaving, a.modelSaving || a.modelForm.TestBusy).OnClick(func() { a.saveModelDraft() })
	}, a.closeChatModelEditor)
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
			return
		}
	}
	a.modelForm.FetchBusy = true
	a.modelForm.FetchNote = locales.Text("拉取中…")
	a.modelForm.FetchSeq++
	seq := a.modelForm.FetchSeq
	base, format, auth, provider := a.modelDraft.BaseURL, a.modelDraft.APIFormat, a.modelDraft.AuthType, a.modelDraft.ProviderName
	rawHeaders := a.modelHeaders
	go func() {
		models, err := a.core.FetchModelList(base, key, headers)
		a.updateRegions([]string{"models"}, func() {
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
	a.runModelTest(m, func() { a.modelForm.TestBusy = false })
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
	a.runModelTest(m, func() { delete(a.modelForm.EntryTestBusy, key) })
}

// runModelTest tests one connection off the UI thread and reports the outcome
// once, after done clears the caller's running flag. The model is named in the
// notice: a test started from the list shows no form to say which row it was.
func (a *desktop) runModelTest(m backend.ModelConfig, done func()) {
	name := modelOption(m)
	go func() {
		err := a.core.TestModelConnection(m)
		a.updateRegions([]string{"models"}, func() {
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

// ---- Image models -------------------------------------------------------

func (a *desktop) imageModelsSection() {
	// Leaving the models page clears this state so the next visit rereads the
	// config; the image tab must rebuild it here or the section renders nothing.
	a.ensureImageModels()
	s := a.imageModels
	if s == nil {
		return
	}
	card("image-defaults", func() {
		ui.Row().Style(style.Gap(gapField), style.Align(style.Center), style.Wrap(true)).Children(func() {

			uikit.Switch(&s.config.Enabled, "").Key("image-enabled").Disabled(s.busy).Label(locales.Text("使用生图工具")).OnChange(func() {
				a.applyImageConfig()
			})
			ui.Text(locales.Text("使用生图工具")).Style(style.FontSize(fsSmall))
			ui.Spacer()
			fieldLabel(locales.Text("默认生图模型"))

			imageModelSelect(&s.generate, s.options(false), a.secondaryInk()).Label(locales.Text("默认生图模型")).Style(style.Width(220)).Disabled(s.busy).OnChange(func() {
				s.chooseDefault(s.generate, false)
				a.applyImageConfig()
			})
			fieldLabel(locales.Text("默认编辑模型"))

			imageModelSelect(&s.edit, s.options(true), a.secondaryInk()).Label(locales.Text("默认编辑模型")).Style(style.Width(220)).Disabled(s.busy).OnChange(func() {
				s.chooseDefault(s.edit, true)
				a.applyImageConfig()
			})
			cardFlat(locales.Text("测试")).Disabled(s.busy || s.config.GenerateModel == nil).OnClick(func() {
				if s.config.GenerateModel != nil {
					s.test = &imageModelTest{model: *s.config.GenerateModel}
					s.testOpen = true
					a.touchUI("models")
				}
			})
		})
		fieldNote(locales.Text("供所有会话共用，原图与每次编辑结果保存在本地。MiniMax 仅支持文生图；工具列表变更在新会话生效。"), a.secondaryInk())
	})
	models := a.filteredImageModels(s)

	if len(models) == 0 {
		emptyState(locales.Text("尚未配置生图模型"), locales.Text("点击“添加”创建第一个生图模型。"), a.secondaryInk())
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
								a.touchUI("models")
								break
							}
						}
					})
					cardFlat(locales.Text("测试")).Disabled(s.busy).OnClick(func() {
						s.test = &imageModelTest{model: *imageIdentity(m)}
						s.testOpen = true
						a.touchUI("models")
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
	query := strings.ToLower(strings.TrimSpace(a.modelSearch))
	var out []backend.ImageModelConfig
	for _, m := range s.config.Models {
		if query != "" {
			haystack := strings.ToLower(m.ProviderName + " " + m.Model + " " + m.BaseURL)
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
	s := a.imageModels
	if s == nil || !s.formOpen {
		return
	}
	title := locales.Text("编辑生图模型")
	if s.editing < 0 {
		title = locales.Text("添加生图模型")
	}
	a.formDialog(&s.formOpen, widthModal, 620, title, "", func() {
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
	}, func() {
		flat(locales.Text("取消")).OnClick(func() { a.setSurface(&s.formOpen, false) })
		primary(locales.Text("保存")).Disabled(s.busy).OnClick(func() { a.saveImageModelDraft() })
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
	model, err := normalizeImageDraft(s.draft, s.draftKeys, s.headers)
	if err == nil {
		err = s.replace(s.editing, &model)
	}
	if err != nil {
		a.notifyError(err.Error())
		return
	}
	s.formOpen = false
	a.applyImageConfig()
}

func (a *desktop) deleteImageModel(m backend.ImageModelConfig) {
	s := a.imageModels
	index := -1
	for i, item := range s.config.Models {
		if imageIdentityKey(item.ProviderName, item.Model) == imageIdentityKey(m.ProviderName, m.Model) {
			index = i
			break
		}
	}
	if index < 0 {
		return
	}
	a.confirmAction(locales.Text("删除图片模型"), modelLabel(m.ProviderName, m.Model), func() error { return nil }, func() {
		_ = s.replace(index, nil)
		s.formOpen = false
		a.applyImageConfig()
	})
}

func (a *desktop) imageModelTestDialog() {
	s := a.imageModels
	if s == nil || s.test == nil {
		return
	}
	if !s.testOpen {
		s.test = nil
		return
	}
	t := s.test
	a.modalCard(&s.testOpen, widthModalWide, func() {
		modalTitle(locales.Text("测试"), modelLabel(t.model.ProviderName, t.model.Model))
		textArea("test-prompt", locales.Text("提示词"), locales.Text("描述要生成或编辑的图片…"), &t.prompt, 100)
		canEdit := false
		for _, m := range s.config.Models {
			if imageIdentityKey(m.ProviderName, m.Model) == imageIdentityKey(t.model.ProviderName, t.model.Model) {
				canEdit = m.Protocol != "minimax-images"
				break
			}
		}
		ui.Row().Style(style.Gap(gapField), style.Align(style.Center), style.Wrap(true)).Children(func() {
			flat(locales.Text("添加参考图")).Disabled(t.busy || !canEdit || len(t.inputs) >= 5).OnClick(func() { a.chooseImageTestInputs(s, t) })

			localizedSelect(&t.ratio, []string{"", "1:1", "3:2", "2:3"}, a.secondaryInk()).Label(locales.Text("比例")).Style(style.Width(120)).Disabled(t.busy)
			if canEdit {
				fieldNote(locales.Text("有参考图时使用图生图。最多 5 张 PNG/JPEG/WebP，合计 20 MiB。"), a.secondaryInk())
			} else {
				fieldNote(locales.Text("此模型仅支持文生图。"), a.secondaryInk())
			}
		})

		if len(t.inputs) > 0 {
			ui.Row().Style(style.Gap(gapField), style.Wrap(true)).Children(func() {
				for i, in := range t.inputs {
					i, in := i, in
					ui.Column().Key(fmt.Sprintf("test-input-%d", i)).Style(style.Width(96), style.Gap(gapTight)).Children(func() {
						if in.preview != nil {
							ui.Image(in.preview).Fit(ui.Contain).Style(style.Width(88), style.Height(88))
						}
						dangerButton(locales.Text("删除")).Disabled(t.busy).OnClick(func() { t.inputs = slices.Delete(t.inputs, i, i+1) })
					})
				}
			})
		}
		inlineError("test-err", t.err)
		ui.Row().Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {
			fieldNote(locales.Text("仅显示本次打开期间的结果，原图自动保存在本地。"), a.secondaryInk())
			ui.Spacer()
			label := locales.Text("文生图")
			if len(t.inputs) > 0 {
				label = locales.Text("图生图")
			}
			primaryBusy(label, t.busy, t.busy || strings.TrimSpace(t.prompt) == "").OnClick(func() { a.runImageModelTest(s, t) })
		})

		for _, result := range t.results {
			result := result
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
							a.updateRegions([]string{"models"}, func() { a.notify(locales.Text("已导出：") + path) })
						}
						return err
					})
				})
			})
		}
	}, func() {
		s.test = nil
	})
}

// ---- Import / export ----------------------------------------------------

func (a *desktop) importModels() {
	if a.modelTab == "语音模型" {
		a.importVoiceModels()
		return
	}
	image := a.modelTab == "图片模型"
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
	if a.modelTab == "语音模型" {
		a.exportVoiceModels()
		return
	}
	image := a.modelTab == "图片模型"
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
