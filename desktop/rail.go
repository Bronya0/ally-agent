// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type modeItem struct {
	id, label, icon string
}

// railModeGap is the distance between two rail entries, shared by both states:
// with one row pitch the entries keep their heights when the rail collapses.
const railModeGap float32 = 2

// railTreeIndent steps a session row in under its workspace's name: the same
// column a page's label takes, so the tree and the page list share one grid.
const railTreeIndent float32 = sizeRailIcon + 10

// railSessionRowHeight is one session row in the rail, and railSessionBlockRows
// is how many of them one workspace shows before its list scrolls.
// is how much of the tree one workspace's list may take before it scrolls on its
// own: less than half, so a busy workspace keeps its neighbours on screen.
const (
	railSessionRowHeight float32 = 30
	railSessionBlockRows         = 4
)

// railMenuMinWidth keeps a group's popup from shrinking to the width of its
// longest label: it hugs the entries, no wider.
const railMenuMinWidth float32 = 132

var baseModes = []modeItem{
	{"chat", "Agent", "chat"},
	{"models", "模型", "models"},
	{"ssh", "SSH", "ssh"},
	{"skills", "技能", "skills"},
	{"mcp", "MCP", "mcp"},
	{"plugins", "插件", "plugins"},
	{"tasks", "任务", "tasks"},
	{"stats", "Token", "stats"},
}

// railPrimaryModes keep rows of their own: the pages opened during a working
// day. The rest open from a menu, so the rail does not grow a row per page.
var railPrimaryModes = []string{"models", "ssh"}

// railModeGroups names the menus the remaining pages open from. The split is by
// what a page is for: what the app can do, and what it has been doing.
var railModeGroups = []struct {
	id, label, icon string
	modes           []string
}{
	{"ability", "能力", "grid", []string{"skills", "mcp", "plugins"}},
	{"run", "运行", "clock", []string{"tasks", "stats"}},
}

func modeByID(id string) (modeItem, bool) {
	for _, mode := range baseModes {
		if mode.id == id {
			return mode, true
		}
	}
	return modeItem{}, false
}

func (a *desktop) modeHidden(id string) bool {
	return modeHiddenIn(a.config.HiddenModes, id)
}

func modeHiddenIn(hiddenModes []string, id string) bool {
	if id == "chat" || id == "settings" {
		return false
	}
	for _, name := range hiddenModes {
		if strings.EqualFold(strings.TrimSpace(name), id) {
			return true
		}
	}
	return false
}

// pluginModeIndex lists the rail entries enabled plugins contribute, as places
// in a.plugins: grouped plugins fold into one entry led by their first member.
type pluginModeIndex struct {
	top    []int
	groups [][]int
}

// pluginModes answers the rail's plugin entries once per change of the plugin
// list: the rail asks on every frame, and building the groups allocates a map.
func (a *desktop) pluginModes() pluginModeIndex {
	return a.pluginIndex.get(a.pluginsRevision, func(uint64) pluginModeIndex {
		var index pluginModeIndex
		groupIndex := map[string]int{}
		for i, p := range a.plugins {
			if !p.Enabled || !p.Valid || p.Mode == "" {
				continue
			}
			if p.Group == nil || p.Group.Key == "" {
				index.top = append(index.top, i)
				continue
			}
			key := p.Group.Key
			at, ok := groupIndex[key]
			if !ok {
				at = len(index.groups)
				groupIndex[key] = at
				index.groups = append(index.groups, nil)
			}
			index.groups[at] = append(index.groups[at], i)
		}
		return index
	})
}

func (a *desktop) rail() {
	p := a.currentPalette()

	if !a.prefs.RailExpanded {

		rail := ui.Column().Style(style.Width(widthRailCollapsed), style.NoShrink(true), style.Background(p.chromeColor()), style.BorderColor(p.line), style.Padding(4, railPadH), style.Gap(railModeGap), style.Align(style.Center), style.BorderWidth(0, 1, 0, 0))
		rail.Children(func() {
			ui.ScrollView().Key("rail-modes").Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Align(style.Center), style.Gap(railModeGap)).Children(func() { a.railModes(false) })
			})

			railToggleButton("rail-open", locales.Text("展开侧边栏（显示菜单名）"), "expand", func() {
				a.prefs.RailExpanded = true
				a.savePrefs()
			}, a.secondaryInk()).Style(style.TextColor(p.muted))
		})
		return
	}
	a.railBody(&a.prefs.RailWidth)
}

func (a *desktop) railBody(width *float32) {
	p := a.currentPalette()
	// The split this rail sits in draws the line between it and the page, so the rail
	// adds none of its own: two borders side by side read as one thick rule.

	rail := ui.Column().Style(style.Width(*width), style.Height(style.Fill), style.NoShrink(true), style.Background(p.chromeColor()), style.Padding(4, 6), style.Gap(railModeGap))
	rail.Children(func() {
		a.railModes(true)
		ui.Column().Style(style.Grow(1), style.MinHeight(0), style.Gap(gapInline)).Children(func() {
			a.railWorkspaces()
		})
		ui.Row().Style(style.NoShrink(true), style.Gap(gapTight), style.Align(style.Center)).Children(func() {

			railToggleButton("rail-close", locales.Text("收起侧边栏"), "collapse", func() {
				a.prefs.RailExpanded = false
				a.savePrefs()
			}, a.secondaryInk()).Style(style.TextColor(p.muted))
		})
	})
}

// railModes draws the rail's entries: the page in use, the pages opened all
// day, one menu per group, and settings last. Hidden modes leave the list and
// its menus; the plugin pages ride along with the plugins entry.
func (a *desktop) railModes(expanded bool) {
	pluginPage := strings.HasPrefix(a.page, "plugin:")
	a.railModeButton(expanded, "chat", locales.Text("Agent"), "chat", a.page == "chat" && !pluginPage)
	for _, id := range railPrimaryModes {
		mode, ok := modeByID(id)
		if !ok || a.modeHidden(id) {
			continue
		}
		a.railModeButton(expanded, mode.id, locales.Text(mode.label), mode.icon, a.page == mode.id)
	}
	plugins := a.pluginModes()
	for _, group := range railModeGroups {
		a.railModeGroupButton(expanded, group.id, group.label, group.icon, group.modes, plugins)
	}
	// The settings entry is always last and never hidden.
	a.railModeButton(expanded, "settings", locales.Text("设置"), "settings", a.page == "settings")
	// The folded rail has no tree, so the workspace history comes along as one more
	// entry, dressed and behaving like the ones above it: same square, same ink.
	if !expanded {
		// The slot keeps the entry's place in the column whatever the popup layer
		// does with the element it wraps: the rail must not size itself to that.
		ui.Box().Key("rail-ws-menu").Style(style.Width(heightRailItemCollapsed), style.Height(heightRailItemCollapsed), style.NoShrink(true)).Children(func() {
			a.workspaceHistoryMenu(style.AnchorTopRight, style.AnchorTopLeft, func(b ui.Element) {
				label := locales.Text("打开工作区历史")
				navItemOn(b, label, "folderopen", false, false, nil, a.secondaryInk())
				uikit.RightTooltip(b, label)
			})
		})
	}
}

// railModeGroupButton opens one group's pages in the app's own menu panel: a
// page of the group being shown carries the accent tint on the entry itself.
func (a *desktop) railModeGroupButton(expanded bool, id, label, iconName string, modes []string, plugins pluginModeIndex) {
	visible := make([]modeItem, 0, len(modes))
	active := false
	for _, modeID := range modes {
		if a.modeHidden(modeID) {
			continue
		}
		mode, ok := modeByID(modeID)
		if !ok {
			continue
		}
		visible = append(visible, mode)
		if a.page == modeID {
			active = true
		}
	}
	if len(visible) == 0 {
		if a.railMenu == id {
			a.closeRailMenu(id)
		}
		return
	}
	for _, i := range plugins.top {
		if a.plugins[i].Mode == a.page {
			active = true
		}
	}
	for _, group := range plugins.groups {
		for _, i := range group {
			if a.plugins[i].Mode == a.page {
				active = true
			}
		}
	}
	c := ui.Current()
	open := ui.NewSignal(false)
	hovered, panelHovered := false, false
	var cancel func()
	update := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
		if !hovered && !panelHovered {
			cancel = c.After(120*time.Millisecond, func() { open.Set(false) })
		}
	}
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	uikit.MenuButtonSignal(open, uikit.MenuOptions{
		MinWidth: railMenuMinWidth, Label: locales.Text(label),
		At: style.AnchorTopRight, Self: style.AnchorTopLeft,
		OnPanel: func(panel ui.Element) {
			panel.OnHover(func(in bool) { panelHovered = in; update() })
			ui.OnCleanup(func() { panelHovered = false })
		},
	}, func(b ui.Element) {
		navItemOn(b, locales.Text(label), iconName, expanded, active, func() { iconGlyph("chevron", sizeCaretInline).Style(style.NoShrink(true)) }, a.secondaryInk())
		b.OnHover(func(in bool) {
			hovered = in
			if in {
				open.Set(true)
			}
			update()
		})
	}, func(m *ui.MenuParts) {
		for _, mode := range visible {
			uikit.MenuItem(m, "nav-"+mode.id, locales.Text(mode.label), uikit.MenuItemOptions{Choice: true, Selected: a.page == mode.id, Icon: iconImage(mode.icon)}, a.secondaryInk()).OnClick(func() { a.changePage(mode.id) })
			if mode.id == "plugins" {
				a.railPluginItems(m, plugins)
			}
		}
	}).Key("nav-group-" + id)
}

func (a *desktop) railMenuFlag(id string) *bool {
	if a.railMenuFlags == nil {
		a.railMenuFlags = map[string]*bool{}
	}
	if flag, ok := a.railMenuFlags[id]; ok {
		return flag
	}
	flag := new(bool)
	a.railMenuFlags[id] = flag
	return flag
}

// railMenuTick applies the hover seen last frame unless a click pinned a group.
func (a *desktop) railMenuTick() {
	a.railMenu = a.railMenuPinned
	if a.railMenu == "" {
		a.railMenu = a.railMenuWant
	}
	a.railMenuWant = ""
}

// closeRailMenu drops the pin and pending hover for the closed group.
func (a *desktop) closeRailMenu(id string) {
	if a.railMenuWant == id {
		a.railMenuWant = ""
	}
	if a.railMenuPinned == id {
		a.railMenuPinned = ""
	}
	*a.railMenuFlag(id) = false
}

// railPluginItems lists the pages enabled plugins add under the plugins entry: a
// plugin that belongs to a group opens from its group's submenu.
func (a *desktop) railPluginItems(m *ui.MenuParts, plugins pluginModeIndex) {
	for _, i := range plugins.top {
		item := a.plugins[i]
		uikit.MenuItem(m, "nav-plugin-"+item.Mode, pluginTitle(item), uikit.MenuItemOptions{Choice: true, Selected: a.page == item.Mode}, a.secondaryInk()).OnClick(func() {
			a.changePage(item.Mode)
		})
	}
	for _, group := range plugins.groups {
		if len(group) == 0 {
			continue
		}
		head := a.plugins[group[0]]
		title := pluginTitle(head)
		if head.Group != nil && head.Group.Title != "" {
			title = head.Group.Title
		}
		// A group is a caption and its pages, not a submenu: a submenu is a
		// second panel the pointer has to cross, and a menu that follows the
		// pointer closes on the way.
		muted(title, fsTiny, a.secondaryInk()).Style(style.Padding(6, 10))
		for _, i := range group {
			item := a.plugins[i]
			uikit.MenuItem(m, "nav-plugin-"+item.Mode, pluginTitle(item), uikit.MenuItemOptions{Choice: true, Selected: a.page == item.Mode}, a.secondaryInk()).OnClick(func() {
				a.changePage(item.Mode)
			})
		}
	}
}

func pluginTitle(p backend.PluginInfo) string {
	if p.Menu.Title != "" {
		return p.Menu.Title
	}
	if p.Name != "" {
		return p.Name
	}
	return p.ID
}

func (a *desktop) railModeButton(expanded bool, id, label, iconName string, active bool) {
	if id == "chat" && active && expanded {
		row := ui.Row().Key("agent-nav-row").Style(style.Width(style.Fill), style.Height(heightRailItem))

		show := hoverOrFocus(row)
		row.Children(func() {
			railNavigationButton("nav-"+id, label, iconName, expanded, active, nil, a.secondaryInk()).Style(style.Grow(1), style.MinWidth(0), style.Padding(0, 28, 0, 0)).OnClick(func() { a.changePage(id) })
			ui.Box().Key("agent-new-slot").Style(style.Position(style.Absolute), style.Right(4), style.Top((heightRailItem-26)/2), style.Width(26), style.Height(26)).Children(func() {
				b := iconAction("agent-new-session", locales.Text("新建会话"), "plus", 26, func() { a.newSession() })
				opacity := func() float32 {
					if show() {
						return 1
					}
					return 0
				}
				uikit.HoverFade(b, opacity)
			})
		})
		return
	}
	railNavigationButton("nav-"+id, label, iconName, expanded, active, nil, a.secondaryInk()).OnClick(func() {
		a.changePage(id)
	})
}

// railWorkspaces draws the workspace tree: every workspace holds its sessions
// under it, so one place answers "where was that conversation" instead of a
// second list that could only ever show the workspace in use.
func (a *desktop) railWorkspaces() {
	p := a.currentPalette()
	// A little air between the page list and the tree: they are different kinds
	// of thing, and the gap is what says so.
	ui.Column().Key("rail-workspaces").Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(24), style.Margin(10, 0, 0, 0)).Children(func() {
		a.railSectionHeader("rail-ws", locales.Text("工作区"), a.prefs.RailWorkspaceOpen, locales.Text("添加工作区"), func() {
			a.prefs.RailWorkspaceOpen = !a.prefs.RailWorkspaceOpen
			if !a.prefs.RailWorkspaceOpen {
				a.railWSSearch = railSearchState{}
			}
			a.savePrefs()
		}, func() { a.chooseWorkspace() }, a.railWSSearch.open, func() {
			a.railWSSearch = railSearchToggle(a.railWSSearch)
			if a.railWSSearch.open && !a.prefs.RailWorkspaceOpen {
				a.prefs.RailWorkspaceOpen = true
				a.savePrefs()
			}
		})
		// The tree fills whatever the rail has left, and is built only while the
		// section is open: a folded section holds no rows at all.
		if !a.prefs.RailWorkspaceOpen {
			return
		}

		ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Style(style.Padding(3, 0, 0)).Children(func() {
			a.railSearchField("rail-ws-search", locales.Text("工作区或会话"), &a.railWSSearch)
			key := a.railTreeKey()
			// A new tree — another visit order or another query — starts at the top,
			// and the lists it held are dropped with it. Folding one workspace open
			// is not a new tree, so its neighbours keep the place they had.
			identity := railListIdentity{visits: key.visits, query: key.query}
			if !a.railListSet || a.railListKey != identity {
				a.railSessionLists, a.railListKey, a.railListSet = nil, identity, true
			}
			tree := ui.ScrollView().Key("workspace-tree").Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Label(locales.Text("工作区会话"))
			tree.Children(func() { a.railTreeContent(key, p) })
		})
	})
}

// workspaceDeleteHint labels the rail's per-workspace delete action, which
// removes the workspace's persisted sessions.
const workspaceDeleteHint = "删除该工作区的全部会话"

// railTree is the tree as the rail draws it: the temporary workspace, one block
// per workspace in visit order, and the note to show when there is nothing to
// list.
type railTree struct {
	temporary bool
	groups    []railGroup
	note      string
}

// railGroup is one workspace in the tree: its own row and the sessions under it,
// narrowed to what a query matched.
type railGroup struct {
	root     string
	open     bool
	sessions []backend.SessionIndexEntry
}

// railListIdentity names the tree the rail holds: another visit order or another
// query replaces it as a whole. Folding one workspace open is not a change of
// tree, so the lists keep their place.
type railListIdentity struct {
	visits uint64
	query  string
}

// railTreeKey names every input the tree depends on, so it is rebuilt when one of
// them changes and not on every frame.
type railTreeKey struct {
	sessions, visits, groups uint64
	current, open            string
	query                    string
}

func (a *desktop) railTreeKey() railTreeKey {
	current, open := "", ""
	if t := a.current(); t != nil {
		current, open = workspaceKey(t.Workspace), t.ID
	}
	return railTreeKey{
		sessions: a.sessRev, visits: a.workspaceVisitsRev, groups: a.railGroupsRev,
		current: current, open: open, query: strings.ToLower(strings.TrimSpace(a.railWSSearch.query)),
	}
}

// railGroups collects the workspaces the tree lists, in visit order, each with the
// sessions it shows: a query narrows both, and a workspace nothing matched drops
// out. It runs once per change of the tree's inputs.
func (a *desktop) railGroups(key railTreeKey) railTree {
	return a.railTreeMemo.get(key, func(railTreeKey) railTree {
		roots := a.workspaceHistoryRoots()
		tree := railTree{temporary: key.query == "" || strings.Contains(strings.ToLower(locales.Text("临时工作区")), key.query)}
		for _, root := range roots {
			all := a.workspaceSessionEntries(root)
			byName := key.query != "" && railWorkspaceMatches(root, key.query)
			sessions := all
			if key.query != "" && !byName {
				sessions = a.sessionsMatching(root, key.query, all)
			}
			if key.query != "" && !byName && len(sessions) == 0 {
				continue
			}
			tree.groups = append(tree.groups, railGroup{root: root, open: key.query != "" || a.railGroupOpen(root), sessions: sessions})
		}
		switch {
		case len(roots) == 0 && key.query == "":
			tree.note = locales.Text("无历史记录")
		case len(tree.groups) == 0 && !tree.temporary:
			tree.note = locales.Text("无匹配结果")
		}
		return tree
	})
}

func railWorkspaceMatches(root, query string) bool {
	return strings.Contains(strings.ToLower(workspaceLabel(root)), query) || strings.Contains(strings.ToLower(root), query)
}

// railTreeContent draws the tree: the temporary workspace, then each workspace's
// own row and, while it is open, the sessions under it.
func (a *desktop) railTreeContent(key railTreeKey, p palette) {
	tree := a.railGroups(key)
	ui.Column().Style(style.Width(style.Fill)).Children(func() {
		if tree.temporary {
			a.railTemporaryWorkspaceRow(p)
		}
		for _, group := range tree.groups {
			a.railWorkspaceGroupRow(group, p)
			if group.open {
				a.railSessions(group, p)
			}
		}

		if tree.note != "" {

			ui.Text(tree.note).Style(style.FontSize(fsSmall), style.TextColor(a.secondaryInk()), style.Padding(0, railContentInset()))
		}
	})
}

// railSessions draws one workspace's sessions as a list of their own: it holds
// four rows and scrolls inside for the rest, and the wheel carries on to the tree
// at its end, so the rail still reads as one column. A fixed window is what keeps
// one busy workspace from pushing its neighbours out of sight.
func (a *desktop) railSessions(group railGroup, p palette) {
	t := a.current()

	ui.List(group.sessions, func(session backend.SessionIndexEntry) string { return session.ID }, func(session backend.SessionIndexEntry, _ ui.ListRow) {
		a.railSessionRow(t, session, p)
	}).RowHeight(railSessionRowHeight).TrackScroll(a.railSessionListState(group.root)).Key("rail-sessions-"+workspaceKey(group.root)).
		Style(style.Width(style.Fill), style.MinHeight(0), style.MaxHeight(railSessionBlockHeight())).Label(workspaceLabel(group.root))
}

// railSessionListState keeps one workspace's sessions where the reader left them,
// so folding a neighbour open does not send the list back to its start.
func (a *desktop) railSessionListState(root string) *ui.ScrollState {
	key := workspaceKey(root)
	if a.railSessionLists == nil {
		a.railSessionLists = map[string]*ui.ScrollState{}
	}
	state, ok := a.railSessionLists[key]
	if !ok {
		state = ui.NewScrollState()
		a.railSessionLists[key] = state
	}
	return state
}

// railSessionBlockHeight is the window one workspace's sessions get: four rows,
// the same in a short rail and a tall one, so every workspace always shows as much
// of itself as its neighbour.
func railSessionBlockHeight() float32 {
	return railSessionRowHeight * railSessionBlockRows
}

// railGroupOpen reports whether a workspace shows its sessions: the choice made
// for it, else whether it is the workspace in use.
func (a *desktop) railGroupOpen(root string) bool {
	if open, ok := a.prefs.RailGroupOpen[workspaceKey(root)]; ok {
		return open
	}
	if t := a.current(); t != nil {
		return sameWorkspace(t.Workspace, root)
	}
	return false
}

// toggleRailGroup folds one workspace open or shut and remembers the choice, so
// the next start shows the tree the way it was left.
func (a *desktop) toggleRailGroup(root string) {
	a.setRailGroupOpen(root, !a.railGroupOpen(root))
}

// setRailGroupOpen records whether one workspace shows its sessions, keeping the
// record to the workspaces the rail still lists so it cannot grow with every
// folder ever opened.
func (a *desktop) setRailGroupOpen(root string, open bool) {
	key := workspaceKey(root)
	if key == "" {
		return
	}
	if a.prefs.RailGroupOpen == nil {
		a.prefs.RailGroupOpen = map[string]bool{}
	}
	a.prefs.RailGroupOpen[key] = open
	defer a.touchUI("rail")
	if len(a.prefs.RailGroupOpen) > maxRecentWorkspaces {
		kept := make(map[string]bool, len(a.prefs.RailGroupOpen))
		for _, listed := range a.workspaceHistoryRoots() {
			if open, ok := a.prefs.RailGroupOpen[workspaceKey(listed)]; ok {
				kept[workspaceKey(listed)] = open
			}
		}
		a.prefs.RailGroupOpen = kept
	}
	a.railGroupsRev++
	a.savePrefs()
}

// revealRailGroup opens the group holding the conversation on screen: switching
// to a session should show the tree it belongs to, even when that workspace was
// folded shut the last time the app ran.
func (a *desktop) revealRailGroup(root string) {
	key := workspaceKey(root)
	if key == "" || a.prefs.RailGroupOpen[key] {
		return
	}
	a.setRailGroupOpen(root, true)
}

// railTreeLabelInk keeps dark-mode history at the rail's secondary ink level,
// with a small lift for the current workspace and session.
func railTreeLabelInk(p palette, active bool) style.Color {
	if !p.dark {
		return p.text
	}
	if active {
		return p.muted.Mix(p.text, 0.30)
	}
	return p.muted
}

// railWorkspaceGroupRow draws a workspace's own row: a folder and the name, the
// actions floating over the row's end while the pointer is on it.
func (a *desktop) railWorkspaceGroupRow(group railGroup, p palette) {
	row := group.root
	active := false
	if t := a.current(); t != nil && sameWorkspace(t.Workspace, row) {
		active = true
	}
	el := ui.Row().Key("rail-ws-"+row).Style(style.Height(railSessionRowHeight), style.Radius(radiusControl), style.Padding(0, railContentInset()), style.Gap(gapInline), style.Align(style.Center))
	// Only the open session below has a selection fill. The current workspace
	// is identified by its label.
	el.Style(style.Background(style.Transparent), style.Hover(style.Background(p.hover)))
	uikit.RightTooltip(el, row)
	el.Children(func() {
		btn := ui.ButtonBase().Key("rail-ws-btn-"+row).Style(style.Grow(1), style.MinWidth(0), style.Height(28), style.Gap(10), style.Justify(style.Start), style.Cursor(style.CursorPointer)).Label(workspaceLabel(row))
		btn.OnClick(func() { a.toggleRailGroup(row) })
		btn.Children(func() {
			// A folder, open or shut, says both "this is a workspace" and whether its
			// sessions are showing: the row no longer needs a triangle beside it.
			folder := "folder"
			if group.open {
				folder = "folderopen"
			}
			// The icon takes the navigation's column, so every name in the rail
			// starts on one line whatever it belongs to.
			ui.Box().Style(style.Width(sizeRailIcon), style.Height(sizeRailIcon), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Children(func() {

				iconGlyph(folder, sizeRailIcon).Style(style.TextColor(a.secondaryInk()))
			})

			name := ui.Text(workspaceLabel(row)).Style(style.FontSize(fontRailLabel), style.TextColor(railTreeLabelInk(p, active)), style.SingleLine(true), style.MinWidth(0), style.Shrink(1))
			if active {

				name.Style(style.FontWeight(600))
			}
		})
		railRowActions(el, p, railSessionRowHeight, func() {
			open := tightIconAction("rail-ws-new-"+row, locales.Text("新建会话"), "plus", 18, func() {
				a.openWorkspaceEntry(row)
			})
			railHoverAction(el, open, false)
			del := tightDangerIconAction("rail-ws-del-"+row, locales.Text(workspaceDeleteHint), "close", 18, func() {
				a.removeWorkspaceHistory(row)
			})
			railHoverAction(el, del, false)
		})
	})
}

// railRowActions floats a row's hover actions over its right end. They are
// placed absolutely, so a hidden action costs the title no width: the name uses
// the whole row, and the actions cover its end only while the pointer is there.
func railRowActions(row ui.Element, p palette, height float32, build func()) {
	bar := ui.Row().Style(style.Position(style.Absolute), style.Right(railContentInset()-2), style.Top((height-22)/2), style.Height(22), style.Radius(4), style.Padding(0, 2), style.Gap(2), style.Align(style.Center))
	show := hoverOrFocus(row)
	bar.Style(style.Background(func() style.Color {
		if show() {
			return p.hover
		}
		return style.Transparent
	}))
	bar.Children(build)
}

// railTemporaryWorkspaceRow offers a fresh sandbox: its sessions live and die
// with the tabs, so it never holds a tree of its own.
func (a *desktop) railTemporaryWorkspaceRow(p palette) {
	label := locales.Text("临时")
	row := ui.Row().Key("rail-ws-temporary").Style(style.Height(railSessionRowHeight), style.Radius(radiusControl), style.Padding(0, railContentInset()), style.Gap(gapInline), style.Align(style.Center))
	row.Style(style.Background(style.Transparent), style.Hover(style.Background(p.hover)))
	uikit.RightTooltip(row, locales.Text("在系统临时目录创建沙箱，随标签页关闭自动删除"))
	row.Children(func() {
		btn := ui.ButtonBase().Key("rail-ws-temporary-btn").Style(style.Grow(1), style.Height(28), style.Gap(10), style.Justify(style.Start), style.Cursor(style.CursorPointer)).Label(label)
		btn.OnClick(func() { a.openWorkspaceEntry("") })
		btn.Children(func() {

			iconGlyph("folderopen", sizeRailIcon).Style(style.NoShrink(true), style.TextColor(a.secondaryInk()))

			ui.Text(label).Style(style.FontSize(fontRailLabel), style.TextColor(a.secondaryInk()), style.SingleLine(true))
		})
	})
}

// removeWorkspaceHistory deletes the persisted sessions recorded for one
// workspace and forgets its visit after successful deletion. A workspace opened
// without a saved session only needs its visit removed.
func (a *desktop) removeWorkspaceHistory(root string) {
	if root == "" || a.closing || a.core == nil {
		return
	}
	ids := a.workspaceSessionIDs(root)
	if len(ids) == 0 {
		// Nothing saved to delete, but the entry is still the record of having
		// worked there, so it goes through the same confirmation.
		a.confirmAction(locales.Text("删除历史记录"), fmt.Sprintf(locales.Text("将从历史中移除 %s。该工作区没有已保存的会话。"), workspaceLabel(root)), func() error {
			return nil
		}, func() {
			a.hideWorkspaceVisit(root)
		})
		return
	}
	var deleted, failures []string
	a.confirmAction(locales.Text("删除历史记录"), fmt.Sprintf(locales.Text("%s 的 %d 个会话将被永久删除，无法恢复。正在运行或压缩中的会话会跳过。"), workspaceLabel(root), len(ids)), func() error {
		deleted, failures = a.deleteWorkspaceSessions(ids, a.core.DeleteSession)
		return nil
	}, func() {
		a.applyWorkspaceRemoval(root, deleted, failures)
	})
}

// deleteWorkspaceSessions removes what the backend accepts and reports both
// lists. A running or compacting session is refused there, and the caller must
// keep it: counting it as deleted blanked a tab whose transcript still exists.
func (a *desktop) deleteWorkspaceSessions(ids []string, remove func(string) error) (deleted, failures []string) {
	for _, id := range ids {
		if err := remove(id); err != nil {
			failures = append(failures, err.Error())
			continue
		}
		deleted = append(deleted, id)
	}
	return deleted, failures
}

// applyWorkspaceRemoval forgets only the sessions that were deleted, and the
// workspace entry itself once none of its sessions are left.
func (a *desktop) applyWorkspaceRemoval(root string, deleted, failures []string) {
	a.forgetSessions(deleted)
	a.reloadSessions()
	if len(failures) > 0 {
		a.queueNotice(fmt.Sprintf(locales.Text("已删除 %d 个会话，%d 个未能删除：%s"), len(deleted), len(failures), strings.Join(failures, "；")), "error")
		return
	}
	a.hideWorkspaceVisit(root)
	a.queueNotice(fmt.Sprintf(locales.Text("已删除 %d 个会话"), len(deleted)), "success")
}

// workspaceSessionIDs lists every session recorded under root. It walks the
// whole index: workspaceSessions caps the list for display, and a deletion must
// not silently leave the rest on disk.
func (a *desktop) workspaceSessionIDs(root string) []string {
	ids := make([]string, 0, len(a.sessions))
	for _, entry := range a.sessions {
		if entry.ID != "" && sameWorkspace(entry.Workspace, root) {
			ids = append(ids, entry.ID)
		}
	}
	return ids
}

// railSessionRow draws one session of the rail. p is the palette the caller
// already resolved, so a row pays no lookup of its own. Sessions sit one step
// right of their workspace's row: the tree reads by indentation alone.
func (a *desktop) railSessionRow(t *conversation, entry backend.SessionIndexEntry, p palette) {
	busy := entry.ID == sessionBusyID(a, entry.ID)
	active := t != nil && t.ID == entry.ID
	// The indent steps the row in under its workspace's name; the end keeps only
	// the rail's own inset, so a title uses the row rather than stopping at a
	// mirror of the indent that nothing draws in.
	row := ui.Row().Style(style.Height(railSessionRowHeight), style.Radius(radiusControl), style.Padding(0, railContentInset(), 0, railContentInset()+railTreeIndent), style.Align(style.Center), style.Gap(gapInline))
	fill := style.Transparent

	if active {
		// One selected pill, the same tint the page list gives its entry.
		fill = style.Palette.Accent.Alpha(0.09)
	} else {
		row.Style(style.Hover(style.Background(p.hover)))
	}

	row.Style(style.Background(fadeColor(row, "fill", fill)))
	title := entry.Title
	if title == "" {
		title = locales.Text("会话")
	}
	uikit.RightTooltip(row, fmt.Sprintf(locales.Text("%s\n%s · %d 条"), title, fmtTime(entry.UpdatedAt), entry.MessageCount))
	row.Children(func() {
		btn := ui.ButtonBase().Key("rail-sess-btn-"+entry.ID).Style(style.Grow(1), style.MinWidth(0), style.Height(28), style.Justify(style.Start), style.Cursor(style.CursorPointer)).Label(title)
		btn.OnClick(func() { a.openSession(entry.ID) })
		btn.Children(func() {
			// FillWidth 把按钮的内容宽真正交给标题：不填满时 Text 拿不到一个确定的宽度，
			// 省略号比可用空间提前许多就落下了。标题吃掉余量，运行状态灯就落在行尾：
			// 每个会话的灯都在同一列，而不是跟着标题长短跑。
			ui.Row().Style(style.Width(style.Fill), style.MinWidth(0), style.Gap(5), style.Align(style.Center)).Children(func() {

				titleText := ui.Text(title).Style(style.FontSize(fontRailLabel), style.TextColor(railTreeLabelInk(p, active)), style.SingleLine(true), style.MinWidth(0), style.Shrink(1), style.Grow(1))
				if active {

					titleText.Style(style.FontWeight(600))
				}

				if busy {

					ui.Box().Style(style.Width(5), style.Height(5), style.NoShrink(true), style.Radius(3), style.Background(p.accent))
				}
			})
		})
		// 悬停操作浮在行尾，不占标题的地方：没悬停时标题能用满整行。
		railRowActions(row, p, railSessionRowHeight, func() {
			rename := tightIconAction("rail-sess-rename-"+entry.ID, locales.Text("重命名会话"), "edit", 18, func() {
				a.openSessionRename(entry.ID, title)
			})
			railHoverAction(row, rename, busy)
			del := tightDangerIconAction("rail-sess-del-"+entry.ID, locales.Text("删除会话"), "close", 18, func() {
				a.deleteSession(entry.ID, title)
			})
			railHoverAction(row, del, busy)
		})
	})
}

func sessionBusyID(a *desktop, id string) string {
	for _, t := range a.tabs {
		if t.ID == id && t.Busy {
			return id
		}
	}
	if t := a.openSessions[id]; t != nil && t.Busy {
		return id
	}
	return ""
}

type workspaceSessionKey struct {
	revision  uint64
	workspace string
}

// workspaceSessionEntries shares the full sorted index with search and menus.
// Filtering and sorting run only when the workspace or session index changes.
func (a *desktop) workspaceSessionEntries(workspace string) []backend.SessionIndexEntry {
	return a.wsSessionMemo.get(workspaceSessionKey{a.sessRev, workspace}, func(key workspaceSessionKey) []backend.SessionIndexEntry {
		var entries []backend.SessionIndexEntry
		for _, entry := range a.sessions {
			if key.workspace == "" || strings.EqualFold(entry.Workspace, key.workspace) {
				entries = append(entries, entry)
			}
		}
		sort.SliceStable(entries, func(i, j int) bool {
			return entries[i].UpdatedAt > entries[j].UpdatedAt
		})
		return entries
	})
}

// Pickers keep their short list; the rail searches and virtualizes the full index.
func (a *desktop) workspaceSessions(workspace string) ([]backend.SessionIndexEntry, int) {
	entries := a.workspaceSessionEntries(workspace)
	return entries[:min(len(entries), 80)], len(entries)
}

// petalsOverlay draws a light decorative layer after the original welcome
// effect: a handful of drifting sakura petals. It runs only while enabled.
func (a *desktop) petalsOverlay() {
	if !a.petals {
		return
	}
	still := uikit.StillMotion()
	ui.Overlay(func() {
		box := ui.Box().Style(style.Width(style.Fill), style.Height(style.Fill)).PassThrough(true)
		box.Draw(func(p *ui.Painter, r ui.Rect) {
			// Paint the petals alone: AnimationFrame on the context asked for a
			// frame that rebuilt the whole view at the display's rate, which a
			// chat full of messages paid for on every petal of every frame.
			// With reduced motion they rest in one still arrangement.
			ms := 0.0
			if !still {
				p.AnimationFrameRate(30)
				ms = float64(p.Now().UnixMilli())
			}
			for i := 0; i < 14; i++ {
				seed := float64(i)*0.37 + ms/4200
				x := float32((float64(i)*0.077 + 0.05) * float64(r.W))
				drift := float32(24 * math.Sin(seed*2.1))
				y := ms/9000 + float64(i)*0.113
				y = float64(r.H) * (y - float64(int(y)))
				p.Fill(ui.Rect{X: r.X + x + drift, Y: r.Y + float32(y), W: 7, H: 4}, style.RGBA(240, 183, 205, 0.55), 2)
			}
		})
	})
}

// Section headers reuse the navigation row's height: the name, its caret, then
// the actions. A section is not a folder, so it carries no icon and starts at the
// rail's own edge; the folders below it are the tree. The caret sits beside the
// name it folds; at the row's end it read as one more action. The add action is a
// sibling, so it never toggles the section.
func (a *desktop) railSectionHeader(id, label string, open bool, tip string, toggle, add func(), searchOpen bool, search func()) {
	ui.Row().Key(id+"-header").Style(style.Width(style.Fill), style.Height(heightRailItem)).Children(func() {
		btn := ui.ButtonBase().Key(id+"-toggle").Style(style.Grow(1), style.MinWidth(0), style.Height(heightControl+4), style.Padding(0, railContentInset()), style.Gap(6), style.Justify(style.Start), style.Radius(radiusControl), style.Cursor(style.CursorPointer)).Label(label)
		btn.OnClick(toggle)
		fill := style.Transparent

		btn.Style(style.Hover(style.Background(style.Palette.SurfaceHover)))

		btn.Style(style.Background(fadeColor(btn, "fill", fill)))
		btn.Children(func() {

			ui.Text(label).Style(style.FontSize(fontRailLabel), style.TextColor(a.secondaryInk()), style.SingleLine(true))
			arrow := "chevron"
			if open {
				arrow = "chevrondown"
			}

			iconGlyph(arrow, sizeCaretInline).Style(style.NoShrink(true), style.TextColor(a.secondaryInk()))
		})
		tone := uikit.IconQuiet
		if searchOpen {
			tone = uikit.IconAccentOn
		}
		uikit.IconButtonSized(id+"-search", locales.Text("搜索")+" · "+label, iconImage("search"), 22, 20*uikit.IconGlyphScale, tone, search, a.secondaryInk()).Style(style.NoShrink(true))
		uikit.IconButtonSized(id+"-add", tip, iconImage("plus"), 22, 20*uikit.IconGlyphScale, uikit.IconQuiet, add, a.secondaryInk()).Style(style.NoShrink(

			// railSearchState is one section's filter: whether its box shows, what was
			// typed, and whether the box still needs the keyboard focus.
			true))
	})
}

type railSearchState struct {
	open  bool
	query string
	focus bool
}

// railSearchToggle opens a closed filter and asks for its focus, or closes it
// and forgets the query, so rows cannot stay filtered with no box in sight.
func railSearchToggle(s railSearchState) railSearchState {
	if s.open {
		return railSearchState{}
	}
	return railSearchState{open: true, focus: true}
}

// railSearchField reveals one section's filter box. The keyboard is asked for
// on the frame the box appears only: asking every frame would keep the field
// from ever losing it.
func (a *desktop) railSearchField(id, label string, s *railSearchState) {
	if !s.open {
		return
	}

	field := uikit.SearchField(&s.query).Key(id).Style(style.Height(24)).Style(style.Padding(0, 6)).Style(style.FontSize(fsSmall)).Style(style.Width(style.Fill)).Style(style.NoShrink(true)).Label(label)
	if s.focus {
		field.Focus()
		s.focus = false
	}
	field.Style(style.Margin(0, 0, 3, 0))
}

// railSessionFilterKey is a query and the rows it filters: the scan runs once
// per change of either, not on every frame.
type railSessionFilterKey struct {
	revision  uint64
	workspace string
	query     string
}

// sessionsMatching keeps the sessions whose title holds the tree's query.
func (a *desktop) sessionsMatching(workspace, query string, entries []backend.SessionIndexEntry) []backend.SessionIndexEntry {
	if query == "" {
		return entries
	}
	return a.railSessFilter.get(railSessionFilterKey{a.sessRev, workspace, query}, func(railSessionFilterKey) []backend.SessionIndexEntry {
		out := make([]backend.SessionIndexEntry, 0, len(entries))
		for _, entry := range entries {
			title := entry.Title
			if title == "" {
				title = locales.Text("会话")
			}
			if strings.Contains(strings.ToLower(title), query) {
				out = append(out, entry)
			}
		}
		return out
	})
}

// Reserve the close slot while hidden; revealing it cannot move the title.
func railHoverAction(row, button ui.Element, disabled bool) {

	show := hoverOrFocus(row)
	opacity := func() float32 {
		if show() {
			return 1
		}
		return 0
	}

	button.Style(style.NoShrink(true)).Disabled(func() bool { return disabled || !show() })
	uikit.HoverFade(button, opacity)
}

var topNavigationIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24"><path d="M4 6.5h16M4 12h11M4 17.5h16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"/></svg>`))

// topNavigationMenu uses the same mode list and plugin index as the rail.
// MenuBase owns dismissal, focus and the opening/closing transition.
func (a *desktop) topNavigationMenu() {

	uikit.MenuButton(nil, uikit.MenuOptions{
		Width: 190, MaxHeightPercent: 85, Label: locales.Text("导航菜单"),
		At: style.AnchorBottomLeft, Self: style.AnchorTopLeft, Gap: 4,
	}, func(b ui.Element) {
		uikit.IconButtonOn(b.Disabled(!a.ready), locales.Text("导航菜单"), topNavigationIcon, 30, 18, uikit.IconQuiet, a.secondaryInk())
	}, func(m *ui.MenuParts) {
		entry := func(id, label, icon string) {
			uikit.MenuItem(m, "top-nav-"+id, label, uikit.MenuItemOptions{
				Choice: true, Selected: a.page == id, Icon: iconImage(icon),
			}, a.secondaryInk()).OnClick(func() { a.changePage(id) })
		}
		plugins := a.pluginModes()
		for _, mode := range baseModes {
			if mode.id == "plugins" {
				for _, i := range plugins.top {
					item := a.plugins[i]
					entry(item.Mode, pluginTitle(item), "plugins")
				}
				for _, group := range plugins.groups {
					for _, i := range group {
						item := a.plugins[i]
						entry(item.Mode, pluginTitle(item), "plugins")
					}
				}
			}
			if !a.modeHidden(mode.id) {
				entry(mode.id, locales.Text(mode.label), mode.icon)
			}
		}
		entry("settings", locales.Text("设置"), "settings")
	}).Key("top-navigation-menu")

}
