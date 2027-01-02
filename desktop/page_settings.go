// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"fmt"
	"math"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"

	backend "ally-dev/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// One navigation entry owns the persistent section ID, its rail caption and
// the corresponding renderer. The tabbed pages supply their own viewport.
var settingsSections = [...]struct {
	id, caption, icon string
	tabbed            bool
	body              func(*desktop)
}{
	{"通用", "", "settings", true, (*desktop).settingsGeneral},
	{"高级", "", "toolbox", true, (*desktop).settingsAdvanced},
	{"网络", "", "network", false, func(a *desktop) { a.viewRegion("settings-network", a.settingsNetwork) }},
	{"API", "", "code", false, (*desktop).settingsAPI},
	{"Web 端", "", "network", false, (*desktop).settingsWeb},
	{"无头模式", "", "terminal", false, (*desktop).settingsHeadless},
	{"安全围栏", "安全", "shield", false, (*desktop).settingsFence},
	{"版本亮点", "版本", "history", false, (*desktop).settingsReleaseNotes},
	{"支持开源", "", "star", false, (*desktop).settingsDonate},
	{"关于", "", "info", false, (*desktop).settingsAbout},
}

// settingsGeneralSections 是「通用」分区标签的源文案。下标只在这里决定：
// 欢迎页按名称定位「上下文」，增删分区不会让入口指错页面。
var settingsGeneralSections = []string{"外观", "提示词", "路径", "对话行为", "应用", "语音输入", "上下文"}

func settingsGeneralSection(label string) int { return slices.Index(settingsGeneralSections, label) }

// localizedLabels translates fixed labels once per list build, so the page's
// own loop does not repeat a lookup per label.
func localizedLabels(sources []string) []string {
	labels := make([]string, len(sources))
	for i, source := range sources {
		labels[i] = locales.Text(source)
	}
	return labels
}

const defaultUserAgentOption = "AllyAgent"

// autoCompactOptions keeps the stored values ("summary" / "recent") and changes
// only what the user reads: a raw English value in the settings form is neither
// self-explanatory nor honest about which one is the default. The default marked
// here is the backend's DefaultAutoCompactMethod.
var autoCompactOptions = []uikit.Option{
	{Value: "summary", Label: "LLM 全文总结"},
	{Value: "recent", Label: "本地裁剪（默认，必要时回退总结）"},
}

var compactThresholdPercentPresets = []string{"30%", "50%", "60%", "80%", "90%"}

var compactThresholdModes = []uikit.RadioOption[string]{
	{Value: backend.CompactThresholdModeRatio, Label: "按比例（默认）"},
	{Value: backend.CompactThresholdModeTokens, Label: "按绝对值"},
}

// settingsPageBody is the inline settings surface: a left section rail and the
// form for the active section. Switching sections keeps the draft; only leaving
// the entire settings page commits ordinary settings.
func (a *desktop) settingsPageBody() {
	if a.settings.Tab == "" {
		a.settings.Tab = "通用"
	}
	a.settingsTab = a.settings.Tab
	ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Gap(gapPage), s.Align(s.Stretch), s.Justify(s.Start)).Children(func() {
		// Keep the secondary navigation compact when the main rail is open.
		// It shares the same truncation and keyboard semantics as the main rail.
		width := uikit.LayoutWidth()
		ui.ScrollView().Style(s.Width(func() float32 { return max(112, min(144, width()*0.20)) }), s.NoShrink(true), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(uikit.NavModeGap)).Children(func() {
				for _, section := range settingsSections {
					label := section.caption
					if label == "" {
						label = section.id
					}
					navItem("settings-"+section.id, locales.Text(label), section.icon, true, a.settings.Tab == section.id, nil, a.secondaryInk()).
						OnClick(func() { a.selectSettingsSection(section.id) })
				}
			})
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Height(s.Fill), s.Justify(s.Start)).Children(func() {
			a.updateSettingsNote()
			for _, section := range settingsSections {
				if section.id != a.settings.Tab {
					continue
				}
				if section.tabbed {
					section.body(a)
				} else {
					a.settingsContent(0, func() { section.body(a) })
				}
				return
			}
			a.settingsContent(0, func() {})
		})
	})
}

// Only the form scrolls; section tabs stay above this viewport.
func (a *desktop) settingsContent(tab int, build func()) {
	a.pageScroller(pagePane{section: a.settings.Tab, tab: tab}).Key("settings-content-" + a.settings.Tab).Children(func() {

		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(settingsMaxWidth), s.MinWidth(0), s.AlignSelf(s.Start), s.Gap(gapPage)).Style(s.Padding(2, 0, gapPage)).Children(build)
	})
}

func (a *desktop) selectSettingsSection(section string) {
	defer a.touchUI("settings")
	a.settings.Tab = section
	a.settingsTab = section
	switch section {
	case "API":
		a.loadAPIService()
	case "Web 端":
		a.updateWeb(nil)
	case "网络":
		if a.configDraft.ProxyMode == "system" {
			a.detectProxy()
		}
	case "支持开源":
		// Decoded on the click, never while drawing the page.
		loadSupportImages()
	}
}

// settingsConfigDraft projects the page state onto the config that would be
// saved. Leaving the page compares it with the saved config instead of always
// writing, so an untouched settings page is silent.
func (a *desktop) settingsConfigDraft() backend.ConfigState {
	cfg := a.configDraft
	if cfg.UserAgent == defaultUserAgentOption {
		cfg.UserAgent = ""
	}
	if n, err := strconv.Atoi(strings.TrimSpace(a.settings.SessionLimitInput)); err == nil && n >= 0 {
		if n != cfg.SessionRetentionLimit() {
			cfg.WorkspaceSessionLimit = &n
		}
	}
	cfg.LLMRetries = int(a.settings.Retries)
	cfg.ToolConcurrency = int(a.settings.Concurrency)
	cfg.SubagentConcurrency = int(a.settings.SubagentConcurrency)
	allow := a.settings.AllowPrivate
	cfg.AllowPrivateNetwork = &allow
	autoUpdate := a.settings.AutoUpdate
	cfg.AutoUpdate = &autoUpdate
	cfg.SendSessionIDHeader = boolPtr(a.settings.SendSessionID)
	cfg.SendXSessionIDHeader = boolPtr(a.settings.SendXSessionID)
	cfg.CompactTimeoutSeconds = int(a.settings.CompactTimeout)
	cfg.CompactThreshold = a.settings.Threshold
	cfg.CompactThresholdMode = a.settings.ThresholdMode
	cfg.CompactThresholdTokens = int(a.settings.ThresholdTokens)
	cfg.MessageFontSize = a.settings.FontMessage
	cfg.CodeFontSize = a.settings.FontCode
	cfg.ToolFontSize = a.settings.FontTool
	cfg.SubFontSize = a.settings.FontSub
	cfg.AuxFontSize = a.settings.FontAux
	cfg.BackgroundOpacity = a.settings.BgOpacity
	for _, lang := range settingsValidationBindings {
		*lang.field(&cfg) = boolPtr(a.settings.Validation[lang.key])
	}
	return cfg
}

// ---- General -------------------------------------------------------------

// Settings actions need a visible outline at rest so file pickers, update
// checks and other one-shot operations read as buttons rather than labels.
func settingsAction(label string, tone ...uikit.Tone) ui.Element {
	options := uikit.ActionOptions{Style: uikit.Ghost, Small: true}
	if len(tone) > 0 {
		options.Tone = tone[0]
	}

	return uikit.Action(label, options).Key("settings-action-" + label)
}

func (a *desktop) settingsGeneral() {
	selected := a.settingsModule("settingsGeneral", localizedLabels(settingsGeneralSections)...)

	a.settingsContent(selected, func() { a.settingsGeneralContent(selected) })
	a.sessionHeaderConfirmDialog()
	a.contextLoadingConfirmDialog()
}

func (a *desktop) settingsGeneralContent(selected int) {
	if selected == settingsGeneralSection("上下文") {
		a.settingsContextLoading()
	}
	if selected == 0 {
		a.languageSetting()
		a.settingsCard("settings-appearance", locales.Text("主题与配色"), "", func() {
			note := locales.Text("选择深色、浅色，或按本地时间自动切换。")
			if a.prefs.Appearance == "auto" {
				note = locales.Text("07:00–17:59 浅色，18:00–06:59 深色。")
			}
			{

				mode := a.settingsRow("appearance-row", locales.Text("外观模式"), note, settingsControlWidth, func() ui.Element {
					return segmentedInk("appearance-mode", &a.settings.AppearanceMode, a.secondaryInk(), locales.Text("深色"), locales.Text("浅色"), locales.Text("自动"))
				})
				mode.OnChange(func() {
					a.selectAppearance([]string{"dark", "light", "auto"}[a.settings.AppearanceMode])
				})
			}
			// Both layouts are positions, not an on/off state: show which one is
			// active instead of a switch whose "off" label is invisible.
			navMode := 0
			if a.prefs.TopNavigation {
				navMode = 1
			}
			{

				row := a.settingsRow("navigation-row", locales.Text("导航栏"), locales.Text("侧边栏常驻左侧；顶部菜单隐藏左侧栏，用 Logo 旁的按钮打开菜单。"), settingsControlWidth, func() ui.Element {
					return segmentedInk("navigation-mode", &navMode, a.secondaryInk(), locales.Text("侧边栏"), locales.Text("顶部菜单"))
				})
				row.OnChange(func() {
					a.prefs.TopNavigation = navMode == 1
					a.savePrefs()
				})
			}
			a.settingsRow("accent-row", locales.Text("配色"), "", settingsControlWidth, func() ui.Element {

				return uikit.OptionGroup().Key("accent-options").Children(func() {
					// Retired presets still resolve to blue without changing stored IDs.
					for _, idx := range paletteChoices {
						idx := idx
						p := palettes[idx]
						swatch := p.accent
						if !a.currentPalette().dark {
							swatch = lightAccents[idx]
						}
						selected := a.prefs.Palette == idx || (idx == paletteBlue && (a.prefs.Palette == paletteLight || a.prefs.Palette == paletteOcean || a.prefs.Palette == paletteMeadow))
						choiceSwatch(fmt.Sprintf("palette-%d", idx), locales.Text(p.name), selected, swatch).OnClick(func() {
							if a.prefs.Appearance == "" {
								if a.currentPalette().dark {
									a.prefs.Appearance = "dark"
								} else {
									a.prefs.Appearance = "light"
								}
							}
							a.prefs.Palette = idx
							// Like selectAppearance, only synchronize the OS theme when
							// hosted by a live window; headless views have no main loop.
							if a.win != nil {
								a.syncNativeAppearance()
							}
							a.savePrefs()
						})
					}
				})
			})
		})
		a.settingsCard("settings-avatar", locales.Text("欢迎页形象"), locales.Text("点击头像可以切换樱花特效；桌宠未开启时也可以摸摸头。"), func() {
			ui.Column().Style(s.Padding(gapField, 0, gapField, 0), s.Gap(gapSection)).Children(func() {
				visible := !a.prefs.HideWelcomeAvatar
				a.settingsSwitch("welcome-avatar-visible", locales.Text("显示欢迎页形象"), "", &visible).OnChange(func() {
					a.prefs.HideWelcomeAvatar = !visible
					a.welcomeAvatarHidden.Set(!visible)
					a.savePrefs()
				})
				selected := a.avatarSelection()
				ui.RadioGroup(func() {
					for _, item := range []struct{ id, label string }{{"eye", "大眼睛"}, {"whale", "大肥鱼"}, {"bot", "小机器人"}, {"gpt", "GPT 龙娘"}, {"claude", "Claude 橙花娘"}, {"deepseek", "DeepSeek 女仆"}, {"gemini", "Gemini 星猫娘"}, {"glm", "GLM 狐狸女仆"}, {"qwen", "千问千金"}} {
						choiceChipOn(ui.RadioBase(selected, item.id), "avatar-"+item.id, locales.Text(item.label), s.Palette.Accent, false).
							OnChange(func() { a.selectAvatarStyle(selected.Peek()) })
					}
				}).Key("avatar-options").Label(locales.Text("欢迎页形象")).Style(uikit.OptionGroupStyle())
				a.viewRegion("settings-custom-avatar", a.settingsCustomAvatarActions)
			})
		})
		a.settingsCard("settings-chat-display", locales.Text("对话行为"), "", func() {
			a.settingsSwitch("show-prompt-rail", locales.Text("显示提问导航"), locales.Text("悬停预览提问，点击跳转。聊天区右侧空间不足时自动隐藏。"), &a.prefs.ShowPromptRail).OnChange(func() { a.savePrefs() })
			a.settingsSwitch("show-thinking", locales.Text("显示思维链"), locales.Text("在输入框上方显示模型返回的最近一段思考内容。没有文本时显示 token 数。"), &a.prefs.ShowThinking).OnChange(func() {
				a.syncThinkingPreview()
				a.savePrefs()
			})
		})
		a.petSettings()
		a.viewRegion("settings-background", func() {
			a.settingsCard("settings-background", locales.Text("应用背景图"), locales.Text("应用页面共享背景图，建议不超过 12 MB。"), func() {
				state := locales.Text("未设置背景图")
				if a.configDraft.BackgroundImage != "" {
					state = locales.Text("已设置：") + a.configDraft.BackgroundImage
				}
				a.settingsRow("background-image-row", locales.Text("背景图片"), state, settingsControlWidth, func() ui.Element {
					return ui.Row().Style(s.Wrap(true), s.Gap(gapField)).Children(func() {
						name := locales.Text("选择图片")
						if a.configDraft.BackgroundImage != "" {
							name = locales.Text("更换图片")
						}
						settingsAction(name).OnClick(func() { a.selectBackgroundImage() })
						if a.configDraft.BackgroundImage != "" {
							settingsAction(locales.Text("清除背景图"), uikit.Error).OnClick(func() { a.clearBackgroundImage() })
						}
					})
				})
				a.settingsRow("background-opacity-row", locales.Text("背景图透明度"), "", settingsControlWidth, func() ui.Element {
					return uikit.SliderWithValue(&a.settings.BgOpacity, 0, 1, locales.Text("背景图透明度"), func(value float64) string { return fmt.Sprintf("%.0f%%", value*100) }).Key("bg-opacity").Style(s.Width(s.Fill))
				})
			})
		})
		a.settingsCard("settings-fonts", locales.Text("阅读字号"), locales.Text("按文字类型限制范围。"), func() {
			ui.Row().Key("font-grid").Style(s.Wrap(true), s.Gap(gapPage), s.Padding(gapField, 0, gapField, 0), s.Align(s.Start)).Children(func() {

				for index, item := range []struct {
					label  string
					value  *float64
					lo, hi float64
				}{
					{locales.Text("消息正文"), &a.settings.FontMessage, 12, 24},
					{locales.Text("代码块"), &a.settings.FontCode, 12, 24},
					{locales.Text("工具卡"), &a.settings.FontTool, 12, 24},
					{locales.Text("次级正文"), &a.settings.FontSub, 11, 18},
					{locales.Text("辅助文字"), &a.settings.FontAux, 10, 20},
				} {
					item := item
					ui.Field(item.label, func() {
						uikit.NumberInput("number", item.label, item.value, item.lo, item.hi, 0.5, a.secondaryInk()).Style(s.Width(s.Fill))
					}).Key(index).
						Style(s.Basis(settingsNumberWidth-gapPage*2), s.Grow(1), s.MaxWidth(settingsNumberWidth), s.MinWidth(0))
				}
			})
		})
	}
	if selected == 1 {
		a.settingsCard("settings-prompt", locales.Text("自定义提示词"), locales.Text("会随每次对话一起发送给模型，例如语言、回复长度与编码偏好。"), func() {
			textArea("custom-prompt", locales.Text("自定义提示词"), locales.Text("例如：请用中文回答、保持回复简洁"), &a.configDraft.CustomPrompt, 240)
		})
	}
	if selected == 2 {
		a.settingsCard("settings-paths", locales.Text("运行环境与请求标识"), "", func() {
			if runtime.GOOS == "windows" {
				a.settingsRow("git-bash-row", locales.Text("Git Bash 路径"), locales.Text("留空自动检测；例如 C:\\Program Files\\Git\\bin\\bash.exe。"), settingsControlWidth, func() ui.Element {
					return textField("git-bash", locales.Text("留空自动检测"), locales.Text("Git Bash 路径"), &a.configDraft.GitBashPath).Style(s.Width(s.Fill))
				})
			}
			a.settingsRow("user-agent-row", "User-Agent", locales.Text("可选预设或自定义；仅用于模型 API 请求，HTTP 工具不受影响。"), settingsControlWidth, func() ui.Element {
				uaPresets := append([]string{defaultUserAgentOption}, backend.ModelUserAgentPresets()...)
				return uikit.ComboboxField(a.configDraft.UserAgent, uaPresets, "User-Agent", uaPresets[0], func(value string) { a.configDraft.UserAgent = value }, a.secondaryInk()).Key("user-agent").Style(s.Width(s.Fill))
			})
		})
	}
	if selected == 3 {
		a.settingsSessionRetention()
		a.settingsCard("settings-execution", locales.Text("请求与执行"), locales.Text("控制请求失败后的重试、单代理工具并发及全局子代理并发。"), func() {
			a.settingsRow("llm-retries-row", locales.Text("LLM 请求重试次数"), locales.Text("0 表示不重试；默认 6 次，最多 10 次。"), settingsNumberWidth, func() ui.Element {
				return uikit.NumberInput("llm-retries", locales.Text("LLM 请求重试次数"), &a.settings.Retries, 0, 10, 1, a.secondaryInk())
			})
			a.settingsRow("tool-concurrency-row", locales.Text("单代理工具执行并发度"), locales.Text("单个代理每批工具的并发上限，范围 1–128，默认 4。"), settingsNumberWidth, func() ui.Element {
				return uikit.NumberInput("tool-concurrency", locales.Text("单代理工具执行并发度"), &a.settings.Concurrency, backend.MinToolConcurrency, backend.MaxToolConcurrency, 1, a.secondaryInk())
			})
			a.settingsRow("subagent-concurrency-row", locales.Text("全局子代理执行并发度"), locales.Text("所有会话与模型定时任务共用执行槽；超出时排队，范围 1–1000，默认 4。"), settingsNumberWidth, func() ui.Element {
				return uikit.NumberInput("subagent-concurrency", locales.Text("全局子代理执行并发度"), &a.settings.SubagentConcurrency, backend.MinSubagentConcurrency, backend.MaxSubagentConcurrency, 1, a.secondaryInk())
			})
		})
		a.settingsCard("settings-session-headers", locales.Text("会话请求头"), locales.Text("保存后对后续任务生效；手动配置的同名请求头不受影响。"), func() {

			a.settingsSwitch("send-session-id", locales.Text("自动发送 session-id"), locales.Text("用于同一会话的后端路由与缓存复用，默认开启。"), &a.settings.SendSessionID).OnChange(func() {
				if a.settings.SendSessionID {
					return
				}
				a.settings.SendSessionID = true
				a.settings.SessionHeaderToDisable = "session-id"
				a.settings.SessionHeaderConfirmOpen.Set(true)
				a.touchUI("settings")
			})
			a.settingsSwitch("send-x-session-id", locales.Text("自动发送 x-session-id"), locales.Text("与 session-id 使用同一会话标识，可独立关闭，默认开启。"), &a.settings.SendXSessionID).OnChange(func() {
				if a.settings.SendXSessionID {
					return
				}
				a.settings.SendXSessionID = true
				a.settings.SessionHeaderToDisable = "x-session-id"
				a.settings.SessionHeaderConfirmOpen.Set(true)
				a.touchUI("settings")
			})
		})
	}
	if selected == 5 {
		a.viewRegion("settings-voice-input", a.settingsVoiceInput)
	}
	if selected == 4 {
		a.settingsCard("settings-app", locales.Text("应用更新"), locales.Text("检查新版本与查看更新日志。"), func() {
			if runtime.GOOS == "windows" {
				a.settingsSwitch("auto-update", locales.Text("自动更新"), locales.Text("有新版本时后台下载，完成提示重启。"), &a.settings.AutoUpdate)
			}
			ui.Row().Style(s.Wrap(true), s.Gap(gapField), s.Padding(gapSection, 0, gapSection, 0)).Children(a.settingsUpdateActions)
		})
		a.settingsCard("settings-startup", locales.Text("启动"), "", func() {
			a.settingsSwitch("autostart", locales.Text("开机自启"), locales.Text("登录系统时自动启动 Ally，新用户默认开启。"), &a.settings.Autostart)
		})
		a.settingsCloseBehavior()
	}
}

func (a *desktop) settingsCustomAvatarActions() {
	ui.Row().Style(s.Wrap(true), s.Gap(gapField)).Children(func() {
		settingsAction(locales.Text("上传自定义形象")).Disabled(a.customAvatarBusy).OnClick(a.chooseCustomAvatar)
		if a.customAvatarAvailable {
			settingsAction(locales.Text("使用自定义形象")).Disabled(a.customAvatarBusy).OnClick(func() { a.selectAvatarStyle("custom") })
			settingsAction(locales.Text("删除自定义形象"), uikit.Error).Disabled(a.customAvatarBusy).OnClick(a.deleteCustomAvatar)
		}
	})
}

func formatCompactThresholdPercent(ratio float64) string {
	percent := strconv.FormatFloat(ratio*100, 'f', 2, 64)
	return strings.TrimRight(strings.TrimRight(percent, "0"), ".") + "%"
}

func parseCompactThresholdPercent(value string) (float64, bool) {
	value = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(value), "%"))
	percent, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(percent) || percent < 20 || percent > 95 {
		return 0, false
	}
	return percent / 100, true
}

func (a *desktop) settingsSessionRetention() {
	a.settingsCard("settings-session-retention", locales.Text("会话保留"), "", func() {
		a.settingsRow("session-retention-row", locales.Text("每工作区会话数量"), locales.Text("默认 200，0 表示不限。正常退出后，下次运行空闲时自动清理超额旧会话，保留打开的会话和草稿。"), settingsNumberWidth, func() ui.Element {
			status := uikit.FieldNormal
			if n, err := strconv.Atoi(strings.TrimSpace(a.settings.SessionLimitInput)); err != nil || n < 0 {
				status = uikit.FieldError
			}
			return uikit.InputStatus(&a.settings.SessionLimitInput, status).Key("workspace-session-limit").Label(locales.Text("每工作区会话数量")).Placeholder("200").Style(s.Width(s.Fill))
		})
	})
}

func (a *desktop) settingsCompactThreshold() {
	note := strings.ReplaceAll(locales.Text("范围 20%%–95%%，默认 60%%。按模型上下文窗口的占用比例触发。"), "%%", "%")
	if a.settings.ThresholdMode == backend.CompactThresholdModeTokens {
		note = strings.ReplaceAll(locales.Text("按 token 数设置；若达到模型上下文窗口上限，会提前按窗口的 95%% 触发。范围 1–10,000,000，默认 300,000 tokens。"), "%%", "%")
	}
	a.settingsRow("compact-threshold-row", locales.Text("上下文自动压缩阈值"), note, settingsControlWidth, func() ui.Element {
		return ui.Column().Key("compact-threshold-controls").Style(s.Width(s.Fill), s.Gap(gapField)).Children(func() {
			modes := []uikit.RadioOption[string]{{Value: compactThresholdModes[0].Value, Label: locales.Text(compactThresholdModes[0].Label)}, {Value: compactThresholdModes[1].Value, Label: locales.Text(compactThresholdModes[1].Label)}}

			uikit.Radios(&a.settings.ThresholdMode, modes, false).Key("compact-threshold-mode").OnChange(func() { a.touchUI("settings") })
			if a.settings.ThresholdMode == backend.CompactThresholdModeTokens {
				uikit.NumberInput("compact-threshold-tokens", locales.Text("压缩阈值（tokens）"), &a.settings.ThresholdTokens, 1, backend.MaxCompactThresholdTokens, 50_000, a.secondaryInk()).Style(s.AlignSelf(s.End))
			} else {
				status := uikit.FieldNormal
				if _, ok := parseCompactThresholdPercent(a.settings.ThresholdPercentInput); !ok {
					status = uikit.FieldError
				}
				uikit.ComboboxFieldStatus(a.settings.ThresholdPercentInput, compactThresholdPercentPresets,
					locales.Text("压缩阈值"), locales.Text("选择或输入"), status,
					func(value string) {
						a.settings.ThresholdPercentInput = value
						if threshold, ok := parseCompactThresholdPercent(value); ok {
							a.settings.Threshold = threshold
						}
					}, a.secondaryInk()).Key("compact-threshold").Style(s.Width(s.Fill))
			}
		})
	})
}

func (a *desktop) sessionHeaderConfirmDialog() {
	if !a.settings.SessionHeaderConfirmOpen.Peek() {
		return
	}
	header := a.settings.SessionHeaderToDisable
	closeDialog := func() {
		a.settings.SessionHeaderConfirmOpen.Set(false)
		a.touchUI("settings")
		a.settings.SessionHeaderToDisable = ""
	}

	a.modalCard(&a.settings.SessionHeaderConfirmOpen, widthModalSmall, func() {
		modalTitle(locales.Text("关闭 ")+header+locales.Text(" 请求头？"), "")

		uikit.SupportingText(locales.Text("关闭后，OpenCode、GPT（ChatGPT）和 OpenRouter 等服务的会话路由可能受到影响，严重降低缓存命中率，并可能导致请求不稳定或可用性下降。实际影响取决于服务端实现，建议保持开启。"), a.secondaryInk())
		modalActions(func() {
			flat(locales.Text("取消")).OnClick(closeDialog)
			primary(locales.Text("继续关闭")).OnClick(func() {
				switch header {
				case "session-id":
					a.settings.SendSessionID = false
				case "x-session-id":
					a.settings.SendXSessionID = false
				}
				closeDialog()
			})
		})
	}, func() {
		a.settings.SessionHeaderToDisable = ""
	})
}

// settingsCloseBehavior is the close-button preference: the tray is how a hidden
// window comes back, so with no tray the button always quits and the note says so
// instead of offering a switch that cannot apply.
func (a *desktop) settingsCloseBehavior() {
	a.settingsCard("settings-close", locales.Text("关闭窗口行为"), locales.Text("右上角关闭按钮的行为；程序在托盘中运行时，左键图标可重新打开窗口。"), func() {
		note := locales.Text("关闭后程序仍在后台运行，左键托盘图标可恢复窗口；关闭此选项时关闭按钮直接退出程序。")
		if a.tray == nil {
			note = locales.Text("当前系统托盘不可用，关闭按钮始终退出程序。")
		}
		{

			sw := a.settingsSwitch("close-to-tray", locales.Text("最小化到系统托盘"), note, &a.prefs.CloseToTray)
			sw.OnChange(func() {
				a.savePrefs()
			})
		}
	})
}

func (a *desktop) settingsVoiceInput() {
	if !voiceInputSupported() {
		a.settingsCard("settings-voice-input", locales.Text("语音输入"), locales.Text("仅支持 Windows 桌面版"), func() {})
		return
	}
	a.settingsCard("settings-voice-input", locales.Text("语音输入"), locales.Text("选择转写模型与麦克风，按住快捷键说话，松开后填入输入框。"), func() {
		// TTS models cannot drive dictation; preserve the ASR-only choices.
		options := make([]uikit.Option, 0, len(a.config.VoiceModels))
		for _, model := range a.config.VoiceModels {
			if backend.VoiceKindOf(model.Kind) != backend.VoiceKindASR {
				continue
			}
			options = append(options, uikit.Option{Value: model.ID, Label: voiceModelLabel(model)})
		}
		if len(options) == 0 {
			fieldNote(locales.Text("请先在模型页添加 ASR 模型"), a.secondaryInk())
			return
		}
		selected := a.prefs.VoiceModelID
		if !voiceModelIDExistsInOptions(options, selected) {
			selected = options[0].Value
		}
		a.settingsRow("voice-model-row", locales.Text("语音模型"), locales.Text("仅列出可用于听写的 ASR 模型。"), settingsControlWidth, func() ui.Element {

			return uikit.SelectField(&selected, options, a.secondaryInk()).Key("voice-input-model").Label(locales.Text("语音模型")).Style(s.Width(s.Fill)).OnChange(func() {
				if selected != a.prefs.VoiceModelID {
					a.prefs.VoiceModelID = selected
					a.savePrefs()
					a.configureVoiceInput()
				}
			})
		})
		deviceID := a.prefs.VoiceInputDeviceID
		deviceOptions := []uikit.Option{{Value: "", Label: locales.Text("系统默认设备")}}
		foundDevice := deviceID == ""
		for _, device := range a.voiceInputDevices {
			deviceOptions = append(deviceOptions, uikit.Option{Value: device.ID, Label: device.Name})
			foundDevice = foundDevice || device.ID == deviceID
		}
		if !foundDevice {
			deviceOptions = append(deviceOptions, uikit.Option{Value: deviceID, Label: locales.Text("已选设备不可用（请选择其他设备）")})
		}
		a.settingsRow("voice-device-row", locales.Text("输入设备"), locales.Text("跟随系统默认，或固定一个麦克风。"), settingsControlWidth, func() ui.Element {
			return ui.Column().Style(s.Width(s.Fill), s.Gap(gapField)).Children(func() {
				ui.Row().Key("voice-input-device-row").Style(s.Width(s.Fill), s.Gap(gapField)).Children(func() {
					uikit.SelectField(&deviceID, deviceOptions, a.secondaryInk()).Key("voice-input-device").Label(locales.Text("输入设备")).Style(s.Grow(1)).Style(s.MinWidth(0)).OnChange(func() {
						if deviceID != a.prefs.VoiceInputDeviceID {
							a.selectVoiceInputDevice(deviceID)
						}
					})
					cardFlat(locales.Text("刷新设备")).OnClick(func() { a.refreshVoiceInputDevices() })
					ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true)).Children(func() {

						if a.voiceInputDevicesBusy {
							ui.Spinner().Style(s.Width(13), s.Height(13))
						}
					})
				})
				if a.voiceInputDevicesError != "" {
					inlineError("voice-input-device-error", a.voiceInputDevicesError)
				}
			})
		})
		hotkeyParts, hotkeyPlaceholder := a.hotkeyPartsFor(a.prefs.VoiceHotkey), ""
		hotkeyNote := locales.Text("直接按键，Esc 取消。")
		if a.voiceHotkeyCapturing {
			hotkeyParts = a.voiceHotkeyPreviewParts
			hotkeyPlaceholder = locales.Text("请按下快捷键组合…")
			hotkeyNote = locales.Text("正在录入：按下想要的组合，全部松开后生效；Esc 取消。")
		}
		a.settingsRow("voice-hotkey-row", locales.Text("按住录音快捷键"), hotkeyNote, settingsControlWidth, func() ui.Element {
			return ui.Row().Style(s.Wrap(true), s.Gap(gapField)).Children(func() {
				ui.Row().Key("voice-hotkey-keys-row").Style(s.Gap(gapInline)).Children(func() {
					a.hotkeyKeycaps(hotkeyParts, hotkeyPlaceholder)
				})
				if a.voiceHotkeyCapturing {
					cardFlat(locales.Text("取消更换")).OnClick(func() { a.finishVoiceHotkeyCapture("") })
				} else {
					cardFlat(locales.Text("更换")).OnClick(func() { a.beginVoiceHotkeyCapture() })
				}
			})
		})
		a.settingsRow("voice-modifier-sides", locales.Text("修饰键"), voiceModifierSidesNote(a.prefs.VoiceModifierLeft, a.prefs.VoiceModifierRight), settingsControlWidth, func() ui.Element {
			return uikit.OptionGroup().Children(func() {
				choiceButton("voice-modifier-left", locales.Text("左"), a.prefs.VoiceModifierLeft, s.Palette.Accent).OnClick(func() {
					a.setVoiceModifierSide(!a.prefs.VoiceModifierLeft, a.prefs.VoiceModifierRight)
				})
				choiceButton("voice-modifier-right", locales.Text("右"), a.prefs.VoiceModifierRight, s.Palette.Accent).OnClick(func() {
					a.setVoiceModifierSide(a.prefs.VoiceModifierLeft, !a.prefs.VoiceModifierRight)
				})
			})
		})

		a.settingsSwitch("voice-input-enabled", locales.Text("语音输入"), locales.Text("按住快捷键说话，松开后转写并填入输入框。"), &a.prefs.VoiceInputEnabled).OnChange(func() {
			if a.prefs.VoiceInputEnabled {
				if !voiceModelIDExists(a.config.VoiceModels, selected) {
					a.prefs.VoiceInputEnabled = false
					a.notifyError(locales.Text("请先选择有效的语音模型"))
					return
				}
				a.prefs.VoiceModelID = selected
			}
			a.savePrefs()
			a.configureVoiceInput()
		})
	})
}

// ---- Advanced ------------------------------------------------------------

// The advanced form, draft projection and default handling share field
// bindings so a language cannot silently be missing from one direction.
var settingsValidationBindings = [...]struct {
	key, label, note string
	field            func(*backend.ConfigState) **bool
}{
	{"Python", "Python", "对改动的 .py 执行语法检查（py_compile）。", func(cfg *backend.ConfigState) **bool { return &cfg.AutoValidationPython }},
	{"Go", "Go", "对受影响包执行 go vet，不下载依赖。", func(cfg *backend.ConfigState) **bool { return &cfg.AutoValidationGo }},
	{"JavaScript", "JavaScript", "使用工作区依赖做语法检查。", func(cfg *backend.ConfigState) **bool { return &cfg.AutoValidationJavaScript }},
	{"TypeScript", "TypeScript / TSX", "使用工作区依赖做类型检查。", func(cfg *backend.ConfigState) **bool { return &cfg.AutoValidationTypeScript }},
	{"Vue", "Vue", "使用工作区依赖检查单文件组件。", func(cfg *backend.ConfigState) **bool { return &cfg.AutoValidationVue }},
	{"Java", "Java", "使用工作区构建工具做编译检查。", func(cfg *backend.ConfigState) **bool { return &cfg.AutoValidationJava }},
	{"JSON", "JSON", "解析 JSON 文件确认结构合法。", func(cfg *backend.ConfigState) **bool { return &cfg.AutoValidationJSON }},
	{"YAML", "YAML", "解析 YAML 文件确认结构合法。", func(cfg *backend.ConfigState) **bool { return &cfg.AutoValidationYAML }},
	{"XML", "XML", "解析 XML 文件确认结构合法。", func(cfg *backend.ConfigState) **bool { return &cfg.AutoValidationXML }},
}

func (a *desktop) settingsAdvanced() {
	selected := a.settingsModule("settingsAdvanced", locales.Text("代码校验"), locales.Text("页面显隐"))

	a.settingsContent(selected, func() { a.settingsAdvancedContent(selected) })
}

func (a *desktop) settingsAdvancedContent(selected int) {
	if selected == 0 {
		a.settingsCard("settings-validation", locales.Text("自动代码校验"), locales.Text("写入文件后做轻量语法检查，默认全部关闭。"), func() {
			for _, lang := range settingsValidationBindings {
				v := a.settings.Validation[lang.key]
				sw := a.settingsSwitch("validation-"+lang.key, lang.label, locales.Text(lang.note), &v)
				sw.OnChange(func() {
					a.settings.Validation[lang.key] = v
				})
			}
		})
	}
	if selected == 1 {
		a.settingsCard("settings-visibility", locales.Text("页面显隐"), locales.Text("隐藏后左侧菜单不再显示该入口；Agent 与设置始终保留。"), func() {
			for _, mode := range baseModes {
				if mode.id == "chat" || mode.id == "plugins" {
					continue
				}
				mode := mode
				visible := !modeHiddenIn(a.configDraft.HiddenModes, mode.id)
				{

					sw := a.settingsSwitch("visible-"+mode.id, mode.label, "", &visible)
					sw.OnChange(func() {
						a.setModeVisible(mode.id, visible)
					})
				}
			}
		})
	}
}

func (a *desktop) setModeVisible(id string, visible bool) {
	// Keep an explicit empty slice when the last hidden page is restored. Nil
	// means "field omitted" to settingsConfig and would preserve the old list.
	hidden := make([]string, 0, len(a.configDraft.HiddenModes)+1)
	for _, name := range a.configDraft.HiddenModes {
		if !strings.EqualFold(name, id) {
			hidden = append(hidden, name)
		}
	}
	if !visible {
		hidden = append(hidden, id)
	}
	a.configDraft.HiddenModes = hidden
}

// ---- Network -------------------------------------------------------------

func (a *desktop) settingsNetwork() {
	a.settingsCard("settings-proxy", locales.Text("网络代理"), locales.Text("应用于模型、HTTP 工具、MCP、命令和后台服务。"), func() {
		{

			mode := a.settingsRow("proxy-mode-row", locales.Text("代理模式"), locales.Text("关闭代理、跟随系统，或手动填写地址。"), settingsControlWidth, func() ui.Element {
				return segmentedInk("proxy-mode", &a.settings.ProxyModeIndex, a.secondaryInk(), locales.Text("关闭代理"), locales.Text("跟随系统代理"), locales.Text("手动代理"))
			})
			mode.OnChange(func() {
				a.setProxyModeDraft([]string{"off", "system", "manual"}[a.settings.ProxyModeIndex])
				if a.configDraft.ProxyMode == "system" {
					a.detectProxy()
				}
			})
		}

		if a.configDraft.ProxyMode == "manual" {
			a.settingsRow("proxy-url-row", locales.Text("代理地址"), locales.Text("例如 http://127.0.0.1:7890 或 socks5://127.0.0.1:7891。"), settingsControlWidth, func() ui.Element {
				return ui.Column().Style(s.Width(s.Fill), s.Gap(gapField)).Children(func() {
					textField("proxy-url", "http://127.0.0.1:7890", locales.Text("代理地址"), &a.configDraft.ProxyURL).Style(s.Width(s.Fill))
					if a.configDraft.ProxyURL != "" && !validProxyURL(a.configDraft.ProxyURL) {
						inlineError("proxy-error", locales.Text("请输入有效的 HTTP、HTTPS 或 SOCKS5 代理地址；填写完整后自动生效。"))
					}
				})
			})
		}
		if a.configDraft.ProxyMode != "off" {
			a.settingsRow("proxy-no-proxy-row", locales.Text("不使用代理的地址"), locales.Text("多个地址用逗号分隔，例如 localhost,127.0.0.1,::1。"), settingsControlWidth, func() ui.Element {
				return textField("proxy-no-proxy", "localhost,127.0.0.1,::1", locales.Text("不使用代理的地址"), &a.configDraft.ProxyNoProxy).Style(s.Width(s.Fill))
			})
		}
		ui.Column().Style(s.Padding(gapSection, 0, gapSection, 0), s.Gap(gapSection)).Children(func() {
			ui.Row().Style(s.Wrap(true), s.Gap(gapField)).Children(func() {
				settingsAction(locales.Text("检测系统代理")).OnClick(func() { a.detectProxy() })
				settingsAction(locales.Text("测试连接")).Disabled(a.configDraft.ProxyMode == "off").OnClick(func() { a.testProxy() })
				ui.Box().Style(s.Width(14), s.Height(14), s.NoShrink(true)).Children(func() {

					ui.Show(func() bool { return a.settings.proxy.signal().Get().busy }, func() {
						ui.Spinner().Style(s.Width(13), s.Height(13))
					})
				})
			})
			ui.DynamicOn(func() string { return a.settings.proxy.signal().Get().note }, func(note string) {
				fieldNote(note, a.secondaryInk())
			})
		})
	})
	a.settings.proxy.show(func(p proxyView) {
		status := p.status
		if status.Enabled || status.Error != "" {
			a.settingsCard("settings-proxy-result", locales.Text("代理检测结果"), "", func() {
				if status.Error != "" {
					notice("error", status.Error, a.secondaryInk())
				}
				kv(locales.Text("来源"), status.Source, a.secondaryInk())
				kv("HTTP", status.HTTPProxy, a.secondaryInk())
				kv("HTTPS", status.HTTPSProxy, a.secondaryInk())
				kv("NO_PROXY", status.NoProxy, a.secondaryInk())
				if status.PACURL != "" {
					kv("PAC", status.PACURL, a.secondaryInk())
					notice("warn", locales.Text("检测到 PAC 自动配置，但当前版本暂不执行 PAC 脚本。"), a.secondaryInk())
				}
			})
		}
	})
	a.settingsCard("settings-private-network", locales.Text("内网访问"), "", func() {
		a.settingsSwitch("allow-private", locales.Text("允许访问内网地址"), locales.Text("允许 HTTP 工具与 MCP 访问内网。关闭后，HTTP/SSE 连接将拒绝 localhost 和内网地址。"), &a.settings.AllowPrivate)
	})
}

func validProxyURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return u.Hostname() != ""
	}
	return false
}

func (a *desktop) detectProxy() {
	if a.core == nil || a.win == nil || a.settings.proxy.peek().busy {
		return
	}
	a.settings.proxy.change(func(p *proxyView) { p.busy = true })
	go func() {
		status := a.core.DetectSystemProxy()
		a.win.Update(func() {
			note := status.Error
			if note == "" {
				note = locales.Text("系统代理：") + status.Source
			}
			a.settings.proxy.set(proxyView{status: status, note: note})
		})
	}()
}

func (a *desktop) testProxy() {
	if a.core == nil || a.win == nil || a.settings.proxy.peek().busy {
		return
	}
	a.settings.proxy.change(func(p *proxyView) { p.busy, p.note = true, locales.Text("正在测试代理…") })
	req := backend.ProxyTestRequest{Mode: a.configDraft.ProxyMode, URL: a.configDraft.ProxyURL, NoProxy: a.configDraft.ProxyNoProxy}
	go func() {
		result := a.core.TestProxy(req)
		a.win.Update(func() {
			note := locales.Text("连接失败：") + result.Error
			if result.OK {
				note = fmt.Sprintf(locales.Text("连接成功 · HTTP %d"), result.StatusCode)
				if dur := fmtDur(result.DurationMS); dur != "" {
					note += " · " + dur
				}
				if result.Proxy != "" {
					note += " · " + result.Proxy
				}
			}
			a.settings.proxy.change(func(p *proxyView) { p.busy, p.note = false, note })
		})
	}()
}

// ---- Security fence ------------------------------------------------------

// fenceRuleDot is the bullet in front of every safety fence rule. A dot marks a
// list item; the shield it replaced was a status mark, and a row of identical
// shields read like a column of warnings.
const fenceRuleDot float32 = 5

// fenceRuleLine is the height of a rule's first text line. The bullet's gutter
// matches it and centres the dot inside, which is what keeps the mark on the
// text's line: aligning the row to the top left the 12px shield riding above
// the 13px text, and a rule that wraps keeps its dot on the first line.
func fenceRuleLine() float32 { return fsSmall * 1.6 }

func fenceRule(text string) {
	ui.Row().Style(s.Gap(gapField), s.Align(s.Start)).Children(func() {

		ui.Box().Style(s.Width(fenceRuleDot), s.Height(fenceRuleLine()), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
			ui.Box().Style(s.Width(fenceRuleDot), s.Height(fenceRuleDot), s.Radius(fenceRuleDot/2), s.Background(s.Palette.Accent))
		})
		ui.Text(text).Style(s.FontSize(fsSmall), s.LineHeight(1.6))
	})
}

func (a *desktop) settingsFence() {
	card("settings-fence", func() {
		sectionTitle(locales.Text("安全围栏机制"))
		fieldNote(locales.Text("命令与文件改动统一受以下规则约束，模型无法绕过。"), a.secondaryInk())
		rules := []string{
			locales.Text("删除命令一律拦下，改用 delete 工具。"),
			locales.Text("写入工作区之外已存在的目标一律拦下。"),
			locales.Text("路径先展开 ~ 再解析符号链接，避免借链接越界。"),
			locales.Text("mkfs、shutdown、reboot、dd 等破坏性命令一律拦下。"),
			locales.Text("工作区 = 主工作区 + 会话附加工作区。"),
			locales.Text("各平台使用同一套规则，不因系统不同而放宽。"),
			locales.Text("写工具可写范围 = 工作区 + Ally 数据目录。"),
			locales.Text("密钥与凭据位置禁止读取。"),
			locales.Text("命令超时或取消时，终止整个进程组。需要后台运行时，请显式启动服务。"),
			locales.Text("后台服务同样受工作区与代理设置约束。"),
			locales.Text("插件 HTTP 只能访问清单声明的域名。"),
			locales.Text("更新包在应用前校验摘要与来源。"),
		}
		for _, rule := range rules {
			fenceRule(rule)
		}
	})
}

// ---- API service ---------------------------------------------------------

func (a *desktop) settingsAPI() {
	c := ui.Current()
	api := &a.settings.api
	busy := func() bool { return api.view.signal().Get().busy }
	a.settingsCard("settings-api", locales.Text("API 服务"), locales.Text("仅监听 127.0.0.1，供本机工具调用；请求需带 Bearer Token。"), func() {
		a.settingsRow("api-enabled", locales.Text("启用 API 服务"), locales.Text("关闭 API 或更换端口、Token 会关闭 Web 端。无头模式始终启用 API。"), 40, func() ui.Element {

			return ui.Box().Children(func() {
				ui.DynamicOn(func() bool { return api.view.signal().Get().enabled }, func(enabled bool) {
					uikit.Switch(&enabled, locales.Text("启用 API 服务")).Key("switch").Disabled(busy).
						OnChange(func() { a.setAPIServiceEnabled(enabled) })
				})
			})
		})
		a.settingsRow("api-port-row", locales.Text("API 端口"), locales.Text("范围 1024–65535；改动后需点击保存。"), settingsNumberWidth, func() ui.Element {
			return ui.NumberInput(api.port.signal(), 1024, 65535, 1).Key("api-port").Label(locales.Text("API 端口")).Disabled(busy)
		})
		a.settingsRow("api-token-row", "API Token", locales.Text("请求头使用 Authorization: Bearer <Token>；留空保存会自动生成。"), settingsControlWidth, func() ui.Element {
			return ui.Row().Style(s.Width(s.Fill), s.Gap(gapField)).Children(func() {
				uikit.InputSignal(api.token.signal()).Key("api-token").Label("API Token").Style(s.Grow(1)).Style(s.MinWidth(0)).Disabled(busy)
				settingsAction(locales.Text("复制")).OnClick(func() {
					c.WriteClipboard(api.token.Peek())
					c.Toast(locales.Text("Token 已复制"))
				})
			})
		})
		ui.Column().Style(s.Padding(gapSection, 0, gapSection, 0), s.Gap(gapSection)).Children(func() {
			ui.Row().Style(s.Wrap(true), s.Gap(gapField)).Children(func() {
				settingsAction(locales.Text("保存"), uikit.Primary).Disabled(busy).OnClick(func() { a.saveAPISettings() })
				settingsAction(locales.Text("重新生成 Token")).Disabled(busy).OnClick(func() { a.regenerateAPIToken() })

				services := c
				settingsAction(locales.Text("接口文档")).OnClick(func() {
					services.OpenURL("https://github.com/Bronya0/ally-agent/blob/main/docs/api.md")
				})
				settingsAction(locales.Text("刷新")).Disabled(busy).OnClick(func() { a.loadAPIService(true) })
			})
			ui.DynamicOn(func() string { return api.view.signal().Get().note }, func(note string) {
				if note != "" {
					notice("info", note, a.secondaryInk())
				}
			})
			ui.DynamicOn(func() string {
				if base := api.view.signal().Get().baseURL; base != "" {
					return base
				}
				return fmt.Sprintf("http://127.0.0.1:%d", int(api.port.Get()))
			}, func(base string) { fieldNote(locales.Text("服务地址：")+base, a.secondaryInk()) })
		})
	})
	a.settingsCard("settings-api-endpoints", locales.Text("接口列表"), "", func() {

		for _, ep := range apiEndpoints {
			ui.Row().Style(s.Wrap(true), s.GapX(gapSection), s.GapY(gapTight), s.Padding(gapField, 0, gapField, 0)).Children(func() {
				methodColor := s.Palette.Accent
				switch ep[0] {
				case "POST":
					methodColor = s.Palette.Success
				case "PUT":
					methodColor = s.Palette.Warning
				case "DELETE":
					methodColor = s.Palette.Danger
				}
				chip(ep[0], methodColor, ui.Untrack(c.Theme).Surface.Mix(methodColor, 0.12)).Style(s.NoShrink(true))
				uikit.CodeText(ep[1], uikit.CodeTextOptions{Font: monoFamily}).Style(s.Grow(1), s.MinWidth(0))

				uikit.Muted(locales.Text(ep[2]), fsTiny, a.secondaryInk())
			})
		}
	})
}

var apiEndpoints = backend.APIEndpoints()

func (a *desktop) loadAPIService(manual ...bool) {
	api := &a.settings.api
	if a.core == nil || a.win == nil || api.view.peek().busy {
		return
	}
	api.revision++
	revision := api.revision
	token, port := api.token.Peek(), api.port.Peek()
	isManual := len(manual) > 0 && manual[0]
	go func() {
		state, err := a.core.GetApiServiceState()
		a.win.Update(func() {
			if revision != api.revision {
				return
			}
			if err != nil {
				api.view.change(func(v *apiView) { v.note = err.Error() })
				if isManual {
					a.notifyError(err.Error())
				}
				return
			}
			a.applyAPIState(state, token, port, "")
			if isManual {
				a.notifySuccess(locales.Text("API 状态已刷新"))
			}
		})
	}()
}

// Refresh service status without discarding fields edited before or during the
// request. The baseline tracks the last values obtained from the service.
func (a *desktop) applyAPIState(state backend.ApiServiceState, requestedToken string, requestedPort float64, note string) {
	api := &a.settings.api
	token, port := api.token.Peek(), api.port.Peek()
	keepToken, keepPort := token != requestedToken, port != requestedPort
	if base := api.baseline; base != nil {
		keepToken = keepToken || token != base.Token
		keepPort = keepPort || port != float64(base.Port)
	}
	if !keepToken {
		token = state.Token
	}
	if !keepPort {
		port = float64(state.Port)
	}
	api.commit(state, token, port, note)
}

func (api *apiSettingsState) commit(state backend.ApiServiceState, token string, port float64, note string) {
	api.baseline = &state
	api.token.Set(token)
	api.port.Set(port)
	api.view.set(apiView{enabled: state.Enabled, baseURL: state.BaseURL, note: note})
}

func (a *desktop) saveAPISettings() {
	a.persistAPISettings(a.settings.api.token.Peek(), false)
}

func (a *desktop) regenerateAPIToken() {
	// An empty token asks the backend to generate one with crypto/rand. Keep the
	// current value visible until the save succeeds, so a disk/listener error
	// cannot leave the UI claiming that a weak or unsaved token is active.
	a.persistAPISettings("", true)
}

func (a *desktop) persistAPISettings(token string, regenerated bool) {
	api := &a.settings.api
	if a.core == nil || a.win == nil || api.view.peek().busy {
		return
	}
	value := api.port.Peek()
	port := int(value)
	if port < 1024 || port > 65535 || float64(port) != value {
		if api.baseline != nil {
			api.port.Set(float64(api.baseline.Port))
		}
		api.view.change(func(v *apiView) { v.note = locales.Text("端口需为 1024-65535 之间的整数") })
		return
	}
	api.view.change(func(v *apiView) { v.busy = true })
	api.revision++
	revision := api.revision
	req := backend.ApiSettingsRequest{Port: port, Token: token}
	go func() {
		state, err := a.core.SaveApiSettings(req)
		a.win.Update(func() {
			if revision != api.revision {
				return
			}
			if err != nil {
				api.view.change(func(v *apiView) { v.busy, v.note = false, err.Error() })
				a.notifyError(err.Error())
				return
			}
			note := locales.Text("API 设置已保存")
			if regenerated {
				note = locales.Text("API Token 已重新生成并保存")
				a.notifySuccess(locales.Text("已生成新 Token"))
			}
			api.commit(state, state.Token, float64(state.Port), note)
		})
	}()
}

func (a *desktop) setAPIServiceEnabled(enabled bool) {
	api := &a.settings.api
	current := api.view.peek()
	if a.core == nil || a.win == nil || current.busy {
		return
	}
	token, port := api.token.Peek(), api.port.Peek()
	api.view.change(func(v *apiView) { v.enabled, v.busy = enabled, true })
	api.revision++
	revision := api.revision
	go func() {
		state, err := a.core.SetApiServiceEnabled(enabled)
		a.win.Update(func() {
			if revision != api.revision {
				return
			}
			if err != nil {
				if state.Port != 0 {
					// A stop can succeed for this run even if saving failed.
					a.applyAPIState(state, token, port, err.Error())
				} else {
					api.view.change(func(v *apiView) { v.busy, v.enabled, v.note = false, current.enabled, err.Error() })
				}
				a.notifyError(err.Error())
				return
			}
			note := locales.Text("API 服务已关闭")
			if state.Enabled {
				note = locales.Text("API 服务已开启")
			}
			a.applyAPIState(state, token, port, note)
		})
	}()
}

// ---- Release notes / about / raw ----------------------------------------

func (a *desktop) settingsReleaseNotes() {
	card("settings-notes", func() {
		sectionTitle(locales.Text("版本亮点"))
		if a.upd.ReleaseVer != "" {
			fieldNote(locales.Text("版本 ")+a.upd.ReleaseVer, a.secondaryInk())
		}
		if strings.TrimSpace(a.upd.ReleaseBody) == "" {
			fieldNote(locales.Text("此构建未内置更新日志。"), a.secondaryInk())
			return
		}
		a.releaseNotesMarkdown(&a.upd.ReleaseSettingsMD, "release-notes-settings-markdown")
	})
}

func (a *desktop) settingsDonate() {
	c := ui.Current()
	card("settings-support-star", func() {
		sectionTitle(locales.Text("在 GitHub 点个 Star"))
		fieldNote(locales.Text("喜欢 Ally 的话，欢迎点个 Star，让更多人发现它。谢谢你！"), a.secondaryInk())

		if githubStarIllustration != nil {
			ui.Image(githubStarIllustration).Fit(ui.Contain).Style(s.Width(720), s.Height(232), s.MaxWidth(s.Percent(100)))
		}
		ui.Row().Style(s.Gap(gapField), s.Wrap(true)).Children(func() {
			settingsAction(locales.Text("前往 GitHub 点 Star")).OnClick(func() {

				c.OpenURL("https://github.com/Bronya0/ally-agent")
			})
			settingsAction(locales.Text("提出建议")).OnClick(func() {
				c.OpenURL("https://github.com/Bronya0/ally-agent/issues")
			})
		})
	})
	card("settings-donate", func() {
		sectionTitle(locales.Text("微信支付"))
		fieldNote(locales.Text("如果你愿意，也可以请开发者喝个下午茶，支持 Ally 继续成长。每一份心意都很珍贵，谢谢你！"), a.secondaryInk())

		if wechatPayQR != nil {
			ui.Image(wechatPayQR).Fit(ui.Contain).Style(s.Width(240), s.Height(235), s.MaxWidth(s.Percent(100)))
		}
	})
}

func (a *desktop) settingsAbout() {
	c := ui.Current()
	card("settings-memory-diagnostics", func() {
		sectionTitle(locales.Text("内存诊断"))
		fieldNote(locales.Text("导出 Go 堆与分配调用栈、协程和回收前后内存数据；会短暂触发垃圾回收。也可在聊天页按 Ctrl+Shift+F12。建议在空闲时、内存增长后各导出一次。"), a.secondaryInk())
		settingsAction(locales.Text("导出内存诊断")).Disabled(a.memoryDiagnosticBusy).OnClick(a.exportMemoryDiagnostics)
	})

	services := c
	{
		card("settings-about", func() {
			uikit.TitleText(locales.Text("关于 Ally"), uikit.TitleHeading)
			fieldNote(locales.Text("自由、开源的桌面 AI 编程助手。"), a.secondaryInk())
			divider()
			uikit.TitleText("GPLv3 only", uikit.TitleItem)
			fieldNote(locales.Text("你可以自由使用、研究、修改与分发本软件；衍生作品必须以同一许可开放源代码；本软件不提供任何担保。"), a.secondaryInk())
			ui.Row().Style(s.Gap(gapField), s.Wrap(true)).Children(func() {
				settingsAction(locales.Text("查看源代码与许可证")).OnClick(func() { services.OpenURL("https://github.com/Bronya0/ally-agent") })
				settingsAction(locales.Text("提意见 / 反馈 Issue")).OnClick(func() { services.OpenURL("https://github.com/Bronya0/ally-agent/issues") })
			})
		})
	}
	{
		card("settings-credits", func() {
			sectionTitle(locales.Text("欢迎页形象素材署名"))
			fieldNote(locales.Text("欢迎页立绘沿用原项目素材，许可为 CC BY-NC-SA 4.0：署名、非商业、相同方式共享。"), a.secondaryInk())
			settingsAction(locales.Text("查看素材来源")).OnClick(func() {
				services.OpenURL("https://github.com/Bronya0/ally-agent/blob/main/resources/avatar/NOTICE.txt")
			})
		})
	}
	{
		card("settings-update", func() {
			sectionTitle(locales.Text("更新"))
			ui.Row().Style(s.Gap(gapField), s.Align(s.Center)).Children(func() {
				a.settingsUpdateActions()
				ui.Spacer()
				a.updateSettingsNote()
			})
		})
	}
}

func (a *desktop) settingsModule(key string, labels ...string) int {
	if a.settings.Modules == nil {
		a.settings.Modules = map[string]int{}
	}
	index := a.settings.Modules[key]

	ui.Column().Key("settings-tabs-"+key).Style(s.Width(s.Fill), s.MaxWidth(settingsMaxWidth), s.NoShrink(true)).Style(s.Padding(2, 0, gapPage)).Children(func() {
		a.scrollTabs("settings-"+key, &index, func() {
			a.settings.Modules[key] = index
			a.touchUI("settings")
		}, labels...)
	})
	return index
}

func (a *desktop) settingsUpdateActions() {
	settingsAction(locales.Text("检查更新")).OnClick(func() { a.checkUpdates(false) })
	if strings.TrimSpace(a.upd.ReleaseBody) != "" {
		settingsAction(locales.Text("查看更新日志")).OnClick(func() { a.selectSettingsSection("版本亮点") })
	}
}

func (a *desktop) updateSettingsNote() {
	ui.DynamicOn(func() string { return a.upd.status.signal().Get().SettingsNote }, func(note string) {
		fieldNote(note, a.secondaryInk())
	})
}
