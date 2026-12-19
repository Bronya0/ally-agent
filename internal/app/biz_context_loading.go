// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"errors"
	"os"
	"slices"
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
	{workspaceHandoffContext, "上次会话交接", "新会话在首次成功压缩前参考同一工作区上次正常完成的问答。"},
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
func (a *App) DraftContextBreakdown(id, workspace string) (ContextBreakdown, bool) {
	if a.SessionContextStarted(id) {
		return ContextBreakdown{}, false
	}
	if id != "" {
		if exists, err := a.storedSessionHistoryExists(id); exists || err != nil {
			return ContextBreakdown{}, false
		}
		if a.sessionsDir != "" {
			if _, err := os.Stat(a.apiRunPath(id)); !errors.Is(err, os.ErrNotExist) {
				return ContextBreakdown{}, false
			}
		}
	}
	result := a.getContextBreakdown(id, workspace)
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
	snapshot, exists := a.sessionContextSettings[sid]
	if !exists {
		if !freeze {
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
	cfg.DisabledContext, cfg.DisabledTools = slices.Clone(snapshot.disabledContext), slices.Clone(snapshot.disabledTools)
	cfg.SubagentDisabledTools = slices.Clone(snapshot.subagentDisabledTools)
	return cfg
}

func optionalContext(cfg ConfigState, id string, load func() string) string {
	if !cfg.ContextEnabled(id) {
		return ""
	}
	return load()
}
