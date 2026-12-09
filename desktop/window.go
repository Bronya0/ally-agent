// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// view composes the window: header, mode rail and the active page. Every
// sub-view is a method so a page can be read (and ported) on its own.
func (a *desktop) view() {
	c := ui.Current()
	a.route = ui.NewSignal(a.routeSnapshot())
	a.viewTabs = slices.Clone(a.tabs)
	a.viewPrefs = a.viewPrefsSnapshot()
	c.SetTheme(a.theme())
	ui.Watch(a.viewRevision("theme").Get, func(_, _ uint64) { c.SetTheme(a.theme()) })
	ui.Show(func() bool { return a.route.Get().ready }, a.globalShortcuts)
	a.mountNotices()
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.Palette.Background)).Selectable().Children(func() {
		a.viewRegion("header", a.headerBar)
		content := func() {
			ui.Column().Key("page-content").Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.Height(s.Fill)).Children(func() {
				ui.DynamicOn(a.route.Get, func(route desktopRoute) {
					if !route.ready {
						a.startupBody()
						return
					}
					if route.page == "models" && route.fullscreen == nil {
						a.pageContent(c.Size().Peek().Width)
						return
					}
					// Some legacy views still compute concrete colors at mount. Refresh
					// those views, not the navigation shell, when the palette changes.
					a.viewRegion("page-appearance", func() {
						switch {
						case route.fullscreen != nil:
							a.mermaidFullscreenView()
						case route.page == "chat":
							a.chatPage(c.Size().Peek().Width)
						default:
							a.viewRegion(route.page, func() { a.pageContent(c.Size().Peek().Width) })
						}
					})
				})
			})
		}
		a.viewRegion("shell", func() {
			if a.prefs.TopNavigation {
				content()
				return
			}
			sidebar := func() { a.viewRegion("rail", a.rail) }
			if a.prefs.RailExpanded {
				width, commit := uikit.Bind(&a.prefs.RailWidth)
				ui.Split(width, sidebar, content).Limits(ui.SplitLimits{FirstMin: 160, FirstMax: 360}).Key("rail-split").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).OnChange(func() {
					commit()
					a.scheduleGeometryPrefsSave()
					a.touchUI("header")
				})
			} else {
				ui.Row().Key("collapsed-layout").Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() { sidebar(); content() })
			}
		})
	})
	a.gitDiffDialog()
	a.taskPopupDialog()
	a.taskLogDialog()
	a.viewRegion("ssh-auth", a.sshAuthDialog)
	a.viewRegion("update-dialog", a.updateDialog)
	a.viewRegion("release-notes", a.releaseNotesDialog)
	a.viewRegion("delete-prompt", a.deleteUserMessageDialog)
	a.viewRegion("session-rename", a.sessionRenameDialog)
	a.viewRegion("image-preview", a.imagePreviewDialog)
	a.viewRegion("petals", a.petalsOverlay)
	bar := c.TitleBar()
	fileRevision := a.viewRevision("active-file")
	uikit.Messages(func() float32 {
		top := max(headerBarHeight, bar.Get().Height)
		route := a.route.Get()
		if route.ready && route.page == "chat" && route.fullscreen == nil && route.explorer {
			fileRevision.Get()
			if a.activeFile() != nil {
				top += fileEditorToolbarHeight
			}
		}
		return top
	})
}

// Startup uses the final window shell, without a second logo or animated scene.
func (a *desktop) startupBody() {
	ui.Column().Key("startup-body").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(padPage)).Children(func() {
		if a.startupError != "" {
			notice("error", a.startupError, a.secondaryInk())
		}
	})
}

func (a *desktop) pageContent(width float32) {
	switch {
	case strings.HasPrefix(a.page, "plugin:"):
		a.pluginPageBody()
	case a.page == "chat":
		a.chatPage(width)
	case a.page == "settings":
		a.panelPage(locales.Text("设置"), locales.Text("离开设置页面时保存；API 设置需单独保存。"), nil, a.settingsPageBody)
	case a.page == "models":
		a.panelPage(locales.Text("模型"), locales.Text("按 Provider 管理对话模型与生图模型"), nil, a.modelsPageBody)
	case a.page == "mcp":
		a.panelPage(locales.Text("MCP 工具池"), "", nil, a.mcpPageBody)
	case a.page == "skills":
		a.panelPage(locales.Text("技能"), "", func() { a.skillSourcesHelp() }, a.skillsPageBody)
	case a.page == "ssh":
		a.panelPage(locales.Text("SSH 授权"),
			locales.Text("添加服务器后，在对话底部勾选授权，模型即可使用 Ally 的 SSH 工具；密钥等凭据由 Ally 管理，不会传给模型。"),
			nil, a.sshPageBody)
	case a.page == "plugins":
		a.panelPage(locales.Text("插件"), "", nil, a.pluginsPageBody)
	case a.page == "tasks":
		a.panelPage(locales.Text("任务"), "", nil, a.tasksPageBody)
	case a.page == "stats":
		a.panelPage("Token", "", nil, a.statsPageBody)
	default:
		emptyState(locales.Text("页面不存在"), a.page, a.secondaryInk())
	}
}

// panelPage is the standard full-height page shell: optional title header plus
// a padded, scrollable body. Pages own their own toolbars so search fields and
// action buttons stay next to the content they act on.
func (a *desktop) panelPage(title, subtitle string, headerActions func(), body func()) {
	fixed := a.page == "models" || a.page == "mcp" || a.page == "skills" || a.page == "ssh" || a.page == "tasks" || a.page == "settings" || a.page == "plugins"

	if fixed {

		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Gap(gapSection)).Style(s.Padding(padPage, padPage, padPage+8)).Children(func() {
			if title != "" {
				pageHeader(title, subtitle, headerActions)
			}
			body()
		})
		return
	}
	a.pageScroller(pagePane{}).Children(func() {

		ui.Column().Style(s.Padding(padPage, padPage, padPage+8)).Style(s.Gap(gapSection)).Children(func() {
			if title != "" {
				pageHeader(title, subtitle, headerActions)
			}
			body()
		})
	})
}

// pagePane identifies the current list or form within a management page.
// Rebuilding the same pane keeps its place; showing different content starts
// at the top. Only the active pane owns a scroll state, not a history of panes.
type pagePane struct {
	section, query string
	tab            int
}

func (a *desktop) pageScroller(pane pagePane) ui.Element {
	if a.pageScroll == nil || a.pagePane != pane {
		a.pagePane = pane
		a.pageScroll = ui.NewScrollState()
	}
	return ui.ScrollView().TrackScroll(a.pageScroll).Style(s.Grow(1), s.MinHeight(0))
}

// chatPage hosts the conversation column plus the optional explorer.
func (a *desktop) chatPage(width float32) {
	chat := func() { a.chatColumn(width) }
	if !a.explorer || a.current() == nil {
		chat()
		return
	}
	if a.prefs.TreeWidth < 150 || a.prefs.TreeWidth > 600 {
		a.prefs.TreeWidth = 270
	}
	// Split sizes its first pane. RTL places that pane on the right; each
	// pane restores the application's text direction before building content.
	ui.Column().Key("explorer-layout").Direction(ui.RightToLeft).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {

		widthValue, commit := uikit.Bind(&a.prefs.TreeWidth)
		ui.Split(widthValue, func() {
			ui.Column().Direction(ui.LeftToRight).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				a.viewRegion("file-tree", a.fileTree)
				a.fileInfoDialog()
			})
		}, func() {
			ui.Column().Direction(ui.LeftToRight).Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0)).Children(func() {
				a.viewRegion("active-file", func() {
					if file := a.activeFile(); file != nil {
						a.fileEditor(file)
					} else {
						chat()
					}
				})
			})
		}).Limits(ui.SplitLimits{FirstMin: 150, FirstMax: 600}).Key("explorer-split").
			Style(s.Width(s.Fill), s.Height(s.Fill)).OnChange(func() {
			commit()
			a.scheduleGeometryPrefsSave()
		})
	})
}

func (a *desktop) chatColumn(width float32) {
	t := a.current()
	if t == nil {
		emptyState(locales.Text("还没有会话"), locales.Text("选择或创建一个工作区开始对话"), a.secondaryInk())
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		a.chatMessages(t, width)
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(chatMaxWidth), s.AlignSelf(s.Center), s.NoShrink(true)).Children(func() {
			ui.DynamicOn(t.askValue().Get, func(ask *askForm) {
				if ask == nil {
					a.composer(t)
					return
				}
				a.askComposer(t, ask, func(req backend.AskSubmitRequest) { a.submitAsk(t, ask, req) })
			})
		})
	})
}
