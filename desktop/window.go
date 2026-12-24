// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"fmt"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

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
	uikit.WindowSurface(func() {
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
				ui.Split(width, sidebar, content).Handle(uikit.SplitHandleWidth).Limits(ui.SplitLimits{FirstMin: 160, FirstMax: 360}).Key("rail-split").Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).OnChange(func() {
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

	o := uikit.PanelPageOptions{Title: title, Subtitle: subtitle, HeaderActions: headerActions, Fixed: fixed}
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
		ui.SplitVertical(size, first, second).Handle(uikit.SplitHandleWidth).Limits(ui.SplitLimits{FirstMin: 180, FirstMax: 1200}).Key(key).
			Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).OnChange(commit)
		return
	}
	ui.Split(size, first, second).Handle(uikit.SplitHandleWidth).Limits(ui.SplitLimits{FirstMin: 220, FirstMax: 1400}).Key(key).
		Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).OnChange(commit)
}

func (a *desktop) chatPage(width float32) {
	chat := func() { a.chatColumn(width) }
	t := a.current()
	if !a.explorer || t == nil {
		chat()
		return
	}
	if a.prefs.TreeWidth < 150 || a.prefs.TreeWidth > 600 {
		a.prefs.TreeWidth = 270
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
						}, editorArea).Handle(uikit.SplitHandleWidth).Limits(ui.SplitLimits{FirstMin: 320, FirstMax: 1000}).Key("chat-file-split").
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
		}).Handle(uikit.SplitHandleWidth).Limits(ui.SplitLimits{FirstMin: 150, FirstMax: 600}).Key("explorer-split").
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
	paneSize := chatView.Size()
	paneWidth := func() float32 { return paneSize.Get().Width }
	chatView.Children(func() {
		a.chatMessages(t, width, paneWidth)
		// Keep the composer in one retained subtree. Only this slot's flex
		// sizing changes as the conversation starts, never the edit control.
		ui.Column().Key("composer-slot").Style(s.Width(s.Fill), s.AlignSelf(s.Center),
			s.MaxWidth(func() float32 { return chatComposerMaxWidth(paneWidth()) }), s.Dynamic(func() s.Attr {
				if t.homeComposer() {
					return s.Of(s.Grow(1), s.MinHeight(0), s.Padding(0, 0, heightHeader), s.Justify(s.Center))
				}
				return s.NoShrink(true)
			})).Children(func() {
			ui.Show(t.homeComposer, func() { a.homeChatTitle(t) })
			a.composer(t)
		})
	})
	// Keyboard navigation can move focus into the retained chat pane without
	// a pointer press or a layout rebuild. Route Find and Escape there too.
	ui.Watch(chatView.FocusWithin, func(focused, _ bool) {
		a.activateChatContent(a.editorStates[editorScopeForTab(t).key()], focused)
	})
}
