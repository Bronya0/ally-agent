// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"errors"
	"fmt"
	"strings"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *desktop) refreshPlugins(manual ...bool) {
	if a.pluginsF.Busy || a.core == nil {
		return
	}
	a.pluginSeq++
	seq := a.pluginSeq
	go func() {
		plugins, err := a.core.ListPlugins()
		a.updateRegions([]string{"plugins", "rail"}, func() {
			if a.pluginSeq != seq || a.closing {
				return
			}
			if err != nil {
				a.notifyError(err.Error())
				return
			}
			a.publishPlugins(plugins)
			if len(manual) > 0 && manual[0] {
				a.notifySuccess(locales.Text("插件列表已刷新"))
			}
		})
	}()
}

// All plugin mutations go through the existing backend. Serializing actions in
// the UI also prevents a slow refresh from restoring a stale list afterwards.
func (a *desktop) pluginAction(work func() (string, error)) {
	if a.pluginsF.Busy || a.core == nil {
		return
	}
	a.pluginsF.Busy = true
	a.touchUI("plugins")
	a.pluginSeq++
	go func() {
		message, err := work()
		// An operation can change the installed files even if a later step
		// fails. Publish the actual registry before reporting the error.
		list, listErr := a.core.ListPlugins()
		a.updateRegions([]string{"plugins", "rail"}, func() {
			a.pluginsF.Busy = false
			if listErr == nil {
				a.publishPlugins(list)
			}
			if err := errors.Join(err, listErr); err != nil {
				a.notifyError(err.Error())
			} else if message != "" {
				a.notifySuccess(message)
			}
		})
	}()
}

func (a *desktop) publishPlugins(list []backend.PluginInfo) {
	a.plugins = list
	a.pluginsRevision++
	if strings.HasPrefix(a.page, "plugin:") {
		if a.currentPlugin() == nil {
			a.hideFilePreview()
			a.page = "plugins"
			a.publishRoute()
			return
		}
		a.touchUI(a.page)
	}
	a.syncPluginHost()
}

func (a *desktop) importPlugin(directory bool) {
	a.pluginAction(func() (string, error) {
		var path string
		var err error
		if directory {
			path, err = a.core.SelectDirectory("")
		} else {
			path, err = a.core.SelectPluginPackage()
		}
		if err != nil || path == "" {
			return "", err
		}
		var p backend.PluginInfo
		if directory {
			p, err = a.core.ImportPluginFromDir(path)
		} else {
			p, err = a.core.ImportPlugin(path)
		}
		if err != nil {
			return "", err
		}
		if !p.Valid {
			return locales.Text("已导入 ") + pluginName(p) + locales.Text("，但它不可用：") + p.LoadError, nil
		}
		return locales.Text("已导入插件 ") + pluginName(p), nil
	})
}

func (a *desktop) setPluginEnabled(p backend.PluginInfo, enabled bool) {
	a.pluginAction(func() (string, error) {
		err := a.core.SetPluginEnabled(p.ID, enabled)
		label := locales.Text("已禁用 ")
		if enabled {
			label = locales.Text("已启用 ")
		}
		return label + pluginName(p), err
	})
}

func (a *desktop) exportPlugin(p backend.PluginInfo, includeData bool) {
	a.pluginAction(func() (string, error) {
		path, err := a.core.ExportPlugin(p.ID, includeData)
		if path == "" {
			return "", err
		}
		return locales.Text("已导出到 ") + path, err
	})
}

func (a *desktop) deletePlugin(p backend.PluginInfo, purge bool) {
	a.pluginsF.DeleteOpen.Set(false)
	a.pluginAction(func() (string, error) {
		err := a.core.DeletePlugin(p.ID, purge)
		return locales.Text("已删除插件 ") + pluginName(p), err
	})
}

func pluginName(p backend.PluginInfo) string {
	if p.Name != "" {
		return p.Name
	}
	return p.ID
}

func (a *desktop) pluginsPageBody() {
	c := ui.Current()

	services := c
	ui.Row().Style(s.Gap(gapField), s.Align(s.Center), s.Wrap(true)).Children(func() {
		fieldNote(fmt.Sprintf(locales.Text("%d 个已安装"), len(a.plugins)), a.secondaryInk())
		ui.Spacer()
		uikit.Tooltip(flat(locales.Text("开发教程")), locales.Text("在浏览器打开插件开发文档")).OnClick(func() {
			services.OpenURL("https://github.com/Bronya0/ally-agent/blob/main/docs/plugin-system.md")
		})
		flat(locales.Text("刷新")).Disabled(a.pluginsF.Busy).OnClick(func() { a.refreshPlugins(true) })
		uikit.Tooltip(flat(locales.Text("从目录安装")).Disabled(a.pluginsF.Busy), locales.Text("从本机任意位置的插件源码目录安装")).OnClick(func() { a.importPlugin(true) })
		uikit.Tooltip(primary(locales.Text("添加")).Disabled(a.pluginsF.Busy), locales.Text("选择插件 zip 包")).OnClick(func() { a.importPlugin(false) })
	})
	if a.pluginsF.Busy {
		busyRow(locales.Text("正在处理插件…"), a.secondaryInk())
	}
	if len(a.plugins) == 0 {
		a.pluginEmptyState()
		return
	}
	a.pageScroller(pagePane{}).Children(func() {
		ui.Column().Style(s.Gap(gapField)).Children(func() {
			for _, p := range a.plugins {
				p := p
				a.pluginRow(p)
			}
		})
	})
	a.pluginDeleteDialog()
}

// pluginEmptyState is the page body until the first plugin: one centred block
// under the toolbar, no panel around it.
func (a *desktop) pluginEmptyState() {
	ui.Column().Key("plugin-empty").Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(gapField)).
		Draw(func(p *ui.Painter, r ui.Rect) {
			// One radial wash behind the copy, centred on the block, so the empty
			// page has depth without an edge to it.
			side := min(max(r.W, r.H), float32(720))
			glow := ui.Rect{X: r.X + (r.W-side)/2, Y: r.Y + (r.H-side)/2 - 24, W: side, H: side}
			p.FillRadialGradient(glow, ui.RadialGradient{
				Center: ui.Point{X: 0.5, Y: 0.5},
				Radius: side / 2,
				Stops: []ui.GradientStop{
					{Color: s.Palette.Accent.Alpha(0.13), At: 0},
					{Color: s.Palette.Accent.Alpha(0), At: 1},
				},
				Oklab: true,
			}, 0)
		}).Children(func() {
		ui.Text("PLUGIN · SDK v1").Style(s.Font(monoFamily), s.FontSize(fsMicro), s.LetterSpacing(1.6), s.TextColor(s.Palette.
			Accent))
		ui.Text(locales.Text("把 Ally 变成你自己的控制台")).Style(s.FontSize(fsDisplay), s.FontWeight(s.Bold), s.TextAlign(s.Center), s.LineHeight(1.3))

		ui.Text(locales.Text("三分钟定制自己想要的页面，比如公司 OA、BUG 管理页面、工时计划表等等。")).
			Style(s.FontSize(fsSmall), s.TextColor(a.secondaryInk()), s.TextAlign(s.Center), s.LineHeight(1.7), s.MaxWidth(560))
		ui.Box().Style(s.Margin(gapField, 0)).Children(func() {
			uikit.Link(locales.Text("开发教程")+"  →",
				"https://github.com/Bronya0/ally-agent/blob/main/docs/plugin-system.md").Style(s.FontSize(fsBody))
		})
	})
}

func (a *desktop) pluginRow(p backend.PluginInfo) {
	name := pluginName(p)
	rowCard("plugin-row-"+p.ID, func() {
		ui.Row().Style(s.Gap(gapField), s.Align(s.Center), s.Wrap(true)).Children(func() {
			ui.Text(name).Style(s.FontSize(fsBody), s.FontWeight(s.Bold))
			version := p.ID
			if p.Version != "" {
				version += "@" + p.Version
			}
			fieldNote(version, a.secondaryInk())
			switch {
			case !p.Valid:
				statusBadge(locales.Text("不可用"), "error")
			case !p.Enabled:
				statusBadge(locales.Text("已禁用"), "idle")
			}
			ui.Spacer()
			enabled := p.Enabled

			uikit.Switch(&enabled, "").Key("plugin-switch-" + p.ID).Disabled(a.pluginsF.Busy || !p.Valid).Label(name).OnChange(func() { a.setPluginEnabled(p, enabled) })
			p := p
			disclosureMenu("plugin-export-button-"+p.ID, locales.Text("导出"), disclosureCard, 210, a.pluginsF.Busy, func(m *ui.MenuParts) {
				uikit.MenuItem(m, "package", locales.Text("导出（只含包本体）"), uikit.MenuItemOptions{}, a.secondaryInk()).OnClick(func() {
					a.exportPlugin(p, false)
				})
				uikit.MenuItem(m, "data", locales.Text("导出（连插件数据一起）"), uikit.MenuItemOptions{}, a.secondaryInk()).OnClick(func() {
					a.exportPlugin(p, true)
				})
			})
			cardDanger(locales.Text("删除")).Disabled(a.pluginsF.Busy).OnClick(func() {
				a.pluginsF.DeleteID = p.ID
				a.pluginsF.Purge = false
				a.pluginsF.DeleteOpen.Set(true)
			})
		})
		if p.Description != "" {

			uikit.Tooltip(ui.Text(p.Description).Style(s.FontSize(fsSmall), s.TextColor(a.secondaryInk()), s.SingleLine(true)), p.Description)
		} else {
			fieldNote(locales.Text("无描述"), a.secondaryInk())
		}
		if meta := pluginMeta(p); meta != "" {
			fieldNote(meta, a.secondaryInk())
		}
		hosts := locales.Text("无")
		if len(p.Permissions.HTTP) > 0 {
			hosts = strings.Join(p.Permissions.HTTP, "、")
		}
		workspace := locales.Text("无")
		if p.Permissions.Workspace == "read" {
			workspace = locales.Text("只读")
		}
		fieldNote(locales.Text("权限：网络 ")+hosts+locales.Text(" ｜ 工作区 ")+workspace, a.secondaryInk())

		uikit.Tooltip(ui.Text(p.Dir).Style(s.Font(monoFamily), s.FontSize(fsTiny), s.TextColor(a.secondaryInk()), s.SingleLine(true)), p.Dir)
		if p.LoadError != "" {
			inlineError("plugin-error-"+p.ID, p.LoadError)
		}
	})
}

func pluginMeta(p backend.PluginInfo) string {
	var parts []string
	if p.Author != "" {
		parts = append(parts, locales.Text("作者 ")+p.Author)
	}
	if p.HasPackage {
		parts = append(parts, locales.Text("包 ")+fmtBytes(p.PackageBytes))
	}
	if p.UpdatedAt != "" {
		parts = append(parts, locales.Text("安装于 ")+p.UpdatedAt)
	}
	return strings.Join(parts, "  ·  ")
}

func (a *desktop) pluginDeleteDialog() {
	a.modalCard(&a.pluginsF.DeleteOpen, widthModalSmall, func() {
		target := backend.PluginInfo{}
		for _, p := range a.plugins {
			if p.ID == a.pluginsF.DeleteID {
				target = p
				break
			}
		}
		modalTitle(locales.Text("删除插件 ")+pluginName(target), locales.Text("删除后侧栏入口会一并消失；重新导入同一个包即可恢复。"))

		uikit.Checkbox(&a.pluginsF.Purge, locales.Text("同时删除插件自己保存的数据（账号、令牌等）")).Key("plugin-purge")
		fieldNote(locales.Text("不勾选时，重装插件可继续使用原有数据。"), a.secondaryInk())
		modalActions(func() {
			flat(locales.Text("取消")).OnClick(func() { a.pluginsF.DeleteOpen.Set(false) })
			dangerButton(locales.Text("删除")).Disabled(a.pluginsF.Busy).OnClick(func() { a.deletePlugin(target, a.pluginsF.Purge) })
		})
	})
}

func (a *desktop) currentPlugin() *backend.PluginInfo {
	for i := range a.plugins {
		if a.plugins[i].Mode == a.page && a.plugins[i].Enabled && a.plugins[i].Valid {
			return &a.plugins[i]
		}
	}
	return nil
}

// pluginPageBody hosts the unchanged v1 plugin mount contract in a MyGo WebView.
func (a *desktop) pluginPageBody() {
	p := a.currentPlugin()
	if p == nil {
		emptyState(locales.Text("插件不存在或已停用"), locales.Text("返回插件管理重新启用。"), a.secondaryInk())
		return
	}
	ui.Column().Key("plugin-page-"+p.ID).Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0)).Children(func() {
		ui.Row().Style(s.Padding(8, 16), s.Gap(gapField)).Children(func() {
			ui.Text(pluginName(*p)).Style(s.FontWeight(s.Bold))
			ui.Spacer()
			flat(locales.Text("重新加载")).OnClick(func() {
				if a.pluginHost != nil {
					a.pluginHost.Reload(p.ID)
				}
			})
			flat(locales.Text("插件管理")).OnClick(func() { a.changePage("plugins") })
		})
		if a.pluginHost == nil {
			return
		}
		// Background plugin events and palette updates must not remount
		// an unchanged WebView.
		type surface struct {
			view    *mygo.WebView
			message string
		}
		ui.DynamicOn(func() surface {
			view, err := a.pluginHost.Page(p.ID)
			if err != nil {
				return surface{message: err.Error()}
			}
			return surface{view: view}
		}, func(current surface) {
			switch {
			case current.message != "":
				notice("error", current.message, a.secondaryInk())
			case current.view != nil:
				ui.WebView(current.view).Key("plugin-surface-"+p.ID).Style(s.Grow(1), s.Width(s.Fill))
			default:
				busyRow(locales.Text("正在加载插件…"), a.secondaryInk())
			}
		})
	})
}
