// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	backend "ally-dev/internal/app"
	"errors"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func fileParent(path string) string {
	return strings.Trim(filepath.ToSlash(filepath.Dir(path)), "/")
}

func normalizeExplorerPath(path string) string {
	path = filepath.ToSlash(filepath.Clean(path))
	return strings.TrimPrefix(path, "./")
}

// editorShown reports whether the file panel shows the code editor rather than a
// preview. Only then does the editor own the find shortcut: every preview kind
// draws its own view and the editor's bar would be built behind it.
func editorShown(file *workspaceFile) bool {
	return file != nil && file.PreviewError == "" && file.PreviewPath == "" && file.PreviewHTML == "" && !workspaceFileKindForPath(file.Path).isOfficeDocument() && !file.MarkupPreview
}

// Give all controls breathing room between the tab strip and toolbar dividers.
const (
	fileEditorToolbarInset  = uikit.PaneToolbarInset
	fileEditorToolbarHeight = uikit.PaneToolbarHeight
)

// editorTabStripHeight is the document tab row above one editor group.
const editorTabStripHeight = uikit.DocumentTabsHeight

// fileNeedsWebView reports whether showing the file needs the workspace's one
// embedded preview slot. Markdown draws in the window, so several panes can show
// their own without competing for it.
func fileNeedsWebView(file *workspaceFile) bool {
	if file == nil {
		return false
	}
	kind := workspaceFileKindForPath(file.Path)
	if kind == workspaceFileMarkdown {
		return false
	}
	if kind.isOfficeDocument() {
		return true
	}
	return file.PreviewPath != "" || file.PreviewHTML != "" || file.MarkupPreview
}

func inactiveWebViewPreviewPlaceholder(file *workspaceFile, allowed bool) bool {
	return fileNeedsWebView(file) && !allowed
}

// editorGroupView draws one editor pane: its document tabs and the active file.
func (a *desktop) editorGroupView(scope editorScope, group int) {
	state := a.editorStates[scope.key()]
	if state == nil || state.Groups[group] == nil || !editorLayoutHasGroup(state.Layout, group) {
		return
	}
	pane := state.Groups[group]
	border := s.Palette.Border
	if state.ActiveGroup == group {
		border = s.Palette.Accent
	}
	if state.PaneDragRevision == nil {
		state.PaneDragRevision = ui.NewSignal(uint64(0))
	}
	groupView := ui.Column().Key(fmt.Sprintf("editor-group-%s-%d", scope.key(), group)).Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0))
	ui.Watch(state.PaneDragRevision.Get, func(_, _ uint64) { groupView.Repaint() })
	groupView.OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind != ui.PointerPress || ev.Button != 0 {
			return
		}
		// A press on a tab must reach the tab's own click handler before
		// selecting the group's current document rebuilds this pane.
		if bounds := groupView.Bounds(); ev.Window.Y < bounds.Y+editorTabStripHeight {
			return
		}
		state.ActiveGroupPinned = false
		if state.ActiveGroup == group && !state.ChatOnly {
			return
		}
		a.selectEditorDocument(scope, pane.Active, group, false)
	})
	groupView.Children(func() {
		// One region per pane: a document switch rebuilds this pane only, so the
		// other panes keep their mounted previews.
		a.viewRegion(editorGroupRegion(scope, group), func() {
			strip := &pane.strip
			if pane.TabBounds == nil {
				pane.TabBounds = map[string]func() ui.Rect{}
			}
			clear(pane.TabBounds)
			drop := ui.NewSignal("")
			uikit.DocumentTabsBar(border, func() {
				tabScroller(strip).Style(s.Grow(1), s.MinWidth(0), s.Height(35)).Children(func() {
					tabElements := make([]ui.Element, 0, len(pane.Tabs))
					ui.Row().Style(s.Height(35), s.Gap(gapTight), s.Align(s.Center)).Children(func() {
						for i, path := range pane.Tabs {
							file := a.editorDocument(scope, path)
							if file == nil {
								continue
							}
							documentID := editorDocumentKey(path)
							label := func() string {
								name := filepath.Base(file.Path)
								if file.modified() {
									name += " ●"
								}
								return name
							}
							el := ui.Row().OnClick(func() {
								if strip.panning {
									return
								}
								a.selectEditorDocument(scope, file.Path, group, false)
							})
							el = uikit.FileTabLabelOn(el, label, file.Path,
								func() bool { return editorDocumentKey(pane.Active) == documentID },
								iconImage("close"), func() {
									if !strip.dragActive() {
										a.closeEditorTab(scope, file.Path, group)
									}
								}, a.secondaryInk()).
								Key(fmt.Sprintf("editor-tab-%s-%d-%s", scope.key(), group, documentID)).
								Style(s.Height(35)).Style(s.MinWidth(80)).Style(s.MaxWidth(220)).
								Label(locales.Text("文件标签 ") + file.Path)
							tabElements = append(tabElements, el)
							el.DrawOver(func(p *ui.Painter, r ui.Rect) {
								target := drop.Peek()
								if target == "" || target == strip.pressID {
									return
								}
								x := r.X - 2
								if target == tabDropAtEnd && i == len(pane.Tabs)-1 {
									x = r.X + r.W - 2
								} else if target != documentID {
									return
								}
								p.Fill(ui.Rect{X: x, Y: r.Y + 5, W: 4, H: r.H - 10}, s.Palette.Accent, 2)
							})
							el.OnPointer(func(ev ui.PointerEvent) {
								if ev.Button != 0 {
									return
								}
								switch ev.Kind {
								case ui.PointerPress:
									strip.pressID = documentID
									pane.DragMode, pane.DragOrigin, pane.DragInsertion = 0, ev.Window, -1
									strip.panning = false
								case ui.PointerMove:
									if strip.pressID != documentID {
										return
									}
									dx, dy := ev.Window.X-pane.DragOrigin.X, ev.Window.Y-pane.DragOrigin.Y
									previousMode := pane.DragMode
									pane.DragMode = editorTabDragMode(pane.DragMode, dx, dy)
									if pane.DragMode == 0 {
										return
									}
									if pane.DragMode == 1 {
										strip.panning = true
									}
									if pane.DragMode == 2 && previousMode != 2 {
										state.PaneDrag = editorPaneDrag{Active: true, Source: group, FilePath: file.Path}
									}
									if pane.DragMode == 2 {
										state.PaneDrag.PointerX, state.PaneDrag.PointerY = ev.Window.X, ev.Window.Y
										a.resolveEditorPaneDrag(state)
										notifyEditorPaneDragChanged(state)
										return
									}
									positions := strip.positions[:0]
									for _, item := range pane.Tabs {
										if get := pane.TabBounds[item]; get != nil {
											r := get()
											positions = append(positions, tabPosition{id: editorDocumentKey(item), x: r.X, width: r.W})
										}
									}
									strip.positions = positions
									pane.DragInsertion = editorTabInsertionIndex(pane.Tabs, positions, documentID, ev.Window.X, tabReorderHysteresis)
									if pane.DragInsertion >= 0 {
										drop.Set(editorTabDropTarget(pane.Tabs, documentID, pane.DragInsertion))
									}
								case ui.PointerRelease, ui.PointerCancel:
									if strip.pressID != documentID {
										return
									}
									strip.pressID = ""
									drop.Set("")
									strip.panning = false
									switch {
									case pane.DragMode == 2 && state.PaneDrag.Active:
										if ev.Kind == ui.PointerRelease {
											a.resolveEditorPaneDrag(state)
										}
										drag := state.PaneDrag
										state.PaneDrag = editorPaneDrag{}
										notifyEditorPaneDragChanged(state)
										// A blur cancels the gesture even over a valid target.
										if ev.Kind == ui.PointerCancel {
											break
										}
										if drag.Drop {
											a.dockEditorTabToEdge(scope, drag.Source, drag.FilePath, drag.Direction)
										} else if drag.Merge {
											a.mergeEditorTabIntoGroup(scope, drag.Source, drag.TargetGroup, drag.FilePath)
										}
									case pane.DragMode == 1 && ev.Kind == ui.PointerRelease && pane.DragInsertion >= 0:
										if moveEditorTabToIndex(&pane.Tabs, documentID, pane.DragInsertion) {
											a.touchUI("active-file")
										}
									}
									pane.DragMode, pane.DragInsertion = 0, -1
								}
							})
							pane.TabBounds[path] = el.Bounds
						}
						// The insertion marker is painted over the tabs, so a new target
						// repaints them instead of rebuilding the strip.
						ui.Watch(drop.Get, func(_, _ string) {
							for _, tabElement := range tabElements {
								tabElement.Repaint()
							}
						})
					})
				})
				if len(state.Groups) > 1 || len(pane.Tabs) > 0 {
					iconAction(fmt.Sprintf("editor-group-close-%s-%d", scope.key(), group), locales.Text("关闭编辑器组"), "close", 22, func() { a.closeEditorGroup(scope, group) })
				}
			})
			if file := a.editorDocument(scope, pane.Active); file != nil {
				a.fileEditor(file, scope, group)
			} else {
				ui.Box().Key(fmt.Sprintf("editor-empty-%s-%d", scope.key(), group)).Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					fieldNote(locales.Text("选择一个文件开始编辑"), a.secondaryInk())
				})
			}
		})
	})
	groupView.DrawOver(func(p *ui.Painter, r ui.Rect) {
		if !state.PaneDrag.Active || !state.PaneDrag.Merge || state.PaneDrag.TargetGroup != group {
			return
		}
		zone := ui.Rect{X: r.X + r.W*0.25, Y: r.Y + r.H*0.25, W: r.W * 0.5, H: r.H * 0.5}
		theme := p.Theme()
		fill := theme.Resolve(theme.Background).Mix(theme.Resolve(theme.Accent), 0.32)
		p.Fill(zone, fill, 8)
	})
	if state.GroupBounds == nil {
		state.GroupBounds = map[int]func() ui.Rect{}
	}
	state.GroupBounds[group] = groupView.Bounds
}

func (a *desktop) fileEditor(file *workspaceFile, scope editorScope, group int) {
	kind := workspaceFileKindForPath(file.Path)
	toolbarKey := fmt.Sprintf("file-toolbar-%s-%d-%s", scope.key(), group, editorDocumentKey(file.Path))
	var contentsSlot ui.Element
	var find *markdownPreviewFind
	if markdownFindAvailable(file) {
		find = a.fileMarkdownFind(scope, group, file)
	}
	ui.Column().Key(fmt.Sprintf("file-editor-%s-%d", scope.key(), group)).Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0), s.BorderColor(s.Palette.Border), s.BorderWidth(0, 0, 0, 1)).Children(func() {
		if kind.hasMediaPlayer() && a.editorGroupIndex(scope) == group {
			a.workspaceMediaShortcuts(file, scope, group)
		}
		uikit.PaneToolbar(toolbarKey+"-actions", ui.NewScrollState(), func() {
			name := func() string {
				if file.modified() {
					return file.Path + " ●"
				}
				return file.Path
			}
			uikit.PaneToolbarTitle(toolbarKey+"-name", name)
			if kind.hasMediaPlayer() {
				a.workspaceMediaToolbar(file, scope, group)
			}
			if kind == workspaceFileMarkdown && !editorShown(file) && file.PreviewError == "" {
				contentsSlot = ui.Row().Key(toolbarKey + "-contents").Style(s.NoShrink(true))
				if find != nil {
					flat(locales.Text("搜索")).Key(toolbarKey + "-find").OnClick(func() {
						a.selectEditorDocument(scope, file.Path, group, false)
						a.openMarkdownFind(scope, group, file)
					})
				}
			}
			if kind.hasMarkupToggle() && !file.loadFailed {
				label := locales.Text("预览")
				if file.MarkupPreview {
					label = locales.Text("编辑源码")
				}
				flat(label).Key(toolbarKey + "-markup").OnClick(func() {
					if !a.workspaceFileCurrent(scope, file) {
						return
					}
					a.selectEditorDocument(scope, file.Path, group, false)
					a.toggleWorkspaceFileMarkupPreview(scope, group, file)
				})
			}
			flat(locales.Text("刷新")).Key(toolbarKey + "-refresh").Disabled(file.Saving.Get).OnClick(func() {
				a.refreshWorkspaceFile(scope, file, group)
			})
			busyButtonWhen(locales.Text("保存"), btnSecondary, file.Saving.Get, func() bool {
				return kind.isPreviewOnly() || !file.modified()
			}).Key(toolbarKey + "-save").OnClick(func() {
				if !a.workspaceFileCurrent(scope, file) || file.Editor == nil || file.Editor.Buffer == nil {
					return
				}
				a.selectEditorDocument(scope, file.Path, group, false)
				a.saveWorkspaceFile(scope, file)
			})
			flat(locales.Text("系统打开")).Key(toolbarKey + "-system-open").OnClick(func() {
				if a.isCurrentEditorScope(scope) && a.workspaceFileCurrent(scope, file) {
					a.openSystemFile(file.Path)
				}
			})
		}, func() {
			iconAction(fmt.Sprintf("editor-close-%s-%d", scope.key(), group), locales.Text("关闭编辑器"), "close", 24, func() { a.closeEditorTab(scope, file.Path, group) }).Style(s.NoShrink(true))
		})

		if file.PreviewError != "" {
			ui.Box().Style(s.Grow(1), s.MinHeight(0), s.Padding(padPage), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.MaxWidth(560), s.AlignSelf(s.Center), s.Gap(gapSection)).Children(func() {
					ui.Text(locales.Text("无法预览此文件")).Style(s.FontSize(fsPageTitle), s.FontWeight(s.Bold), s.TextAlign(s.Center), s.Width(s.Fill))
					fieldNote(file.PreviewError, a.secondaryInk())
					ui.Row().Style(s.Justify(s.Center), s.Gap(gapInline)).Children(func() {
						flat(locales.Text("重试预览")).Key(toolbarKey + "-preview-retry").OnClick(func() {
							if !a.workspaceFileCurrent(scope, file) {
								return
							}
							if file.loadFailed || kind.isOfficeDocument() {
								a.refreshWorkspaceFile(scope, file, group)
								return
							}
							file.PreviewError = ""
							a.touchUI(editorGroupRegion(scope, group))
						})
						flat(locales.Text("用系统应用打开")).Key(toolbarKey + "-preview-system-open").OnClick(func() {
							if a.isCurrentEditorScope(scope) && a.workspaceFileCurrent(scope, file) {
								a.openSystemFile(file.Path)
							}
						})
					})
				})
			})
			return
		}
		if inactiveWebViewPreviewPlaceholder(file, a.workspacePreviewFileAllowed(scope, file, group)) {
			ui.Box().Key(fmt.Sprintf("editor-preview-inactive-%s-%d", scope.key(), group)).Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				fieldNote(locales.Text("该工作区一次只能显示一个内嵌预览，请选中此文件组查看。"), a.secondaryInk())
			})
			return
		}
		if !editorShown(file) {
			var findSlot ui.Element
			if find != nil {
				findSlot = ui.Column().Key(toolbarKey+"-find-slot").Style(s.Width(s.Fill), s.NoShrink(true))
			}
			if md := a.workspaceFilePreviewView(file, scope, group); md != nil {
				if contentsSlot.Valid() {
					contentsSlot.Children(func() { markdownPreviewContents(md) })
				}
				if findSlot.Valid() {
					findSlot.Children(func() { a.markdownFindBar(find, file, scope, group, md) })
				}
			}
			return
		}
		file.Editor.ReadOnly = a.closing || file.Saving.Peek()

		editor.View(file.Editor).Key(fmt.Sprintf("editor-%s-%d-%s", scope.key(), group, editorDocumentKey(file.Path))).Style(s.Grow(1)).Style(s.MinHeight(0)).Style(s.Width(s.Fill))
	})
}

func (a *desktop) fileTree() {
	c := ui.Current()
	if a.fileScroll == nil {

		a.fileScroll = ui.NewScrollState()
	}
	p := a.currentPalette()
	ink := p.muted.Mix(p.text, 0.25)
	// Unselectable keeps the window-wide selectable text layer from claiming
	// right-clicks: without it every secondary click opens the root text menu
	// and neither a row menu nor the blank-area menu ever sees RightClicked.
	// Split owns the width and separator. A fixed width here would leave the
	// toolbar outside the pane when the user drags the divider inwards.
	uikit.ToolPane(s.Transparent, func() {

		services := c
		ui.Shortcut( // TODO(mygo 1.0): c.OnShortcut is gone: ui.Shortcut(mods, key, fn), for as long as the component is shown; for the keys while the focus is inside an element, el.OnShortcut(mods, key, fn)
			ui.Cmd, ui.KeyV, func() { a.pasteFiles(services, "") })
		uikit.PaneBar(uikit.PaneBarOptions{Height: 42, PadX: padRow, Gap: 3, AlignCenter: true, BottomBorder: true}, func() {
			uikit.SearchField(&a.filesF.Search.Input).Placeholder("").OnSubmit(func() { a.searchFiles(a.filesF.Search.Input) }).Key("explorer-search").
				Label(locales.Text("搜索工作区文件")).Style(s.Height(28), s.FontSize(fsSmall), s.MinWidth(0), s.Grow(1), s.Background(s.Transparent))
			uikit.IconButton("explorer-refresh", locales.Text("刷新"), iconImage("refresh"), 22, uikit.IconQuiet, func() { a.searchFiles(a.filesF.Search.Input) }, ink)
			if t := a.current(); t != nil {
				state := a.editorState(editorScopeForTab(t))
				ui.DynamicOn(func() bool {
					a.watchEditorSelection()
					return state.ChatVisible && !state.ChatOnly
				}, func(editorOnlyNext bool) {
					label := locales.Text("会话与编辑器并排")
					if editorOnlyNext {
						label = locales.Text("只显示编辑器")
					}
					uikit.IconButton("editor-layout-toggle-"+workspaceKey(t.Workspace), label, iconImage("grid"), 22, uikit.IconQuiet, func() { a.cycleExplorerLayout(editorScopeForTab(t)) }, ink)
				})
			}
			uikit.IconButton("explorer-close", locales.Text("关闭文件栏"), iconImage("close"), 22, uikit.IconQuiet, func() { a.setExplorerOpen(false) }, ink)
		})
		if a.filesF.Search.Busy {
			fieldNote(locales.Text("正在搜索…"), a.secondaryInk())
		} else if a.filesF.Search.Note != "" {
			fieldNote(a.filesF.Search.Note, a.secondaryInk())
		}
		// Put the fallback menu on the viewport: the content column can be
		// shorter than it, even with FillHeight in a scrolling container.
		// A row's own menu takes precedence over this ancestor's menu.
		// The zero OutlineState chooses its first row; a tree starts on none.
		area := ui.Column().Key("explorer-tree-"+a.fileRoot).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(3, 0))
		area.Children(func() {
			expanded, chosen := a.expandedFiles(), a.selectedFileValue()
			tree := uikit.QuietTree(a.fileIndex.roots, func(path string) string { return path }, a.fileTreeKids, func(path string, row ui.TreeRow) { a.fileTreeRow(path, row, p) }, 23, p.accent).
				Expanded(expanded).Select(chosen).Prefix(func(ui.TreeRow) {}).
				RowLabel(func(path string) string { return a.fileIndex.nodes[path].name }).OnActivate(func(path string) { a.activateFileRow(services, path) }).
				Label(locales.Text("工作区文件列表"))
			tree.TrackScroll(a.fileScroll).
				OnShortcut(ui.Cmd, ui.KeyC, func() { a.copyFileChosen(services) }).
				OnShortcut(ui.Cmd, ui.KeyX, func() { a.cutExplorerFile(services, a.fileChosenPath()) }).
				OnShortcut(0, ui.KeyEscape, func() { a.cancelExplorerCut(services) }).
				OnShortcut(ui.Cmd, ui.KeyV, func() { a.pasteBesideFileChosen(services) })
			// Listing follows the expansion set: this effect lists what is open
			// once the tree shows, and again whenever that set changes. Reading it
			// while rendering would start a read outside any binding.
			ui.Effect(func() {
				if expanded.Len() == 0 {
					return
				}
				a.loadOpenedFileDirs()
			})
		})
		uikit.ContextMenu(area, func(m *ui.Menu) {
			a.explorerFolderActions(m, "", true)
			m.Item(locales.Text("复制绝对路径")).OnClick(func() {
				if t := a.current(); t != nil && t.Workspace != "" {
					full, err := filepath.Abs(t.Workspace)
					if err != nil {
						a.notifyError(locales.Text("复制工作区路径失败：") + err.Error())
					} else {
						services.WriteClipboard(full)
					}
				}
			})
			m.Separator()
			m.Item(locales.Text("粘贴文件")).OnClick(func() {
				a.pasteFiles(services, "")
			})
			m.Separator()
			m.Item(locales.Text("刷新")).OnClick(func() {
				a.refreshFiles(true)
			})
		})
		helpOpen, commitHelp := uikit.Bind(&a.filesF.HelpOpen)
		uikit.Reveal(helpOpen, func() {
			ui.Column().Style(s.Padding(8, 10), s.Gap(2), s.BorderColor(s.Palette.Border), s.BorderWidth(1, 0, 0, 0)).Children(func() {
				fieldNote(locales.Text("文件浏览器帮助"), a.secondaryInk())
				for _, line := range []string{
					locales.Text("输入文件名后回车搜索；清空后回车还原目录树"),
					locales.Text("单击文件打开，单击目录展开"),
					locales.Text("右键文件：复制文件 / 复制路径 / 重命名 / 删除 / 属性"),
					locales.Text("右键空白处：复制工作区绝对路径 / 粘贴文件；同名文件自动另存副本"),
					locales.Text("文件和文件夹均可复制、剪切和粘贴，同名自动编号"),
					locales.Text("Ctrl+C 复制，Ctrl+X 剪切，Ctrl+V 粘贴，Esc 取消剪切"),
					locales.Text("Ctrl+S 保存当前文件（带版本校验）"),
					locales.Text("Ctrl+Space 补全，悬停查看符号信息，F12 / ⌘或Ctrl+点击跳转 Go 定义"),
					locales.Text("Markdown 可切换预览，图片直接预览"),
				} {
					fieldNote("· "+line, a.secondaryInk())
				}
			})
		}).Key("explorer-help-reveal")

		uikit.PaneBar(uikit.PaneBarOptions{Height: 26, PadX: padRow, TopBorder: true}, func() {
			uikit.IconButton("explorer-open", locales.Text("在文件管理器中打开工作区"), iconImage("folderopen"), 22, uikit.IconQuiet, func() {
				if t := a.current(); t != nil {
					p := t.Workspace
					a.job(func() error { return a.core.OpenPathInFileManager(p) })
				}
			}, ink)
			ui.Spacer()
			uikit.IconButton("explorer-help", locales.Text("文件浏览器帮助"), iconImage("info"), 22, uikit.IconQuiet, func() {
				helpOpen.Set(!helpOpen.Peek())
				commitHelp()
			}, ink)
			addButton("explorer-new-file", locales.Text("新建文件"), "plus", 22, func() { a.openFilePrompt(false, "") })
		})
	})
	a.filePromptDialog()
}

// fileTreeEntry is one row of the explorer tree: the entry a listing gave, plus
// the identity the tree keys it by, normalized once as the listing arrives so
// no frame rewrites a path.
type fileTreeEntry struct {
	entry backend.FileEntry
	path  string
	name  string
	// depth is how deep the path sits: its separators, which is where the
	// outline indents it to.
	depth int
}

func newFileTreeEntry(entry backend.FileEntry) fileTreeEntry {
	path := filepath.ToSlash(entry.Path)
	name := entry.Name
	if name == "" {
		name = filepath.Base(path)
	}
	if entry.Symlink {
		name += " →"
	}
	return fileTreeEntry{entry: entry, path: path, name: name, depth: strings.Count(path, "/")}
}

// Classify only rows that Outline mounts. All glyphs come from the shared
// SVG table; the index needs neither a per-file icon nor another cache.
func fileTreeIcon(entry backend.FileEntry, path string) *ui.SVG {
	if entry.Dir {
		return iconImage("folder")
	}
	if entry.Symlink {
		return iconImage("link")
	}
	switch workspaceFileKindForPath(path) {
	case workspaceFileImage, workspaceFileSVG:
		return iconImage("image")
	case workspaceFileMarkdown:
		return iconImage("book")
	case workspaceFileHTML:
		return iconImage("code")
	case workspaceFileVideo, workspaceFileAudio:
		return iconImage("play")
	default:
		return iconImage("file")
	}
}

// explorerIndex is what the tree asks for without touching a listing: the paths
// Outline lists at the top and under each directory, and each path's row. It is
// rebuilt when a listing arrives, never in a frame.
type explorerIndex struct {
	roots []string
	kids  map[string][]string
	nodes map[string]fileTreeEntry
}

// emptyFileKids keeps the arrow of a directory whose listing is still on its
// way: Outline shows one for every item whose children are not nil.
var emptyFileKids = []string{}

func (a *desktop) fileChosenPath() string { return a.selectedFileValue().Get() }

// activateFileRow does what a click on a row does: a file opens, a directory
// expands or collapses.
func (a *desktop) activateFileRow(services *ui.Context, path string) {
	node, ok := a.fileIndex.nodes[path]
	if !ok {
		return
	}
	if node.entry.Dir {
		a.toggleFolder(path)
		return
	}
	a.openFile(node.entry.Path, workspaceFileLoadOptions{preferHTMLPreview: true, post: services.Post})
}

// copyFileChosen copies the file the tree is on, or the file the editor shows
// when the tree has no row of its own.
func (a *desktop) copyFileChosen(services *ui.Context) {
	if path := a.fileChosenPath(); path != "" {
		if _, ok := a.fileIndex.nodes[path]; ok {
			a.copyExplorerFile(services, path)
		}
		return
	}
	if file := a.activeFile(); file != nil {
		a.copyExplorerFile(services, file.Path)
	}
}

// pasteBesideFileChosen pastes into the directory the tree is on, or beside the
// file it is on, and into the workspace root with no row chosen.
func (a *desktop) pasteBesideFileChosen(services *ui.Context) {
	path := a.fileChosenPath()
	if path == "" {
		a.pasteFiles(services, "")
		return
	}
	if node, ok := a.fileIndex.nodes[path]; ok && node.entry.Dir {
		a.pasteFiles(services, path)
		return
	}
	a.pasteFiles(services, fileParent(path))
}

// reindexFileTree rebuilds the derived view of the listings. Listings land a
// few times per user action, so this stays out of the frame; every writer of
// files or fileChildren calls it.
func (a *desktop) reindexFileTree() {
	index := explorerIndex{
		roots: make([]string, 0, len(a.files)),
		kids:  make(map[string][]string, len(a.fileChildren)),
		nodes: make(map[string]fileTreeEntry, len(a.files)),
	}
	for _, entry := range a.files {
		node := newFileTreeEntry(entry)
		index.roots = append(index.roots, node.path)
		index.nodes[node.path] = node
	}
	for parent, entries := range a.fileChildren {
		paths := make([]string, 0, len(entries))
		for _, entry := range entries {
			node := newFileTreeEntry(entry)
			paths = append(paths, node.path)
			index.nodes[node.path] = node
		}
		index.kids[parent] = paths
	}
	a.fileIndex = index
	a.touchUI("file-tree")
}

// fileTreeKids is Outline's children function: a directory's listed paths, or
// an empty list for one whose listing is still on its way, so its arrow stays.
// Files have none. It never reads disk: loadOpenedFileDirs starts the reads.
func (a *desktop) fileTreeKids(path string) []string {
	if kids, loaded := a.fileIndex.kids[path]; loaded {
		return kids
	}
	if node, ok := a.fileIndex.nodes[path]; ok && node.entry.Dir {
		return emptyFileKids
	}
	return nil
}

// loadOpenedFileDirs lists the expanded directories that have no listing yet.
// Outline asks children for every row in view, expanded or not, so a read there
// would list every directory on screen; the expansion set decides instead.
func (a *desktop) loadOpenedFileDirs() {
	if a.expandedFiles().Len() == 0 {
		return
	}
	for _, path := range a.expandedFiles().PeekKeys() {
		if _, loaded := a.fileIndex.kids[path]; loaded {
			continue
		}
		if !a.fileBranchOpen(path) {
			continue
		}
		a.loadFolderChildren(path)
	}
}

// fileTreeRow draws one row: the indent, the arrow, the name, what a click
// does, the tooltip and the menu. It draws the indent and the arrow itself so
// the row keeps the tree's look: 23 pixels high, four plus sixteen a level, a
// 16 pixel arrow, a 2 pixel gap, and the quiet tint of a chosen row across the
// width, on the panel color rather than the list's accent fill.
func (a *desktop) fileTreeRow(path string, item ui.TreeRow, p palette) {
	c := ui.Current()
	node, ok := a.fileIndex.nodes[path]
	if !ok {
		return
	}

	entry, services := node.entry, c
	expanded := a.expandedFiles()
	hidden := strings.HasPrefix(entry.Name, ".")
	row := uikit.IndentedTreeRow(item, node.name, uikit.IndentedTreeRowOptions{
		Depth: node.depth, Icon: fileTreeIcon(entry, path), Branch: entry.Dir, Expanded: func() bool { return expanded.Has(path) },
		Height: 23, DimLabel: hidden, Ink: uikit.TreeLabelInk(p.dark, hidden, item.Selected, p.muted, p.text),
		DimRow: func() bool {
			cut := a.filesF.Cut.Get()
			return cut != nil && cut.path == path && a.current() != nil && a.current().Workspace == cut.root
		},
	})
	// The interactive row content takes the click, so sync its choice with
	// the tree before opening; keyboard navigation continues from that row.
	row.OnClick(func() {
		a.selectedFileValue().Set(path)
		a.activateFileRow(services, path)
	})
	// The shared menu keeps row-specific actions ahead of the viewport's.
	uikit.ContextMenu(row, func(m *ui.Menu) {
		target := path
		if !entry.Dir {
			target = fileParent(path)
		}
		a.explorerFolderActions(m, target, entry.Dir)
		m.Separator()
		copyLabel := locales.Text("复制文件")
		if entry.Dir {
			copyLabel = locales.Text("复制文件夹")
		}
		m.Item(copyLabel).OnClick(func() { a.copyExplorerFile(services, path) })
		if !entry.Symlink {
			m.Item(locales.Text("剪切")).OnClick(func() { a.cutExplorerFile(services, path) })
		}
		m.Item(locales.Text("粘贴文件")).OnClick(func() { a.pasteFiles(services, target) })
		m.Separator()
		m.Item(locales.Text("复制相对路径")).OnClick(func() {
			services.WriteClipboard(path)
		})
		m.Item(locales.Text("复制完整路径")).OnClick(func() {
			full := path
			if t := a.current(); t != nil {
				full = filepath.Join(t.Workspace, filepath.FromSlash(path))
			}
			services.WriteClipboard(full)
		})
		m.Item(locales.Text("属性")).OnClick(func() {
			a.openFileInfo(entry.Path)
		})
		m.Separator()
		m.Item(locales.Text("重命名")).OnClick(func() {
			a.openRenamePrompt(path)
		})
		m.Item(locales.Text("删除")).Danger().OnClick(func() {
			a.deleteFileEntry(entry)
		})
		if entry.Dir {
			// A directory row refreshes just itself, not the whole tree.
			m.Item(locales.Text("刷新")).OnClick(func() {
				a.refreshFolder(path)
			})
		}
	})
}

// Both the tree's blank area and directory rows expose these folder actions.
func (a *desktop) explorerFolderActions(m *ui.Menu, path string, canCreate bool) {
	if canCreate {
		m.Item(locales.Text("新建文件")).OnClick(func() { a.openFilePrompt(false, path) })
		m.Item(locales.Text("新建目录")).OnClick(func() { a.openFilePrompt(true, path) })
	}
	m.Item(locales.Text("打开目录")).OnClick(func() { a.openInManager(path) })
}

func (a *desktop) openInManager(path string) {
	if t := a.current(); t != nil {
		req := backend.WorkspacePathRequest{Workspace: t.Workspace, Path: path}
		a.job(func() error { return a.core.OpenWorkspacePathInFileManagerAt(req) })
	}
}

func (a *desktop) openFilePrompt(dir bool, parent string) {
	a.filesF.PromptGeneration++
	a.filesF.PromptBusy.Set(false)
	defer a.filesF.NewOpen.Set(true)
	a.filesF.NewDir = dir
	a.filesF.NewParent = parent
	a.filesF.NewName = ""
	a.filesF.Rename = false
	a.filesF.RenameOf = ""
	a.filesF.PromptErr.Set("")
}

// openRenamePrompt targets the right-clicked node itself, never whichever
// document happens to be open.
func (a *desktop) openRenamePrompt(path string) {
	a.filesF.PromptGeneration++
	a.filesF.PromptBusy.Set(false)
	defer a.filesF.NewOpen.Set(true)
	a.filesF.NewDir = false
	a.filesF.NewParent = fileParent(path)
	a.filesF.NewName = filepath.Base(filepath.FromSlash(path))
	a.filesF.Rename = true
	a.filesF.RenameOf = path
	a.filesF.PromptErr.Set("")
}

func (a *desktop) filePromptDialog() {
	a.modalCard(&a.filesF.NewOpen, widthModalSmall, func() {
		title := locales.Text("新建文件")
		if a.filesF.Rename {
			title = locales.Text("重命名")
		} else if a.filesF.NewDir {
			title = locales.Text("新建目录")
		}
		busy := a.filesF.PromptBusy.Get
		modalTitle(title, locales.Text("名称不含路径分隔符。"))

		uikit.Input(&a.filesF.NewName).OnSubmit(a.submitFilePrompt).Key("file-prompt-name").Label(locales.Text("文件名称")).Style(s.Width(s.Fill)).AutoFocus().Disabled(busy)
		// Enter in the name field submits, as a desktop dialog does: the button is
		// not the only way to confirm. The field's own value is the newest one at
		// that point, so it is copied into the dialog state before submitting.
		ui.DynamicOn(a.filesF.PromptErr.Get, func(err string) { inlineError("file-prompt-error", err) })
		modalActions(func() {
			flat(locales.Text("取消")).Disabled(busy).OnClick(a.closeFilePrompt)
			primary(map[bool]string{true: locales.Text("保存"), false: locales.Text("创建")}[a.filesF.Rename]).Disabled(busy).OnClick(a.submitFilePrompt)
		})
	})
}

func (a *desktop) closeFilePrompt() {
	a.filesF.NewOpen.Set(false)
}

func (a *desktop) submitFilePrompt() {
	t := a.current()
	f := &a.filesF
	if t == nil || !f.NewOpen.Peek() || f.PromptBusy.Peek() || a.closing {
		return
	}
	name := strings.TrimSpace(f.NewName)
	if name == "" || strings.ContainsAny(name, `/\`) {
		f.PromptErr.Set(locales.Text("名称无效，请输入不含路径的名称"))

		return
	}
	workspace, path := t.Workspace, f.RenameOf
	if f.Rename && path == "" {
		if old := a.activeFile(); old != nil {
			path = old.Path
		}
		if path == "" {
			a.closeFilePrompt()
			return
		}
	}
	// Same-name rename is a no-op, not an external change that closes tabs.
	if f.Rename && filepath.Base(filepath.FromSlash(path)) == name {
		a.closeFilePrompt()
		return
	}
	if f.Rename && a.editorPathWritePending(workspace, path) != nil {
		f.PromptErr.Set(locales.Text("请先保存此文件的修改，再重命名。"))
		return
	}
	full := name
	if f.NewParent != "" {
		full = f.NewParent + "/" + name
	}
	rename, dir, generation := f.Rename, f.NewDir, f.PromptGeneration
	f.PromptBusy.Set(true)
	f.PromptErr.Set("")

	go func() {
		var err error
		switch {
		case rename:
			_, err = a.core.RenamePath(backend.RenamePathRequest{Workspace: workspace, Path: path, NewName: name})
		case dir:
			err = a.core.CreateDirectory(backend.CreateDirectoryRequest{Workspace: workspace, Path: full})
		default:
			_, err = a.core.CreateFile(backend.CreateFileRequest{Workspace: workspace, Path: full})
		}
		a.win.Update(func() {
			if !a.finishFilePrompt(generation, err) {
				return
			}
			if rename {
				a.explorerPathChanged(workspace, path)
				a.notifySuccess(locales.Text("已重命名"))
			} else {
				a.refreshWorkspaceFiles(workspace)
				a.notifySuccess(locales.Text("已创建 ") + full)
			}
		})
	}()
}

func (a *desktop) finishFilePrompt(generation uint64, err error) bool {
	f := &a.filesF
	if f.PromptGeneration == generation {
		f.PromptBusy.Set(false)
		if f.NewOpen.Peek() {
			if err != nil {
				f.PromptErr.Set(err.Error())

				return false
			}
			a.closeFilePrompt()
		}
	}
	if err != nil {
		a.notifyError(err.Error())
		return false
	}
	return true
}

// editorPathWritePending detects dirty or saving buffers in every independent
// editor tab viewing the physical path, including a directory's descendants.
func (a *desktop) editorPathWritePending(workspace, path string) *workspaceFile {
	// Two different workspace roots can refer to the same on-disk file
	// (e.g. a monorepo and one of its subprojects). Compare absolute,
	// segment-aware paths rather than only roots or relative file names.
	target, err := filepath.Abs(filepath.Join(workspace, filepath.FromSlash(path)))
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	check := func(scope editorScope) *workspaceFile {
		key := scope.key()
		if seen[key] || scope.root == "" {
			return nil
		}
		seen[key] = true
		blocked := func(file *workspaceFile) bool {
			if file == nil || !(file.Saving.Peek() || file.Editor != nil && file.Editor.Buffer != nil && file.Editor.Buffer.Modified()) {
				return false
			}
			actual, err := filepath.Abs(filepath.Join(scope.root, filepath.FromSlash(file.Path)))
			return err == nil && workspacePathContains(target, actual)
		}
		for _, file := range a.editorDocumentsByTab[key] {
			if blocked(file) {
				return file
			}
		}
		if file := a.workspaceFiles[key]; blocked(file) {
			return file
		}
		return nil
	}
	for _, tab := range a.tabs {
		if file := check(editorScopeForTab(tab)); file != nil {
			return file
		}
	}
	// Standalone editor views use a workspace-root key instead of a tab
	// ID; preserve their protection without creating temporary editor maps.
	for key := range a.editorDocumentsByTab {
		if !strings.HasPrefix(key, editorTabKeyPrefix) {
			if file := check(editorScopeForKey(key)); file != nil {
				return file
			}
		}
	}
	for key := range a.workspaceFiles {
		if !strings.HasPrefix(key, editorTabKeyPrefix) {
			if file := check(editorScopeForKey(key)); file != nil {
				return file
			}
		}
	}
	return nil
}

func (a *desktop) canDeleteExplorerPath(workspace, path string) bool {
	if file := a.editorPathWritePending(workspace, path); file != nil {
		// Do not delete the disk file only to ask about discarding its editor
		// afterwards. Cancelling that later prompt cannot restore the file.
		message := locales.Text("存在未保存的文件修改")
		if file.Saving.Peek() {
			message = locales.Text("文件正在保存，请稍后关闭")
		}
		a.notify(message + "：" + file.Path)
		return false
	}
	return true
}

func (a *desktop) deleteFileEntry(entry backend.FileEntry) {
	t := a.current()
	if t == nil || !a.canDeleteExplorerPath(t.Workspace, entry.Path) {
		return
	}
	kind := locales.Text("文件")
	if entry.Dir {
		kind = locales.Text("目录")
	}
	detail := locales.Text("确定删除") + kind + "「" + entry.Name + locales.Text("」吗？此操作不可恢复。")
	workspace := t.Workspace
	// The native dialog is asynchronous. Recheck on the UI thread after
	// confirmation, before starting a destructive filesystem operation.
	a.confirmAction(locales.Text("确认删除"), detail, nil, func() {
		if a.closing || !a.canDeleteExplorerPath(workspace, entry.Path) {
			return
		}
		go func() {
			err := a.core.DeletePath(backend.DeletePathRequest{Workspace: workspace, Paths: []string{entry.Path}, Recursive: entry.Dir})
			a.win.Update(func() {
				if err != nil {
					a.notifyError(err.Error())
					return
				}
				a.explorerPathChanged(workspace, entry.Path)
				a.notifySuccess(locales.Text("已删除") + kind + "「" + entry.Name + "」")
			})
		}()
	})
}

// Async file operations belong to their captured workspace even if another tab
// is active when they finish. A renamed directory also invalidates descendants.
func (a *desktop) explorerPathChanged(workspace, path string) {
	a.cancelEditorLoadsUnder(workspace, path)
	for _, scope := range a.editorScopesInWorkspace(workspace) {
		var affected []*workspaceFile
		for _, file := range a.editorDocuments(scope) {
			if workspacePathContains(path, file.Path) {
				affected = append(affected, file)
			}
		}
		for _, file := range affected {
			a.closeEditorDocumentEverywhere(scope, file)
		}
	}
	a.refreshWorkspaceFiles(workspace)
}

func (a *desktop) refreshWorkspaceFiles(workspace string) {
	if current := a.current(); current != nil && sameWorkspace(current.Workspace, workspace) {
		a.refreshFiles()
	}
}

// workspacePathContains reports whether child is the same workspace-relative
// path as parent or lies beneath it at a path-segment boundary.
func workspacePathContains(parent, child string) bool {
	parent = filepath.Clean(filepath.FromSlash(parent))
	child = filepath.Clean(filepath.FromSlash(child))
	if parent == "." {
		return !filepath.IsAbs(child)
	}
	if child == "." {
		return false
	}
	parentParts := strings.Split(filepath.ToSlash(parent), "/")
	childParts := strings.Split(filepath.ToSlash(child), "/")
	if len(parentParts) > len(childParts) {
		return false
	}
	caseInsensitive := runtime.GOOS == "windows" || runtime.GOOS == "darwin"
	for i, part := range parentParts {
		if caseInsensitive {
			if !strings.EqualFold(part, childParts[i]) {
				return false
			}
		} else if part != childParts[i] {
			return false
		}
	}
	return true
}

func (a *desktop) toggleFolder(path string) {
	if a.expandedFiles().Has(path) {
		a.expandedFiles().Delete(path)
		return
	}
	a.expandedFiles().Add(path)
	// Expanding always reads the directory again. Nothing watches the
	// workspace, so files added or removed outside the app (terminal, git,
	// another tool) only show up after a read, and a cached listing would keep
	// showing what was there when the directory was first opened. The previous
	// listing stays on screen until the new one lands, so the tree does not
	// flash empty; loadFolderChildren skips a read that is already in flight.
	a.loadFolderChildren(path)
}

// prepareFileTree retains visible rows and disclosure state during a refresh of
// the same workspace. Collapsed listings are invalidated for their next open.
func (a *desktop) prepareFileTree(root string) {
	a.selectFileTree(root)
	before := len(a.fileChildren)
	for path := range a.fileChildren {
		if !a.expandedFiles().Has(path) {
			delete(a.fileChildren, path)
		}
	}
	a.fileLoading = map[string]*explorerFolderRead{}
	if len(a.fileChildren) != before {
		a.reindexFileTree()
	}
}

// applyFileTreeEntries refreshes expanded descendants lazily, using the current
// disclosure state so a user collapse during an in-flight refresh is respected.
func (a *desktop) applyFileTreeEntries(parent string, entries []backend.FileEntry) {
	previous, loaded := a.fileChildren[parent]
	if parent == "" {
		previous, loaded = a.files, true
	}
	if loaded && slices.Equal(previous, entries) {
		// An unchanged parent can still contain a changed, expanded subdirectory.
		for _, entry := range entries {
			if entry.Dir {
				path := filepath.ToSlash(entry.Path)
				if a.fileBranchOpen(path) {
					a.loadFolderChildren(path)
				}
			}
		}
		return
	}
	prefix := ""
	if parent != "" {
		prefix = parent + "/"
	}
	dirs := map[string]bool{}
	for _, entry := range entries {
		if entry.Dir {
			dirs[filepath.ToSlash(entry.Path)] = true
		}
	}
	removed := func(path string) bool {
		if !strings.HasPrefix(path, prefix) {
			return false
		}
		child, _, _ := strings.Cut(strings.TrimPrefix(path, prefix), "/")
		return !dirs[prefix+child]
	}
	for _, path := range a.expandedFiles().PeekKeys() {
		if removed(path) {
			a.expandedFiles().Delete(path)
		}
	}
	// Collapsed branches retain cached rows too. Retire their listings and
	// reads when the parent disappears or becomes a regular file.
	for path := range a.fileChildren {
		if removed(path) {
			delete(a.fileChildren, path)
		}
	}
	for path := range a.fileLoading {
		if removed(path) {
			delete(a.fileLoading, path)
		}
	}
	if parent == "" {
		a.files = entries
	} else {
		if a.fileChildren == nil {
			a.fileChildren = map[string][]backend.FileEntry{}
		}
		a.fileChildren[parent] = entries
	}
	a.reindexFileTree()
	for path := range dirs {
		if a.fileBranchOpen(path) {
			a.loadFolderChildren(path)
		}
	}
}

// A remembered expansion below a collapsed ancestor is not visible and must
// not cause background reads, including when an older parent read completes.
func (a *desktop) fileBranchOpen(path string) bool {
	for {
		if !a.expandedFiles().Has(path) {
			return false
		}
		index := strings.LastIndexByte(path, '/')
		if index < 0 {
			return true
		}
		path = path[:index]
	}
}

// refreshFolder reloads one directory in place and keeps the tree expanded,
// instead of rebuilding the whole tree.
func (a *desktop) refreshFolder(path string) {
	if a.filesF.Search.Query != "" {
		a.refreshFiles()
		return
	}
	if path == "" {
		a.refreshFiles()
		return
	}
	// Keep the current rows visible while the replacement listing is in flight.
	a.expandedFiles().Add(path)
	a.loadFolderChildren(path, true)
}

type explorerFolderRead struct {
	epoch int
}

// The listing API treats blank input as the workspace root. Keep the tree key
// verbatim and only disambiguate an actual whitespace-only directory at the call.
func explorerFolderListPath(path string) string {
	if path != "" && strings.TrimSpace(path) == "" {
		return "./" + path
	}
	return path
}

// loadFolderChildren lists one directory into fileChildren.
func (a *desktop) loadFolderChildren(path string, manual ...bool) {
	if !a.explorer || a.core == nil || a.fileLoading[path] != nil || a.filesF.Search.Query != "" {
		return
	}
	t := a.current()
	if t == nil {
		return
	}
	if a.fileLoading == nil {
		a.fileLoading = map[string]*explorerFolderRead{}
	}
	read := &explorerFolderRead{epoch: a.fileEpoch}
	a.fileLoading[path] = read
	root := t.Workspace
	go func() {
		result, err := a.core.ListFiles(backend.ListFilesRequest{Workspace: root, Path: explorerFolderListPath(path), MaxDepth: 1, Limit: 1000, IncludeHidden: true, IncludeIgnored: true})
		a.win.Update(func() {
			a.finishFolderChildren(path, read, result, err, len(manual) > 0 && manual[0])
		})
	}()
}

func (a *desktop) finishFolderChildren(path string, read *explorerFolderRead, result backend.ListFilesResult, err error, manual bool) {
	if read.epoch != a.fileEpoch || a.fileLoading[path] != read {
		return
	}
	delete(a.fileLoading, path)
	if err != nil {
		// Stop frame-driven retries. Reopening the directory or refreshing
		// explicitly starts another read.
		a.expandedFiles().Delete(path)
		a.notifyError(err.Error())
		return
	}
	a.applyFileTreeEntries(path, result.Entries)
	if manual {
		a.notifySuccess(locales.Text("目录已刷新"))
	}
	if result.Truncated {
		a.notify(locales.Text("目录过大，仅显示前 1000 项"))
	}
}

// copyExplorerFile publishes native file representations rather than path text,
// allowing Explorer/Finder and other applications to paste the actual file.
func (a *desktop) copyExplorerFile(services *ui.Context, path string) {
	t := a.current()
	if t == nil {
		return
	}
	data, err := transfer.FileData(filepath.Join(t.Workspace, filepath.FromSlash(path)))
	if err != nil {
		a.notifyError(locales.Text("复制文件失败：") + err.Error())
		return
	}
	a.filesF.Cut.Set(nil)
	services.Clipboard().SetData(data)
	a.notifySuccess(locales.Text("文件已复制"))
}

// pasteFiles captures the clipboard and destination on the UI thread. The
// background copy stays pinned to that workspace even if the user switches tabs.
func (a *desktop) pasteFiles(services *ui.Context, target string) {
	t := a.current()
	if t == nil {
		return
	}
	data := services.Clipboard().Data(transfer.FileList, transfer.URIList, explorerCutFormat)
	sources, err := data.Files()
	staleCut := false
	if token, e := data.Read(explorerCutFormat); e == nil {
		cut := a.filesF.Cut.Peek()
		if cut != nil && cut.token == string(token) {
			if cut.root != t.Workspace {
				a.notify(locales.Text("剪切仅支持同一工作区"))
				return
			}
			if err == nil && len(sources) == 1 && filepath.Clean(sources[0]) == filepath.Join(cut.root, cut.path) {
				a.pasteExplorerCut(services, cut, target)
				return
			}
			a.filesF.Cut.Set(nil)
		}
		staleCut = true
	}
	a.filesF.Cut.Set(nil)
	if staleCut {
		if uri, readErr := data.Read(transfer.FileList); readErr == nil {
			services.Clipboard().SetData(explorerFileListClipboard(uri))
		}
	}
	if err != nil && !errors.Is(err, transfer.ErrFormat) {
		a.notifyError(locales.Text("读取剪贴板失败：") + err.Error())
		return
	}
	if len(sources) == 0 {
		a.notify(locales.Text("剪贴板中没有文件"))
		return
	}
	if a.core == nil {
		return
	}
	req := backend.CopyFilesIntoWorkspaceRequest{Workspace: t.Workspace, TargetDir: target, Sources: sources}
	win := a.win
	go func() {
		result, err := a.core.CopyFilesIntoWorkspace(req)
		if win == nil {
			return
		}
		win.Update(func() {
			if err != nil {
				a.notifyError(err.Error())
				return
			}
			if len(result.Failed) > 0 {
				a.notifyError(fmt.Sprintf(locales.Text("已复制 %d 个文件，%d 项失败"), len(result.Copied), len(result.Failed)))
			} else if len(result.Copied) == 0 {
				a.notify(locales.Text("剪贴板中没有文件"))
			} else {
				a.notifySuccess(fmt.Sprintf(locales.Text("已粘贴 %d 个文件"), len(result.Copied)))
			}
			if current := a.current(); current != nil && workspaceKey(current.Workspace) == workspaceKey(req.Workspace) {
				if req.TargetDir == "" {
					a.refreshFiles()
				} else {
					a.refreshFolder(req.TargetDir)
				}
			}
		})
	}()
}

// ---- File info -----------------------------------------------------------

func (a *desktop) openFileInfo(path string) {
	a.openFileInfoWithNote(path, "")
}

func (a *desktop) openFileInfoWithNote(path, note string) {
	t := a.current()
	if t == nil {
		return
	}
	// The modal covers the preview without retiring its page or playback position.
	a.hideFilePreview()
	a.closeFileInfo()
	a.filesF.InfoPath = path
	a.filesF.InfoWorkspace = t.Workspace
	a.filesF.InfoNote = note
	a.filesF.InfoDetails = false
	a.loadFileInfo(false)
	a.filesF.InfoOpen.Set(true)
}

func (a *desktop) closeFileInfo() {
	a.clearFileInfo()
	// Escape and outside clicks have already changed InfoOpen at this point.
	a.resumeWorkspaceFilePreview()
}

func (a *desktop) clearFileInfo() {
	if a.filesF.InfoCancel != nil {
		a.filesF.InfoCancel()
		a.filesF.InfoCancel = nil
	}
	a.filesF.InfoGeneration++
	a.filesF.InfoOpen.Set(false)
	a.filesF.InfoBusy = false
	a.filesF.InfoError = ""
	a.filesF.Info = backend.WorkspaceFileInfo{}
}

func (a *desktop) loadFileInfo(details bool) {
	defer a.touchUI("file-info")
	if a.filesF.InfoCancel != nil {
		a.filesF.InfoCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.filesF.InfoCancel = cancel
	a.filesF.InfoGeneration++
	generation := a.filesF.InfoGeneration
	req := backend.WorkspacePathRequest{Workspace: a.filesF.InfoWorkspace, Path: a.filesF.InfoPath}
	a.filesF.InfoBusy = true
	a.filesF.InfoError = ""
	core, win := a.core, a.win
	go func() {
		defer cancel()
		info, err := core.InspectWorkspaceFile(ctx, req, details)
		if ctx.Err() != nil {
			return
		}
		win.Update(func() { a.finishFileInfo(generation, details, info, err) })
	}()
}

func (a *desktop) finishFileInfo(generation uint64, details bool, info backend.WorkspaceFileInfo, err error) {
	if generation != a.filesF.InfoGeneration || !a.filesF.InfoOpen.Peek() || a.closing {
		return
	}
	a.filesF.InfoCancel = nil
	a.filesF.InfoBusy = false
	if err != nil {
		a.filesF.InfoError = err.Error()
	} else {
		a.filesF.Info = info
		a.filesF.InfoDetails = details
	}
	a.touchUI("file-info")
}

func (a *desktop) fileInfoDialog() {
	a.modalCard(&a.filesF.InfoOpen, 640, func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
			ui.Text(locales.Text("文件信息")).Style(s.FontSize(fsDialogTitle), s.FontWeight(s.Bold))
			ui.Spacer()
			iconAction("file-info-close", locales.Text("关闭属性"), "close", 24, a.closeFileInfo)
		})
		a.viewRegion("file-info", a.fileInfoContent)
	}, a.closeFileInfo)
}

func (a *desktop) fileInfoContent() {
	info := a.filesF.Info
	fieldNote(a.filesF.InfoPath, a.secondaryInk())
	if a.filesF.InfoNote != "" {
		fieldNote(a.filesF.InfoNote, a.secondaryInk())
	}
	if a.filesF.InfoBusy {
		busyRow(locales.Text("正在读取文件信息…"), a.secondaryInk())
		return
	}
	if a.filesF.InfoError != "" {
		notice("error", locales.Text("读取文件信息失败：")+a.filesF.InfoError, a.secondaryInk())
		return
	}
	a.fileInfoSection(locales.Text("基本信息"), [][2]string{
		{locales.Text("相对路径"), info.Path},
		{locales.Text("完整路径"), info.Absolute},
		{locales.Text("大小"), fmt.Sprintf("%s (%d B)", fmtBytes(info.Size), info.Size)},
		{locales.Text("类型"), strings.TrimPrefix(info.Extension, ".")},
	})
	a.fileInfoSection(locales.Text("时间"), [][2]string{
		{locales.Text("修改时间"), info.ModTime},
		{locales.Text("创建时间"), info.BirthTime},
	})
	if info.IsDir && a.filesF.InfoDetails {
		a.fileInfoSection(locales.Text("目录统计"), [][2]string{
			{locales.Text("子目录数"), fmt.Sprint(info.DirCount)},
			{locales.Text("文件数"), fmt.Sprint(info.FileCount)},
			{locales.Text("总大小"), fmtBytes(info.TotalSize)},
		})
	}
	if info.SHA256 != "" {
		a.fileInfoSection(locales.Text("校验和"), [][2]string{
			{"MD5", info.MD5},
			{"SHA-256", info.SHA256},
			{"CRC32", info.CRC32},
		})
	}
	a.fileInfoSection(locales.Text("存储与权限"), [][2]string{
		{locales.Text("权限"), info.Mode},
		{locales.Text("占用空间"), fmtBytes(info.AllocSize)},
		{locales.Text("块数"), fmt.Sprint(info.Blocks)},
		{locales.Text("块大小"), fmtBytes(info.BlockSize)},
		{locales.Text("链接目标"), info.LinkTarget},
	})
	modalActions(func() {
		if !a.filesF.InfoDetails {
			label := locales.Text("计算校验和")
			if info.IsDir {
				label = locales.Text("统计目录")
			}
			flat(label).OnClick(func() { a.loadFileInfo(true) })
		}
		if !info.IsDir {
			req := backend.WorkspacePathRequest{Workspace: a.filesF.InfoWorkspace, Path: a.filesF.InfoPath}
			flat(locales.Text("系统应用打开")).OnClick(func() { a.job(func() error { return a.core.OpenWorkspaceFile(req) }) })
		}
		flat(locales.Text("关闭")).OnClick(a.closeFileInfo)
	})
}

func (a *desktop) fileInfoSection(title string, rows [][2]string) {
	c := ui.Current()
	uikit.PropertySection(strings.ToUpper(title), func() {
		for _, row := range rows {
			if row[1] == "" {
				continue
			}
			row := row
			uikit.PropertyRow(row[0], row[1], uikit.PropertyRowOptions{Monospace: monoFamily, Action: func() {
				iconAction("copy-"+title+row[0], locales.Text("复制"), "copy", 18, func() {
					c.WriteClipboard(row[1])
					c.Toast(locales.Text("已复制"))
				})
			}})
		}
	}, a.secondaryInk())
}

// ---- Git diff ------------------------------------------------------------

func (a *desktop) loadGitDiff(t *conversation, repo string, manual ...bool) {
	if t == nil || a.core == nil || a.win == nil {
		return
	}
	a.filesF.GitGeneration++
	generation, workspace := a.filesF.GitGeneration, t.Workspace
	a.filesF.GitBusy = true
	a.touchUI("git-diff")
	core, win := a.core, a.win
	go func() {
		result := core.GetGitDiff(workspace, repo)
		win.Update(func() {
			if !a.finishGitDiff(generation, result) {
				return
			}
			if len(manual) > 0 && manual[0] {
				if result.Error != "" {
					a.notifyError(result.Error)
				} else {
					a.notifySuccess(locales.Text("Git 改动已刷新"))
				}
			}
		})
	}()
}

func (a *desktop) finishGitDiff(generation uint64, result backend.GitDiffResult) bool {
	if generation != a.filesF.GitGeneration || !a.filesF.GitOpen.Peek() || a.closing {
		return false
	}
	a.filesF.GitBusy = false
	a.filesF.GitData = result
	a.filesF.GitTree = buildGitTree(result.Files)
	a.touchUI("git-diff")
	return true
}

func (a *desktop) closeGitDiff() {
	a.filesF.GitGeneration++
	a.filesF.GitBusy = false
	if a.core != nil {
		a.core.CancelGitDiff()
	}
	a.filesF.GitOpen.Set(false)
}

func (a *desktop) gitDiffChoice() *ui.Signal[string] {
	if a.filesF.GitChoice == nil {
		a.filesF.GitChoice = ui.NewSignal("")
	}
	return a.filesF.GitChoice
}

func (a *desktop) gitDiffDialog() {
	size := ui.Current().Size()
	uikit.Dialog(a.filesF.GitOpen.signal(a.closeGitDiff), widthModalWide, func(panel ui.Element) {
		panel.Label(locales.Text("Git 改动")).Style(s.Width(func() float32 { return size.Get().Width * 0.9 }),
			s.Height(func() float32 { return size.Get().Height * 0.85 }))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(gapSection)).Selectable().Children(func() {
			a.viewRegion("git-diff", a.gitDiffContent)
		})
	})
}

func (a *desktop) gitDiffContent() {
	data := a.filesF.GitData
	ui.Row().Style(s.Align(s.Center), s.Gap(gapField), s.Wrap(true)).Children(func() {
		ui.Text(locales.Text("Git 改动")).Style(s.FontSize(fsDialogTitle), s.FontWeight(s.Bold))
		if data.Branch != "" {
			neutralChip(data.Branch)
		}
		if data.Truncated {
			statusBadge(locales.Text("已截断"), "warn")
		}
		ui.Spacer()
		flat(locales.Text("刷新")).Disabled(a.filesF.GitBusy).OnClick(func() { a.loadGitDiff(a.current(), a.filesF.GitRepo, true) })
		iconAction("git-diff-close", locales.Text("关闭"), "close", 24, a.closeGitDiff)
	})
	if a.filesF.GitBusy {
		busyRow(locales.Text("正在加载 diff…"), a.secondaryInk())
		return
	}
	if data.Error != "" {
		notice("error", data.Error, a.secondaryInk())
		return
	}
	if !data.IsRepo {
		emptyState(locales.Text("当前目录不是 Git 仓库"), "", a.secondaryInk())
		return
	}
	if len(data.Files) == 0 {
		emptyState(locales.Text("当前没有 Git 改动"), "", a.secondaryInk())
		return
	}
	choice := a.gitDiffChoice()
	ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Gap(gapSection), s.Align(s.Stretch)).Children(func() {
		ui.Column().Style(s.Width(s.Percent(30)), s.MinWidth(120), s.MinHeight(0)).Children(func() {
			a.gitTreeRows(a.filesF.GitTree, data.Files, choice)
		})
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
			ui.DynamicOn(choice.Get, func(path string) { a.gitDiffFile(data.Files, path) })
		})
	})
}

// ParseStatusZ sorts by path, keeping the tracked change before its possible
// untracked replacement. Give that second row its own key without changing
// a unique file's selection on refresh when it moves in or out of the index.
func gitDiffFileKey(files []backend.GitDiffFile, index int) string {
	path := files[index].Path
	if index > 0 && files[index-1].Path == path {
		return "replacement:" + path
	}
	return "file:" + path
}

func (a *desktop) gitDiffFile(files []backend.GitDiffFile, key string) {
	for i, file := range files {
		if gitDiffFileKey(files, i) != key {
			continue
		}
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Gap(gapInline)).Children(func() {
			ui.Row().Style(s.Gap(gapField), s.Align(s.Center)).Children(func() {
				ui.Text(file.Path).Style(s.Font(monoFamily), s.FontSize(fsSmall), s.Grow(1), s.SingleLine(true))
				if file.Binary {
					statusBadge(locales.Text("二进制"), "warn")
				}
				if file.Truncated {
					statusBadge(locales.Text("已截断"), "warn")
				}
			})
			if file.Diff == "" {
				fieldNote(locales.Text("无文本 diff。"), a.secondaryInk())
				return
			}
			if state, metadata := gitPatchState(file); state != nil {
				if metadata != "" {
					ui.Text(metadata).Style(s.Width(s.Fill), s.Font(monoFamily), s.FontSize(fsSmall),
						s.TextColor(a.secondaryInk())).Selectable()
				}
				uikit.DiffViewer(state).Key("git-native-diff").Label("Git diff").
					Style(s.Width(s.Fill), s.MinWidth(0), s.Grow(1), s.MinHeight(0))
			} else {
				gitUnifiedDiff(file.Diff, a.secondaryInk())
			}
		})
		return
	}
	fieldNote(locales.Text("选择一个文件查看改动。"), a.secondaryInk())
}

func gitStatusLetter(status string) string {
	switch strings.ToUpper(status) {
	case "ADDED", "A":
		return "A"
	case "DELETED", "D":
		return "D"
	case "MODIFIED", "M":
		return "M"
	case "RENAMED", "R":
		return "R"
	case "UNTRACKED", "?":
		return "?"
	}
	if status == "" {
		return "M"
	}
	return status[:1]
}

type gitTreeNode struct {
	name, path string
	status     string
	index      int
	children   []*gitTreeNode
}

func buildGitTree(files []backend.GitDiffFile) []*gitTreeNode {
	root := &gitTreeNode{index: -1}
	// Index directory prefixes once. Wide trees previously scanned every
	// preceding sibling for each new directory, making a large Git dialog
	// quadratic even before its virtual rows had a chance to render.
	dirs := make(map[string]*gitTreeNode)
	leaves := make([]gitTreeNode, len(files))
	for index, file := range files {
		path := filepath.ToSlash(file.Path)
		node := root
		rest := path
		for {
			name, tail, found := strings.Cut(rest, "/")
			if !found {
				// A deleted file and a new folder can have the same name.
				leaves[index] = gitTreeNode{
					name: name, path: gitDiffFileKey(files, index), index: index, status: gitStatusLetter(file.Status),
				}
				node.children = append(node.children, &leaves[index])
				break
			}
			rest = tail
			prefix := path[:len(path)-len(rest)-1]
			child := dirs[prefix]
			if child == nil {
				child = &gitTreeNode{name: name, path: "dir:" + prefix, index: -1}
				dirs[prefix] = child
				node.children = append(node.children, child)
			}
			node = child
		}
	}
	var order func(*gitTreeNode)
	order = func(n *gitTreeNode) {
		slices.SortStableFunc(n.children, func(a, b *gitTreeNode) int {
			switch {
			case a.index < 0 && b.index >= 0:
				return -1
			case a.index >= 0 && b.index < 0:
				return 1
			}
			return strings.Compare(a.name, b.name)
		})
		for _, child := range n.children {
			if child.index < 0 {
				order(child)
			}
			if n.status == "" {
				n.status = child.status
			} else if n.status != child.status {
				n.status = "M"
			}
		}
	}
	order(root)
	return root.children
}
func (a *desktop) gitTreeRows(nodes []*gitTreeNode, files []backend.GitDiffFile, choice *ui.Signal[string]) {
	var openPaths []string
	var collect func([]*gitTreeNode)
	collect = func(items []*gitTreeNode) {
		for _, node := range items {
			if node.index < 0 {
				openPaths = append(openPaths, node.path)
				collect(node.children)
			}
		}
	}
	collect(nodes)
	expanded := ui.NewSet(openPaths...)
	// The Git tree picks files the quiet way the file tree does; the default
	// accent fill is loud beside the diff.
	uikit.QuietTree(nodes, func(node *gitTreeNode) string { return node.path }, func(node *gitTreeNode) []*gitTreeNode { return node.children }, func(node *gitTreeNode, row ui.TreeRow) {
		rowEl := uikit.QuietTreeRow(row).OnClick(func() {
			if node.index < 0 {
				row.Toggle()
			} else {
				choice.Set(node.path)
			}
		})
		// Paint the text color explicitly before and after selection so the
		// color transition never animates from an unset (transparent) value.
		rowEl.Style(s.TextColor(s.Palette.Text))
		uikit.CompactTreeLabel(node.name)
		uikit.TreeMetadata(node.status, a.secondaryInk())
		if node.index >= 0 {
			file := files[node.index]
			if file.Added > 0 {
				uikit.TreeMetadata(fmt.Sprintf("+%d", file.Added), s.Palette.Success)
			}
			if file.Deleted > 0 {
				uikit.TreeMetadata(fmt.Sprintf("-%d", file.Deleted), s.Palette.Danger)
			}
		}
	}, 25, s.Palette.Accent).Expanded(expanded).Select(choice).RowLabel(func(node *gitTreeNode) string { return node.name }).Key("git-tree")
}
