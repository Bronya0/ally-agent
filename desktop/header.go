// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/locales"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"ally-dev/desktop/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// headerBarHeight is the height of the window chrome: the header bar, and the
// title bar the window declares.
const headerBarHeight = 44

const headerTrafficLightGap float32 = 12

// headerBar is the 44px window chrome: wordmark, workspace tabs, workspace
// management, explorer toggle, update entry and the window buttons.
func (a *desktop) headerBar() {
	c := ui.Current()
	p := a.currentPalette()
	// macOS draws the traffic lights over the content of a hidden title bar.
	// Keep their room clear so no control sits under them, and start the drag
	// strip beside them; the bar is zero elsewhere and in full screen.

	bar := c.TitleBar().Peek()
	railWidth := widthRailCollapsed
	railSpan := railWidth
	if a.prefs.RailExpanded && !a.prefs.TopNavigation {
		railWidth = a.prefs.RailWidth
		railSpan = railWidth + railDividerWidth
	}
	if a.prefs.TopNavigation {
		railSpan = 80
	}
	minLeading := widthRailCollapsed
	if bar.Left > 0 {
		minLeading += headerTrafficLightGap
	}
	leading := max(minLeading, railSpan-bar.Left)
	if a.prefs.TopNavigation {
		leading = 80
		if bar.Left > 0 {
			leading += headerTrafficLightGap
		}
	}
	// The wordmark starts on the icon column when the rail is open, and is centred
	// in the 45 wide collapsed rail, where a left-aligned mark would read as
	// crowded to one side. The few DIPs it moves there are worth the balance.
	logoInset := float32(6) + railGutter
	logoAlign := style.Start
	if !a.prefs.RailExpanded || a.prefs.TopNavigation {
		logoInset, logoAlign = 0, style.Center
	}
	logoInset = max(float32(0), logoInset-bar.Left)
	if bar.Left > 0 && !a.prefs.TopNavigation {
		// macOS 隐藏标题栏：红绿灯是左边缘，logo 跟它们保持固定距离，不在
		// 侧栏那一列里居中，否则侧栏宽度一变它就跟着漂。
		logoInset, logoAlign = headerTrafficLightGap, style.Start
	}
	tabsStart := bar.Left + leading

	row := ui.Row().Style(style.Height(max(headerBarHeight, bar.Height)), style.NoShrink(true), style.Background(p.headerColor()), style.BorderWidth(0), style.BorderColor(style.Transparent)).Draw(func(painter *ui.Painter, r ui.Rect) {
		painter.Fill(ui.Rect{X: r.X + tabsStart, Y: r.Y + r.H - 1, W: max(float32(0), r.W-tabsStart), H: 1}, p.line, 0)
	})
	if bar.Left > 0 || bar.Right > 0 {

		row.Style(style.Padding(0, bar.Right, 0, bar.Left))
	}
	row.Unselectable().DragWindow().Children(func() {
		// The leading header column shares the rail's live width, including
		// its resize divider. Native traffic lights take precedence on macOS.

		ui.Row().Key("header-rail").Label(locales.Text("标题栏侧栏区")).Style(style.Width(leading), style.NoShrink(true), style.Height(style.Fill), style.Padding(0, 0, 0, logoInset), style.Align(style.Center)).Children(func() {
			logoWidth := float32(64)
			if a.prefs.RailExpanded && !a.prefs.TopNavigation {
				logoWidth = 52
			}
			if a.prefs.TopNavigation {
				logoWidth = 45
			}

			wordmark := ui.Column().Label(locales.Text("应用 Logo")).Style(style.Width(min(logoWidth, leading-logoInset)), style.Height(style.Fill), style.Justify(style.Center), style.Align(logoAlign)).Children(func() {
				colors := [4]style.Color{
					wordmarkGradientColor(p, 0.14),
					wordmarkGradientColor(p, 0.43),
					wordmarkGradientColor(p, 0.61),
					wordmarkGradientColor(p, 0.84),
				}
				ui.RichText(func() {
					ui.Text("A").Style(style.TextColor(colors[0]))
					ui.Text("l").Style(style.TextColor(colors[1]))
					ui.Text("l").Style(style.TextColor(colors[2]))
					ui.Text("y").Style(style.TextColor(colors[3]))
				}).Style(style.FontSize(logoFontSize), style.FontWeight(700), style.LetterSpacing(-0.4))
			})
			// The wordmark is the app's home entry, matching the first rail item:
			// it returns to the Agent page from wherever the user is.

			uikit.Tooltip(wordmark.Style(style.Cursor(style.CursorPointer)), locales.Text("点击 logo：回到 Agent 页面"))
			wordmark.OnClick(func() {
				a.changePage("chat")
			})
			if a.prefs.RailExpanded && !a.prefs.TopNavigation && a.version != "" {
				version := "v" + strings.TrimPrefix(a.version, "v")
				ui.ButtonBase().Key("header-version").Label(version).Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill), style.Padding(4, 0, 0, 0), style.Justify(style.Start), style.Cursor(style.CursorPointer)).OnClick(func() {
					c.OpenURL("https://github.com/Bronya0/ally-agent")
				}).Children(func() {
					ui.Text(version).Style(style.MinWidth(0), style.Grow(1), style.SingleLine(true), style.FontSize(fsTiny), style.TextColor(a.secondaryInk())).TooltipTruncated()
				})
			}
			if a.prefs.TopNavigation {
				a.topNavigationMenu()
			}
		})
		a.workspaceTabs()
		a.headerActions()
	})
}

// workspaceTabs draws open workspaces and their history-menu entry.
func (a *desktop) workspaceTabs() {
	c := ui.Current()
	selected := ui.NewSignal(a.active)
	ui.Watch(func() int {
		return slices.Index(a.viewTabs.get(), a.route.Get().conversation)
	}, func(i, _ int) { selected.Set(i) })
	canClose := func() bool { return len(a.viewTabs.get()) > 1 }
	dragging := false
	ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill), style.Overflow(style.Clip)).Children(func() {
		tabScroller(a.tabStripOf("header-tabs")).Style(style.MinWidth(0), style.Height(style.Fill)).Children(func() {
			ui.Row().Style(style.Height(style.Fill), style.Align(style.Stretch)).Children(func() {
				tabs := ui.TabsBase(selected)
				tabs.Reorder(func(from, to int) {
					active := a.current()
					a.tabs = ui.MoveItems(a.tabs, []int{from}, to)
					a.active = slices.Index(a.tabs, active)
					a.publishRoute()
				})
				tabs.List.Style(style.Height(style.Fill), style.Align(style.Stretch)).OnChange(func() {
					if !dragging {
						a.activateWorkspaceTab(selected.Peek())
					}
				}).Children(func() {
					ui.For(a.viewTabs.get, func(tab *conversation) *conversation { return tab }, func(tab *conversation) {
						row := tabs.Tab().OnClick(func() {
							index := slices.Index(a.tabs, tab)
							if index < 0 {
								return
							}
							// Reselecting the already active tab still returns to chat.
							// Switching to a different tab restores its own layout instead.
							if tab == a.current() && a.page == "chat" {
								scope := editorScopeForTab(tab)
								if state := a.editorStates[scope.key()]; state != nil && !state.ChatOnly && a.hasEditorFiles(scope) {
									a.activateChatContent(state, true)
									if !state.ChatVisible {
										a.hideFilePreview()
										a.refreshEditorLayout()
									}
								}
							}
							a.activateWorkspaceTab(index)
						}).OnDragging(func(started bool) {
							if started {
								dragging = true
								return
							}
							// MyGo selects the dropped tab. Restore Ally's active
							// selection after the drop without switching chats.
							c.Post(func() { selected.Set(a.active); dragging = false })
						})
						active := func() bool { return a.route.Get().conversation == tab }
						activity := tab.activityValue()
						busy := func() bool { v := activity.Get(); return v.busy || v.compact }
						uikit.WorkspaceTabOn(row, sessionTabLabel(tab), sessionTabTip(tab), active, busy, canClose, iconImage("close"), func() {
							a.closeWorkspaceTab(slices.Index(a.tabs, tab))
						}, a.secondaryInk()).Style(style.Height(style.Fill)).Label(locales.Text("工作区标签 ") + tab.ID)
					})
				})
				a.workspaceHistoryMenu(ui.Placement{Side: ui.SideBottom, Align: style.End, Offset: 6}, func(b ui.Element) {
					uikit.IconButtonOn(b.Disabled(!a.ready), locales.Text("打开工作区历史"), iconImage("plus"), 26, 26*uikit.IconGlyphScale, uikit.IconQuiet, a.secondaryInk())
				}).Style(style.AlignSelf(style.Center), style.MarginStart(4))
			})
		})
		// Leave the empty part of the header to the window drag handle.
		ui.Box().DragWindow().Style(style.Grow(1), style.MinWidth(24), style.Height(style.Fill), style.NoShrink(true))
	})
}

// openWorkspaceEntry opens a workspace every entry point shares: the header
// menu and the rail's workspace rows both land on this one function.
func (a *desktop) openWorkspaceEntry(workspace string) { a.newConversation(workspace) }

// workspaceAddTrigger styles the workspace entry: the header's first button and
// the folded rail's own draw the same glyph and open the same menu.
func (a *desktop) workspaceAddTrigger(b ui.Element) {
	addButtonOn(b.Disabled(!a.ready), locales.Text("添加工作区"), "addfolder", 30)
}

// Both workspace entries share the same menu builder. Their open flags belong
// to the controls, not global desktop state; MenuBase handles outside presses.
// at and self place the panel for the entry that opens it: the header's button
// drops it below, the folded rail opens it to the right.
func (a *desktop) workspaceHistoryMenu(place ui.Placement, trigger func(ui.Element)) ui.Element {
	return uikit.MenuButton(nil, uikit.MenuOptions{
		Width: 300, MaxHeight: 420, MaxHeightPercent: 85, NoScroll: true, Label: locales.Text("工作区历史菜单"),
		Placement: place,
	}, trigger, func(m *ui.MenuParts) {
		// The two entries that create a workspace stay on top while the history
		// under them scrolls.
		header := menuFixedGroup()
		header.Children(func() {
			uikit.MenuItem(m, "add", locales.Text("＋ 添加工作区"), uikit.MenuItemOptions{}, a.secondaryInk()).OnClick(a.chooseWorkspace)
			uikit.MenuItem(m, "temporary", locales.Text("临时工作区"), uikit.MenuItemOptions{}, a.secondaryInk()).OnClick(func() { a.newConversation("") })
			divider()
		})
		roots := a.workspaceHistoryRoots()
		// Same-named workspaces carry their path as a subtitle: a tooltip over the
		// row would cover the entry above it and read as a second highlight.
		counts := map[string]int{}
		for _, root := range roots {
			counts[filepath.Base(root)]++
		}
		rows := menuScrollingRows(85, 420, 90)
		rows.Children(func() {
			for _, root := range roots {
				root := root
				base := filepath.Base(root)
				opts := uikit.MenuItemOptions{Icon: iconImage("folderopen")}
				rowStyles := []style.Attr{style.Padding(0, 9)}
				if counts[base] > 1 {
					opts.Subtitle = root
				} else {
					rowStyles = append([]style.Attr{style.Height(32)}, rowStyles...)
				}
				item := uikit.MenuItem(m, root, base, opts, a.secondaryInk()).
					Label(locales.Text("打开工作区 ") + root)
				item.Style(rowStyles...)
				item.OnClick(func() { a.openWorkspaceEntry(root) })
				// The history entry carries the rail's own delete action: both lists
				// remove the same record, so neither should be the only way to do it.
				item.Children(func() {
					del := dangerIconAction("ws-history-del-"+root, locales.Text(workspaceDeleteHint), "close", 18, func() {
						a.removeWorkspaceHistory(root)
					})
					railHoverAction(del, hoverOrFocus(item), false)
				})
			}
			if len(roots) == 0 {
				muted(locales.Text("无历史记录"), fsSmall, a.secondaryInk()).Style(style.Padding(padRow))
			}
		})
	})
}

// headerActions draws the workspace history, explorer and window actions.
func (a *desktop) headerActions() {
	c := ui.Current()
	p := a.currentPalette()

	a.workspaceHistoryMenu(ui.Placement{Side: ui.SideBottom, Align: style.End, Offset: 6}, func(b ui.Element) {
		a.workspaceAddTrigger(b)
	})

	pageOK := a.page == "chat" || strings.HasPrefix(a.page, "plugin:")
	// The explorer toggle carries the theme colour even while it is off: a muted
	// glyph made the header's folder read as decoration. Off is half accent, on is
	// the full accent, so the state reads from the stroke alone — no fill behind it.
	tone := iconAccent
	if a.explorer {
		tone = iconAccentOn
	}
	explorer := iconButtonSized("files-toggle", locales.Text("打开工作区文件浏览器"), "folderopen", 30, tone, func() { a.setExplorerOpen(!a.explorer) })
	explorer.Disabled(!pageOK)

	ui.DynamicOn(func() string {
		tag := a.upd.status.signal().Get().Tag
		if tag == a.prefs.DismissedUpdateTag {
			return ""
		}
		return tag
	}, func(tag string) {
		if tag != "" {
			tip := locales.Text("发现新版本 ") + tag + locales.Text("，点击自动更新")
			uikit.Tooltip(uikit.Action(tip, uikit.ActionOptions{Tone: uikit.Success, Style: uikit.Secondary, Circle: true, Icon: iconImage("download")}).Key("update-badge").Style(style.Width(30), style.Height(30)).Style(style.AlignSelf(style.Center)).OnClick(a.startUpdate), tip)
		} else {
			iconButton("github", locales.Text("打开 GitHub 项目主页"), "github", func() {
				c.OpenURL("https://github.com/Bronya0/ally-agent")
			}).Style(style.TextColor(p.muted))
		}
	})

	// The header draws these itself unless the system already shows them:
	// macOS keeps its traffic lights, and its title bar room is never zero.

	if bar := c.TitleBar().Peek(); a.win != nil && bar.Height == 0 && bar.Left == 0 && bar.Right == 0 {
		windowAction("window-min", locales.Text("最小化"), "min", p.headerColor(), func() { a.win.Minimize() }, a.secondaryInk())
		windowAction("window-max", locales.Text("最大化"), "max", p.headerColor(), func() {
			if a.win.IsMaximized() {
				a.win.Unmaximize()
			} else {
				a.win.Maximize()
			}
		}, a.secondaryInk())
		closeLabel := locales.Text("退出应用")
		if a.closeHidesToTray() {
			closeLabel = locales.Text("隐藏到系统托盘")
		}
		closeBtn := windowButton("window-close", closeLabel, "close", p.headerColor(), true, func() { a.win.Close() }, a.secondaryInk())
		_ = closeBtn
	}
}

func workspaceLabel(root string) string {
	if root == "" {
		return locales.Text("未选择工作区")
	}
	if tempWorkspace(root) {
		return locales.Text("临时")
	}
	return filepath.Base(root)
}

// sessionTabLabel identifies the workspace; conversation titles stay in the
// session list and can change independently of the title bar.
func sessionTabLabel(tab *conversation) string {
	if tab == nil {
		return workspaceLabel("")
	}
	if tempWorkspace(tab.Workspace) {
		return locales.Text("临时工作区")
	}
	return workspaceLabel(tab.Workspace)
}

func sessionTabTip(tab *conversation) string {
	if tab == nil {
		return workspaceTip("")
	}
	return workspaceTip(tab.Workspace)
}

func workspaceTip(root string) string {
	if root == "" {
		return locales.Text("未选择工作区")
	}
	return root
}

// tempWorkspace reports a sandbox directory the app created and owns. The name
// is the only marker, and DeleteTempWorkspace guards on the same prefix.
func tempWorkspace(root string) bool {
	return strings.HasPrefix(strings.ToLower(filepath.Base(filepath.Clean(root))), "ally-temp-")
}

// removeTempWorkspace deletes a sandbox after its last tab closed. A temporary
// workspace can carry several sessions, and removing the directory with the
// first closed tab left the rest reading a folder that no longer existed.
func (a *desktop) removeTempWorkspace(root string) {
	if a.core == nil || !tempWorkspace(root) {
		return
	}
	go func(path string) {
		if err := a.core.DeleteTempWorkspace(path); err != nil {
			a.fail(err)
		}
	}(root)
}

func (a *desktop) closeWorkspaceTab(index int) {
	if root := a.detachWorkspaceTab(index); root != "" {
		a.removeTempWorkspace(root)
	}
}

// detachWorkspaceTab removes the tab and returns a temporary directory when
// its last reference in the tab strip is gone.
func (a *desktop) detachWorkspaceTab(index int) string {
	if a.closing || index < 0 || index >= len(a.tabs) || len(a.tabs) <= 1 {
		return ""
	}
	t := a.tabs[index]
	if t.Busy || (t.UI != nil && t.UI.CompactBusy) {
		return ""
	}
	stillOpen := false
	for i, tab := range a.tabs {
		if i != index && sameWorkspace(tab.Workspace, t.Workspace) {
			stillOpen = true
			break
		}
	}
	scope := editorScopeForTab(t)
	// A closed tab can no longer own an unsaved buffer. Let the user
	// save it or explicitly discard it from its file tab before closing.
	for _, file := range a.editorDocuments(scope) {
		if file.Saving.Peek() || file.Editor != nil && file.Editor.Buffer != nil && file.Editor.Buffer.Modified() {
			if file.Saving.Peek() {
				a.notify(locales.Text("文件正在保存，请稍后关闭"))
			} else {
				a.notify(locales.Text("未保存的文件") + "：" + file.Path)
			}
			return ""
		}
	}
	previous := a.current()
	if previous == t {
		a.clearFileInfo()
		a.closeFilePrompt()
		if a.filesF.Search.Query != "" {
			a.resetFileSearch()
		}
	}
	a.rememberSession(t)
	a.tabs = slices.Delete(a.tabs, index, index+1)
	a.refreshNativeTray()
	a.releaseWorkspaceFile(scope)
	if !stillOpen {
		a.releaseWorkspaceFileTree(t.Workspace)
	}
	sessionStillOpen := false
	for _, tab := range a.tabs {
		if tab.ID == t.ID {
			sessionStillOpen = true
			break
		}
	}
	if !sessionStillOpen {
		releaseCommandDetails(t)
		a.releaseSessionHTMLPreviews(t.ID)
	}
	if index < a.active {
		a.active--
	}
	if a.active >= len(a.tabs) {
		a.active = len(a.tabs) - 1
	}
	if next := a.current(); next != previous {
		a.activateTab(a.active)
		if a.page == "chat" {
			a.refreshFiles()
			a.refreshSessionFooter(next)
			a.refreshGit(next)
		}
	} else {
		a.publishRoute()
	}
	a.releaseMemory()
	if !stillOpen && tempWorkspace(t.Workspace) {
		return t.Workspace
	}
	return ""
}

// updateDialog mirrors the original card modal: progress, state text, and the
// action row that changes with the update lifecycle.
func (a *desktop) updateDialog() {
	c := ui.Current()
	p := a.currentPalette()
	a.modalCard(&a.upd.Open, 460, func() {
		a.upd.status.show(func(u updateStatus) {
			ui.Column().Style(style.Gap(gapSection)).Children(func() {
				ui.Row().Style(style.Align(style.Center)).Children(func() {
					ui.Text(locales.Text("软件更新")).Style(style.FontSize(fsDialogTitle), style.FontWeight(style.Bold))
					ui.Spacer()
					iconAction("update-close", locales.Text("关闭"), "close", 24, func() {
						if !u.installing() {
							a.upd.Open.Set(false)
						}
					}).Disabled(u.installing())
				})

				switch u.State {
				case "checking":
					busyRow(locales.Text("正在检查更新…"), a.secondaryInk())
				case "downloading", "extracting":
					ui.Text(map[string]string{"downloading": locales.Text("正在下载更新…"), "extracting": locales.Text("正在解压更新…")}[u.State])

					ui.Text(locales.Text("版本 ")+u.Tag).Style(style.FontSize(fsCaption), style.TextColor(p.muted))
					value := u.Progress / 100
					if value < 0 || value > 1 {
						value = -1
					}
					uikit.Progress(value).Label(locales.Text("更新进度"))
					ui.Row().Children(func() {
						label := fmt.Sprintf("%.0f%%", u.Progress)
						if u.Progress < 0 {
							label = locales.Text("已下载 ") + fmtBytes(u.BytesNow)
						}

						ui.Text(label).Style(style.FontSize(fsCaption), style.TextColor(p.muted))
						ui.Spacer()
						if u.BytesTotal > 0 {

							ui.Text(fmtBytes(u.BytesNow)+" / "+fmtBytes(u.BytesTotal)).Style(style.FontSize(fsCaption), style.TextColor(p.muted))
						}
					})
				case "available":
					ui.Text(locales.Text("发现新版本 ") + u.Tag)
					if !u.CanAuto {
						fieldNote(locales.Text("当前平台请下载压缩包后手动更新。"), a.secondaryInk())
					}
				case "ready":
					ui.Text(locales.Text("新版本 ") + u.Tag + locales.Text(" 已下载完成"))
					fieldNote(updateReadyNote(runtime.GOOS), a.secondaryInk())
				case "preparing":
					busyRow(locales.Text("正在保存会话与设置…"), a.secondaryInk())
				case "applying":
					busyRow(locales.Text("正在应用更新…"), a.secondaryInk())
				case "restarting":
					label := locales.Text("正在重启 Ally…")
					if runtime.GOOS == "windows" {
						label = locales.Text("更新已安装，正在退出；请重新打开 Ally。")
					}
					busyRow(label, a.secondaryInk())
				case "error":
					ui.Text(locales.Text("更新失败")).Style(style.TextColor(style.Palette.Danger))
					ui.Text(u.Error).Style(style.FontSize(fsTiny), style.TextColor(style.Palette.Danger)).Selectable()
				case "latest":
					ui.Text(locales.Text("已是最新版本")).Style(style.TextColor(style.Palette.Success))
				}
				ui.Row().Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {

					services := c
					flat(locales.Text("发行说明")).OnClick(func() {
						services.OpenURL("https://github.com/Bronya0/ally-agent/releases")
					})
					flat(locales.Text("项目主页")).OnClick(func() { services.OpenURL("https://github.com/Bronya0/ally-agent") })
					ui.Spacer()
					switch {
					case u.Busy:
						if u.State == "downloading" || u.State == "extracting" {
							flat(locales.Text("取消下载")).Disabled(u.Cancelling).OnClick(func() {
								if a.core != nil && a.core.CancelUpdate() {
									a.upd.status.change(func(s *updateStatus) { s.Cancelling = true })
								}
							})
						}
					case u.State == "available":
						flat(locales.Text("稍后")).OnClick(func() { a.upd.Open.Set(false) })
						if u.CanAuto {
							primary(locales.Text("下载更新")).OnClick(func() { a.startUpdate() })
						} else {
							primary(locales.Text("前往下载")).OnClick(func() { services.OpenURL("https://github.com/Bronya0/ally-agent/releases/tag/" + u.Tag) })
						}
					case u.State == "ready":
						flat(locales.Text("跳过此版本")).OnClick(a.skipUpdate)
						flat(locales.Text("稍后")).OnClick(func() { a.upd.Open.Set(false) })
						primary(updateApplyLabel(runtime.GOOS)).OnClick(a.applyUpdate)
					case u.State == "error":
						flat(fmt.Sprint(locales.Text("关闭"))).OnClick(func() { a.upd.Open.Set(false) })
						primary(locales.Text("重试")).OnClick(func() {
							if u.Applied || u.RetryApply {
								a.applyUpdate()
							} else {
								a.startUpdate()
							}
						})
					default:
						if u.State == "latest" {
							flat(locales.Text("关闭")).OnClick(func() { a.upd.Open.Set(false) })
						}
					}
				})
			})
		})
	}, func() {
		// Escape and backdrop presses must respect the same lock as close:
		// editing again after the update save barrier would lose changes.
		if a.upd.status.peek().installing() {
			a.upd.Open.Set(true)
		}
	})
}

// togglePetals is a small decorative switch on the welcome page: clicking the
// avatar or wordmark turns the falling-petal overlay on or off.
func (a *desktop) togglePetals() {
	a.petals.Set(!a.petals.Peek())
}
