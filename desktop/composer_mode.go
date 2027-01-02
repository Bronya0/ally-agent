// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"maps"
	"slices"

	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	toolshared "ally-dev/internal/tools/shared"
	"ally-dev/locales"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type toolModeSelectorState struct {
	mode      string
	locked    bool
	overrides int
}

func (a *desktop) toolModeLocked(t *conversation) bool {
	return a.closing || t.Busy || t.ptcProbe != nil || t.uiState().CompactBusy || t.deletingHistory || a.sessionDeleting[t.ID]
}

func toolModeLabel(mode string) string {
	switch backend.NormalizeToolMode(mode) {
	case backend.ChatMode:
		return locales.Text("聊天模式")
	case backend.PTCMode:
		return locales.Text("PTC 模式")
	default:
		return locales.Text("标准模式")
	}
}

func toolModeIcon(mode string) string {
	switch backend.NormalizeToolMode(mode) {
	case backend.ChatMode:
		return "chat-bubble"
	case backend.PTCMode:
		return "terminal"
	default:
		return "chat"
	}
}

// Pending Python checks are bound to one particular conversation and one
// request. A slow result must not switch modes or consume revised input.
type ptcProbeRequest struct {
	choice                   uint64 // manual selection order, not a send probe
	send                     bool
	text, draft, model, mode string
	modelRef                 *backend.ModelIdentity
	attachments              []backend.AttachmentInput
}

func (a *desktop) selectToolMode(t *conversation, mode string) {
	mode = backend.NormalizeToolMode(mode)
	if a.toolModeLocked(t) {
		return
	}
	a.toolModeChoice++
	choice := a.toolModeChoice
	if backend.NormalizeToolMode(t.ToolMode) == mode {
		// Selecting an already-active mode in an old tab is still an
		// explicit choice for future conversations.
		a.rememberToolMode(mode, choice)
		return
	}
	if mode == backend.PTCMode && a.core != nil {
		a.beginPTCProbe(t, &ptcProbeRequest{mode: backend.NormalizeToolMode(t.ToolMode), choice: choice})
		return
	}
	a.commitToolMode(t, mode, choice)
}

func (a *desktop) rememberToolMode(mode string, choice uint64) {
	// The Python availability probe is asynchronous. Its late success may
	// switch its own tab but must not overwrite a newer successful choice.
	if choice <= a.toolModeRemembered {
		return
	}
	a.toolModeRemembered = choice
	if a.prefs.LastToolMode != mode {
		a.prefs.LastToolMode = mode
		a.savePrefs()
	}
}

func (a *desktop) commitToolMode(t *conversation, mode string, choice uint64) {
	if a.toolModeLocked(t) || backend.NormalizeToolMode(t.ToolMode) == mode {
		return
	}
	if a.core != nil {
		if err := a.core.PrepareToolModeChange(t.ID); err != nil {
			a.notifyError(err.Error())
			return
		}
	}
	t.ToolMode = mode
	t.toolModeRevision++
	t.publishFooter()
	a.rememberToolMode(mode, choice)
	if a.core != nil {
		a.persist(t)
	}
	a.refreshSessionFooter(t)
	if a.current() == t {
		a.focusValue().Set(t.ID)
	}
}

func (a *desktop) beginPTCProbe(t *conversation, req *ptcProbeRequest) {
	t.ptcProbe = req
	t.publishFooter()
	core, win := a.core, a.win
	if core == nil || win == nil {
		return
	} // Headless UI fixtures post completion explicitly.
	go func() {
		err := core.PTCAvailable()
		win.Update(func() { a.finishPTCProbe(t, req, err) })
	}()
}

func (a *desktop) finishPTCProbe(t *conversation, req *ptcProbeRequest, err error) {
	if t.ptcProbe != req {
		return
	}
	t.ptcProbe = nil
	t.publishFooter()
	if !slices.Contains(a.tabs, t) || a.toolModeLocked(t) || backend.NormalizeToolMode(t.ToolMode) != req.mode {
		return
	}
	defer func() {
		if a.current() == t {
			a.focusValue().Set(t.ID)
		}
	}()
	if err != nil {
		// Do not change modes or consume the input. A quick action without a
		// pre-existing draft can still be retried as ordinary text.
		if req.send && t.Draft == "" && req.draft == "" && req.text != "" {
			t.setDraft(req.text)
		}
		a.notifyError(locales.Text("PTC 模式需要本机 Python 3。"))
		return
	}
	if !req.send {
		a.commitToolMode(t, backend.PTCMode, req.choice)
		return
	}
	if t.Draft != req.draft || !slices.Equal(t.PendingAttachments, req.attachments) || t.AttachmentLoading ||
		t.Model != req.model || !samePTCProbeModel(t.ModelRef, req.modelRef) {
		a.notify(locales.Text("输入或附件已变化，请重新发送。"))
		return
	}
	if a.sendWithPTCAdmission(t, req.text, true) {
		t.uiState().CmdOpen.Set(false)
		t.closeMentionSearch()
	}
}

func samePTCProbeModel(a, b *backend.ModelIdentity) bool {
	if a == nil || b == nil {
		return a == b
	}
	return sameModelIdentity(*a, *b)
}

func (a *desktop) toolModeSelector(t *conversation, compact ...func() bool) {
	showLabel := func() bool { return len(compact) == 0 || !compact[0]() }
	mode := backend.NormalizeToolMode(t.ToolMode)
	locked := a.toolModeLocked(t)
	ink := a.secondaryInk()
	label := locales.Text("对话模式")
	placement := ui.Placement{Side: ui.SideTop, Offset: 6}
	if !t.homeComposer() {
		placement.Side, placement.Align = ui.SideBottom, style.End
	}
	uikit.MenuButton(nil, uikit.MenuOptions{Width: 258, MaxHeight: 330, Placement: placement}, func(b ui.Element) {
		b.Key("composer-tool-mode").Label(label).Description(toolModeLabel(mode)).Disabled(locked).DimDisabled(false).Style(
			style.Height(uikit.ButtonHeightSmall), style.Padding(1, 5), style.Gap(5), style.Align(style.Center),
			style.MinWidth(0), style.Radius(radiusSmall), style.Background(style.Transparent), style.Hover(style.Background(style.Palette.SurfaceHover)), style.TextColor(ink))
		if !locked {
			b.Style(style.Cursor(style.CursorPointer))
		}
		b.Children(func() {
			iconGlyph(toolModeIcon(mode), 15).Style(style.TextColor(ink), style.NoShrink(true))
			ui.Show(showLabel, func() {
				ui.Text(toolModeLabel(mode)).Style(style.FontSize(fsSmall), style.SingleLine(true), style.TextColor(ink))
				iconGlyph("chevron", 11).Style(style.Rotate(90), style.TextColor(ink), style.NoShrink(true))
			})
		})
		uikit.Tooltip(b, func() string {
			if t.ptcProbe != nil {
				return locales.Text("正在检查 Python 3…")
			}
			if locked {
				return locales.Text("运行中锁定：本轮结束后切换才生效")
			}
			if !showLabel() {
				return toolModeLabel(mode)
			}
			return ""
		})
	}, func(m *ui.MenuParts) {
		for _, option := range []struct{ mode, note string }{
			{backend.StandardMode, locales.Text("常规工具调用")},
			{backend.ChatMode, locales.Text("纯聊天，禁用所有工具")},
			{backend.PTCMode, locales.Text("每次调用独立运行 Python")},
		} {
			uikit.MenuItem(m, option.mode, toolModeLabel(option.mode), uikit.MenuItemOptions{
				Choice: true, Selected: mode == option.mode, Icon: iconImage(toolModeIcon(option.mode)), Subtitle: option.note,
			}, ink).OnClick(func() { a.selectToolMode(t, option.mode) })
		}
		divider()
		uikit.MenuItem(m, "session-tool-settings", locales.Text("会话工具配置"), uikit.MenuItemOptions{Icon: iconImage("settings")}, ink).
			OnClick(func() { a.openSessionToolSettings(t) })
	})
}

func (a *desktop) openSessionToolSettings(t *conversation) {
	if a.toolModeLocked(t) {
		return
	}
	st := t.uiState()
	st.ToolOverrideDraft = backend.NormalizeToolOverrides(t.ToolOverrides)
	st.ToolDefaults = slices.Clone(a.config.DisabledTools)
	if a.core != nil {
		st.ToolDefaults = a.core.SessionToolDefaults(t.ID)
	}
	st.ToolSettingsOpen.Set(true)
}

func (a *desktop) saveSessionToolSettings(t *conversation) {
	st := t.uiState()
	if a.applySessionOverrides(t, st.ToolOverrideDraft) {
		st.ToolSettingsOpen.Set(false)
	}
}

func (a *desktop) applySessionOverrides(t *conversation, draft map[string]bool) bool {
	if a.toolModeLocked(t) {
		return false
	}
	overrides := backend.NormalizeToolOverrides(draft)
	if a.core != nil {
		if err := a.core.SetSessionToolOverrides(t.ID, overrides); err != nil {
			a.notifyError(err.Error())
			return false
		}
	}
	if !maps.Equal(t.ToolOverrides, overrides) {
		t.ToolOverrides = overrides
		t.toolModeRevision++
		t.publishFooter()
		if a.core != nil {
			a.persist(t)
		}
		a.refreshSessionFooter(t)
	}
	return true
}

type sessionCapability struct {
	key, label, detail string
	enabled            bool
}

func (a *desktop) sessionCapabilities(kind string, defaults []string) []sessionCapability {
	var items []sessionCapability
	switch kind {
	case "skills":
		for _, sk := range a.skills {
			items = append(items, sessionCapability{backend.SkillOverrideKey(sk.Name), sk.Name, "", !a.skillDisabled(sk.Name)})
		}
	case "mcp":
		for _, server := range a.mcpServers {
			if str(server, "status") == "disabled" {
				continue
			}
			host := str(server, "name")
			for _, raw := range list(server, "tools") {
				if tool, ok := raw.(map[string]any); ok {
					name := str(tool, "name")
					items = append(items, sessionCapability{backend.McpOverrideKey(host, name), name, host, !boolOf(tool, "disabled")})
				}
			}
		}
	case "tools":
		seen := map[string]bool{}
		for _, tool := range toolshared.Builtins() {
			if tool.Function == nil {
				continue
			}
			name := toolshared.BuiltinDisableKey(tool.Function.Name)
			if seen[name] {
				continue
			}
			seen[name] = true
			items = append(items, sessionCapability{name, builtinToolLabel(tool.Function.Name), name, !slices.ContainsFunc(defaults, builtinNameMatches(name))})
		}
	}
	return items
}

func (a *desktop) capabilityRows(t *conversation, items []sessionCapability, live bool) {
	if len(items) == 0 {
		fieldNote(locales.Text("暂无工具"), a.secondaryInk())
		return
	}
	values := t.uiState().ToolOverrideDraft
	if live {
		values = t.ToolOverrides
	}
	footer := t.footerValue()
	locked := func() bool {
		footer.Get()
		return a.toolModeLocked(t)
	}
	for _, item := range items {
		value, explicit := values[item.key]
		if !explicit {
			value = item.enabled
		}
		enabled := ui.NewSignal(value)
		overridden := ui.NewSignal(explicit)
		commit := func(inherit bool) {
			draft := t.uiState().ToolOverrideDraft
			if live {
				draft = maps.Clone(t.ToolOverrides)
				if draft == nil {
					draft = map[string]bool{}
				}
			}
			if inherit {
				delete(draft, item.key)
			} else {
				draft[item.key] = enabled.Peek()
			}
			if live && !a.applySessionOverrides(t, draft) {
				draft = t.ToolOverrides
			}
			v, ok := draft[item.key]
			if !ok {
				v = item.enabled
			}
			enabled.Set(v)
			overridden.Set(ok)
		}
		inherited := locales.Text("跟随全局（启用）")
		if !item.enabled {
			inherited = locales.Text("跟随全局（禁用）")
		}
		ui.Row().Key(item.key).Style(style.Width(style.Fill), style.Height(32), style.Align(style.Center), style.Gap(gapInline)).Children(func() {
			ui.Row().Style(style.Grow(1), style.MinWidth(0), style.Align(style.Center), style.Gap(gapInline)).Children(func() {
				ui.Text(item.label).Style(style.FontSize(fsSmall), style.SingleLine(true), style.MinWidth(0)).TooltipTruncated()
				if item.detail != "" && item.detail != item.label {
					ui.Text(item.detail).Style(style.FontSize(fsTiny), style.TextColor(a.secondaryInk()), style.SingleLine(true), style.MinWidth(0), style.Shrink(1)).TooltipTruncated()
				}
			})
			ui.Show(overridden.Get, func() {
				mutedIconAction("inherit", inherited, "undo", 24, func() { commit(true) }).Disabled(locked)
			})
			uikit.SwitchSignal(enabled, item.label, uikit.SwitchOptions{Small: true}).Key("override-" + item.key).Disabled(locked).OnChange(func() { commit(false) })
		})
	}
}

func (a *desktop) sessionToolDialog(t *conversation) {
	st := t.uiState()
	key := "session-tool-settings-" + t.ID
	a.formDialog(&st.ToolSettingsOpen, 520, 630, locales.Text("会话工具配置"),
		locales.Text("会话配置优先于全局默认；聊天模式始终禁用全部工具。依赖及模型能力限制仍生效。"),
		func() {
			group := ui.NewSignal(0)
			uikit.SegmentedSignal(group, []style.Color{a.secondaryInk()}, locales.Text("内置工具"), locales.Text("技能"), locales.Text("MCP 工具池"))
			a.viewRegion(key, func() {
				ui.DynamicOn(group.Get, func(index int) {
					kind := []string{"tools", "skills", "mcp"}[index]
					a.capabilityRows(t, a.sessionCapabilities(kind, st.ToolDefaults), false)
				})
			})
		}, func() {
			uikit.Action(locales.Text("全部跟随全局"), uikit.ActionOptions{Style: uikit.Quaternary}).OnClick(func() {
				st.ToolOverrideDraft = map[string]bool{}
				a.touchUI(key)
			})
			ui.Spacer()
			uikit.Action(locales.Text("取消"), uikit.ActionOptions{Style: uikit.Secondary}).OnClick(func() { st.ToolSettingsOpen.Set(false) })
			uikit.Action(locales.Text("保存"), uikit.ActionOptions{Tone: uikit.Primary}).OnClick(func() { a.saveSessionToolSettings(t) })
		})
}
