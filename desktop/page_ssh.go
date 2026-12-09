// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	backend "ally-dev/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// sshUngrouped 是界面用的未分组标签，直接取后端常量：两边各写一份“未分组”正是
// 未分组被列成两个标签的来由——后端把空分组存成这个字面量，界面又无条件补一次。
const sshUngrouped = backend.SSHUngroupedGroup

func (a *desktop) sshPageBody() {
	if a.sshF.TestBusy == nil {
		a.sshF.TestBusy = map[string]bool{}
	}
	ui.Row().Key("ssh-supported-platforms").Style(s.Gap(gapInline), s.Align(s.Center), s.Wrap(true)).Children(func() {
		ui.Text(locales.Text("支持的远端系统")).Style(s.FontSize(fsSmall), s.FontWeight(s.Bold))
		accentChip("Linux")
		accentChip("macOS")
		accentChip("Windows")
	})
	ui.Row().Style(s.Gap(gapField), s.Align(s.Center), s.Wrap(true)).Children(func() {

		uikit.Input(&a.sshF.Search).Placeholder(locales.Text("搜索")).Key("ssh-search").Label(locales.Text("搜索 SSH 服务器")).Style(s.Width(200)).
			OnChange(func() { a.touchUI("ssh-results") })
		ui.Spacer()
		flat(locales.Text("导入")).OnClick(func() { a.importSSH() })
		flat(locales.Text("导出")).Disabled(len(a.sshServers) == 0).OnClick(a.openSSHExport)
		flat(locales.Text("刷新")).OnClick(func() { a.refreshSSH(true) })
		primary(locales.Text("添加")).OnClick(func() { a.openSSHEditor("", "") })
	})
	a.sshExportDialog(a.exportText)
	groups := a.sshGroups(true)
	if len(a.sshServers) == 0 {
		emptyState(locales.Text("暂无配置的 SSH 服务器"), locales.Text("点击“添加”录入第一台服务器。"), a.secondaryInk())
		a.sshEditorDialog()
		return
	}
	group := ""
	if len(groups) > 0 {
		group = groups[0]
	}
	if len(groups) > 1 {
		index := 0
		for i, g := range groups {
			if g == a.sshF.GroupName {
				index = i
			}
		}
		if index >= len(groups) {
			index = 0
		}
		a.scrollTabs("ssh-groups", &index, func() {
			a.sshF.Group = index
			a.sshF.GroupName = groups[index]
			a.touchUI("ssh")
		}, sshGroupLabels(groups)...)
		a.sshF.GroupName = groups[index]
		a.sshF.Group = index
		group = groups[index]
	}
	a.pageScroller(pagePane{section: group}).Children(func() {
		ui.Column().Style(s.Gap(gapInline)).Children(func() {
			a.viewRegion("ssh-results", func() { a.sshResults(groups) })
		})
	})
	a.sshEditorDialog()
}

func (a *desktop) sshResults(groups []string) {
	active := sshUngrouped
	if a.sshF.GroupName != "" {
		active = a.sshF.GroupName
	}
	query := strings.ToLower(strings.TrimSpace(a.sshF.Search))
	shown := 0

	for _, node := range a.sshServers {
		if len(groups) > 1 && sshGroupName(node.Group) != active {
			continue
		}
		if query != "" {
			haystack := strings.ToLower(node.Alias + " " + node.Host + " " + node.Username + " " + node.Description + " " + node.Group)
			if !strings.Contains(haystack, query) {
				continue
			}
		}
		shown++
		node := node
		rowCard("ssh-"+node.ID, func() {
			ui.Row().Style(s.Gap(gapField), s.Align(s.Center), s.Wrap(true)).Children(func() {
				uikit.Tooltip(ui.Text(node.Host).Style(s.Font(monoFamily), s.FontSize(fsBody), s.FontWeight(s.Bold)), fmt.Sprintf("%s@%s:%d", node.Username, node.Host, node.Port))
				if node.RiskLevel != "" {
					sshRiskBadge(node.RiskLevel)
				}
				neutralChip(node.Username)
				neutralChip(fmt.Sprintf(":%d", node.Port))
				if node.Alias != "" {
					neutralChip(node.Alias)
				}
				if node.Status == "pending_approval" {
					statusBadge(locales.Text("待审批"), "warn")
				}
				ui.Spacer()
				cardFlatBusy(locales.Text("测试"), a.sshF.TestBusy[node.ID]).OnClick(func() { a.testSSHNode(node) })
				cardFlat(locales.Text("复制")).OnClick(func() { a.openSSHClone(node) })
				cardFlat(locales.Text("编辑")).OnClick(func() { a.openSSHEditor(node.ID, node.Group) })
				cardDanger(locales.Text("删除")).OnClick(func() {
					a.confirmAction(locales.Text("删除服务器"), node.Alias, func() error { return a.core.DeleteSSHServer(node.ID) }, func() { a.refreshSSH() })
				})
			})
			if node.Description != "" {

				uikit.Tooltip(ui.Text(node.Description).Style(s.FontSize(fsSmall), s.TextColor(a.secondaryInk()), s.SingleLine(true)), node.Description)
			}
		})
	}
	if shown == 0 {
		// shown counts search hits, so it cannot say whether the group holds
		// any server: an empty 未分组 tab used to report a search that never ran.
		if query != "" {
			emptyState(locales.Text("无匹配结果"), "", a.secondaryInk())
		} else {
			emptyState(locales.Text("这个分组还没有服务器"), locales.Text("在“添加”里把服务器归到这个分组。"), a.secondaryInk())
		}
	}
}

func (a *desktop) sshGroups(includeEmptyUngrouped bool) []string {
	seen := map[string]bool{}
	groups := make([]string, 0, len(a.sshServers)+1)
	for _, node := range a.sshServers {
		group := sshGroupName(node.Group)
		if group != sshUngrouped && !seen[group] {
			groups = append(groups, group)
		}
		seen[group] = true
	}
	sort.Strings(groups)
	// The editor and tabs offer 未分组 even when empty; export only lists groups with nodes.
	if includeEmptyUngrouped || seen[sshUngrouped] {
		groups = append(groups, sshUngrouped)
	}
	return groups
}

func sshGroupName(group string) string {
	if group = strings.TrimSpace(group); group == "" {
		return sshUngrouped
	}
	return group
}

func sshGroupInput(group string) string {
	if sshGroupName(group) == sshUngrouped {
		return locales.Text(sshUngrouped)
	}
	return group
}

func sshGroupLabels(groups []string) []string {
	labels := append([]string(nil), groups...)
	for i, group := range groups {
		if group == sshUngrouped {
			labels[i] = locales.Text(sshUngrouped)
		}
	}
	return labels
}

func sshPortInput(port int) float64 {
	if port < 1 || port > 65535 {
		return 22
	}
	return float64(port)
}

func (a *desktop) openSSHEditor(id, group string) {
	a.sshF.EditorTestSeq++
	a.sshF.EditorTestBusy = false
	a.setSurface(&a.sshF.EditorOpen, true)
	a.touchUI("ssh")
	a.sshF.CloneMode = false
	a.sshF.CloneSource = ""
	a.sshF.EditingID = id
	a.sshF.GroupInput = sshGroupInput(group)
	a.sshF.Port = 22
	if id != "" {
		for _, node := range a.sshServers {
			if node.ID == id {
				a.sshF.Draft = node
				a.sshF.GroupInput = sshGroupInput(node.Group)
				a.sshF.Port = sshPortInput(node.Port)
				a.sshF.OrgGroup = node.Group
				return
			}
		}
	}
	a.sshF.Draft = backend.SSHServerNode{Port: 22, AuthType: "password", RiskLevel: "low", CreatedBy: "user", Status: "approved", Group: group}
}

func (a *desktop) openSSHClone(source backend.SSHServerNode) {
	a.sshF.EditorTestSeq++
	a.sshF.EditorTestBusy = false
	clone := source
	clone.ID = ""
	clone.Alias = nextSSHCloneAlias(source.Alias, a.sshServers)
	clone.CreatedAtMS = 0
	clone.UpdatedAtMS = 0
	a.setSurface(&a.sshF.EditorOpen, true)
	a.touchUI("ssh")
	a.sshF.CloneMode = true
	a.sshF.CloneSource = source.Alias
	a.sshF.EditingID = ""
	a.sshF.OrgGroup = source.Group
	a.sshF.Draft = clone
	a.sshF.GroupInput = sshGroupInput(clone.Group)
	a.sshF.Port = sshPortInput(clone.Port)
}

func nextSSHCloneAlias(base string, servers []backend.SSHServerNode) string {
	stem := strings.TrimSpace(base)
	if stem == "" {
		stem = "node"
	}
	stem += "-copy"
	taken := make(map[string]bool, len(servers))
	for _, server := range servers {
		taken[strings.ToLower(strings.TrimSpace(server.Alias))] = true
	}
	if !taken[strings.ToLower(stem)] {
		return stem
	}
	for i := 2; i <= len(servers)+2; i++ {
		candidate := fmt.Sprintf("%s-%d", stem, i)
		if !taken[strings.ToLower(candidate)] {
			return candidate
		}
	}
	return stem + "-copy"
}

func (a *desktop) sshEditorDialog() {
	if !a.sshF.EditorOpen {
		return
	}
	d := &a.sshF.Draft
	auth := ui.NewSignal(d.AuthType)
	title := locales.Text("添加 SSH 服务器")
	if a.sshF.CloneMode {
		title = locales.Text("复制 SSH 服务器")
	} else if a.sshF.EditingID != "" {
		title = locales.Text("编辑 SSH 服务器")
	}
	height := float32(600)
	if d.AuthType == "password" {
		height = 650
	} else if d.AuthType == "key" {
		height = 700
	}
	a.formDialog(&a.sshF.EditorOpen, 560, height, title, "", func() {
		fieldRowRequired("ssh-alias", locales.Text("昵称"), &d.Alias)
		if a.sshF.CloneMode {
			source := a.sshF.CloneSource
			if source == "" {
				source = locales.Text("原服务器配置")
			}
			fieldNote(locales.Text("从「")+source+locales.Text("」复制；保存后会创建新的服务器配置。"), a.secondaryInk())
		}
		fieldLabel(locales.Text("分组"))

		uikit.ComboboxField(a.sshF.GroupInput, sshGroupLabels(a.sshGroups(true)), locales.Text("分组"), locales.Text("选择或输入分组"), func(value string) { a.sshF.GroupInput = value }, a.secondaryInk()).Key("ssh-group").Style(s.Width(s.Fill))
		ui.Row().Style(s.Gap(gapSection), s.Align(s.Start)).Children(func() {
			ui.Column().Style(s.Grow(2), s.Basis(0)).Children(func() { fieldRowRequired("ssh-host", locales.Text("主机"), &d.Host) })
			ui.Column().Style(s.Grow(1), s.Basis(0), s.Gap(gapTight)).Children(func() {
				fieldLabel(locales.Text("端口"))
				uikit.NumberInput("ssh-port", locales.Text("端口"), &a.sshF.Port, 1, 65535, 1)
			})
		})
		ui.Row().Style(s.Gap(gapSection), s.Align(s.Start)).Children(func() {
			ui.Column().Style(s.Grow(1), s.Basis(0)).Children(func() { fieldRowRequired("ssh-user", locales.Text("用户名"), &d.Username) })
			ui.Column().Style(s.Grow(1), s.Basis(0), s.Gap(gapTight)).Children(func() {
				fieldLabel(locales.Text("认证方式"))
				authOptions := []uikit.Option{
					{Value: "agent", Label: locales.Text("本机免密")},
					{Value: "key", Label: locales.Text("私钥文件")},
					{Value: "password", Label: locales.Text("密码")},
				}
				uikit.SelectField(&d.AuthType, authOptions, a.secondaryInk()).Key("ssh-auth").Label(locales.Text("认证方式")).Style(s.Width(s.Fill)).OnChange(func() {
					d.Password = ""
					d.KeyPath = ""
					auth.Set(d.AuthType)
				})
			})
		})

		ui.DynamicOn(auth.Get, func(kind string) {
			switch kind {
			case "agent":
				fieldNote(locales.Text("使用本机默认私钥或 SSH Agent；不读取 ~/.ssh/config。"), a.secondaryInk())
			case "key":
				ui.Column().Key("field-ssh-key").Style(s.Gap(gapTight), s.JustifySelf(s.Stretch), s.AlignSelf(s.Stretch), s.MinWidth(0), s.NoShrink(true)).Children(func() {
					label := uikit.FieldLabelRequired(locales.Text("私钥路径"))
					ui.Row().Style(s.Gap(gapField), s.Align(s.Center)).Children(func() {
						uikit.Input(&d.KeyPath).Placeholder(fieldExample("ssh-key", locales.Text("私钥路径"))).Style(s.Width(s.Fill)).Style(s.MinWidth(0)).Style(s.FontSize(fsBody)).LabelledBy(label)
						flat(locales.Text("选择文件")).Style(s.NoShrink(true)).OnClick(func() {
							go func() {
								p, err := a.core.SelectPrivateKeyFile()
								if err != nil {
									a.fail(err)
									return
								}
								if p != "" {
									a.updateRegions([]string{"ssh", "ssh-auth"}, func() { d.KeyPath = p })
								}
							}()
						})
					})
				})
				fieldRow("ssh-passphrase", locales.Text("私钥口令（可选）"), &d.Password, true)
				fieldNote(locales.Text("明文保存在本机配置目录，请勿共享该文件。"), a.secondaryInk())
			case "password":
				fieldRowRequiredPassword("ssh-password", locales.Text("密码"), &d.Password)
				fieldNote(locales.Text("明文保存在本机配置目录，请勿共享该文件。"), a.secondaryInk())
			}
		})
		fieldLabelRequired(locales.Text("用途描述"))
		textArea("ssh-desc", locales.Text("用途描述"), locales.Text("例如：测试环境 Redis 节点，负责商品缓存"), &d.Description, 60)
		fieldLabel(locales.Text("风险等级"))
		risk := 0
		if d.RiskLevel == "high" {
			risk = 1
		}
		ui.Row().Style(s.Gap(gapField)).Children(func() {
			for n, title := range []string{locales.Text("常规"), locales.Text("生产（高危保护）")} {
				n := n
				tone := s.Palette.Success
				if n == 1 {
					tone = s.Palette.Danger
				}
				choiceButton(fmt.Sprintf("ssh-risk-%d", n), title, risk == n, tone).
					OnClick(func() { d.RiskLevel = []string{"low", "high"}[n] })
			}
		})
	}, func() {
		flatBusy(locales.Text("测试"), a.sshF.EditorTestBusy, a.sshF.EditorTestBusy || a.sshF.Busy).OnClick(a.testSSHForm)
		flat(locales.Text("取消")).OnClick(func() {
			a.setSurface(&a.sshF.EditorOpen, false)
			a.touchUI("ssh")
			a.sshF.CloneMode = false
			a.sshF.CloneSource = ""
		})
		primaryBusy(locales.Text("保存"), a.sshF.Busy, a.sshF.Busy).OnClick(func() { a.saveSSHNode() })
	}, func() {
		a.sshF.CloneMode = false
		a.sshF.CloneSource = ""
	})
}

func (a *desktop) saveSSHNode() {
	d := a.sshF.Draft
	d.Alias = strings.TrimSpace(d.Alias)
	d.Host = strings.TrimSpace(d.Host)
	d.Username = strings.TrimSpace(d.Username)
	d.Description = strings.TrimSpace(d.Description)
	d.Group = strings.TrimSpace(a.sshF.GroupInput)
	if d.Group == sshUngrouped || d.Group == locales.Text(sshUngrouped) {
		d.Group = ""
	}
	if d.Alias == "" {
		a.notify(locales.Text("昵称必填"))
		return
	}
	for _, node := range a.sshServers {
		if !strings.EqualFold(node.Alias, d.Alias) {
			continue
		}
		if node.ID != a.sshF.EditingID {
			a.notify(locales.Text("该昵称已被其他服务器使用"))
			return
		}
	}
	if d.Host == "" {
		a.notify(locales.Text("主机必填"))
		return
	}
	if d.Username == "" {
		a.notify(locales.Text("用户名必填"))
		return
	}
	if d.Description == "" {
		a.notify(locales.Text("用途描述必填"))
		return
	}
	if d.AuthType == "password" && d.Password == "" {
		a.notify(locales.Text("请填写密码，或改用其它认证方式"))
		return
	}
	if d.AuthType == "key" && d.KeyPath == "" {
		a.notify(locales.Text("请填写私钥路径"))
		return
	}
	port := a.sshF.Port
	if math.IsNaN(port) || math.IsInf(port, 0) || port < 1 || port > 65535 || port != math.Trunc(port) {
		a.notify(locales.Text("端口必须是 1 至 65535 的整数"))
		return
	}
	d.Port = int(port)
	if d.RiskLevel == "" {
		d.RiskLevel = "low"
	}
	a.sshF.Busy = true
	go func() {
		err := a.core.SaveSSHServer(d)
		servers := a.core.ListAllSSHServers()
		a.updateRegions([]string{"ssh", "ssh-auth"}, func() {
			a.sshF.Busy = false
			if err != nil {
				a.notifyError(err.Error())
				return
			}
			a.setSurface(&a.sshF.EditorOpen, false)
			a.touchUI("ssh")
			a.sshF.CloneMode = false
			a.sshF.CloneSource = ""
			a.sshServers = servers
			a.notifySuccess(locales.Text("服务器配置已保存"))
		})
	}()
}

func (a *desktop) testSSHNode(node backend.SSHServerNode) {
	a.sshF.TestBusy[node.ID] = true
	go func() {
		result := a.core.TestSSHServer(node)
		a.updateRegions([]string{"ssh", "ssh-auth"}, func() {
			delete(a.sshF.TestBusy, node.ID)
			a.notifySSHTestResult(result)
		})
	}()
}

func (a *desktop) testSSHForm() {
	node, ok := sshTestDraft(a.sshF.Draft, a.sshF.Port)
	if !ok {
		a.notifyError(locales.Text("端口必须是 1 至 65535 的整数"))
		return
	}
	seq := a.sshF.EditorTestSeq
	a.sshF.EditorTestBusy = true
	go func() {
		result := a.core.TestSSHServer(node)
		a.updateRegions([]string{"ssh", "ssh-auth"}, func() {
			if a.sshF.EditorTestSeq != seq {
				return
			}
			a.sshF.EditorTestBusy = false
			if a.sshF.EditorOpen {
				a.notifySSHTestResult(result)
			}
		})
	}()
}

func sshTestDraft(node backend.SSHServerNode, port float64) (backend.SSHServerNode, bool) {
	if math.IsNaN(port) || math.IsInf(port, 0) || port < 1 || port > 65535 || port != math.Trunc(port) {
		return backend.SSHServerNode{}, false
	}
	// An empty host must be validated as entered, rather than looking up the
	// saved node by ID in TestSSHServer.
	node.ID = ""
	node.Port = int(port)
	return node, true
}

func (a *desktop) notifySSHTestResult(result backend.SSHTestResult) {
	if result.OK {
		note := locales.Text("SSH 连通性测试通过")
		if dur := fmtDur(result.DurationMS); dur != "" {
			note += "（" + dur + "）"
		}
		a.notify(note)
	} else {
		a.notifyError(locales.Text("SSH 连通性测试失败：") + result.Error)
	}
}

func (a *desktop) importSSH() {
	go func() {
		path, err := a.core.SelectJSONFile(locales.Text("导入 SSH 配置"))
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
			Nodes []backend.SSHServerNode `json:"nodes"`
		}
		if err := json.Unmarshal([]byte(data), &payload); err != nil || len(payload.Nodes) == 0 {
			a.updateRegions([]string{"ssh", "ssh-auth"}, func() { a.notify(locales.Text("文件格式不正确，需要包含 nodes 数组的 JSON")) })
			return
		}
		added, updated, failures := importSSHNodes(a.core, payload.Nodes)
		servers := a.core.ListAllSSHServers()
		a.updateRegions([]string{"ssh", "ssh-auth"}, func() {
			a.sshServers = servers
			message := fmt.Sprintf(locales.Text("导入完成：新增 %d，更新 %d"), added, updated)
			if len(failures) > 0 {
				a.notifyError(message + fmt.Sprintf(locales.Text("，失败 %d："), len(failures)) + strings.Join(failures, "；"))
			} else {
				a.notifySuccess(message)
			}
		})
	}()
}

type sshImportStore interface {
	ListAllSSHServers() []backend.SSHServerNode
	SaveSSHServer(backend.SSHServerNode) error
}

func importSSHNodes(store sshImportStore, nodes []backend.SSHServerNode) (added, updated int, failures []string) {
	for _, node := range nodes {
		node = backend.NormalizeSSHImportNode(node)
		existing := false
		// IDs identify nodes on this installation, not in the exported file.
		node.ID = ""
		for _, current := range store.ListAllSSHServers() {
			if strings.EqualFold(current.Alias, node.Alias) {
				node.ID = current.ID
				existing = true
				break
			}
		}
		if err := store.SaveSSHServer(node); err != nil {
			failures = append(failures, fmt.Sprintf("%s：%v", node.Alias, err))
			continue
		}
		if existing {
			updated++
		} else {
			added++
		}
	}
	return
}

func (a *desktop) openSSHExport() {
	groups := a.sshGroups(false)
	if len(groups) == 0 {
		return
	}
	a.sshF.ExportGroups = make(map[string]*bool, len(groups))
	for _, group := range groups {
		checked := true
		a.sshF.ExportGroups[group] = &checked
	}
	a.setSurface(&a.sshF.ExportOpen, true)
	a.touchUI("ssh")
}

func (a *desktop) closeSSHExport() {
	a.setSurface(&a.sshF.ExportOpen, false)
	a.touchUI("ssh")
	a.sshF.ExportGroups = nil
}

func (a *desktop) sshExportDialog(save func(name, content string)) {
	if !a.sshF.ExportOpen {
		return
	}
	groups := a.sshGroups(false)
	selection := a.sshF.ExportGroups
	selected := func() bool {
		for _, group := range groups {
			if checked := selection[group]; checked != nil && *checked {
				return true
			}
		}
		return false
	}
	hasSelection := ui.NewSignal(selected())

	a.formDialog(&a.sshF.ExportOpen, widthModalSmall, 340, locales.Text("导出 SSH 配置"),
		locales.Text("导出文件含密码等凭据明文，请妥善保管"), func() {
			if len(groups) == 0 {
				fieldNote(locales.Text("暂无配置的 SSH 服务器"), a.secondaryInk())
				return
			}
			ui.CheckboxGroup(locales.Text("所有分组"), func() {
				for _, group := range groups {
					checked := selection[group]
					if checked == nil {
						// Groups added while the dialog is open must be selected explicitly.
						checked = new(bool)
						selection[group] = checked
					}

					value := ui.NewSignal(*checked)
					ui.Checkbox(value, sshGroupInput(group)).Key(group)
					ui.Watch(value.Get, func(on, _ bool) { *checked = on; hasSelection.Set(selected()) })
				}
			}).Key("ssh-export-groups")

		}, func() {
			flat(locales.Text("取消")).OnClick(a.closeSSHExport)
			primary(locales.Text("导出")).Disabled(func() bool { return !hasSelection.Get() }).OnClick(func() {
				var nodes []backend.SSHServerNode
				for _, node := range a.sshServers {
					if checked := selection[sshGroupName(node.Group)]; checked != nil && *checked {
						nodes = append(nodes, node)
					}
				}
				if len(nodes) == 0 {
					return
				}
				data, err := json.MarshalIndent(map[string][]backend.SSHServerNode{"nodes": nodes}, "", "  ")
				if err != nil {
					a.notifyError(err.Error())
					return
				}
				a.closeSSHExport()
				save("ally-ssh-cluster-"+nowDate()+".json", string(data))
			})
		}, a.closeSSHExport)
}

// ---- Workspace authorization modal --------------------------------------

func (a *desktop) loadSSHAuth(workspace string) {
	a.sshF.AuthWorkspace = workspace
	a.sshF.AuthReady = false
	a.sshF.AuthDraft = nil
	a.sshF.AuthLoadSeq++
	seq, tail := a.sshF.AuthLoadSeq, a.sshAuthTail
	go func() {
		if tail != nil {
			<-tail
		}
		servers := a.core.ListAllSSHServers()
		allowed := a.core.GetWorkspaceAllowedServers(workspace)
		a.updateRegions([]string{"ssh", "ssh-auth"}, func() {
			if seq != a.sshF.AuthLoadSeq || !a.sshF.AuthOpen || !sameWorkspace(a.sshF.AuthWorkspace, workspace) {
				return
			}
			a.sshServers = servers
			a.sshF.AuthDraft = map[string]bool{}
			for _, id := range allowed {
				a.sshF.AuthDraft[id] = true
			}
			a.sshF.AuthReady = true
			if a.sshAllowed == nil {
				a.sshAllowed = map[string][]string{}
			}
			a.sshAllowed[workspace] = allowed
		})
	}()
}

func (a *desktop) sshAuthDialog() {
	if !a.sshF.AuthOpen {
		return
	}
	workspace := a.sshF.AuthWorkspace
	a.modalCard(&a.sshF.AuthOpen, widthModalWide, func() {
		ui.Row().Style(s.Align(s.Center)).Children(func() {
			ui.Text(locales.Text("SSH 授权")).Style(s.FontSize(fsDialogTitle), s.FontWeight(s.Bold))
			ui.Spacer()
			flat(locales.Text("管理 SSH")).OnClick(func() {
				a.commitSSHAuth(workspace)
				a.setSurface(&a.sshF.AuthOpen, false)
				a.touchUI("ssh-auth")
				a.changePage("ssh")
			})
			iconAction("ssh-auth-close", locales.Text("关闭 SSH 授权"), "close", 24, func() { a.commitSSHAuth(workspace); a.setSurface(&a.sshF.AuthOpen, false); a.touchUI("ssh-auth") })
		})
		fieldNote(locales.Text("勾选的服务器允许当前工作区的会话使用；凭据由 Ally 管理，不会传给模型。"), a.secondaryInk())
		if !a.sshF.AuthReady {
			busyRow(locales.Text("正在读取工作区授权…"), a.secondaryInk())
			return
		}
		query := strings.ToLower(strings.TrimSpace(a.sshF.AuthSearch))
		onlyAllowed := a.sshF.AuthOnlyAllowed
		ui.Row().Style(s.Gap(gapField), s.Align(s.Center)).Children(func() {

			uikit.Input(&a.sshF.AuthSearch).Placeholder(locales.Text("搜索")).Key("ssh-auth-search").Label(locales.Text("搜索服务器")).Style(s.Width(200))
			uikit.Checkbox(&a.sshF.AuthOnlyAllowed, locales.Text("只看已授权")).Key("ssh-auth-only")
		})
		allowedCount := 0
		for _, v := range a.sshF.AuthDraft {
			if v {
				allowedCount++
			}
		}
		fieldNote(fmt.Sprintf(locales.Text("已授权 %d 台"), allowedCount), a.secondaryInk())
		groups := []string{}
		seen := map[string]bool{}
		for _, node := range a.sshServers {
			if onlyAllowed && !a.sshF.AuthDraft[node.ID] {
				continue
			}
			if query != "" && !strings.Contains(strings.ToLower(node.Alias+" "+node.Host+" "+node.Username+" "+node.Description+" "+node.Group), query) {
				continue
			}
			group := strings.TrimSpace(node.Group)
			if group == "" {
				group = sshUngrouped
			}
			if !seen[group] {
				seen[group] = true
				groups = append(groups, group)
			}
		}
		sort.Strings(groups)
		if len(groups) > 0 {
			// Pin the selected group before drawing the strip: the strip
			// must sit above the list exactly like MCP's, never between
			// the note lines, or its height shifts with the selection.
			index := 0
			for i, group := range groups {
				if group == a.sshF.AuthGroup {
					index = i
					break
				}
			}
			a.sshF.AuthGroup = groups[index]
			a.scrollTabs("ssh-auth-groups", &index, func() {
				for i, group := range groups {
					if i == index {
						a.sshF.AuthGroup = group
					}
				}
				a.touchUI("ssh-auth")
			}, groups...)
		}
		// The tab strip and its list stay outside the scroller: only the rows
		// scroll (main caps .ssh-auth-scroll at 52vh). The list gets a fixed
		// height so switching tabs never moves the tab strip.
		ui.ScrollView().Style(s.MaxHeight(380)).Children(func() {
			ui.Column().Style(s.Gap(1)).Children(func() {

				for _, node := range a.sshServers {
					node := node
					group := strings.TrimSpace(node.Group)
					if group == "" {
						group = sshUngrouped
					}
					if len(groups) > 1 && group != a.sshF.AuthGroup {
						continue
					}
					checked := a.sshF.AuthDraft[node.ID]
					if onlyAllowed && !checked {
						continue
					}
					if query != "" {
						haystack := strings.ToLower(node.Alias + " " + node.Host + " " + node.Username + " " + node.Description + " " + node.Group)
						if !strings.Contains(haystack, query) {
							continue
						}
					}
					row := ui.Row().Key("ssh-auth-"+node.ID).Style(s.Height(28), s.Padding(0, padRow), s.Gap(gapField), s.Align(s.Center), s.Radius(radiusSmall))

					row.Style(s.Hover(s.Background(s.Palette.SurfaceHover)))
					// Main toggles on row click (checkbox stops propagation);
					// the row also gets the pointer cursor like every rail row.

					row.Style(s.Cursor(s.CursorPointer))
					row.Children(func() {
						uikit.Checkbox(&checked, "").Key("ssh-auth-check-" + node.ID).OnClick(func() {
							a.sshF.AuthDraft[node.ID] = !a.sshF.AuthDraft[node.ID]
						})
						ui.Text(node.Alias).Style(s.FontSize(fsSmall), s.Width(140), s.SingleLine(true))

						ui.Text(node.Username+"@"+node.Host+":"+fmt.Sprint(node.Port)).Style(s.Font(monoFamily), s.FontSize(fsTiny), s.TextColor(a.secondaryInk()), s.Width(200), s.SingleLine(true))

						uikit.Tooltip(ui.Text(node.Description).Style(s.FontSize(fsTiny), s.TextColor(a.secondaryInk())), node.Description).Style(s.SingleLine(true)).Style(s.Grow(1))
						sshRiskBadge(node.RiskLevel)
					})

					row.OnClick(func() {
						a.sshF.AuthDraft[node.ID] = !a.sshF.AuthDraft[node.ID]
					})
				}
			})
		})
		if len(a.sshServers) == 0 {
			emptyState(locales.Text("暂无配置的 SSH 服务器"), locales.Text("先在 SSH 页面添加服务器。"), a.secondaryInk())
		}

	}, func() {
		if a.sshF.AuthReady {
			a.commitSSHAuth(workspace)
		}
	})
}

func (a *desktop) commitSSHAuth(workspace string) {
	if workspace == "" || !a.sshF.AuthReady || !sameWorkspace(a.sshF.AuthWorkspace, workspace) {
		return
	}
	var ids []string
	for id, allowed := range a.sshF.AuthDraft {
		if allowed {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	// A close click can also produce Dismissed; submit this draft only once.
	a.sshF.AuthReady = false
	result := a.queueSSHAuthSave(workspace, ids)
	go func() {
		err := <-result
		a.updateRegions([]string{"ssh", "ssh-auth"}, func() {
			a.refreshSSH()
			if err != nil {
				a.notifyError(err.Error())
				return
			}
			a.notify(locales.Text("当前工作区授权已更新"))
		})
	}()
}

// Capture queue state on the UI thread; disk writes stay in ordered workers.
func (a *desktop) queueSSHAuthSave(workspace string, ids []string) <-chan error {
	previous := a.sshAuthTail
	done := make(chan struct{})
	result := make(chan error, 1)
	a.sshAuthTail = done
	ids = append([]string(nil), ids...)
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		err := a.core.SetWorkspaceAllowedServers(workspace, ids)
		a.writeFailures.record("ssh:"+workspace, err)
		result <- err
		close(result)
	}()
	return result
}

func sshRiskBadge(level string) ui.Element {
	label, tone := locales.Text("低风险"), uikit.Success
	if level == "high" {
		label, tone = locales.Text("高风险"), uikit.Error
	}
	return uikit.ColorTag(label, uikit.TagOptions{Tone: tone, Compact: true, Round: true, Borderless: true})
}
