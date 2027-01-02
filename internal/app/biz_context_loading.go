// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	toolshared "ally-dev/internal/tools/shared"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
)

// ContextLoadingOption describes one optional automatic context source.
type ContextLoadingOption struct{ ID, Label, Description string }

const BuiltinSystemContext = "builtin_system_prompt"

var contextLoadingOptions = []ContextLoadingOption{
	{BuiltinSystemContext, "内置系统提示词与运行环境", "关闭后不发送 Ally 的内置系统提示词和运行环境，不改变工具权限。"},
	{"user_instructions", "用户级指令", "加载 ~/.agents/AGENTS.md。"},
	{"project_instructions", "工作区根指令", "加载根目录 AGENTS.md，兼容 CLAUDE.md。"},
	{"subdirectory_instructions", "子目录指令", "加载一级非隐藏子目录的 AGENTS.md。"},
	{"custom_prompt", "自定义提示词", "加载设置中的自定义提示词。"},
	{"user_profile", "用户档案", "加载 USER.md 中的跨项目偏好。"},
	{"skills", "技能清单", "加载已启用技能的元数据，正文按需加载。"},
	{"mcp_catalog", "MCP 工具清单", "加载 MCP 工具目录，完整定义仍按需查询；不改变连接与工具执行权限。"},
	{"workspace_map", "工作区结构", "仅加载工作区根路径和子目录。"},
	{"memory_index", "记忆索引", "加载记忆路径和描述，正文仍按需读取。"},
	{"project_lessons", "项目教训", "加载 LESSONS.md 的近期索引条目，正文按需读取。"},
	{"code_graph", "代码图谱", "加载 CODEGRAPH.md 的项目导航。"},
}

func ContextLoadingOptions() []ContextLoadingOption { return slices.Clone(contextLoadingOptions) }
func (cfg ConfigState) ContextEnabled(id string) bool {
	return !slices.Contains(cfg.DisabledContext, id)
}

const ContextChangedEvent = "context:changed"

func (a *App) emitContextChange() { a.emit(ContextChangedEvent, nil) }

// SessionContextStarted is the cheap in-memory guard for an async UI result.
// An admitted run already owns its session, even before it freezes the prefix.
func (a *App) SessionContextStarted(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, frozen := a.sessionContextSettings[id]
	_, mutating := a.sessionMutations[id]
	return frozen || mutating || a.activeRunForSession(id) != ""
}

// DraftContextBreakdown is only for settings-driven refreshes. A prior run
// that was released, truncated or restored can still have no visible rows.
func (a *App) DraftContextBreakdown(id, workspace string, modes ...string) (ContextBreakdown, bool) {
	if a.SessionContextStarted(id) {
		return ContextBreakdown{}, false
	}
	if id != "" {
		if exists, err := a.storedSessionHistoryExists(id); exists || err != nil {
			return ContextBreakdown{}, false
		}
		if a.sessionDB != nil {
			if run, err := a.readAPIRun(id); err != nil || run.Outcome.RunID != "" || len(run.Receipts) != 0 {
				return ContextBreakdown{}, false
			}
		} else if a.sessionsDir != "" {
			if _, err := os.Stat(a.apiRunPath(id)); !errors.Is(err, os.ErrNotExist) {
				return ContextBreakdown{}, false
			}
		}
	}
	result := a.getContextBreakdown(id, workspace, modes...)
	return result, !a.SessionContextStarted(id)
}

type contextSettingsSnapshot struct{ disabledContext, disabledTools, subagentDisabledTools []string }

// Keep choices across prompt refresh/compaction; release them with the session.
// Preview callers must never create a snapshot.
func (a *App) contextSettingsForSession(sid string, cfg ConfigState, freeze bool) ConfigState {
	if sid == "" {
		return cfg
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	cfg.sessionOverrides = a.sessionToolOverrides[sid]
	snapshot, exists := a.sessionContextSettings[sid]
	if !exists {
		if !freeze {
			cfg.DisabledTools = applySessionToolOverrides(cfg.DisabledTools, a.sessionToolOverrides[sid])
			return cfg
		}
		snapshot = contextSettingsSnapshot{
			disabledContext:       slices.Clone(cfg.DisabledContext),
			disabledTools:         slices.Clone(cfg.DisabledTools),
			subagentDisabledTools: slices.Clone(cfg.SubagentDisabledTools),
		}
		if a.sessionContextSettings == nil {
			a.sessionContextSettings = map[string]contextSettingsSnapshot{}
		}
		a.sessionContextSettings[sid] = snapshot
	}
	cfg.DisabledContext = slices.Clone(snapshot.disabledContext)
	cfg.DisabledTools = applySessionToolOverrides(snapshot.disabledTools, a.sessionToolOverrides[sid])
	cfg.SubagentDisabledTools = slices.Clone(snapshot.subagentDisabledTools)
	return cfg
}

// A session override is tri-state: absent inherits the frozen global default,
// true explicitly enables, and false explicitly disables the built-in.
func applySessionToolOverrides(base []string, overrides map[string]bool) []string {
	if len(overrides) == 0 {
		return slices.Clone(base)
	}
	off := make(map[string]bool, len(base))
	for _, name := range base {
		off[toolshared.BuiltinDisableKey(name)] = true
	}
	for name, enabled := range overrides {
		if !toolshared.IsBuiltinTool(name) {
			continue
		}
		if enabled {
			delete(off, name)
		} else {
			off[name] = true
		}
	}
	return slices.Sorted(maps.Keys(off))
}

type sessionOverrides map[string]bool

func SkillOverrideKey(name string) string {
	return "skill:" + strings.ToLower(strings.TrimSpace(name))
}

func McpOverrideKey(server, name string) string {
	return "mcp:" + mcpServerID(server) + "." + name
}

func (o sessionOverrides) mcpEnabled(server, name string, disabled bool) bool {
	if len(o) > 0 {
		if enabled, ok := o[McpOverrideKey(server, name)]; ok {
			return enabled
		}
	}
	return !disabled
}

func NormalizeToolOverrides(overrides map[string]bool) map[string]bool {
	out := make(map[string]bool, len(overrides))
	// Sort aliases for deterministic normalization of legacy or imported data.
	for _, name := range slices.Sorted(maps.Keys(overrides)) {
		if skill, ok := strings.CutPrefix(name, "skill:"); ok && strings.TrimSpace(skill) != "" {
			out[SkillOverrideKey(skill)] = overrides[name]
			continue
		}
		if id, ok := strings.CutPrefix(name, "mcp:"); ok {
			if _, _, valid := SplitMcpToolID(id); valid {
				out[name] = overrides[name]
			}
			continue
		}
		key := toolshared.BuiltinDisableKey(name)
		if toolshared.IsBuiltinTool(key) {
			out[key] = overrides[name]
		}
	}
	return out
}

// SessionToolDefaults returns the underlying defaults, without overrides, for
// the per-conversation settings dialog. It never freezes a draft session.
func (a *App) SessionToolDefaults(sid string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if saved, ok := a.sessionContextSettings[sid]; ok {
		return slices.Clone(saved.disabledTools)
	}
	return slices.Clone(a.config.DisabledTools)
}

func (a *App) invalidateToolModeMeasurementLocked(sid string) {
	delete(a.contextAnchors, sid)
	a.invalidateSessionContextLockLocked(sid)
	if live, ok := a.liveBreakdown[sid]; ok {
		live.MeasuredTokens, live.MeasuredMessages, live.TrailingTokens = 0, 0, 0
		live.hasRequestContext = false
		finalizeContextBreakdownTotal(&live)
		a.liveBreakdown[sid] = live
	}
}

func (a *App) setSessionToolOverridesLocked(sid string, overrides map[string]bool) {
	if sid == "" {
		return
	}
	overrides = NormalizeToolOverrides(overrides)
	if maps.Equal(a.sessionToolOverrides[sid], overrides) {
		return
	}
	if a.sessionToolOverrides == nil {
		a.sessionToolOverrides = make(map[string]map[string]bool)
	}
	if len(overrides) == 0 {
		delete(a.sessionToolOverrides, sid)
	} else {
		a.sessionToolOverrides[sid] = overrides
	}
	// Explicit session configuration change: refresh the schema/catalog and
	// skill listing together, without replacing the frozen global defaults.
	delete(a.sessionRequestPrefixes, sid)
	a.invalidateToolModeMeasurementLocked(sid)
}

// SetSessionToolOverrides changes only the selected idle conversation.
func (a *App) SetSessionToolOverrides(sid string, overrides map[string]bool) error {
	a.mu.Lock()
	if _, changing := a.sessionMutations[sid]; changing || a.activeRunForSession(sid) != "" {
		a.mu.Unlock()
		return errSessionBusy
	}
	if _, compacting := a.compactingCancels[sid]; compacting {
		a.mu.Unlock()
		return errSessionCompacting
	}
	a.setSessionToolOverridesLocked(sid, overrides)
	a.mu.Unlock()
	return nil
}
