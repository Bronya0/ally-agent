// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	toolshared "ally-dev/internal/tools/shared"
	"ally-dev/locales"
	"fmt"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"slices"
	"sort"
	"strings"
)

var contextLoadingOptions = backend.ContextLoadingOptions()

func toggledDisabledItem(items []string, id string, enabled bool) []string {
	result := make([]string, 0, len(items)+1)
	for _, item := range items {
		if item != id {
			result = append(result, item)
		}
	}
	if !enabled {
		result = append(result, id)
	}
	return result
}

func (a *desktop) settingsContextSources() {
	title := locales.Text("上下文加载")
	note := locales.Text("默认开启；离开设置后保存，仅新会话生效。关闭自动加载不限制按需读取文件。")
	uikit.FormCardWithAction("settings-context-sources", title, note, func() {
		enabled := slices.ContainsFunc(contextLoadingOptions, func(option backend.ContextLoadingOption) bool {
			return a.configDraft.ContextEnabled(option.ID)
		})
		uikit.Switch(&enabled, title).Key("context-all").Description(note).OnChange(func() {
			disabled := a.configDraft.DisabledContext
			for _, option := range contextLoadingOptions {
				disabled = toggledDisabledItem(disabled, option.ID, enabled)
			}
			a.configDraft.DisabledContext = disabled
			a.touchUI("settings-context-sources")
		})
	}, func() {
		for _, option := range contextLoadingOptions {
			enabled := a.configDraft.ContextEnabled(option.ID)

			a.settingsSwitch("context-"+option.ID, locales.Text(option.Label), locales.Text(option.Description), &enabled).OnChange(func() {
				if enabled || option.ID == backend.BuiltinSystemContext {
					a.configDraft.DisabledContext = toggledDisabledItem(a.configDraft.DisabledContext, option.ID, enabled)
					a.touchUI("settings-context-sources")
					return
				}
				// Every source carries the same consequence, so one shared warning
				// covers all of them instead of a paragraph per switch.
				a.settings.ContextLoadingToDisable = option.ID
				a.settings.ContextLoadingConfirmOpen.Set(true)
				a.touchUI("settings")
			})
		}
		fieldNote(locales.Text("MCP 连接与工具权限由 MCP 页管理。"), a.secondaryInk())
		fieldNote(fmt.Sprintf(locales.Text("自动加载合计上限 %d KiB；超限会提示，不静默丢弃项目规则或清单项。"), backend.AutomaticContextBudgetBytes/1024), a.secondaryInk())
	}, a.secondaryInk()).Style(style.MaxWidth(settingsMaxWidth))
}

func (a *desktop) settingsContextLoading() {
	a.viewRegion("settings-context-sources", a.settingsContextSources)
	a.settingsContextCompact()
	a.settingsBuiltinTools()
}

func (a *desktop) settingsBuiltinTools() {
	title := locales.Text("内置工具 Schema")
	note := locales.Text("所有内置工具均可单独开关，也可一键切换；仅新会话生效。")
	uikit.FormCardWithAction("settings-context-tools", title, note, func() {
		a.viewRegion("settings-builtin-master", func() {
			available, enabled := false, false
			for _, tool := range a.toolInventory {
				if !isBuiltinToolEntry(tool) || tool.AvailabilityReason != "" {
					continue
				}
				available = true
				enabled = enabled || a.builtinToolEnabled(tool)
			}
			uikit.SwitchWithOptions(&enabled, title, uikit.SwitchOptions{Disabled: !available}).
				Key("builtin-all").Description(note).OnChange(func() {
				disabled := a.configDraft.DisabledTools
				for _, tool := range a.toolInventory {
					if isBuiltinToolEntry(tool) && (!enabled || tool.AvailabilityReason == "") {
						disabled = toggledBuiltinTool(disabled, tool.Name, enabled)
					}
				}
				a.configDraft.DisabledTools = disabled
				a.touchUI("settings-builtin-master")
				a.touchUI("settings-builtin-grid")
			})
		})
	}, func() {
		open, commit := uikit.Bind(&a.contextToolsOpen)
		ui.Collapsible(locales.Text("内置工具开关"), open, func() {

			uikit.Input(&a.builtinToolSearch).Placeholder(locales.Text("搜索")).Key("settings-builtin-search").Style(style.Width(style.Fill)).
				OnChange(func() { a.touchUI("settings-builtin-grid") })
			a.viewRegion("settings-builtin-grid", a.builtinToolsGrid)
		}).Key("settings-builtin-tools").OnChange(commit).
			Style(style.Width(style.Fill))
	}, a.secondaryInk()).Style(style.MaxWidth(settingsMaxWidth))
}

// settingsContextCompact is the trimming half of the context tab: when history
// is shortened before a request, and how long the summary may take. It reads and
// writes the same draft fields as before, so moving it changes nothing about
// what gets saved.
func (a *desktop) settingsContextCompact() {
	a.settingsCard("settings-context", locales.Text("上下文管理"), locales.Text("在接近上下文上限时精简历史，为后续任务留出空间。"), func() {
		a.settingsRow("compact-method-row", locales.Text("上下文自动压缩方式"), locales.Text("全文总结调用模型；本地裁剪优先在本机精简。悬浮选择框查看详情，修改对新任务生效。"), settingsControlWidth, func() ui.Element {
			method := a.configDraft.AutoCompactMethod
			if method == "" {
				method = backend.DefaultAutoCompactMethod
			}
			options := make([]uikit.Option, len(autoCompactOptions))
			for i, option := range autoCompactOptions {
				options[i] = uikit.Option{Value: option.Value, Label: locales.Text(option.Label)}
			}

			control := uikit.SelectField(&method, options, a.secondaryInk()).Key("compact-method").Label(locales.Text("压缩方式")).Style(style.Width(style.Fill)).
				OnChange(func() { a.configDraft.AutoCompactMethod = method })
			return uikit.Tooltip(control, locales.Text("全文总结：调用模型生成摘要。本地裁剪：保留最近一轮完整任务，旧工具只留目的与结果元信息，移除旧推理，保留用户消息和助手回复正文；减不下来时自动回退到全文总结。"))
		})
		a.settingsCompactThreshold()
		a.settingsRow("compact-timeout-row", locales.Text("压缩超时时间"), locales.Text("等待摘要生成的最长时间；30–3600 秒，默认 180 秒。"), settingsNumberWidth, func() ui.Element {
			return uikit.NumberInput("compact-timeout", locales.Text("压缩超时时间"), &a.settings.CompactTimeout, 30, 3600, 30, a.secondaryInk())
		})
	})
}

// focusBuiltinToolsSettings selects Settings → General → Context with the
// built-in tool grid expanded. The page is already active when the welcome
// popover calls this, and the section is located by name rather than index.
func (a *desktop) focusBuiltinToolsSettings() {
	a.selectSettingsSection("通用")
	index := settingsGeneralSection("上下文")
	if index < 0 {
		return
	}
	if a.settings.Modules == nil {
		a.settings.Modules = map[string]int{}
	}
	a.settings.Modules["settingsGeneral"] = index
	a.contextToolsOpen = true
}

// contextLoadingConfirmDialog warns once for every optional source: turning one
// off has the same consequence whichever one it is, so the wording lives here
// instead of beside each switch.
func (a *desktop) contextLoadingConfirmDialog() {
	if !a.settings.ContextLoadingConfirmOpen.Peek() {
		return
	}
	id := a.settings.ContextLoadingToDisable
	label := id
	for _, option := range contextLoadingOptions {
		if option.ID == id {
			label = locales.Text(option.Label)
			break
		}
	}
	closeDialog := func() {
		a.settings.ContextLoadingConfirmOpen.Set(false)
		a.touchUI("settings")
		a.settings.ContextLoadingToDisable = ""
	}

	a.modalCard(&a.settings.ContextLoadingConfirmOpen, widthModalSmall, func() {
		modalTitle(fmt.Sprintf(locales.Text("关闭「%s」？"), label), "")

		ui.Text(locales.Text("关闭只对之后的新会话生效，已有对话保持原样；这些会话会缺少这类自动上下文，模型可能因此忽略项目约定、个人偏好或项目教训。它仍可主动读取对应文件，所以关闭不等于禁止访问。建议只关掉确定用不上的项。")).
			Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()), style.LineHeight(1.5)).Selectable()
		modalActions(func() {
			flat(locales.Text("取消")).OnClick(closeDialog)
			primary(locales.Text("仍然关闭")).OnClick(func() {
				a.configDraft.DisabledContext = toggledDisabledItem(a.configDraft.DisabledContext, id, false)
				closeDialog()
			})
		})
	}, func() {
		a.settings.ContextLoadingToDisable = ""
	})
}

// builtinToolKey identifies one filtered, sorted grid: the search text plus a
// fingerprint of the inventory it was derived from.
type builtinToolKey struct {
	query string
	count int
	sum   uint64
}

// builtinToolKeyFor fingerprints the inventory without allocating. The pointer
// moves and every keystroke repaint the grid, so neither may re-lower and re-sort
// the whole inventory.
func builtinToolKeyFor(inventory []backend.ToolDefinitionSummary, query string) builtinToolKey {
	key := builtinToolKey{query: query, count: len(inventory), sum: 14695981039346656037}
	mix := func(s string) {
		for i := 0; i < len(s); i++ {
			key.sum = (key.sum ^ uint64(s[i])) * 1099511628211
		}
		key.sum = (key.sum ^ 0xff) * 1099511628211
	}
	for _, tool := range inventory {
		mix(tool.Name)
		if query != "" {
			// Only the search reads the description, so without a query it cannot
			// make the memo stale and stays out of the fingerprint.
			mix(tool.Description)
		}
		mix(tool.Source)
		mix(tool.Server)
		if tool.AvailabilityReason != "" {
			// The switch reads the reason when it is pressed, so a copy kept from before
			// the model was configured must not outlive it and refuse the toggle.
			mix(tool.AvailabilityReason)
		}
	}
	return key
}

// builtinToolListsFor filters and sorts the inventory once per key.
func (a *desktop) builtinToolListsFor(key builtinToolKey) []backend.ToolDefinitionSummary {
	var tools []backend.ToolDefinitionSummary
	for _, tool := range a.toolInventory {
		if !isBuiltinToolEntry(tool) {
			continue
		}
		if key.query != "" && !strings.Contains(strings.ToLower(builtinToolLabel(tool.Name)+" "+tool.Name+" "+tool.Description), key.query) {
			continue
		}
		tools = append(tools, tool)
	}
	sort.SliceStable(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	return tools
}

func (a *desktop) builtinToolsGrid() {
	// The column repeats the page's own gap and carries the grid's memo: the
	// built-in list is filtered and sorted once per change, not once per repaint.
	holder := ui.Column().Key("builtin-tools-list").Style(style.Gap(gapInline))
	query := strings.ToLower(strings.TrimSpace(a.builtinToolSearch))
	tools := new(memoOf[builtinToolKey, []backend.ToolDefinitionSummary]).get(builtinToolKeyFor(a.toolInventory, query), a.builtinToolListsFor)
	holder.Children(func() {
		render := func(tool backend.ToolDefinitionSummary) {
			rowCard("builtin-"+tool.Name, func() {
				ui.Row().Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {
					uikit.Tooltip(ui.Text(builtinToolLabel(tool.Name)).Style(style.FontSize(fsSmall), style.FontWeight(style.Bold)), tool.Name)
					ui.Spacer()
					enabled := a.builtinToolEnabled(tool)
					blocked := a.builtinToolDependencyBlocked(tool)
					switchControl := uikit.SwitchWithOptions(&enabled, "", uikit.SwitchOptions{Disabled: blocked}).
						Key("builtin-switch-" + tool.Name).Label(tool.Name).OnChange(func() { a.setBuiltinToolEnabled(tool, enabled) })
					if blocked {
						uikit.Tooltip(switchControl, locales.Text("先启用「执行 MCP 工具」。"))
					}
				})
				ui.Row().Style(style.Gap(gapInline), style.Align(style.Center)).Children(func() {
					neutralChip(tool.Name)
				})
			})
		}

		ui.Box().Key("builtin-rest").Style(style.Columns(style.Repeat(3, style.Fr(1))), style.Gap(gapField)).Children(func() {
			for _, tool := range tools {
				render(tool)
			}
		})
		if len(tools) == 0 {
			emptyState(locales.Text("没有匹配的工具"), "", a.secondaryInk())
		}
	})
}

var builtinToolLabels = map[string]string{
	"read": "读取文件", "edit": "编辑文件", "create": "创建文件", "delete": "删除路径", "command": "执行命令",
	"list_files": "列目录", "screenshot": "截图", "image_generate": "生成图片", "image_edit": "编辑图片",
	"service": "后台服务", "wait": "等待", "ask": "提问", "suggest": "建议", "scheduled_task": "计划任务",
	"fetch": "网络请求", "http_request": "网络请求", "web_fetch": "抓取网页", "remote_read": "远程读取", "remote_edit": "远程编辑",
	"remote_create_file": "远程创建", "remote_delete_path": "远程删除", "remote_run_command": "远程命令",
	"remote_transfer": "远程传输", "ssh_cluster": "列出 SSH 节点", "calculate": "计算器", "render_html": "渲染 HTML",
	"plan": "计划", "subagent": "子代理", "skill": "技能",
	"ToolExec": "执行 MCP 工具", "ToolSearch": "查找 MCP 工具", "micro_compact": "微压缩",
}

func builtinToolLabel(name string) string {
	if label, ok := builtinToolLabels[name]; ok {
		return locales.Text(label)
	}
	return name
}

func isBuiltinToolEntry(tool backend.ToolDefinitionSummary) bool {
	return tool.Source != "mcp"
}

func builtinNameMatches(name string) func(string) bool {
	canonical := toolshared.BuiltinDisableKey(name)
	return func(candidate string) bool { return toolshared.BuiltinDisableKey(candidate) == canonical }
}

func toggledBuiltinTool(disabled []string, name string, enabled bool) []string {
	result := slices.DeleteFunc(slices.Clone(disabled), builtinNameMatches(name))
	if !enabled {
		result = append(result, toolshared.BuiltinDisableKey(name))
	}
	return result
}

func (a *desktop) builtinToolDependencyBlocked(tool backend.ToolDefinitionSummary) bool {
	return toolshared.NormalizeName(tool.Name) == "toolsearch" &&
		slices.ContainsFunc(a.configDraft.DisabledTools, builtinNameMatches("ToolExec"))
}

func (a *desktop) builtinToolEnabled(tool backend.ToolDefinitionSummary) bool {
	return tool.AvailabilityReason == "" && !a.builtinToolDependencyBlocked(tool) &&
		!slices.ContainsFunc(a.configDraft.DisabledTools, builtinNameMatches(tool.Name))
}

func (a *desktop) setBuiltinToolEnabled(tool backend.ToolDefinitionSummary, enabled bool) {
	if !isBuiltinToolEntry(tool) {
		return
	}
	if enabled && tool.AvailabilityReason != "" {
		a.notify(locales.Text(tool.AvailabilityReason))
		a.touchUI("settings-builtin-grid")
		return
	}
	a.configDraft.DisabledTools = toggledBuiltinTool(a.configDraft.DisabledTools, tool.Name, enabled)
	a.touchUI("settings-builtin-master")
	a.touchUI("settings-builtin-grid")
}
