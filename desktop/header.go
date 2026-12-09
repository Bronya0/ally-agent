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
	backend "ally-dev/internal/app"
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

	// One read: the header is rebuilt when the window's chrome or the prefs change.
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
			if bar.Left > 0 && !a.prefs.TopNavigation {
				logoWidth = leading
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
	strip := a.tabStripOf("header-tabs")
	positions := make(map[string]func() ui.Rect, len(a.tabs))
	drop := ui.NewSignal("")
	ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill), style.Overflow(style.Clip)).Children(func() {
		tabScroller(strip).Style(style.MinWidth(0), style.Height(style.Fill)).Children(func() {
			ui.Row().Style(style.Height(style.Fill), style.Align(style.Stretch)).Children(func() {
				tabElements := make([]ui.Element, 0, len(a.tabs))
				for i, tab := range a.tabs {
					el := uikit.WorkspaceTab(sessionTabLabel(tab), sessionTabTip(tab), i == a.active, tab.Busy, len(a.tabs) > 1, iconImage("close"), func() {
						if !strip.gesture.Panning {
							if a.page != "chat" || i != a.active {
								a.hideFilePreview()
							}
							a.page = "chat"
							if state := a.editorStates[workspaceKey(tab.Workspace)]; state != nil && a.hasEditorFiles(tab.Workspace) {
								state.ChatOnly = true
							}
							a.activateWorkspaceTab(slices.Index(a.tabs, tab))
						}
					}, func() { a.closeWorkspaceTab(slices.Index(a.tabs, tab)) }, nil, a.secondaryInk()).Key("wtab-" + tab.ID).Style(style.Height(style.Fill)).Label(locales.Text("工作区标签 ") + tab.ID)
					positions[tab.ID] = el.Bounds
					tabElements = append(tabElements, el)
					el.DrawOver(func(p *ui.Painter, r ui.Rect) {
						target := drop.Peek()
						if target == "" || target == strip.pressID {
							return
						}
						x := r.X - 2
						if target == tabDropAtEnd && i == len(a.tabs)-1 {
							x = r.X + r.W - 2
						} else if target != tab.ID {
							return
						}
						p.Fill(ui.Rect{X: x, Y: r.Y + 5, W: 4, H: r.H - 10}, style.Palette.Accent, 2)
					})
					var origin ui.Point
					insertion := -1
					el.OnPointer(func(ev ui.PointerEvent) {
						if ev.Button != 0 {
							return
						}
						switch ev.Kind {
						case ui.PointerPress:
							strip.pressID, origin, insertion = tab.ID, ev.Window, -1
							strip.gesture.Panning = false
						case ui.PointerMove:
							if strip.pressID != tab.ID {
								return
							}
							dx, dy := ev.Window.X-origin.X, ev.Window.Y-origin.Y
							if !strip.gesture.Panning && (absTabDelta(dx) < tabReorderDragSlop || absTabDelta(dx) < absTabDelta(dy)) {
								return
							}
							strip.gesture.Panning = true
							strip.positions = strip.positions[:0]
							for _, item := range a.tabs {
								if get := positions[item.ID]; get != nil {
									r := get()
									strip.positions = append(strip.positions, tabPosition{id: item.ID, x: r.X, width: r.W})
								}
							}
							insertion = conversationTabInsertionIndex(a.tabs, strip.positions, tab.ID, ev.Window.X, tabReorderHysteresis)
							if insertion >= 0 {
								drop.Set(conversationTabDropTarget(a.tabs, tab.ID, insertion))
							}
						case ui.PointerRelease, ui.PointerCancel:
							if strip.pressID != tab.ID {
								return
							}
							strip.pressID = ""
							drop.Set("")
							if ev.Kind == ui.PointerRelease && strip.gesture.Panning && insertion >= 0 {
								var moved bool
								a.active, _, moved = moveOpenConversationTabToIndex(a.tabs, strip.positions, a.active, tab.ID, insertion)
								if moved {
									a.publishRoute()
								}
							}
							c.Post(func() { strip.gesture.Panning = false })
						}
					})
				}
				// The insertion marker is painted over the tabs, so a new target
				// repaints them instead of rebuilding the strip.
				ui.Watch(drop.Get, func(_, _ string) {
					for _, tabElement := range tabElements {
						tabElement.Repaint()
					}
				})
				a.workspaceHistoryMenu(ui.Placement{Side: ui.SideBottom, Align: style.End, Offset: 6}, func(b ui.Element) {
					uikit.IconButtonOn(b.Disabled(!a.ready), locales.Text("打开工作区历史"), iconImage("plus"), 26, 26*uikit.IconGlyphScale, uikit.IconQuiet, a.secondaryInk())
				}).Style(style.AlignSelf(style.Center), style.MarginStart(4))
			})
		})
		// A scroll surface takes pointer presses even where it has no tabs.
		// Leave the empty part of the header to a dedicated drag handle.
		ui.Box().DragWindow().Style(style.Grow(1), style.MinWidth(24), style.Height(style.Fill), style.NoShrink(true))
	})
}

func absTabDelta(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

const tabReorderHysteresis float32 = 8
const tabReorderDragSlop float32 = 10
const tabDropAtEnd = "\x00end"

func conversationTabDropTarget(tabs []*conversation, draggedID string, destination int) string {
	from := -1
	for i, tab := range tabs {
		if tab != nil && tab.ID == draggedID {
			from = i
			break
		}
	}
	if from < 0 {
		return ""
	}
	if destination == from {
		return draggedID
	}
	if destination < from {
		return tabs[destination].ID
	}
	if destination+1 < len(tabs) {
		return tabs[destination+1].ID
	}
	return tabDropAtEnd
}

func conversationTabInsertionIndex(tabs []*conversation, positions []tabPosition, draggedID string, pointerX, hysteresis float32) int {
	if len(tabs) < 2 || len(positions) != len(tabs) {
		return -1
	}
	from := -1
	for i, tab := range tabs {
		if tab != nil && tab.ID == draggedID {
			from = i
			break
		}
	}
	if from < 0 {
		return -1
	}
	current := from
	newIndex := 0
	x := positions[0].x
	virtualIndex := 0
	leftBarrier, rightBarrier := float32(-1<<30), float32(1<<30)
	for i, tab := range tabs {
		if tab.ID == draggedID {
			continue
		}
		mid := x + positions[i].width/2
		if virtualIndex == current-1 {
			leftBarrier = mid
		}
		if virtualIndex == current {
			rightBarrier = mid
		}
		if pointerX >= mid {
			newIndex++
		}
		virtualIndex++
		x += positions[i].width
	}
	if newIndex > current && pointerX < rightBarrier+hysteresis {
		newIndex = current
	} else if newIndex < current && pointerX > leftBarrier-hysteresis {
		newIndex = current
	}
	return newIndex
}

func moveOpenConversationTabToIndex(tabs []*conversation, positions []tabPosition, active int, fromID string, destination int) (int, map[string]tabReorderMotion, bool) {
	if len(tabs) < 2 || len(positions) != len(tabs) {
		return active, nil, false
	}
	from := -1
	for i, tab := range tabs {
		if tab != nil && tab.ID == fromID {
			from = i
			break
		}
	}
	if from < 0 || destination < 0 || destination >= len(tabs) || from == destination {
		return active, nil, false
	}
	byID := make(map[string]tabPosition, len(positions))
	for i, tab := range tabs {
		if tab != nil {
			byID[tab.ID] = positions[i]
		}
	}
	dragged := tabs[from]
	if from < destination {
		copy(tabs[from:destination], tabs[from+1:destination+1])
	} else {
		copy(tabs[destination+1:from+1], tabs[destination:from])
	}
	tabs[destination] = dragged
	if active == from {
		active = destination
	} else {
		if from < active {
			active--
		}
		if destination <= active {
			active++
		}
	}
	newX := positions[0].x
	motions := make(map[string]tabReorderMotion, len(tabs)-1)
	for _, tab := range tabs {
		old := byID[tab.ID]
		if tab.ID != fromID {
			if delta := old.x - newX; delta > 0.5 || delta < -0.5 {
				motions[tab.ID] = tabReorderMotion{offset: delta}
			}
		}
		newX += old.width
	}
	if len(motions) == 0 {
		motions = nil
	}
	return active, motions, true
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

	services := c
	if a.upd.Tag != "" && a.upd.Tag != a.prefs.DismissedUpdateTag {
		tip := locales.Text("发现新版本 ") + a.upd.Tag + locales.Text("，点击自动更新")

		uikit.Tooltip(uikit.Action(tip, uikit.ActionOptions{Tone: uikit.Success, Style: uikit.Secondary, Circle: true, Icon: iconImage("download")}).Key("update-badge").Style(style.Width(30), style.Height(30)).Style(style.AlignSelf(style.Center)).OnClick(func() { a.startUpdate() }), tip)
	} else {

		iconButton("github", locales.Text("打开 GitHub 项目主页"), "github", func() {
			services.OpenURL("https://github.com/Bronya0/ally-agent")
		}).Style(style.TextColor(p.muted))
	}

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
	if t.Busy {
		return ""
	}
	previous := a.current()
	a.rememberSession(t)
	a.tabs = slices.Delete(a.tabs, index, index+1)
	a.refreshNativeTray()
	stillOpen := false
	for _, tab := range a.tabs {
		if sameWorkspace(tab.Workspace, t.Workspace) {
			stillOpen = true
			break
		}
	}
	if !stillOpen {
		a.releaseWorkspaceFileTree(t.Workspace)
		files := a.editorDocuments(t.Workspace)
		allClean := true
		for _, file := range files {
			if file.Saving || file.Editor != nil && file.Editor.Buffer != nil && file.Editor.Buffer.Modified() {
				allClean = false
				break
			}
		}
		if allClean {
			a.releaseWorkspaceFile(t.Workspace)
		}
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
		ui.Column().Style(style.Gap(gapSection)).Children(func() {
			ui.Row().Style(style.Align(style.Center)).Children(func() {
				ui.Text(locales.Text("软件更新")).Style(style.FontSize(fsDialogTitle), style.FontWeight(style.Bold))
				ui.Spacer()
				iconAction("update-close", locales.Text("关闭"), "close", 24, func() {
					if !a.upd.installing() {
						a.setSurface(&a.upd.Open, false)
						a.touchUI("update-dialog")
					}
				}).Disabled(a.upd.installing())
			})
			switch a.upd.State {
			case "downloading", "extracting", "preparing", "applying", "restarting", "ready", "error", "latest", "checking", "available":
			default:
				a.upd.State = "idle"
			}

			switch a.upd.State {
			case "checking":
				busyRow(locales.Text("正在检查更新…"), a.secondaryInk())
			case "downloading", "extracting":
				ui.Text(map[string]string{"downloading": locales.Text("正在下载更新…"), "extracting": locales.Text("正在解压更新…")}[a.upd.State])

				ui.Text(locales.Text("版本 ")+a.upd.Tag).Style(style.FontSize(fsCaption), style.TextColor(p.muted))
				value := a.upd.Progress / 100
				if value < 0 || value > 1 {
					value = -1
				}
				uikit.Progress(value).Label(locales.Text("更新进度"))
				ui.Row().Children(func() {
					label := fmt.Sprintf("%.0f%%", a.upd.Progress)
					if a.upd.Progress < 0 {
						label = locales.Text("已下载 ") + fmtBytes(a.upd.BytesNow)
					}

					ui.Text(label).Style(style.FontSize(fsCaption), style.TextColor(p.muted))
					ui.Spacer()
					if a.upd.BytesTotal > 0 {

						ui.Text(fmtBytes(a.upd.BytesNow)+" / "+fmtBytes(a.upd.BytesTotal)).Style(style.FontSize(fsCaption), style.TextColor(p.muted))
					}
				})
			case "available":
				ui.Text(locales.Text("发现新版本 ") + a.upd.Tag)
				if !a.upd.CanAuto {
					fieldNote(locales.Text("当前平台请下载压缩包后手动更新。"), a.secondaryInk())
				}
			case "ready":
				ui.Text(locales.Text("新版本 ") + a.upd.Tag + locales.Text(" 已下载完成"))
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
				ui.Text(a.upd.Error).Style(style.FontSize(fsTiny), style.TextColor(style.Palette.Danger)).Selectable()
			case "latest":
				ui.Text(locales.Text("已是最新版本")).Style(style.TextColor(style.Palette.Success))
			}
			if a.upd.Note != "" && a.upd.State != "error" {
				fieldNote(a.upd.Note, a.secondaryInk())
			}
			ui.Row().Style(style.Gap(gapField), style.Align(style.Center)).Children(func() {

				services := c
				flat(locales.Text("发行说明")).OnClick(func() {
					services.OpenURL("https://github.com/Bronya0/ally-agent/releases")
				})
				flat(locales.Text("项目主页")).OnClick(func() { services.OpenURL("https://github.com/Bronya0/ally-agent") })
				ui.Spacer()
				switch {
				case a.upd.Busy:
					if a.upd.State == "downloading" || a.upd.State == "extracting" {
						flat(locales.Text("取消下载")).Disabled(a.upd.Cancelling).OnClick(func() {
							if a.core.CancelUpdate() {
								a.upd.Cancelling = true
							}
						})
					}
				case a.upd.State == "available":
					flat(locales.Text("稍后")).OnClick(func() { a.setSurface(&a.upd.Open, false); a.touchUI("update-dialog") })
					if a.upd.CanAuto {
						primary(locales.Text("下载更新")).OnClick(func() { a.startUpdate() })
					} else {
						primary(locales.Text("前往下载")).OnClick(func() { services.OpenURL("https://github.com/Bronya0/ally-agent/releases/tag/" + a.upd.Tag) })
					}
				case a.upd.State == "ready":
					flat(locales.Text("跳过此版本")).OnClick(a.skipUpdate)
					flat(locales.Text("稍后")).OnClick(func() { a.setSurface(&a.upd.Open, false); a.touchUI("update-dialog") })
					primary(updateApplyLabel(runtime.GOOS)).OnClick(a.applyUpdate)
				case a.upd.State == "error":
					flat(fmt.Sprint(locales.Text("关闭"))).OnClick(func() { a.setSurface(&a.upd.Open, false); a.touchUI("update-dialog") })
					primary(locales.Text("重试")).OnClick(func() {
						if a.upd.Applied || a.upd.RetryApply {
							a.applyUpdate()
						} else {
							a.startUpdate()
						}
					})
				default:
					if a.upd.State == "latest" {
						flat(locales.Text("关闭")).OnClick(func() { a.setSurface(&a.upd.Open, false); a.touchUI("update-dialog") })
					}
				}
			})
		})
	})
	_ = backend.UpdateDownloadResult{}
}

// togglePetals is a small decorative switch on the welcome page: clicking the
// avatar or wordmark turns the falling-petal overlay on or off.
func (a *desktop) togglePetals() {
	a.petals = !a.petals
	// The overlay lives in its own retained region: without a revision bump
	// the mounted layer keeps whatever it built on the previous click.
	a.touchUI("petals")
}
