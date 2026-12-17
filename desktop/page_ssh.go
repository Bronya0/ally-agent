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
	ui.Row().Key("ssh-supported-platforms").Style(s.Gap(gapInline), s.Align(s.Center), s.Wrap(true)).Children(func() {
		ui.Text(locales.Text("支持的远端系统")).Style(s.FontSize(fsSmall), s.FontWeight(s.Bold))
		accentChip("Linux")
		accentChip("macOS")
		accentChip("Windows")
	})
	ui.Row().Style(s.Gap(gapField), s.Align(s.Center), s.Wrap(true)).Children(func() {

		uikit.InputSignal(a.sshF.Search.signal()).Placeholder(locales.Text("搜索")).Key("ssh-search").Label(locales.Text("搜索 SSH 服务器")).Style(s.Width(200))
		ui.Spacer()
		flat(locales.Text("导入")).OnClick(func() { a.importSSH() })
		a.viewRegion("ssh-nodes", func() {
			flat(locales.Text("导出")).Disabled(len(a.sshServers) == 0).OnClick(a.openSSHExport)
		})
		flat(locales.Text("刷新")).OnClick(func() { a.refreshSSH(true) })
		primary(locales.Text("添加")).OnClick(func() { a.openSSHEditor("", "") })
	})
	ui.Dynamic(func() {
		a.viewRevision("ssh-nodes").Get()
		a.sshNodeList(a.sshF.GroupName.Get())
	})
	a.viewRegion("ssh-editor", a.sshEditorDialog)
	a.sshExportDialog(a.exportText)
}

func (a *desktop) sshNodeList(selected string) {
	groups := a.sshGroups(true)
	if len(a.sshServers) == 0 {
		emptyState(locales.Text("暂无配置的 SSH 服务器"), locales.Text("点击“添加”录入第一台服务器。"), a.secondaryInk())
		return
	}
	group := ""
	if len(groups) > 0 {
		group = groups[0]
	}
	if len(groups) > 1 {
		index := 0
		for i, g := range groups {
			if g == selected {
				index = i
			}
		}
		if index >= len(groups) {
			index = 0
		}
		a.scrollTabs("ssh-groups", &index, func() {
			a.sshF.GroupName.Set(groups[index])
		}, sshGroupLabels(groups)...)
		group = groups[index]
	}
	a.pageScroller(pagePane{section: group}).Children(func() {
		ui.Column().Style(s.Gap(gapInline)).Children(func() {
			ui.Dynamic(func() {
				a.sshResults(groups, group, a.sshF.Search.Get())
			})
		})
	})
}

func sshNodeMatches(node backend.SSHServerNode, query string) bool {
	if query == "" {
		return true
	}
	fields := node.Alias + " " + node.Host + " " + node.Username + " " + node.Description + " " + node.Group
	return strings.Contains(strings.ToLower(fields), query)
}

func (a *desktop) sshResults(groups []string, active, search string) {
	query := strings.ToLower(strings.TrimSpace(search))
	shown := 0

	for _, node := range a.sshServers {
		if len(groups) > 1 && sshGroupName(node.Group) != active {
			continue
		}
		if !sshNodeMatches(node, query) {
			continue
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
				cardFlatBusyWhen(locales.Text("测试"), func() bool { return a.sshF.TestBusy.Get(node.ID) }, nil).OnClick(func() { a.testSSHNode(node) })
				cardFlat(locales.Text("复制")).OnClick(func() { a.openSSHClone(node) })
				cardFlat(locales.Text("编辑")).OnClick(func() { a.openSSHEditor(node.ID, node.Group) })
				cardDanger(locales.Text("删除")).OnClick(func() {
					a.confirmAction(locales.Text("删除服务器"), node.Alias, func() error { return a.core.DeleteSSHServer(node.ID) }, nil)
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
	a.sshF.EditorTestBusy.Set(false)
	a.sshF.EditorOpen.Set(true)
	a.touchUI("ssh-editor")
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
	a.sshF.EditorTestBusy.Set(false)
	clone := source
	clone.ID = ""
	clone.Alias = nextSSHCloneAlias(source.Alias, a.sshServers)
	clone.CreatedAtMS = 0
	clone.UpdatedAtMS = 0
	a.sshF.EditorOpen.Set(true)
	a.touchUI("ssh-editor")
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
	if !a.sshF.EditorOpen.Peek() {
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
									a.updateRegions([]string{"ssh-editor"}, func() { d.KeyPath = p })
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
		risk := "low"
		if d.RiskLevel == "high" {
			risk = "high"
		}
		selected := ui.NewSignal(risk)
		ui.RadioGroup(func() {
			choiceChipOn(ui.RadioBase(selected, "low"), "ssh-risk-0", locales.Text("常规"), s.Palette.Success, false).
				OnChange(func() { d.RiskLevel = selected.Peek() })
			choiceChipOn(ui.RadioBase(selected, "high"), "ssh-risk-1", locales.Text("生产（高危保护）"), s.Palette.Danger, false).
				OnChange(func() { d.RiskLevel = selected.Peek() })
		}).Style(s.Direction(s.Horizontal), s.Gap(gapField))
	}, func() {
		busyButtonWhen(locales.Text("测试"), btnSecondary, a.sshF.EditorTestBusy.Get, a.sshF.Busy.Get).OnClick(a.testSSHForm)
		flat(locales.Text("取消")).OnClick(func() {
			a.sshF.EditorOpen.Set(false)
			a.touchUI("ssh-editor")
			a.sshF.CloneMode = false
			a.sshF.CloneSource = ""
		})
		busyButtonWhen(locales.Text("保存"), btnPrimary, a.sshF.Busy.Get, nil).OnClick(func() { a.saveSSHNode() })
	}, func() {
		a.sshF.CloneMode = false
		a.sshF.CloneSource = ""
	})
}

func (a *desktop) saveSSHNode() {
	if a.sshF.Busy.Peek() {
		return
	}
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
	submitted := a.sshF.editorSnapshot()
	a.sshF.Busy.Set(true)
	go func() {
		saved, err := a.core.SaveSSHServerSnapshot(d)
		a.win.Update(func() {
			a.sshF.Busy.Set(false)
			if err != nil {
				a.notifyError(err.Error())
				return
			}
			if a.sshF.applySavedEditor(submitted, saved) {
				a.touchUI("ssh-editor")
				a.touchUI("ssh-nodes")
			}
			a.notifySuccess(locales.Text("服务器配置已保存"))
		})
	}()
}

func (a *desktop) testSSHNode(node backend.SSHServerNode) {
	if a.sshF.TestBusy.Peek(node.ID) {
		return
	}
	a.sshF.TestBusy.Set(node.ID, true)
	go func() {
		result := a.core.TestSSHServer(node)
		a.win.Update(func() {
			a.sshF.TestBusy.Set(node.ID, false)
			a.notifySSHTestResult(result)
		})
	}()
}

func (a *desktop) testSSHForm() {
	if a.sshF.EditorTestBusy.Peek() || a.sshF.Busy.Peek() {
		return
	}
	node, ok := sshTestDraft(a.sshF.Draft, a.sshF.Port)
	if !ok {
		a.notifyError(locales.Text("端口必须是 1 至 65535 的整数"))
		return
	}
	seq := a.sshF.EditorTestSeq
	a.sshF.EditorTestBusy.Set(true)
	go func() {
		result := a.core.TestSSHServer(node)
		a.win.Update(func() {
			if a.sshF.finishEditorTest(seq, node) {
				a.notifySSHTestResult(result)
			}
		})
	}()
}

type sshEditorSnapshot struct {
	seq   uint64
	node  backend.SSHServerNode
	port  float64
	group string
}

func (f *sshForm) editorSnapshot() sshEditorSnapshot {
	return sshEditorSnapshot{seq: f.EditorTestSeq, node: f.Draft, port: f.Port, group: f.GroupInput}
}

// An old save may refresh the stored inventory, but must not close a newer draft.
func (f *sshForm) applySavedEditor(submitted sshEditorSnapshot, saved backend.SSHServerNode) bool {
	if !f.EditorOpen.Peek() || f.EditorTestSeq != submitted.seq {
		return false
	}
	if f.editorSnapshot() != submitted {
		// Continue editing the same saved node, not a second new node.
		f.EditingID = saved.ID
		f.Draft.ID = saved.ID
		f.Draft.CreatedAtMS = saved.CreatedAtMS
		return false
	}
	f.EditorOpen.Set(false)
	f.CloneMode = false
	f.CloneSource = ""
	f.GroupName.Set(sshGroupName(saved.Group))
	return true
}

func (f *sshForm) finishEditorTest(seq uint64, tested backend.SSHServerNode) bool {
	if f.EditorTestSeq != seq {
		return false
	}
	f.EditorTestBusy.Set(false)
	current, ok := sshTestDraft(f.Draft, f.Port)
	return f.EditorOpen.Peek() && ok && current == tested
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
			a.win.Update(func() { a.notify(locales.Text("文件格式不正确，需要包含 nodes 数组的 JSON")) })
			return
		}
		added, updated, failures := importSSHNodes(a.core, payload.Nodes)
		a.win.Update(func() {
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
	a.sshF.ExportOpen.Set(true)
	a.touchUI("ssh-export")
}

func (a *desktop) closeSSHExport() {
	a.sshF.ExportOpen.Set(false)
	a.touchUI("ssh-export")
	a.sshF.ExportGroups = nil
}

func (a *desktop) sshExportDialog(save func(name, content string)) {
	a.viewRegion("ssh-export", func() { a.sshExportContent(save) })
}

func (a *desktop) sshExportContent(save func(name, content string)) {
	if !a.sshF.ExportOpen.Peek() {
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
	a.refreshSSH()
}

func (a *desktop) sshAuthDialog() {
	if !a.sshF.AuthOpen.Peek() {
		return
	}
	workspace := a.sshF.AuthWorkspace
	a.modalCard(&a.sshF.AuthOpen, widthModalWide, func() {
		ui.Row().Style(s.Align(s.Center)).Children(func() {
			ui.Text(locales.Text("SSH 授权")).Style(s.FontSize(fsDialogTitle), s.FontWeight(s.Bold))
			ui.Spacer()
			flat(locales.Text("管理 SSH")).OnClick(func() {
				a.commitSSHAuth(workspace)
				a.sshF.AuthOpen.Set(false)
				a.touchUI("ssh-auth")
				a.changePage("ssh")
			})
			iconAction("ssh-auth-close", locales.Text("关闭 SSH 授权"), "close", 24, func() { a.commitSSHAuth(workspace); a.sshF.AuthOpen.Set(false); a.touchUI("ssh-auth") })
		})
		fieldNote(locales.Text("勾选的服务器允许当前工作区的会话使用；凭据由 Ally 管理，不会传给模型。"), a.secondaryInk())
		if !a.sshF.AuthReady {
			busyRow(locales.Text("正在读取工作区授权…"), a.secondaryInk())
			return
		}
		ui.Row().Style(s.Gap(gapField), s.Align(s.Center)).Children(func() {

			uikit.InputSignal(a.sshF.AuthSearch.signal()).Placeholder(locales.Text("搜索")).Key("ssh-auth-search").Label(locales.Text("搜索服务器")).Style(s.Width(200))
			ui.Checkbox(a.sshF.AuthOnlyAllowed.signal(), locales.Text("只看已授权")).Key("ssh-auth-only").Style(s.FontSize(fsBody))
		})
		ui.Dynamic(func() {
			a.viewRevision("ssh-auth-results").Get()
			a.sshAuthResults(a.sshF.AuthSearch.Get(), a.sshF.AuthOnlyAllowed.Get())
		})
	}, func() {
		if a.sshF.AuthReady {
			a.commitSSHAuth(workspace)
		}
	})
}

func (a *desktop) sshAuthResults(search string, onlyAllowed bool) {
	query := strings.ToLower(strings.TrimSpace(search))
	selected := a.viewRevision("ssh-auth-selection")
	ui.Text(func() string {
		selected.Get()
		count := 0
		for _, allowed := range a.sshF.AuthDraft {
			if allowed {
				count++
			}
		}
		return fmt.Sprintf(locales.Text("已授权 %d 台"), count)
	}).Style(s.FontSize(fsTiny), s.TextColor(a.secondaryInk()))
	servers := a.sshServers
	var groups []string
	matches := make(map[string][]int)
	for i, node := range servers {
		if onlyAllowed && !a.sshF.AuthDraft[node.ID] {
			continue
		}
		if !sshNodeMatches(node, query) {
			continue
		}
		group := sshGroupName(node.Group)
		if len(matches[group]) == 0 {
			groups = append(groups, group)
		}
		matches[group] = append(matches[group], i)
	}
	sort.Strings(groups)
	if len(groups) == 0 {
		switch {
		case len(a.sshServers) == 0:
			emptyState(locales.Text("暂无配置的 SSH 服务器"), locales.Text("先在 SSH 页面添加服务器。"), a.secondaryInk())
		case onlyAllowed && query == "":
			emptyState(locales.Text("暂无已授权的服务器"), "", a.secondaryInk())
		default:
			emptyState(locales.Text("无匹配结果"), "", a.secondaryInk())
		}
		return
	}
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
		a.touchUI("ssh-auth-results")
	}, groups...)
	// The tab strip and its list stay outside the scroller: only the rows
	// scroll (main caps .ssh-auth-scroll at 52vh). The list gets a fixed
	// height so switching tabs never moves the tab strip.
	ui.ScrollView().Style(s.MaxHeight(380)).Children(func() {
		ui.Column().Style(s.Gap(1)).Children(func() {
			for _, i := range matches[a.sshF.AuthGroup] {
				node := servers[i]
				checked := a.sshF.AuthDraft[node.ID]
				row := ui.Row().Key("ssh-auth-"+node.ID).Style(s.Height(28), s.Padding(0, padRow), s.Gap(gapField), s.Align(s.Center), s.Radius(radiusSmall))

				row.Style(s.Hover(s.Background(s.Palette.SurfaceHover)))
				value := ui.NewSignal(checked)
				commit := func() {
					a.sshF.AuthDraft[node.ID] = value.Peek()
					a.touchUI("ssh-auth-selection")
					if onlyAllowed {
						a.touchUI("ssh-auth-results")
					}
				}
				row.Style(s.Cursor(s.CursorPointer))
				row.Children(func() {
					ui.Checkbox(value, "").Key("ssh-auth-check-" + node.ID).Label(node.Alias).OnChange(commit)
					ui.Text(node.Alias).Style(s.FontSize(fsSmall), s.Width(140), s.SingleLine(true))

					ui.Text(node.Username+"@"+node.Host+":"+fmt.Sprint(node.Port)).Style(s.Font(monoFamily), s.FontSize(fsTiny), s.TextColor(a.secondaryInk()), s.Width(200), s.SingleLine(true))

					uikit.Tooltip(ui.Text(node.Description).Style(s.FontSize(fsTiny), s.TextColor(a.secondaryInk())), node.Description).Style(s.SingleLine(true)).Style(s.Grow(1))
					sshRiskBadge(node.RiskLevel)
				})

				row.OnClick(func() {
					value.Set(!value.Peek())
					commit()
				})
			}
		})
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
		a.win.Update(func() {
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
