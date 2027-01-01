// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"sort"
	"strings"
	"time"

	backend "ally-dev/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type mcpSaveOptions struct {
	replaceAll bool
	baseRaw    string
	onSuccess  func()
}

// Avoid rebuilding a very long checklist on every frame of a height animation.
// Large lists use a paint-only fade while the existing page scroll remains instant.
const mcpAnimatedChecklistLimit = 40

// mcpServerEntry mirrors the fields the editor owns; unknown keys survive in
// Extra so a hand-edited mcp.json is round-tripped without loss.
type mcpServerEntry struct {
	Command       string                     `json:"command,omitempty"`
	Args          []string                   `json:"args,omitempty"`
	Env           map[string]string          `json:"env,omitempty"`
	Cwd           string                     `json:"cwd,omitempty"`
	Transport     string                     `json:"transport,omitempty"`
	URL           string                     `json:"url,omitempty"`
	Headers       map[string]string          `json:"headers,omitempty"`
	Enabled       *bool                      `json:"enabled,omitempty"`
	DisabledTools []string                   `json:"disabledTools,omitempty"`
	Extra         map[string]json.RawMessage `json:"-"`
}

func (e mcpServerEntry) transportName() string {
	return (backend.McpServerConfig{Transport: e.Transport, Command: e.Command, URL: e.URL}).TransportName()
}

// The editor's options are the values TransportName reports, so a stored
// transport always matches an option and only the label reads differently.
const (
	mcpTransportStdio = "stdio"
	mcpTransportSSE   = "sse"
	mcpTransportHTTP  = "streamable-http"
)

// mcpTransport is the transport the open editor is on, inferred the way the
// connection does.
func (a *desktop) mcpTransport() string {
	if name := (backend.McpServerConfig{Transport: a.mcpF.Transport}).TransportName(); name != "" {
		return name
	}
	return mcpTransportStdio
}

func mcpTransportLabelFor(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case mcpTransportSSE:
		return "SSE"
	case "http", "rest", mcpTransportHTTP:
		return "Streamable HTTP"
	case "", mcpTransportStdio:
		return "stdio"
	}
	return name
}

func (e *mcpServerEntry) UnmarshalJSON(data []byte) error {
	type plain mcpServerEntry
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	*e = mcpServerEntry(p)
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err == nil {
		for _, k := range []string{"command", "args", "env", "cwd", "transport", "url", "headers", "enabled", "disabledTools"} {
			delete(all, k)
		}
		if len(all) > 0 {
			e.Extra = all
		}
	}
	return nil
}

func (e mcpServerEntry) MarshalJSON() ([]byte, error) {
	type plain mcpServerEntry
	base, err := json.Marshal(plain(e))
	if err != nil {
		return nil, err
	}
	if len(e.Extra) == 0 {
		return base, nil
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(base, &all); err != nil {
		return nil, err
	}
	for k, v := range e.Extra {
		all[k] = v
	}
	return json.Marshal(all)
}

type mcpConfigDoc struct {
	Extra   map[string]json.RawMessage
	Servers map[string]mcpServerEntry
}

func (d *mcpConfigDoc) UnmarshalJSON(data []byte) error {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	serversRaw, ok := all["mcpServers"]
	delete(all, "mcpServers")
	d.Extra = all
	d.Servers = map[string]mcpServerEntry{}
	if !ok || len(serversRaw) == 0 || string(serversRaw) == "null" {
		return nil
	}
	return json.Unmarshal(serversRaw, &d.Servers)
}

func (d mcpConfigDoc) MarshalJSON() ([]byte, error) {
	all := map[string]json.RawMessage{}
	for k, v := range d.Extra {
		all[k] = v
	}
	servers, err := json.Marshal(d.Servers)
	if err != nil {
		return nil, err
	}
	all["mcpServers"] = servers
	return json.Marshal(all)
}

func parseMCPConfig(raw string) (*mcpConfigDoc, error) {
	doc := &mcpConfigDoc{Servers: map[string]mcpServerEntry{}}
	// GetMcpConfig returns the original file, including a possible UTF-8 BOM.
	raw = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "\ufeff"))
	if raw == "" {
		return doc, nil
	}
	if err := json.Unmarshal([]byte(raw), doc); err != nil {
		return nil, err
	}
	if doc.Servers == nil {
		doc.Servers = map[string]mcpServerEntry{}
	}
	return doc, nil
}

type mcpListData struct {
	doc            *mcpConfigDoc
	names          []string
	err            error
	searchRevision uint64
	searchText     map[string]string
}

func prepareMCPList(raw string) mcpListData {
	doc, err := parseMCPConfig(raw)
	data := mcpListData{doc: doc, err: err}
	if err == nil {
		for name := range doc.Servers {
			data.names = append(data.names, name)
		}
		sort.Strings(data.names)
	}
	return data
}

// The search input can update on every keystroke while the catalog and its
// tool names stay unchanged. Cache lowercase fields once per list snapshot,
// invalidate when any server status revision changes (even same-size edits).
func (data *mcpListData) ensureSearchRevision(revision uint64) {
	if data.searchRevision != revision {
		data.searchRevision = revision
		data.searchText = nil
	}
}

func (data *mcpListData) matches(name string, status map[string]any, query string) bool {
	if query == "" {
		return true
	}
	haystack, ok := data.searchText[name]
	if !ok {
		entry := data.doc.Servers[name]
		haystack = mcpSearchText(name, entry, status)
		if data.searchText == nil {
			data.searchText = make(map[string]string, len(data.names))
		}
		data.searchText[name] = haystack
	}
	return strings.Contains(haystack, query)
}

func (a *desktop) mcpPageActions() {
	pageAction(locales.Text("导入"), "download").Disabled(a.mcpF.blocked).OnClick(a.importMCP)
	a.viewRegion("mcp-content", func() {
		pageAction(locales.Text("导出"), "upload").Disabled(a.mcpF.blocked).OnClick(a.exportMCP)
	})
	pageAction(locales.Text("刷新"), "refresh").Disabled(a.mcpF.blocked).OnClick(func() { a.refreshMCPAll(true) })
	a.linkMenu("mcp-market", [][2]string{{locales.Text("魔搭 ModelScope"), "https://modelscope.cn/mcp"}, {locales.Text("火山引擎 Volcengine"), "https://www.volcengine.com/mcp"}, {"Glama", "https://glama.ai/mcp/servers"}, {"PulseMCP", "https://www.pulsemcp.com"}})
	addEntryButton().Disabled(a.mcpF.blocked).OnClick(func() { a.openMCPEditor("") })
}

func (a *desktop) mcpPageBody() {
	if a.mcpF.ToolOpen == nil {
		a.mcpF.ToolOpen = map[string]bool{}
	}
	uikit.FilterBar(uikit.FilterBarOptions{Search: a.mcpF.Search.signal(), SearchKey: "mcp-search", SearchLabel: locales.Text("搜索 MCP"), Placeholder: locales.Text("搜索 MCP")}, nil, nil)

	a.pageScroller(pagePane{}).Children(func() {
		ui.Column().Style(s.Gap(gapInline)).Children(func() { a.viewRegion("mcp-content", a.mcpServerList) })
	})
	a.mcpEditorDialog()
}

func (a *desktop) mcpServerList() {
	holder := ui.Column().Key("mcp-server-list").Style(s.Width(s.Fill), s.Gap(uikit.GapList))
	data := prepareMCPList(a.mcpText)
	holder.Children(func() { ui.DynamicOn(a.mcpF.Search.Get, func(string) { a.renderMCPServerList(&data) }) })
}

func (a *desktop) renderMCPServerList(data *mcpListData) {
	if data.err != nil {
		notice("error", locales.Text("读取 MCP 配置失败：")+data.err.Error(), a.secondaryInk())
		return
	}
	// Event handlers edit a shallow copy; the memoized source stays immutable.
	// The copy is made by the click itself: a frame that only repaints needs none,
	// and the whole server table would otherwise be cloned on every frame.
	var edit *mcpConfigDoc
	editDoc := func() *mcpConfigDoc {
		if edit == nil {
			edit = &mcpConfigDoc{Extra: data.doc.Extra, Servers: maps.Clone(data.doc.Servers)}
		}
		return edit
	}
	names := data.names
	query := strings.ToLower(strings.TrimSpace(a.mcpF.Search.Peek()))
	// The index is built once per replacement of the status list, so each row
	// reads its status by name instead of asking for the whole index again.
	statuses := a.mcpStatusIndex()
	data.ensureSearchRevision(a.mcpServersRev)
	shown := 0
	for _, name := range names {
		entry := data.doc.Servers[name]
		status := statuses[name]
		if !data.matches(name, status, query) {
			continue
		}
		shown++
		tools := list(status, "tools")
		rowCard("mcp-"+name, func() {
			toolOpen := ui.NewSignal(a.mcpF.ToolOpen[name])
			ui.Column().Key("mcp-body-" + name).Style(s.Width(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(gapInline)).Children(func() {
					uikit.ListItemHeader(uikit.ListHeaderOptions{Title: name, Leading: func() { statusDot(str(status, "status")) }, Metadata: func() {
						neutralChip(mcpTransportLabel(entry, status))
					}, Actions: func() {
						enabledCount := 0
						for _, item := range tools {
							if m, ok := item.(map[string]any); ok && !boolOf(m, "disabled") {
								enabledCount++
							}
						}
						if len(tools) > 0 {
							label := fmt.Sprintf(locales.Text("工具 %d/%d"), enabledCount, len(tools))
							btn := cardFlat(label)
							btn.OnClick(func() { toolOpen.Set(!toolOpen.Peek()); a.mcpF.ToolOpen[name] = toolOpen.Peek() })
						} else if count := int(num(status, "toolCount")); count > 0 {
							fieldNote(fmt.Sprintf(locales.Text("%d 个工具"), count), a.secondaryInk())
						}
						stateText := mcpStatusText(str(status, "status"))

						ui.Text(stateText).Style(s.FontSize(fsSmall), s.TextColor(toneColor(str(status, "status"), a.secondaryInk())))
						enabled := entry.Enabled == nil || *entry.Enabled

						uikit.Switch(&enabled, "").Key("mcp-enabled-" + name).Label(locales.Text("启用 ") + name).Disabled(a.mcpF.blocked).OnChange(func() {
							entry.Enabled = boolPtr(enabled)
							doc := editDoc()
							doc.Servers[name] = entry
							a.saveMCPDoc(doc)
						})
						cardFlat(locales.Text("编辑")).Disabled(a.mcpF.blocked).OnClick(func() { a.openMCPEditor(name) })
						cardDanger(locales.Text("删除")).Disabled(a.mcpF.blocked).OnClick(func() {
							a.confirmMCPDeletion(name)
						})
					}})
					if errText := str(status, "error"); errText != "" {
						inlineError("mcp-error-"+name, errText)
					}
				})
				// The checklist takes a provider so a document is cloned only on edit.
				checklist := func() {

					ui.Column().Style(s.Width(s.Fill)).Style(s.Padding(gapInline, 0, 0)).Children(func() {
						a.mcpToolChecklist(name, entry, editDoc, status)
					})
				}
				if len(tools) <= mcpAnimatedChecklistLimit {
					uikit.Reveal(toolOpen, checklist).Key("mcp-tools-reveal-" + name)
				} else {
					uikit.FadeReveal(toolOpen, checklist).Key("mcp-tools-fade-" + name)
				}
			})
		})
	}
	if shown == 0 {
		if len(names) == 0 {
			uikit.EmptyPanel(iconImage("mcp"), locales.Text("暂无 MCP 服务"), locales.Text("点击“添加”创建第一个服务。"), nil)
		} else {
			uikit.EmptyPanel(iconImage("search"), locales.Text("无匹配结果"), locales.Text("清空搜索框可查看全部结果。"), nil)
		}
	}
}

// Deleting a server removes its credentials and tool preferences. Reuse the
// native confirmation and keep the edit base captured at the click, so the
// existing merge transaction detects an edit during the confirmation.
func (a *desktop) confirmMCPDeletion(name string) {
	base := a.mcpText
	doc, err := parseMCPConfig(base)
	if err != nil {
		a.notifyError(locales.Text("读取 MCP 配置失败：") + err.Error())
		return
	}
	if _, exists := doc.Servers[name]; !exists {
		return
	}
	delete(doc.Servers, name)
	a.confirmAction(locales.Text("删除服务器"), "MCP · "+name, nil, func() {
		if a.mcpF.blocked() {
			a.notify(locales.Text("正在处理…"))
			return
		}
		a.saveMCPDoc(doc, mcpSaveOptions{baseRaw: base, onSuccess: func() { delete(a.mcpF.ToolOpen, name) }})
	})
}

func (a *desktop) setMCPServers(servers []map[string]any) {
	a.mcpServers = servers
	enabled := 0
	for _, server := range servers {
		enabled += int(num(server, "enabledToolCount"))
	}
	a.mcpSummary = fmt.Sprintf(locales.Text("%d 个工具"), enabled)
	a.mcpServersRev++
	a.touchUI("welcome-summary")
}

func (a *desktop) mcpPoolLabel() string {
	if a.mcpSummary == "" {
		return fmt.Sprintf(locales.Text("%d 个工具"), 0)
	}
	return a.mcpSummary
}

// mcpPoolChip shows the pool count and opens the list behind it: the same
// panel the welcome page displays, anchored to the count instead of a table
// cell so the number itself leads to the tools.
func (a *desktop) mcpPoolChip() {
	label := a.mcpPoolLabel()
	chip := accentChip(label).Key("mcp-pool-chip").Style(s.Cursor(s.CursorPointer)).Label(locales.Text("MCP 工具池") + " " + label)

	chip.OnClick(func() {
		a.mcpF.PoolOpen.Set(!a.mcpF.PoolOpen.Peek())
	})
	a.popoverPanel(chip, &a.mcpF.PoolOpen, 320, func() {
		ui.Text(locales.Text("MCP 工具池")).Style(s.FontSize(fsSection), s.FontWeight(s.Bold), s.Padding(gapInline, padCard))
		ui.ScrollView().Style(s.MaxHeight(320)).Children(func() {
			ui.Column().Style(s.Gap(2), s.Padding(4, 10)).Children(func() { a.mcpPoolTools() })
		})
	})
}

// mcpPoolTools lists the discovered tools grouped by server, marking the ones
// a server has switched off. It feeds the pool chip and the welcome panel;
// both read the same status list, so the rows are written once.
func (a *desktop) mcpPoolTools() {
	shown := false

	for _, server := range a.mcpServers {
		tools := list(server, "tools")
		if len(tools) == 0 {
			continue
		}
		shown = true
		enabled := 0
		for _, item := range tools {
			if m, ok := item.(map[string]any); ok && !boolOf(m, "disabled") {
				enabled++
			}
		}

		ui.Row().Style(s.Gap(gapTight), s.Align(s.Center)).Style(s.Padding(gapTight, 0, 0)).Children(func() {
			statusDot(str(server, "status"))
			uikit.TitleText(str(server, "name"), uikit.TitleSection)
			ui.Spacer()
			fieldNote(fmt.Sprintf(locales.Text("工具 %d/%d"), enabled, len(tools)), a.secondaryInk())
		})
		for _, item := range tools {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name := str(m, "name")
			disabled := boolOf(m, "disabled")
			if disabled {
				name += locales.Text("（已停用）")
			}
			row := ui.Row().Style(s.Padding(0, gapInline), s.Gap(gapTight), s.Align(s.Center))
			row.Children(func() {
				text := ui.Text(name).Style(s.FontSize(fsTiny), s.SingleLine(true))
				if disabled {

					text.Style(s.TextColor(a.secondaryInk()))
				}
			})
			uikit.Tooltip(row, str(m, "description"))
		}
	}
	if shown {
		return
	}
	if len(a.mcpServers) == 0 {
		fieldNote(locales.Text("无 MCP 服务"), a.secondaryInk())
		return
	}
	fieldNote(locales.Text("连接成功后这里会列出该服务发现的工具。"), a.secondaryInk())
}

// mcpStatusIndex maps a server name to its status map. It is rebuilt once per
// replacement of the status list instead of being walked once per row: the list
// page reads every visible row on every frame. A server without status is simply
// absent, and a missing map reads like an empty one through str and list.
func (a *desktop) mcpStatusIndex() map[string]map[string]any {
	return a.mcpStatusMemo.get(a.mcpServersRev, func(uint64) map[string]map[string]any {
		index := make(map[string]map[string]any, len(a.mcpServers))
		for _, server := range a.mcpServers {
			name := str(server, "name")
			if _, exists := index[name]; !exists {
				index[name] = server
			}
		}
		return index
	})
}

func mcpSearchText(name string, entry mcpServerEntry, status map[string]any) string {
	tools := list(status, "tools")
	fields := make([]string, 0, len(tools)+6)
	fields = append(fields, name, entry.Command, entry.URL, entry.Transport)
	for _, item := range tools {
		if m, ok := item.(map[string]any); ok {
			fields = append(fields, str(m, "name"))
		}
	}
	if len(fields) == 4 {
		fields = append(fields, "") // preserve the empty tool-name field
	}
	fields = append(fields, mcpTransportLabel(entry, status))
	return strings.ToLower(strings.Join(fields, " "))
}

func mcpTransportLabel(entry mcpServerEntry, status map[string]any) string {
	name := str(status, "transport")
	if name == "" {
		name = entry.transportName()
	}
	return mcpTransportLabelFor(name)
}

func (a *desktop) mcpToolChecklist(name string, entry mcpServerEntry, docOf func() *mcpConfigDoc, status map[string]any) {
	disabledTools := make(map[string]bool, len(entry.DisabledTools))
	for _, name := range entry.DisabledTools {
		disabledTools[name] = true
	}
	ui.Column().Key("mcp-tools-"+name).Style(s.Width(s.Fill), s.Padding(8, 10), s.Gap(2), s.Background(s.Palette.Background), s.Radius(radiusSmall)).Children(func() {
		fieldNote(locales.Text("勾选的工具注入模型上下文，取消勾选即停用；对端新增工具默认启用；下一会话生效，不触发重连。"), a.secondaryInk())

		for _, item := range list(status, "tools") {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			toolName := str(m, "name")
			enabled := !disabledTools[toolName]
			enabledPtr := &enabled
			ui.Row().Style(s.Gap(gapField), s.Align(s.Center)).Children(func() {

				uikit.Checkbox(enabledPtr, toolName).Key("mcp-tool-" + name + "-" + toolName).Disabled(a.mcpF.blocked).OnChange(func() {
					doc := docOf()
					entry = doc.Servers[name]
					set := map[string]bool{}
					for _, t := range entry.DisabledTools {
						set[t] = true
					}
					if *enabledPtr {
						delete(set, toolName)
					} else {
						set[toolName] = true
					}
					entry.DisabledTools = nil
					for t := range set {
						entry.DisabledTools = append(entry.DisabledTools, t)
					}
					sort.Strings(entry.DisabledTools)
					doc.Servers[name] = entry
					a.saveMCPDoc(doc)
				})

				uikit.EllipsisText(str(m, "description"), uikit.EllipsisOptions{Size: fsTiny, Ink: []s.Color{a.secondaryInk()}})
			})
		}
		if len(list(status, "tools")) == 0 {
			fieldNote(locales.Text("连接成功后这里会列出该服务发现的工具。"), a.secondaryInk())
		}
	})
}

func (a *desktop) openMCPEditor(name string) {
	doc, err := parseMCPConfig(a.mcpText)
	if err != nil {
		a.notifyError(locales.Text("读取 MCP 配置失败：") + err.Error())
		return
	}
	defer a.mcpF.EditorOpen.Set(true)
	a.mcpF.Editing = name
	if name != "" {
		entry := doc.Servers[name]
		a.mcpF.Name = name
		a.mcpF.Transport = entry.transportName()
		if a.mcpF.Transport == "" {
			a.mcpF.Transport = "stdio"
		}
		a.mcpF.Command = entry.Command
		a.mcpF.Args = formatArgs(entry.Args)
		a.mcpF.Env = formatPairs(entry.Env)
		a.mcpF.URL = entry.URL
		a.mcpF.Headers = formatPairs(entry.Headers)
		return
	}
	a.mcpF.Name = ""
	a.mcpF.Transport = "stdio"
	a.mcpF.Command = ""
	a.mcpF.Args = ""
	a.mcpF.Env = ""
	a.mcpF.URL = ""
	a.mcpF.Headers = ""
}

func formatPairs(values map[string]string) string {
	if len(values) == 0 {
		return ""
	}
	raw, _ := json.MarshalIndent(values, "", "  ")
	return string(raw)
}

func (a *desktop) mcpEditorDialog() {
	a.formSurface(&a.mcpF.EditorOpen, widthModal, func(panel ui.Element, close func()) {
		title := locales.Text("添加 MCP 服务")
		if a.mcpF.Editing != "" {
			title = locales.Text("编辑 MCP 服务")
		}
		height := float32(550)
		if a.mcpTransport() != mcpTransportStdio {
			height = 430
		}
		transport := ui.NewSignal(a.mcpTransport())
		formPanel(panel, height, title, "", close, func() {
			uikit.FormGrid("mcp-header-fields", func() {
				fieldRowRequired("mcp-name", locales.Text("服务名称"), &a.mcpF.Name)
				uikit.FieldGroup(locales.Text("传输方式"), func() {
					current := a.mcpTransport()
					transports := []uikit.Option{
						{Value: mcpTransportStdio, Label: mcpTransportLabelFor(mcpTransportStdio)},
						{Value: mcpTransportSSE, Label: mcpTransportLabelFor(mcpTransportSSE)},
						{Value: mcpTransportHTTP, Label: mcpTransportLabelFor(mcpTransportHTTP)},
					}

					uikit.SelectField(&current, transports, a.secondaryInk()).Key("mcp-transport").Label(locales.Text("传输方式")).Style(s.Width(s.Fill)).OnChange(func() {
						a.mcpF.Transport = current
						transport.Set(current)
					})
				})
			})
			ui.DynamicOn(transport.Get, func(kind string) {
				if kind == mcpTransportStdio {
					fieldRowRequired("mcp-command", locales.Text("命令"), &a.mcpF.Command)
					fieldLabel(locales.Text("参数"))
					textArea("mcp-args", locales.Text("参数"), `["-y", "@playwright/mcp"]`, &a.mcpF.Args, 90).Style(s.Width(s.Fill))
					fieldNote(locales.Text("填写 JSON 字符串数组，保留参数中的空格和逗号；无参数可留空。"), a.secondaryInk())
					fieldLabel(locales.Text("环境变量"))
					textArea("mcp-env", locales.Text("环境变量"), `{"API_KEY": "your-api-key"}`, &a.mcpF.Env, 70)
					fieldNote(locales.Text("JSON 对象，也支持每行 KEY=value。"), a.secondaryInk())
				} else {
					fieldRowRequired("mcp-url", "URL", &a.mcpF.URL)
					fieldNote(locales.Text("例如 http://127.0.0.1:9121/mcp（SSE 通常为 /sse）。"), a.secondaryInk())
					fieldLabel(locales.Text("请求头"))
					textArea("mcp-headers", locales.Text("请求头"), `{"Authorization": "Bearer your-token"}`, &a.mcpF.Headers, 70)
					fieldNote(locales.Text("JSON 对象，也支持每行 Key:Value。"), a.secondaryInk())
				}
			})
		}, func() {
			flat(locales.Text("取消")).OnClick(func() { a.mcpF.EditorOpen.Set(false) })
			busyButtonWhen(locales.Text("保存"), btnPrimary, a.mcpF.Busy.Get, a.mcpF.ImportBusy.Get).OnClick(a.saveMCPEditor)
		})
	})
}

func (a *desktop) saveMCPEditor() {
	name := strings.TrimSpace(a.mcpF.Name)
	if name == "" {
		a.notify(locales.Text("请填写服务名称"))
		return
	}
	doc, err := parseMCPConfig(a.mcpText)
	if err != nil {
		a.notifyError(locales.Text("读取 MCP 配置失败：") + err.Error())
		return
	}
	if _, exists := doc.Servers[name]; exists && a.mcpF.Editing != name {
		a.notifyError(locales.Text("已存在同名 MCP 服务，请使用其他名称"))
		return
	}
	entry := doc.Servers[name]
	if a.mcpF.Editing != "" && a.mcpF.Editing != name {
		entry = doc.Servers[a.mcpF.Editing]
		delete(doc.Servers, a.mcpF.Editing)
	}
	transport := a.mcpTransport()
	// A stdio server without a command and a remote server without an address both
	// save fine and only fail on the next connect, where the error no longer points
	// at the field. Reject them here instead.
	if transport == mcpTransportStdio {
		if strings.TrimSpace(a.mcpF.Command) == "" {
			a.notify(locales.Text("请填写启动命令"))
			return
		}
	} else if !mcpURLValid(a.mcpF.URL) {
		a.notify(locales.Text("请填写有效的 MCP 地址（http:// 或 https://）"))
		return
	}
	if transport == mcpTransportHTTP {
		transport = "http" // the spelling other MCP clients write
	}
	entry.Transport = transport
	if transport == "stdio" {
		args, err := parseMCPArgs(a.mcpF.Args)
		if err != nil {
			a.notifyError(locales.Text("参数必须是 JSON 字符串数组：") + err.Error())
			return
		}
		entry.Command = strings.TrimSpace(a.mcpF.Command)
		entry.Args = args
		entry.Env, err = parsePairs(a.mcpF.Env, "=")
		if err != nil {
			a.notifyError(locales.Text("环境变量必须是 JSON 字符串对象：") + err.Error())
			return
		}
		entry.URL = ""
		entry.Headers = nil
	} else {
		entry.URL = strings.TrimSpace(a.mcpF.URL)
		entry.Headers, err = parsePairs(a.mcpF.Headers, ":")
		if err != nil {
			a.notifyError(locales.Text("请求头必须是 JSON 字符串对象：") + err.Error())
			return
		}
		entry.Command = ""
		entry.Args = nil
		entry.Env = nil
	}
	doc.Servers[name] = entry
	a.saveMCPDoc(doc, mcpSaveOptions{onSuccess: func() { a.mcpF.EditorOpen.Set(false) }})
}

// mcpURLValid reports whether the editor's address is one the remote transports can
// dial: SSE and Streamable HTTP both speak http(s) and need a host.
func mcpURLValid(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func formatArgs(args []string) string {
	if len(args) == 0 {
		return ""
	}
	data, _ := json.MarshalIndent(args, "", "  ")
	return string(data)
}

func parseMCPArgs(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var values []any
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		return nil, err
	}
	if values == nil {
		return nil, fmt.Errorf("expected a JSON string array")
	}
	args := make([]string, len(values))
	for i, value := range values {
		text, ok := value.(string)
		if !ok {
			return nil, fmt.Errorf("argument %d must be a string", i+1)
		}
		args[i] = text
	}
	return args, nil
}

func parsePairs(raw, sep string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	out := map[string]string{}
	if strings.HasPrefix(raw, "{") {
		// Decoding directly into strings would silently turn JSON null into "".
		var pairs map[string]*string
		if err := json.Unmarshal([]byte(raw), &pairs); err != nil {
			return nil, err
		}
		for name, value := range pairs {
			if value == nil {
				return nil, fmt.Errorf("value for %q must be a string", name)
			}
			out[name] = *value
		}
		return out, nil
	}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.Contains(line, sep) {
			continue
		}
		kv := strings.SplitN(line, sep, 2)
		out[strings.TrimSpace(kv[0])] = strings.TrimSpace(kv[1])
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func (a *desktop) saveMCPDoc(doc *mcpConfigDoc, options ...mcpSaveOptions) {
	if a.mcpF.Busy.Peek() || a.mcpF.ImportBusy.Peek() || a.core == nil || a.win == nil {
		return
	}
	opt := mcpSaveOptions{baseRaw: a.mcpText}
	if len(options) > 0 {
		opt = options[0]
		if opt.baseRaw == "" && !opt.replaceAll {
			opt.baseRaw = a.mcpText
		}
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		a.notifyError(err.Error())
		return
	}
	raw := string(data)
	a.mcpF.Busy.Set(true)
	a.mcpF.Revision++
	revision := a.mcpF.Revision
	go func() {
		var saved string
		var err error
		if opt.replaceAll {
			err = a.core.SaveMcpConfigIfUnchanged(opt.baseRaw, raw)
		} else {
			saved, err = a.core.MergeMcpConfig(opt.baseRaw, raw)
		}
		if err == nil {
			err = a.core.ReconcileMcpServers()
		}
		var servers []map[string]any
		var names []string
		if err == nil {
			if saved == "" || opt.replaceAll {
				saved, _ = a.core.GetMcpConfig()
			}
			servers = a.core.GetMcpServers()
			if d, e := parseMCPConfig(saved); e == nil {
				for name := range d.Servers {
					names = append(names, name)
				}
				sort.Strings(names)
			}
		}
		a.updateRegions([]string{"mcp-content"}, func() {
			if revision != a.mcpF.Revision {
				return
			}
			a.mcpF.Busy.Set(false)
			if err != nil {
				a.notifyError(locales.Text("保存 MCP 配置失败：") + err.Error())
				a.refreshMCPAll()
				return
			}
			a.mcpText = saved
			a.mcpServerNames = names
			a.setMCPServers(servers)
			a.refreshMCPInventory()
			if opt.onSuccess != nil {
				opt.onSuccess()
			}
			a.notifySuccess(locales.Text("MCP 配置已保存"))
		})
	}()
}

func (a *desktop) refreshMCPAll(manual ...bool) {
	if a.mcpF.Busy.Peek() || a.mcpF.ImportBusy.Peek() {
		return
	}
	a.mcpF.Revision++
	revision := a.mcpF.Revision
	go func() {
		raw, err := a.core.GetMcpConfig()
		var servers []map[string]any
		var names []string
		if err == nil {
			servers = a.core.GetMcpServers()
			if doc, e := parseMCPConfig(raw); e == nil {
				for name := range doc.Servers {
					names = append(names, name)
				}
				sort.Strings(names)
			}
		}
		a.updateRegions([]string{"mcp-content"}, func() {
			// ImportBusy 不在这里拦截：导入文件对话框打开期间不会有写盘在飞，
			// 而在飞的这次读取若被丢掉，页面会一直停在“没有服务”的空状态。
			if revision != a.mcpF.Revision || a.mcpF.Busy.Peek() {
				return
			}
			if err != nil {
				a.notifyError(locales.Text("读取 MCP 配置失败：") + err.Error())
				return
			}
			a.mcpText = raw
			a.setMCPServers(servers)
			a.mcpServerNames = names
			a.refreshMCPInventory()
			if len(manual) > 0 && manual[0] {
				a.notifySuccess(locales.Text("MCP 列表已刷新"))
			}
		})
	}()
}

func (a *desktop) refreshMCPInventory() {
	if a.core == nil || a.win == nil {
		return
	}
	a.mcpF.ToolRevision++
	revision := a.mcpF.ToolRevision
	go func() {
		tools := a.core.ListBuiltinTools()
		a.updateRegions([]string{"mcp-content", "settings-builtin-master", "settings-builtin-grid"}, func() {
			if a.closing || revision != a.mcpF.ToolRevision {
				return
			}
			a.toolInventory = tools
			a.builtinToolCount = enabledBuiltinToolCount(tools)
			a.touchUI("welcome-summary")
		})
	}()
}

func (f *mcpForm) blocked() bool {
	return f.Busy.Get() || f.ImportBusy.Get()
}

func readMCPImport(core *backend.App) (doc *mcpConfigDoc, baseRaw, problem string) {
	// Use the backend's baseline, not an absent or stale page cache.
	baseRaw, err := core.GetMcpConfig()
	if err != nil {
		return nil, "", locales.Text("读取 MCP 配置失败：") + err.Error()
	}
	path, err := core.SelectJSONFile(locales.Text("导入 MCP 配置"))
	if err != nil {
		return nil, "", err.Error()
	}
	if path == "" {
		return nil, "", ""
	}
	data, err := core.ReadLocalTextFile(path)
	if err != nil {
		return nil, "", err.Error()
	}
	if err := backend.ValidateMcpImport(data); err != nil {
		return nil, "", locales.Text("无法导入：MCP 配置不是有效的 JSON") + " (" + err.Error() + ")"
	}
	doc, err = parseMCPConfig(data)
	if err != nil {
		return nil, "", locales.Text("无法导入：MCP 配置不是有效的 JSON")
	}
	return doc, baseRaw, ""
}

func (a *desktop) importMCP() {
	if a.mcpF.Busy.Peek() || a.mcpF.ImportBusy.Peek() || a.core == nil || a.win == nil {
		return
	}
	a.mcpF.ImportBusy.Set(true)
	go func() {
		doc, baseRaw, problem := readMCPImport(a.core)
		a.win.Update(func() { a.finishMCPImport(doc, baseRaw, problem) })
	}()
}

func (a *desktop) finishMCPImport(doc *mcpConfigDoc, baseRaw, problem string) {
	a.mcpF.ImportBusy.Set(false)
	if a.closing {
		return
	}
	if problem != "" {
		a.notifyError(problem)
	} else if doc != nil {
		a.saveMCPDoc(doc, mcpSaveOptions{replaceAll: true, baseRaw: baseRaw})
	}
}

func (a *desktop) exportMCP() {
	name := "ally-mcp-" + nowDate() + ".json"
	a.job(func() error {
		raw, err := a.core.GetMcpConfig()
		if err != nil {
			return err
		}
		path, err := a.core.ExportTextFile(name, raw, "JSON", "*.json")
		if err == nil && path != "" {
			a.win.Update(func() { a.notify(locales.Text("已导出：") + path) })
		}
		return err
	})
}

func nowDate() string {
	return time.Now().Format("2006-01-02")
}
