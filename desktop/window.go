// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Side panes keep their preferred DIPs across resize. Native Split applies
// the transient limits, without overwriting the saved widths or remounting
// the chat, file tree or sidebar. Header and rail use the same width rule.
const (
	railDefaultWidth       float32 = 208
	railMinWidth           float32 = 160
	railMaxWidth           float32 = 360
	treeDefaultWidth       float32 = 248
	treeMinWidth           float32 = 150
	treeComfortWidth       float32 = 200
	treeMaxWidth           float32 = 600
	workspaceMinWidth      float32 = 500
	chatEditorDefaultWidth float32 = 620
)

func (a *desktop) railPaneLimits(room float32) ui.SplitLimits {
	route := a.route.Get()
	reserved := workspaceMinWidth + paneDividerWidth
	if route.ready && route.page == "chat" && route.explorer && route.conversation != nil && route.fullscreen == nil {
		reserved += treeComfortWidth + paneDividerWidth
	}
	return ui.SplitLimits{FirstMin: railMinWidth, FirstMax: max(railMinWidth, min(railMaxWidth, room-reserved))}
}

func (a *desktop) railVisibleWidth(room, preferred float32) float32 {
	l := a.railPaneLimits(room)
	return min(max(preferred, l.FirstMin), l.FirstMax)
}

func explorerPaneLimits(room float32) ui.SplitLimits {
	// Give the conversation/editor the majority of the interior. The
	// tree can still be wide on large displays, and restores on resize.
	return ui.SplitLimits{FirstMin: treeMinWidth, FirstMax: max(treeMinWidth,
		min(treeMaxWidth, room*0.4, room-workspaceMinWidth-paneDividerWidth))}
}

func chatEditorPaneLimits(room float32) ui.SplitLimits {
	// In a compact window the chat and editor must both remain usable.
	// Let their minima scale down together instead of squeezing the
	// editor to MyGo's bare 40-DIP minimum or overflowing the pane.
	rest := max(float32(0), room-paneDividerWidth)
	editorMin := min(float32(280), rest*0.42)
	return ui.SplitLimits{FirstMin: min(float32(320), rest-editorMin), FirstMax: 1000, SecondMin: editorMin}
}

// Editor subgroups use a symmetric minimum that can fit the actual pane,
// not the whole window. The native split still keeps its own 40-DIP edge.
func editorGroupPaneLimits(room, minimum, maximum float32) ui.SplitLimits {
	minimum = min(minimum, max(0, room-paneDividerWidth)/2)
	return ui.SplitLimits{FirstMin: minimum, FirstMax: maximum, SecondMin: minimum}
}

const (
	dataUpgradeRunning = "running"
	dataUpgradeFailed  = "failed"
)

// Keep the same window throughout upgrade; mount the normal shell only when
// the databases and preferences are ready. No controls can write while upgrading.
func (a *desktop) startupView() {
	ui.DynamicOn(a.dataUpgrade.Get, func(state string) {
		if state == "" {
			a.view()
			// The first actual chat frame gets priority over optional pet
			// and voice windows. AfterFrame requests no animation frames.
			ui.AfterFrame(func() {
				if a.ready && a.startupExtrasPending && a.win != nil {
					a.startupExtrasPending = false
					a.win.Update(a.startDesktopExtras)
				}
			})
			return
		}
		ui.Current().SetTheme(a.theme())
		ui.Column().Key("data-upgrade").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(padPage), s.Align(s.Center), s.Justify(s.Center), s.Gap(12)).Children(func() {
			if state == dataUpgradeFailed {
				notice("error", a.startupError, a.secondaryInk())
				uikit.Action(locales.Text("关闭"), uikit.ActionOptions{}).OnClick(a.shutdown)
				return
			}
			ui.Text(locales.Text("数据格式升级中…")).Style(s.FontSize(16), s.TextColor(s.Palette.Text))
			ui.ProgressBar(func() float64 {
				p := a.dataUpgradeProgress.Get()
				if p.Total <= 0 {
					return -1
				}
				return float64(p.Done) / float64(p.Total)
			}).Label(locales.Text("迁移进度")).Style(s.Width(280), s.Height(6))
			ui.Text(func() string { return migrationProgressText(a.dataUpgradeProgress.Get()) }).Style(s.FontSize(fsSmall), s.TextColor(a.secondaryInk()))
		})
	})
}

func migrationProgressText(p backend.MigrationProgress) string {
	var text string
	switch p.Phase {
	case backend.MigrationPreparing:
		text = locales.Text("正在准备迁移数据…")
	case backend.MigrationWorkspaces:
		text = locales.Text("正在检查工作区…")
	case backend.MigrationSessions:
		text = locales.Text("正在迁移会话…")
	case backend.MigrationVerifying:
		text = locales.Text("正在校验数据库…")
	case backend.MigrationCleaning:
		text = locales.Text("正在清理旧格式文件…")
	default:
		text = locales.Text("正在迁移并校验数据，请稍候。")
	}
	if p.Total > 0 {
		return fmt.Sprintf("%s  %d / %d", text, p.Done, p.Total)
	}
	return text
}

// view composes the window: header, mode rail and the active page. Every
// sub-view is a method so a page can be read (and ported) on its own.
func (a *desktop) view() {
	c := ui.Current()
	bar := c.TitleBar()
	// Native traffic lights and their inset can change in full screen. Refresh
	// only the header, leaving the active page and its editor state mounted.
	ui.Watch(bar.Get, func(_, _ ui.TitleBar) { a.touchUI("header") })
	a.route = ui.NewSignal(a.routeSnapshot())
	a.viewTabs = viewData[[]*conversation]{value: ui.NewSignalFunc(slices.Clone(a.tabs), nil)}
	a.viewPrefs = a.viewPrefsSnapshot()
	c.SetTheme(a.theme())
	ui.Watch(a.viewRevision("theme").Get, func(_, _ uint64) { c.SetTheme(a.theme()) })
	ui.Show(func() bool { return a.route.Get().ready }, a.globalShortcuts)
	a.mountNotices()
	railWidth, commitRail := uikit.Bind(&a.prefs.RailWidth)
	uikit.WindowSurface(func() {
		a.viewRegion("header", func() { a.headerBar(railWidth.Get) })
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
		ui.Column().Key("workspace-shell").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			a.chatBackgroundLayer()
			a.viewRegion("shell", func() {
				if a.prefs.TopNavigation {
					content()
					return
				}
				sidebar := func() { a.viewRegion("rail", a.rail) }
				if a.prefs.RailExpanded {
					ui.Split(railWidth, sidebar, content).Handle(uikit.SplitHandleWidth).LimitsFunc(a.railPaneLimits).Reset(railDefaultWidth).Label(locales.Text("导航侧栏宽度")).Key("rail-split").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).OnChange(func() {
						commitRail()
						a.scheduleGeometryPrefsSave()
					})
				} else {
					ui.Row().Key("collapsed-layout").Style(s.Grow(1), s.MinHeight(0), s.Align(s.Stretch)).Children(func() { sidebar(); content() })
				}
			})
		})
	})
	a.confirmation.Mount()
	a.gitDiffDialog()
	a.taskDetailDialog()
	a.taskLogDialog()
	a.viewRegion("ssh-auth", a.sshAuthDialog)
	a.updateDialog()
	a.releaseNotesDialog()
	a.viewRegion("delete-prompt", a.deleteUserMessageDialog)
	a.sessionRenameDialog()
	a.viewRegion("image-preview", a.imagePreviewDialog)
	ui.Show(a.petals.Get, a.petalsOverlay)
	fileRevision := a.viewRevision("active-file")
	uikit.Messages(func() float32 {
		top := max(headerBarHeight, bar.Get().Height)
		route := a.route.Get()
		if route.ready && route.page == "chat" && route.fullscreen == nil && route.explorer {
			fileRevision.Get()
			if a.activeFile() != nil {
				// An editor pane stacks its document tabs above its toolbar.
				top += editorTabStripHeight + fileEditorToolbarHeight
			}
		}
		return top
	})
}

// Until the usable composer is ready, use a static status in the normal
// shell instead of an empty main panel or a second animated splash.
func (a *desktop) startupBody() {
	ui.Column().Key("startup-body").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(padPage), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		if a.startupError != "" {
			notice("error", a.startupError, a.secondaryInk())
			return
		}
		ui.Text(locales.Text("正在加载…")).Style(s.FontSize(fsSmall), s.TextColor(a.secondaryInk()))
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
		a.panelPage(locales.Text("模型"), "", a.modelPageActions, a.modelsPageBody)
	case a.page == "mcp":
		a.panelPage(locales.Text("MCP 工具池"), locales.Text("支持 stdio、SSE 和 Streamable HTTP。配置自动保存，工具目录在新会话中更新。"), a.mcpPageActions, a.mcpPageBody)
	case a.page == "skills":
		a.panelPage(locales.Text("技能"), "", a.skillsPageActions, a.skillsPageBody)
	case a.page == "ssh":
		a.panelPage(locales.Text("SSH 授权"),
			locales.Text("在对话底部勾选服务器即可授权当前工作区。支持 Linux、macOS 和 Windows，密钥由 Ally 保管。"),
			a.sshPageActions, a.sshPageBody)
	case a.page == "plugins":
		a.panelPage(locales.Text("插件"), "", a.pluginPageActions, a.pluginsPageBody)
	case a.page == "tasks":
		a.panelPage(locales.Text("任务"), "", a.taskPageActions, a.tasksPageBody)
	case a.page == "stats":
		a.panelPage("Token", "", nil, a.statsPageBody)
	default:
		emptyState(locales.Text("页面不存在"), a.page, a.secondaryInk())
	}
}

// Keep page actions above the filters and the scrolling results.
func (a *desktop) panelPage(title, subtitle string, headerActions func(), body func()) {
	fixed := a.page == "models" || a.page == "mcp" || a.page == "skills" || a.page == "ssh" || a.page == "tasks" || a.page == "settings" || a.page == "plugins"

	o := uikit.PanelPageOptions{Title: title, Subtitle: subtitle, Icon: iconImage(a.page), HeaderActions: headerActions, Fixed: fixed}
	switch a.page {
	case "skills":
		o.Accessory = a.skillSourcesHelp
	case "plugins":
		o.Accessory = a.pluginCount
	case "mcp":
		o.Accessory = func() { a.viewRegion("mcp-content", a.mcpPoolChip) }
	}
	if !fixed {
		o.Scroll = a.pageScrollState(pagePane{})
	}
	uikit.PanelPage(o, body)
}

// pagePane identifies the current list or form within a management page.
// Rebuilding the same pane keeps its place; showing different content starts
// at the top. Only the active pane owns a scroll state, not a history of panes.
type pagePane struct {
	section, query string
	tab            int
}

func (a *desktop) pageScrollState(pane pagePane) *ui.ScrollState {
	if a.pageScroll == nil || a.pagePane != pane {
		a.pagePane = pane
		a.pageScroll = ui.NewScrollState()
	}
	return a.pageScroll
}

func (a *desktop) pageScroller(pane pagePane) ui.Element {
	return uikit.PageScroll(a.pageScrollState(pane))
}

// chatPage hosts the conversation, optional explorer tree and one or more editor groups.
func (a *desktop) editorLayoutView(scope editorScope, node *editorLayoutNode) {
	if node == nil {
		return
	}
	state := a.editorStates[scope.key()]
	if state == nil {
		a.editorLayoutNodeView(scope, node)
		return
	}
	// One registration for the whole area: a chord belongs to the window, and the
	// active pane's document is the one it saves.
	ui.Shortcut(ui.Cmd, ui.KeyS, a.saveFile)
	if state.PaneDragRevision == nil {
		state.PaneDragRevision = ui.NewSignal(uint64(0))
	}
	layoutView := ui.Column().Key("editor-layout-root-"+scope.key()).Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0))
	ui.Watch(state.PaneDragRevision.Get, func(_, _ uint64) { layoutView.Repaint() })
	if state.GroupBounds == nil {
		state.GroupBounds = map[int]func() ui.Rect{}
	} else {
		clear(state.GroupBounds)
	}
	layoutView.Children(func() { a.editorLayoutNodeView(scope, node) })
	state.LayoutBounds = layoutView.Bounds
	if state.PaneDrag.Active {
		a.resolveEditorPaneDrag(state)
	}
	layoutView.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if !state.PaneDrag.Active || !state.PaneDrag.Drop {
			return
		}
		zone := r
		switch state.PaneDrag.Direction {
		case splitLeft:
			zone.W *= 0.25
		case splitRight:
			zone.X += zone.W * 0.75
			zone.W *= 0.25
		case splitUp:
			zone.H *= 0.25
		case splitDown:
			zone.Y += zone.H * 0.75
			zone.H *= 0.25
		}
		theme := p.Theme()
		fill := theme.Resolve(theme.Background).Mix(theme.Resolve(theme.Accent), 0.38)
		p.Fill(zone, fill, 4)
	})
}

func (a *desktop) editorLayoutNodeView(scope editorScope, node *editorLayoutNode) {
	if node == nil {
		return
	}
	if node.leaf() {
		a.editorGroupView(scope, node.Group)
		return
	}
	key := fmt.Sprintf("editor-layout-%s-%d", scope.key(), node.ID)
	first := func() { a.editorLayoutNodeView(scope, node.First) }
	second := func() { a.editorLayoutNodeView(scope, node.Second) }
	size, commit := uikit.Bind(&node.SplitSize)
	vertical := node.Direction == splitDown || node.Direction == splitUp
	if vertical {
		ui.SplitVertical(size, first, second).Handle(uikit.SplitHandleWidth).LimitsFunc(func(room float32) ui.SplitLimits { return editorGroupPaneLimits(room, 180, 1200) }).Key(key).
			Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).OnChange(commit)
		return
	}
	ui.Split(size, first, second).Handle(uikit.SplitHandleWidth).LimitsFunc(func(room float32) ui.SplitLimits { return editorGroupPaneLimits(room, 220, 1400) }).Key(key).
		Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).OnChange(commit)
}

func (a *desktop) chatPage(width float32) {
	chat := func() { a.chatColumn(width) }
	t := a.current()
	if !a.explorer || t == nil {
		chat()
		return
	}
	if a.prefs.TreeWidth < treeMinWidth || a.prefs.TreeWidth > treeMaxWidth {
		a.prefs.TreeWidth = treeDefaultWidth
	}
	scope := editorScopeForTab(t)
	// Split sizes its first pane. RTL places the explorer on the right; restore
	// normal direction in the content pane before splitting chat and editors.
	ui.Column().Key("explorer-layout").Direction(ui.RightToLeft).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
		widthValue, commit := uikit.Bind(&a.prefs.TreeWidth)
		ui.Split(widthValue, func() {
			ui.Column().Direction(ui.LeftToRight).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				a.viewRegion("file-tree", a.fileTree)
				a.fileInfoDialog()
			})
		}, func() {
			ui.Column().Key("chat-editor-area-"+scope.key()).Direction(ui.LeftToRight).Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0)).Children(func() {
				// The shell decides whether chat or editors show; the editor area
				// rebuilds on its own when only the selected document changes, so a
				// click inside an editor never rebuilds the transcript.
				a.viewRegion("editor-layout", func() {
					if !a.hasEditorFiles(scope) {
						chat()
						return
					}
					state := a.editorState(scope)
					editorArea := func() {
						ui.Column().Key("editor-area").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0)).Children(func() {
							a.viewRegion("active-file", func() { a.editorLayoutView(scope, state.Layout) })
						})
					}
					if state.ChatVisible {
						chatWidth, commitChat := uikit.Bind(&state.ChatWidth)
						ui.Split(chatWidth, func() {
							ui.Column().Key("chat-pane").Style(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0)).Children(chat)
						}, editorArea).Handle(uikit.SplitHandleWidth).LimitsFunc(chatEditorPaneLimits).Reset(chatEditorDefaultWidth).Label(locales.Text("对话与编辑器宽度")).Key("chat-file-split").
							Style(s.Width(s.Fill), s.Height(s.Fill)).OnChange(commitChat)
						return
					}
					if state.ChatOnly {
						chat()
						return
					}
					editorArea()
				})
			})
		}).Handle(uikit.SplitHandleWidth).LimitsFunc(explorerPaneLimits).Reset(treeDefaultWidth).Label(locales.Text("文件栏宽度")).Key("explorer-split").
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
	chatView := ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerPress && ev.Button == 0 {
			a.activateChatContent(a.editorStates[editorScopeForTab(t).key()], true)
		}
	})
	// Read the laid-out chat pane, not the screen or the whole window. A
	// sidebar or editor split can change this size without remounting chat.
	chatView.Children(func() {
		paneWidth := uikit.LayoutWidth()
		a.chatMessages(t, width, paneWidth)
		// Keep the composer in one retained subtree. Only this slot's flex
		// sizing changes as the conversation starts, never the edit control.
		ui.Column().Key("composer-slot").Style(s.Width(s.Fill), s.AlignSelf(s.Center),
			s.MaxWidth(func() float32 { return chatLaneOuterWidth(paneWidth()) }), s.Dynamic(func() s.Attr {
				if t.homeComposer() {
					return s.Of(s.Grow(1), s.MinHeight(0), s.Padding(0, 0, heightHeader), s.Justify(s.Center))
				}
				return s.NoShrink(true)
			})).Children(func() {
			a.composer(t)
		})
	})
	// Keyboard navigation can move focus into the retained chat pane without
	// a pointer press or a layout rebuild. Route Find and Escape there too.
	ui.Watch(chatView.FocusWithin, func(focused, _ bool) {
		a.activateChatContent(a.editorStates[editorScopeForTab(t).key()], focused)
	})
}
