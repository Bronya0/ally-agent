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
	a.settingsSubagentTools()
}

type builtinToolSettings struct {
	prefix, title, note, disclosure string
	open                            *bool
	query                           *string
	child                           bool
}

func (a *desktop) settingsBuiltinTools() {
	a.settingsToolScope(builtinToolSettings{
		prefix: "builtin", title: locales.Text("内置工具 Schema"),
		note:       locales.Text("所有内置工具均可单独开关，也可一键切换；仅新会话生效。"),
		disclosure: locales.Text("内置工具开关"), open: &a.contextToolsOpen, query: &a.builtinToolSearch,
	})
}

func (a *desktop) settingsSubagentTools() {
	a.settingsToolScope(builtinToolSettings{
		prefix: "subagent", title: locales.Text("子代理工具"),
		note:       locales.Text("仅对新会话生效，不改变主对话工具。文件和命令仍遵循现有权限设置。"),
		disclosure: locales.Text("子代理工具开关"), open: &a.contextSubagentToolsOpen, query: &a.subagentToolSearch,
		child: true,
	})
}

func (a *desktop) settingsToolScope(scope builtinToolSettings) {
	master := "settings-" + scope.prefix + "-master"
	grid := "settings-" + scope.prefix + "-grid"
	cardKey := "settings-" + scope.prefix + "-tools-card"
	if !scope.child {
		cardKey = "settings-context-tools"
	}
	uikit.FormCardWithAction(cardKey, scope.title, scope.note, func() {
		a.viewRegion(master, func() {
			tools := a.settingsToolInventory(scope.child)
			available, enabled := false, false
			for _, tool := range tools {
				if !isBuiltinToolEntry(tool) || !a.toolSettingAvailable(tool, scope.child) {
					continue
				}
				available = true
				enabled = enabled || a.toolSettingEnabled(tool, scope.child)
			}
			uikit.SwitchWithOptions(&enabled, scope.title, uikit.SwitchOptions{Disabled: !available}).
				Key(scope.prefix + "-all").Description(scope.note).OnChange(func() {
				field := a.toolSettingDisabledList(scope.child)
				disabled := *field
				for _, tool := range tools {
					if !isBuiltinToolEntry(tool) {
						continue
					}
					if scope.child && !a.toolSettingAvailable(tool, true) || !scope.child && enabled && tool.AvailabilityReason != "" {
						continue
					}
					disabled = toggledBuiltinTool(disabled, tool.Name, enabled)
				}
				*field = disabled
				a.refreshToolSettings(scope.child)
			})
		})
	}, func() {
		open, commit := uikit.Bind(scope.open)
		ui.Collapsible(scope.disclosure, open, func() {
			uikit.Input(scope.query).Placeholder(locales.Text("搜索")).Key("settings-" + scope.prefix + "-search").Style(style.Width(style.Fill)).
				OnChange(func() { a.touchUI(grid) })
			a.viewRegion(grid, func() { a.settingsToolsGrid(scope) })
		}).Key("settings-" + scope.prefix + "-tools").OnChange(commit).
			Style(style.Width(style.Fill))
	}, a.secondaryInk()).Style(style.MaxWidth(settingsMaxWidth))
}

func (a *desktop) settingsToolInventory(child bool) []backend.ToolDefinitionSummary {
	tools := a.toolInventory
	if child && len(tools) > 0 && !slices.ContainsFunc(tools, func(t backend.ToolDefinitionSummary) bool {
		return isBuiltinToolEntry(t) && toolshared.NormalizeName(t.Name) == "list_files"
	}) {
		// Directory inspection is declared only for children, not in ListTools.
		tools = append(slices.Clone(tools), backend.ToolDefinitionSummary{Name: "list_files", Source: "built-in"})
	}
	return tools
}

func (a *desktop) toolSettingDisabledList(child bool) *[]string {
	if child {
		return &a.configDraft.SubagentDisabledTools
	}
	return &a.configDraft.DisabledTools
}

func (a *desktop) toolSettingAvailable(tool backend.ToolDefinitionSummary, child bool) bool {
	if child {
		return a.subagentToolBlockReason(tool) == ""
	}
	return tool.AvailabilityReason == ""
}

func (a *desktop) toolSettingEnabled(tool backend.ToolDefinitionSummary, child bool) bool {
	if child {
		return a.subagentToolSwitchReason(tool) == "" && !slices.ContainsFunc(a.configDraft.SubagentDisabledTools, builtinNameMatches(tool.Name))
	}
	return a.builtinToolEnabled(tool)
}

func (a *desktop) subagentToolBlockReason(tool backend.ToolDefinitionSummary) string {
	if backend.SubagentToolFixedDisabled(tool.Name) {
		return locales.Text("子代理不可使用此工具")
	}
	if tool.AvailabilityReason != "" {
		return locales.Text(tool.AvailabilityReason)
	}
	if toolshared.NormalizeName(tool.Name) == "list_files" && slices.ContainsFunc(a.configDraft.DisabledTools, builtinNameMatches("read")) {
		return locales.Text("先启用内置的「读取文件」。")
	}
	if a.builtinToolDependencyBlocked(tool) || slices.ContainsFunc(a.configDraft.DisabledTools, builtinNameMatches(tool.Name)) {
		return locales.Text("内置工具中已关闭")
	}
	return ""
}

func (a *desktop) subagentToolSwitchReason(tool backend.ToolDefinitionSummary) string {
	if reason := a.subagentToolBlockReason(tool); reason != "" {
		return reason
	}
	if toolshared.NormalizeName(tool.Name) == "toolsearch" && slices.ContainsFunc(a.configDraft.SubagentDisabledTools, builtinNameMatches("ToolExec")) {
		return locales.Text("先启用「执行 MCP 工具」。")
	}
	return ""
}

func (a *desktop) refreshToolSettings(child bool) {
	if !child {
		a.touchUI("settings-builtin-master")
		a.touchUI("settings-builtin-grid")
	}
	a.touchUI("settings-subagent-master")
	a.touchUI("settings-subagent-grid")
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
func builtinToolListsFor(inventory []backend.ToolDefinitionSummary, key builtinToolKey) []backend.ToolDefinitionSummary {
	var tools []backend.ToolDefinitionSummary
	for _, tool := range inventory {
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

func (a *desktop) settingsToolsGrid(scope builtinToolSettings) {
	// The column repeats the page's own gap and carries the grid's memo: the
	// built-in list is filtered and sorted once per change, not once per repaint.
	holder := ui.Column().Key(scope.prefix + "-tools-list").Style(style.Gap(gapInline))
	query := strings.ToLower(strings.TrimSpace(*scope.query))
	inventory := a.settingsToolInventory(scope.child)
	tools := new(memoOf[builtinToolKey, []backend.ToolDefinitionSummary]).get(builtinToolKeyFor(inventory, query), func(key builtinToolKey) []backend.ToolDefinitionSummary {
		return builtinToolListsFor(inventory, key)
	})
	holder.Children(func() {
		render := func(tool backend.ToolDefinitionSummary) {
			rowCard(scope.prefix+"-"+tool.Name, func() {
				ui.Row().Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {
					uikit.Tooltip(ui.Text(builtinToolLabel(tool.Name)).Style(style.FontSize(fsSmall), style.FontWeight(style.Bold)), tool.Name)
					ui.Spacer()
					enabled := a.toolSettingEnabled(tool, scope.child)
					label, reason := tool.Name, ""
					if scope.child {
						label = scope.title + " · " + tool.Name
						reason = a.subagentToolSwitchReason(tool)
					} else if a.builtinToolDependencyBlocked(tool) {
						reason = locales.Text("先启用「执行 MCP 工具」。")
					}
					switchControl := uikit.SwitchWithOptions(&enabled, "", uikit.SwitchOptions{Disabled: reason != ""}).
						Key(scope.prefix + "-switch-" + tool.Name).Label(label).OnChange(func() {
						if scope.child {
							if a.subagentToolSwitchReason(tool) == "" {
								field := a.toolSettingDisabledList(true)
								*field = toggledBuiltinTool(*field, tool.Name, enabled)
								a.refreshToolSettings(true)
							}
							return
						}
						a.setBuiltinToolEnabled(tool, enabled)
					})
					if reason != "" {
						uikit.Tooltip(switchControl, reason)
					}
				})
				ui.Row().Style(style.Gap(gapInline), style.Align(style.Center)).Children(func() {
					neutralChip(tool.Name)
					if scope.child {
						if reason := a.subagentToolSwitchReason(tool); reason != "" {
							ui.Text(reason).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()), style.SingleLine(true), style.MinWidth(0))
						}
					}
				})
			})
		}

		ui.Box().Key(scope.prefix+"-rest").Style(style.Columns(style.Repeat(3, style.Fr(1))), style.Gap(gapField)).Children(func() {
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
	a.refreshToolSettings(false)
}
