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

const maxModelOutputTokens = 10_000_000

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

func (a *desktop) modelPageActions() {
	tab := a.modelTabSelection()
	ui.DynamicOn(tab.Get, func(tab int) {
		if tab == modelTabChat {
			pageAction(locales.Text("心跳探测"), "stats").OnClick(a.openHeartbeat)
		}
	})
	pageAction(locales.Text("导入"), "download").OnClick(a.importModels)
	ui.DynamicOn(tab.Get, func(tab int) {
		a.viewRegion("models", func() {
			hasModels := len(a.config.Models) > 0
			switch tab {
			case modelTabImage:
				hasModels = a.config.ImageGeneration != nil && len(a.config.ImageGeneration.Models) > 0
			case modelTabVoice:
				hasModels = len(a.config.VoiceModels) > 0
			}
			pageAction(locales.Text("导出"), "upload").Disabled(!hasModels).OnClick(a.exportModels)
		})
	})
	addEntryButton().OnClick(a.addModel)
}

// The provider and list share a filtered index. Keep the search input, tabs
// and dialog owners outside the results so updates preserve focus and drafts.
func (a *desktop) modelsPageBody() {
	tab := a.modelTabSelection()
	uikit.FilterBar(uikit.FilterBarOptions{
		Search: a.modelSearch.signal(), SearchKey: "model-search", SearchLabel: locales.Text("搜索模型"), Placeholder: locales.Text("搜索模型或供应商"),
		Tabs: func() {
			a.scrollSignalTabs("models-tabs", tab, uikit.TabOptions{Style: uikit.DefaultTabStyle}, func() {
				if tab.Peek() != modelTabVoice {
					a.cancelVoiceRecording()
				}
				if tab.Peek() == modelTabChat {
					a.openChatModelEditorIfNeeded()
				} else {
					a.cancelOAuthWhenLeaving()
				}
			}, locales.Text("对话模型"), locales.Text("图片模型"), locales.Text("语音模型"))
		},
	}, nil, nil)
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
			a.heartbeatDialog()
		}
	})
}

func (a *desktop) addModel() {
	switch a.activeModelTab() {
	case modelTabVoice:
		a.ensureVoiceModels()
		if !a.voiceModels.busy.Peek() {
			a.voiceModels.open(-1)
		}
	case modelTabImage:
		a.ensureImageModels()
		if !a.imageModels.busy.Peek() {
			a.imageModels.openForm(-1)
		}
	default:
		if a.modelSaving.Peek() {
			return
		}
		a.editModel(-1)
		list := buildChatModelList(a.config.Models, a.modelSearch.Peek(), a.recentChatModels())
		if len(list.providers) > 0 {
			a.modelDraft.ProviderName = list.provider(a.modelProvider.Peek())
		}
		a.modelForm.Open.Set(true)
	}
}

func (a *desktop) recentChatModels() []string {
	if len(a.prefs.RecentModels) == 0 && a.config.LastUsedModel != nil {
		for _, model := range a.config.Models {
			if sameModelIdentity(modelIdentity(model), *a.config.LastUsedModel) {
				return []string{modelKey(model)}
			}
		}
	}
	return a.prefs.RecentModels
}

func (a *desktop) modelResults(tab int) {
	var filtered func() chatModelList
	if tab == modelTabChat {
		var index indexedMemo[chatModelListKey, chatModelList]
		list := ui.NewMemoFunc(func() chatModelList {
			a.viewRevision("models").Get()
			a.viewRevision("model-results").Get()
			query := a.modelSearch.Get()
			recent := a.recentChatModels()
			return index.get(len(a.config.Models), query+"\x00"+strings.Join(recent, "\x00"),
				func(i int) chatModelListKey { return chatModelListKeyFor(a.config.Models[i]) },
				func() chatModelList { return buildChatModelList(a.config.Models, query, recent) })
		}, nil)
		filtered = list.Get
		// A refresh of model details need not rebuild the provider strip.
		// The shared index is scoped to this tab, not the whole model page.
		modelProviderTabs("models-providers", a.tabStripOf("models-providers").scrollState(), filtered, a.modelProvider.signal(), nil)
	}
	ui.Dynamic(func() {
		a.viewRevision("models").Get()
		a.viewRevision("model-results").Get()
		query := a.modelSearch.Get()
		var chatModels chatModelList
		provider := ""
		if tab == modelTabChat {
			chatModels = filtered()
			provider = chatModels.provider(a.modelProvider.Get())
		}

		a.pageScroller(pagePane{section: provider, query: query, tab: tab}).Children(func() {
			ui.Column().Style(style.Gap(uikit.GapList)).Children(func() {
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
	if a.modelForm.Open.Peek() && a.modelDraft.AuthType == "chatgpt_oauth" && a.oauth != nil {
		a.loadOAuthAccounts()
	}
}

func modelProviderTabs(id string, scroll *ui.ScrollState, list func() chatModelList, provider *ui.Signal[string], changed func()) {
	providers := ui.NewMemoFunc(func() []string { return list().providers }, slices.Equal)
	ui.Dynamic(func() {
		order := providers.Get()
		if len(order) == 0 {
			return
		}
		selected := max(0, slices.Index(order, provider.Peek()))
		uikit.ScrollTabs(id, scroll, &selected, uikit.TabOptions{Style: uikit.DefaultTabStyle, Secondary: true}, func() {
			provider.Set(order[selected])
			if changed != nil {
				changed()
			}
		}, order...)
	})
}

// A search may hide the last choice. Only a user selection replaces it.
func (list chatModelList) provider(selected string) string {
	if len(list.providers) == 0 {
		return selected
	}
	return list.providers[max(0, slices.Index(list.providers, selected))]
}

func (a *desktop) chatModelsSection(models []backend.ModelConfig, indices []int, provider string) {
	if len(indices) == 0 {
		if len(models) > 0 {
			uikit.EmptyPanel(iconImage("search"), locales.Text("没有匹配的模型"), locales.Text("清空上方搜索框可查看全部模型。"), nil)
			return
		}
		uikit.EmptyPanel(iconImage("models"), locales.Text("尚未配置对话模型"), locales.Text("点击“添加”创建第一个模型。"), nil)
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
		uikit.SummaryRow("chat-model-"+modelKey(m), uikit.ListHeaderOptions{Title: modelTitle(m), Compact: true, Metadata: func() {
			neutralChip(apiFormatLabel(m.APIFormat))
			if m.DisplayName != "" && m.DisplayName != m.Model {
				neutralChip(m.Model)
			}
		}, Actions: func() {
			cardFlatBusyWhen(locales.Text("测试"), func() bool { return a.modelForm.EntryTestBusy.Get(modelIdentity(m)) }, a.modelSaving.Get).OnClick(func() { a.testSavedModel(m) })
			if backend.IsDeepSeekOfficialEndpoint(m.BaseURL) {
				id := modelIdentity(m)
				cardFlatBusyWhen(locales.Text("余额"), func() bool { return a.modelForm.entryBalance.Get(id).request != 0 }, a.modelSaving.Get).OnClick(func() { a.queryModelBalance(m) })
			}

			cardFlat(locales.Text("复制")).Disabled(a.modelSaving.Get).OnClick(func() { a.cloneModel(index) })
			cardFlat(locales.Text("编辑")).Disabled(a.modelSaving.Get).OnClick(func() {
				for i, item := range a.config.Models {
					if sameModelIdentity(modelIdentity(item), modelIdentity(m)) {
						a.editModel(i)
						break
					}
				}
				a.modelForm.Open.Set(true)
			})
			cardDanger(locales.Text("删除")).Disabled(a.modelSaving.Get).OnClick(func() { a.deleteModel(m) })
		}}, func() {
			base := m.BaseURL
			if base == "" {
				base = locales.Text("未配置 Base URL")
			}
			uikit.EllipsisText(base, uikit.EllipsisOptions{Selectable: true, Size: fsTiny})

			ui.DynamicOn(func() string { return a.modelForm.entryBalance.Get(modelIdentity(m)).amount }, func(balance string) {
				if balance == "" {
					return
				}
				fieldNote(locales.Text("余额") + " " + balance)
			})
		}, func() {
			context, output := modelTokenLimit(m.ContextWindow), modelTokenLimit(m.MaxTokens)
			outLabel := locales.Text("输出上限") + " " + output
			ctxLabel := locales.Text("上下文窗口") + " " + context
			uikit.Tooltip(neutralChip(output).Label(outLabel), outLabel)
			uikit.Tooltip(neutralChip(context).Label(ctxLabel), ctxLabel)
		})
	}
}

func modelTokenLimit(v int) string {
	if v <= 0 {
		return "-"
	}
	return strings.ToLower(statsNumber(float64(v)))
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
	return matchingChatModels(models, recent, func(i int) bool {
		return query == "" || strings.Contains(chatModelSearchText(models[i]), query)
	})
}

func chatModelSearchText(m backend.ModelConfig) string {
	return strings.ToLower(m.ProviderName + " " + m.DisplayName + " " + m.Model + " " + m.BaseURL)
}

func matchingChatModels(models []backend.ModelConfig, recent []string, matches func(int) bool) chatModelList {
	var out chatModelList
	for i := range models {
		if matches(i) {
			out.indices = append(out.indices, i)
		}
	}
	sort.SliceStable(out.indices, func(i, j int) bool { return models[out.indices[i]].Model < models[out.indices[j]].Model })
	seen := map[string]bool{}
	for _, option := range recent {
		for _, i := range out.indices {
			if modelKey(models[i]) != option && modelOption(models[i]) != option {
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
	visible := a.modelForm.Open.signal(a.closeChatModelEditor)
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
			a.chatModelActions)
	})
}

func (a *desktop) chatModelFields() {
	c := ui.Current()
	fieldLabel(locales.Text("认证方式"))
	auth := a.modelDraft.AuthType
	authOptions := []uikit.Option{{Value: "api_key", Label: locales.Text("API Key 认证")}, {Value: "chatgpt_oauth", Label: locales.Text("ChatGPT 登录")}}

	uikit.SelectField(&auth, authOptions, a.secondaryInk()).Key("model-auth").Label(locales.Text("认证方式")).Style(style.Width(style.Fill)).Disabled(a.modelSaving.Get).OnChange(func() {
		a.changeModelAuth(auth)
	})
	if a.modelForm.CloneMode {
		fieldNote(fmt.Sprintf(locales.Text("从「%s」复制；API Key 需重新填写，Model ID 不能与原条目相同。"), a.modelForm.CloneSource), a.secondaryInk())
	}

	if a.modelDraft.AuthType == "chatgpt_oauth" {
		if a.oauth == nil {
			a.oauth = &oauthState{}
		}
		a.oauth.show(a.oauthPanel)
		uikit.FormGrid("oauth-model-fields", func() {
			uikit.FieldGroup(locales.Text("供应商名称"), func() {
				uikit.Input(&a.modelDraft.ProviderName).Key("oauth-provider").Label(locales.Text("供应商名称")).Style(style.Width(style.Fill)).Disabled(true)
			})
			uikit.FieldGroup(locales.Text("ChatGPT 模型"), func() {
				a.oauth.show(func(o oauthView) {
					options := make([]string, 0, len(o.models)+1)
					for _, m := range o.models {
						options = append(options, m.Slug)
					}
					if a.modelDraft.Model != "" && !slices.Contains(options, a.modelDraft.Model) {
						options = append(options, a.modelDraft.Model)
					}
					uikit.Select(&a.modelDraft.Model, options, a.secondaryInk()).Key("oauth-model").Label(locales.Text("ChatGPT 模型")).Style(style.Width(style.Fill)).Disabled(a.modelSaving.Get).OnChange(func() {
						for _, m := range o.models {
							if m.Slug == a.modelDraft.Model {
								a.modelDraft.DisplayName = m.DisplayName
								break
							}
						}
					})
				})
			})
			a.modelReasoningContextFields("oauth-context-window")
		})
	} else {
		fieldLabel(locales.Text("供应商快速配置"))
		names := catalogProviderOptions()
		uikit.ComboboxField(a.modelProviderPreset, names, locales.Text("供应商快速配置"), "", func(chosen string) {
			a.modelProviderPreset = chosen
			if provider := findCatalogProviderByName(chosen); provider != nil {
				a.modelDraft.ProviderName = provider.Name
				a.modelDraft.BaseURL = provider.BaseURL
				a.modelDraft.APIFormat = provider.APIFormat
				a.reconcileTokenField()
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
			a.invalidateModelFetch()
			a.touchUI("model-provider-catalog")
			a.touchUI("model-provider-fields")
		}, a.secondaryInk()).Key("model-provider-preset").Style(style.Width(style.Fill))
		a.viewRegion("model-provider-catalog", func() {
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
						a.touchUI("model-provider-fields")
					}, a.secondaryInk()).Key("model-provider-model").Style(style.Grow(1))
					if provider.Doc != "" {

						services := c
						flat(locales.Text("查看供应商文档")).OnClick(func() { services.OpenURL(provider.Doc) })
					}
				})
				fieldNote(fmt.Sprintf(locales.Text("已从内置目录填入 %s 的接口地址、格式和模型参数；API Key 仍需自行填写。"), provider.Name), a.secondaryInk())
			}
		})
		a.viewRegion("model-provider-fields", func() {
			uikit.FormGrid("model-main-fields", func() {
				name := locales.Text("供应商名称")
				uikit.FormField("field-provider-name", name, func() ui.Element {
					return uikit.Input(&a.modelDraft.ProviderName).Placeholder(fieldExample("provider-name", name)).Style(style.MinWidth(0), style.FontSize(fsBody)).OnChange(a.invalidateModelFetch)
				})
				uikit.FieldGroup(locales.Text("接口格式"), func() {

					apiFormatSelect(&a.modelDraft.APIFormat, a.secondaryInk()).Label(locales.Text("接口格式")).Style(style.Width(style.Fill)).
						OnChange(func() { a.reconcileTokenField(); a.invalidateModelFetch(); a.touchUI("model-provider-fields") })
				})
				uikit.RequiredFieldGroup("Model", func() {
					ui.Row().Style(style.Gap(gapField)).Children(func() {
						// One searchable field that lists the models fetched from the provider
						// and still accepts a hand-typed id.
						choices := ui.NewMemoFunc(func() []string { return a.modelDraftOptions(a.modelForm.fetch.get().models) }, nil)
						uikit.ComboboxFieldOptions(a.modelDraft.Model, choices.Get, "Model ID", modelIDPlaceholder(a.modelDraft.APIFormat), func(value string) { a.modelDraft.Model = value }, a.secondaryInk()).Key("model-id").Style(style.Grow(1))
						busyButtonWhen(locales.Text("拉取模型"), btnSecondary, func() bool { return a.modelForm.fetch.get().busy }, a.modelSaving.Get).OnClick(func() { a.fetchModelList() })
					})
					a.modelForm.fetch.show(func(result modelListFetch) {
						if result.failed {
							inlineError("model-fetch-note", result.note)
						} else {
							fieldNote(result.note, a.secondaryInk())
						}
					})
				})
				uikit.RequiredFormField("field-base-url", "Base URL", func() ui.Element {
					return uikit.Input(&a.modelDraft.BaseURL).Placeholder(fieldExample("base-url", "Base URL")).Style(style.MinWidth(0), style.FontSize(fsBody)).OnChange(a.invalidateModelFetch)
				})
			})
			a.modelKeyFields("chat", "remove-key-", "API Key %d", &a.modelKeys, &a.modelForm.KeyEpoch, a.invalidateModelFetch)
			uikit.FormGrid("model-parameters", func() {
				uikit.FieldGroup("Max Tokens", func() {
					if err := modelNumberCombobox("max-tokens", "Max Tokens", &a.modelForm.MaxTokensInput, &a.modelMaxTokens, modelMaxTokenPresets, maxModelOutputTokens, a.secondaryInk()); err != nil {
						inlineError("max-tokens-error", err.Error())
					}
				})
				a.modelReasoningContextFields("context-window")
			}, 1, 1, 1)
			a.modelHeaderFields("model", "custom-headers", &a.modelForm.AdvancedOpen, &a.modelHeaders, 90,
				"随该模型每个 API 请求发送，可覆盖 Authorization / User-Agent；传输层头会被忽略。", a.invalidateModelFetch)
		})
	}
}

type modelKeyDrag struct {
	owner             *int
	generation, index int
}

// modelKeyFields shares the per-editor key rows without sharing draft data,
// changing region identity, or reusing an input after its index is removed.
func (a *desktop) modelKeyFields(kind, removePrefix, label string, keys *[]string, epoch *int, firstChanged ...func()) {
	region := kind + "-model-keys"
	fieldLabel("API Keys")
	a.viewRegion(region, func() {
		generation := *epoch
		for i := range *keys {
			valid := func(d modelKeyDrag) bool {
				return d.owner == epoch && d.generation == generation && generation == *epoch &&
					d.index >= 0 && d.index < len(*keys) && d.index != i && i < len(*keys)
			}
			move := func(from, to int) {
				if from == to || from < 0 || to < 0 || from >= len(*keys) || to >= len(*keys) || generation != *epoch {
					return
				}
				first := (*keys)[0]
				value := (*keys)[from]
				if from < to {
					copy((*keys)[from:to], (*keys)[from+1:to+1])
				} else {
					copy((*keys)[to+1:from+1], (*keys)[to:from])
				}
				(*keys)[to] = value
				if first != (*keys)[0] && len(firstChanged) > 0 {
					firstChanged[0]()
				}
				(*epoch)++
				a.touchUI(region)
			}
			over := ui.NewSignal(false)
			row := ui.Row().Key(fmt.Sprintf("%s-key-%d-%d", kind, generation, i)).Style(style.Gap(gapTight), style.Align(style.Center))
			if len(*keys) > 1 {
				row.Style(style.Radius(4), style.Background(func() style.Color {
					if over.Get() {
						return style.Palette.Accent.Alpha(0.14)
					}
					return style.Transparent
				})).OnDrop(func(d modelKeyDrag, _ ui.Point) {
					if valid(d) {
						move(d.index, i)
					}
				}).OnDragOver(func(d modelKeyDrag, active bool) { over.Set(active && valid(d)) })
			}
			row.Children(func() {
				if len(*keys) > 1 {
					uikit.DragHandle("reorder", fmt.Sprintf(locales.Text("拖动排序 Key %d"), i+1), modelKeyDrag{epoch, generation, i}, a.secondaryInk()).
						OnShortcut(0, ui.KeyUp, func() { move(i, i-1) }).
						OnShortcut(0, ui.KeyDown, func() { move(i, i+1) })
				}
				ui.Text(fmt.Sprint(i+1)).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()), style.Width(14))
				password := uikit.PasswordInputInk("password", fmt.Sprintf(label, i+1), &(*keys)[i], a.secondaryInk()).Style(style.Grow(1))
				if i == 0 && len(firstChanged) > 0 {
					password.OnChange(firstChanged[0])
				}
				if len(*keys) > 1 {
					dangerIconAction(removePrefix+fmt.Sprint(i), locales.Text("移除密钥"), "close", 22, func() {
						*keys = append((*keys)[:i], (*keys)[i+1:]...)
						if i == 0 && len(firstChanged) > 0 {
							firstChanged[0]()
						}
						(*epoch)++
						a.touchUI(region)
					})
				}
			})
		}
	})
	flat(locales.Text("＋ 添加 Key")).OnClick(func() {
		*keys = append(*keys, "")
		// A slice append may change element addresses; remount the bound inputs.
		(*epoch)++
		a.touchUI(region)
	})
	fieldNote(locales.Text("可留空（本地推理无需鉴权）。多个 Key 按顺序故障切换，只在尚未开始输出时切换。"), a.secondaryInk())
}

func (a *desktop) modelReasoningContextFields(contextKey string) {
	ui.Column().Style(style.Gap(gapTight)).Children(func() {
		label := locales.Text("思考强度")
		fieldLabel(label)
		localizedSelect(&a.modelDraft.ReasoningEffort, reasoningLevels, a.secondaryInk()).Label(label).Style(style.Width(style.Fill))
	})
	ui.Column().Style(style.Gap(gapTight)).Children(func() {
		label := locales.Text("上下文窗口")
		fieldLabel(label)
		if err := modelNumberCombobox(contextKey, label, &a.modelForm.ContextInput, &a.modelContextWindow, modelContextWindowPresets, 10_000_000, a.secondaryInk()); err != nil {
			inlineError(contextKey+"-error", err.Error())
		}
	})
}

func (a *desktop) modelHeaderFields(kind, fieldKey string, open *bool, headers *string, height float32, note string, changed ...func()) {
	key := kind + "-advanced"
	advanced, commit := uikit.Bind(open)
	ui.Column().Key(key + "-group").Style(style.Width(style.Fill)).Children(func() {
		liveDisclosure(key, locales.Text("高级设置"), disclosureFlat, advanced).Style(style.AlignSelf(style.Start)).OnClick(func() {
			advanced.Set(!advanced.Peek())
			commit()
		})
		uikit.Reveal(advanced, func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(16)).Style(style.Padding(16, 0, 0)).Children(func() {
				fieldLabel(locales.Text("自定义请求头（JSON）"))
				input := textArea(fieldKey, locales.Text("自定义请求头"), `{"X-Header": "value"}`, headers, height)
				if len(changed) > 0 {
					input.OnChange(changed[0])
				}
				fieldNote(locales.Text(note), a.secondaryInk())
				if kind == "model" {
					if a.modelDraft.APIFormat != backend.APIFormatAnthropicMessages {
						label := locales.Text("输出上限字段")
						uikit.FieldGroup(label, func() {
							options := []uikit.Option{{Value: "", Label: "Auto"}, {Value: "omit", Label: locales.Text("不发送")}}
							if a.modelDraft.APIFormat != backend.APIFormatOpenAIResponses {
								options = append(options, uikit.Option{Value: "max_tokens", Label: "max_tokens"}, uikit.Option{Value: "max_completion_tokens", Label: "max_completion_tokens"})
							}
							uikit.SelectField(&a.modelDraft.TokenField, options, a.secondaryInk()).Key("token-field").Label(label).Style(style.Width(style.Fill))
						})
					}
					fieldLabel(locales.Text("自定义请求体（JSON）"))
					textArea("custom-body", locales.Text("自定义请求体"), `{"reasoning_effort": "high"}`, &a.modelBody, 90)
					fieldNote(locales.Text("覆盖自动请求参数；null 删除字段。留空不修改，消息及工具等核心字段不可覆盖。"), a.secondaryInk())
				}
			})
		}).Key(key + "-details")
	})
}

func (a *desktop) chatModelActions() {
	busyButtonWhen(locales.Text("测试连接"), btnSecondary, a.modelForm.TestBusy.Get, a.modelSaving.Get).OnClick(func() { a.testModelDraft() })
	flat(locales.Text("取消")).OnClick(a.closeChatModelEditor)
	label := locales.Text("保存修改")
	if a.modelEdit < 0 {
		label = locales.Text("添加")
	}
	busyButtonWhen(label, btnPrimary, a.modelSaving.Get, a.modelForm.TestBusy.Get).OnClick(a.saveModelDraft)
}

// modelDraftOptions is what the Model dropdown can offer: the models returned
// by the last 拉取模型 call first, then the ones already configured against the
// same endpoint, so an existing id stays pickable before any fetch happens.
func (a *desktop) modelDraftOptions(fetched []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(fetched)+len(a.config.Models)+1)
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, name := range fetched {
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
	return defaultChatModelID
}

func (a *desktop) fetchModelList() {
	if a.modelForm.fetch.peek().busy || a.modelSaving.Peek() {
		return
	}
	key := ""
	if len(a.modelKeys) > 0 {
		key = strings.TrimSpace(a.modelKeys[0])
	}
	headers := map[string]string{}
	if strings.TrimSpace(a.modelHeaders) != "" {
		if err := json.Unmarshal([]byte(a.modelHeaders), &headers); err != nil {
			a.modelForm.fetch.change(func(v *modelListFetch) {
				v.note, v.failed = locales.Text("拉取模型列表失败：自定义请求头必须是 JSON 对象"), true
			})
			return
		}
	}
	a.modelForm.fetch.change(func(v *modelListFetch) { v.busy, v.failed, v.note = true, false, locales.Text("拉取中…") })
	a.modelForm.FetchSeq++
	seq := a.modelForm.FetchSeq
	base, format, auth, provider := a.modelDraft.BaseURL, a.modelDraft.APIFormat, a.modelDraft.AuthType, a.modelDraft.ProviderName
	rawHeaders := a.modelHeaders
	go func() {
		models, err := a.core.FetchModelList(base, key, headers)
		a.win.Update(func() {
			if a.modelForm.FetchSeq != seq {
				return
			}
			next := a.modelForm.fetch.peek()
			next.busy = false
			defer func() { a.modelForm.fetch.set(next) }()
			currentKey := ""
			if len(a.modelKeys) > 0 {
				currentKey = strings.TrimSpace(a.modelKeys[0])
			}
			if !a.modelForm.Open.Peek() || a.modelDraft.BaseURL != base || a.modelDraft.APIFormat != format || a.modelDraft.AuthType != auth || a.modelDraft.ProviderName != provider || currentKey != key || a.modelHeaders != rawHeaders {
				next.note = ""
				return
			}
			if err != nil {
				next.note, next.failed = locales.Text("拉取模型列表失败：")+err.Error(), true
				return
			}
			if len(models) == 0 {
				next.note = locales.Text("接口未返回任何模型")
				return
			}
			next.note = fmt.Sprintf(locales.Text("已获取 %d 个模型，可在 Model 下拉中选择。"), len(models))
			next.models = models
		})
	}()
}

func (a *desktop) invalidateModelFetch() {
	a.modelForm.FetchSeq++
	a.modelForm.fetch.set(modelListFetch{})
}

func (a *desktop) testModelDraft() {
	if a.modelForm.TestBusy.Peek() || a.modelSaving.Peek() {
		return
	}
	m, err := a.preparedModelDraft()
	if err != nil {
		a.notifyError(err.Error())
		return
	}
	a.modelForm.TestBusy.Set(true)
	a.runModelTest(m, func() { a.modelForm.TestBusy.Set(false) })
}

// testSavedModel runs the editor's connection test for a model already in the
// list. The entry brings its own keys and headers, so nothing in the editor
// draft takes part.
func (a *desktop) testSavedModel(m backend.ModelConfig) {
	id := modelIdentity(m)
	if a.modelSaving.Peek() || a.modelForm.EntryTestBusy.Peek(id) {
		return
	}
	a.modelForm.EntryTestBusy.Set(id, true)
	a.runModelTest(m, func() { a.modelForm.EntryTestBusy.Set(id, false) })
}

// runModelTest tests one connection off the UI thread and reports the outcome
// once, after done clears the caller's running flag. The model is named in the
// notice: a test started from the list shows no form to say which row it was.
func (a *desktop) runModelTest(m backend.ModelConfig, done func()) {
	name := modelOption(m)
	go func() {
		err := a.core.TestModelConnection(m)
		a.win.Update(func() {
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
	next := a.modelForm.entryBalance.Peek(id)
	if a.modelSaving.Peek() || next.request != 0 {
		return
	}
	a.modelForm.balanceSeq++
	request := a.modelForm.balanceSeq
	next.request = request
	a.modelForm.entryBalance.Set(id, next)
	name := modelOption(m)
	go func() {
		balances, err := a.core.QueryModelBalance(m)
		a.win.Update(func() {
			next := a.modelForm.entryBalance.Peek(id)
			if next.request != request {
				return
			}
			next.request = 0
			if err != nil {
				a.notifyError(name + " · " + locales.Text("查询余额失败：") + err.Error())
			} else {
				next.amount = formatModelBalance(balances)
			}
			a.modelForm.entryBalance.Set(id, next)
		})
	}()
}

// invalidateModelBalance drops a row's amount, which is what saving or
// deleting that model has to do: the amount belongs to the previous key.
func (a *desktop) invalidateModelBalance(id backend.ModelIdentity) {
	a.modelForm.entryBalance.Set(id, modelBalanceView{})
}

// Imported presets may replace a credential without changing model identity.
func (a *desktop) invalidateImportedModelBalances(models []backend.ModelConfig) {
	for _, model := range models {
		a.invalidateModelBalance(modelIdentity(model))
	}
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
			a.win.Update(func() {
				a.ensureImageModels()
				if a.imageModels.busy.Peek() {
					return
				}
				next := cloneImages(&a.imageModels.config)
				added, updated := 0, 0
				for _, m := range models {
					replaced := false
					for i := range next.Models {
						if imageIdentityKey(next.Models[i].ProviderName, next.Models[i].Model) == imageIdentityKey(m.ProviderName, m.Model) {
							next.Models[i] = m
							replaced = true
							updated++
							break
						}
					}
					if !replaced {
						next.Models = append(next.Models, m)
						added++
					}
				}
				a.commitImageConfig(next, false, fmt.Sprintf(locales.Text("导入完成：新增 %d 个，更新 %d 个"), added, updated))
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

		a.win.Update(func() {
			var added, updated int
			a.commitChatModelConfig(func() error {
				var err error
				added, updated, err = a.core.ImportNativeModels(models)
				return err
			}, func(cfg backend.ConfigState) {
				a.invalidateImportedModelBalances(models)
				a.publishModelConfig(cfg)
				a.notifySuccess(fmt.Sprintf(locales.Text("导入完成：新增 %d 个，更新 %d 个"), added, updated))
			})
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
