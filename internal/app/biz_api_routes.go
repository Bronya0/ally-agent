// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
)

type apiHandler func(*App, http.ResponseWriter, *http.Request)

// One inventory owns dispatch and the settings page's endpoint list.
type apiRoute struct {
	method, path, description string
	handle                    apiHandler
	web                       bool // Explicit opt-in for the LAN HTTPS listener.
}

// A malformed or misspelled runId must never turn a guarded operation
// into an unguarded one. URL.Query silently drops malformed pairs.
func apiQuery(handle apiHandler, names ...string) apiHandler {
	return func(a *App, w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			q, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil {
				apiWriteError(w, 400, "invalid query string")
				return
			}
			for key, values := range q {
				if !slices.Contains(names, key) || len(values) != 1 {
					apiWriteError(w, 400, "expected a single value per query parameter: "+strings.Join(names, ", "))
					return
				}
				if key == "runId" && (strings.TrimSpace(values[0]) == "" || len(values[0]) > 256) {
					apiWriteError(w, 400, "runId must be non-empty and at most 256 bytes")
					return
				}
			}
		}
		handle(a, w, r)
	}
}

// Parameterless actions accept an empty body or {}, but never silently
// execute an action with an invalid body or unexpected options.
func apiNoArgs(handle apiHandler) apiHandler {
	return func(a *App, w http.ResponseWriter, r *http.Request) {
		if err := apiDecodeOptionalBody(r, &struct{}{}); err != nil {
			apiWriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		handle(a, w, r)
	}
}

var apiRoutes = []apiRoute{
	{"GET", "/api/v1/health", "健康检查", (*App).apiHandleHealth, false},
	{"POST", "/api/v1/ai/complete", "直接调用模型补全", (*App).apiHandleAIComplete, false},
	{"GET", "/api/v1/sessions", "会话列表", apiQuery((*App).apiHandleListSessions, "workspace", "indexOnly"), true},
	{"POST", "/api/v1/sessions", "创建会话", (*App).apiHandleCreateSession, true},
	{"GET", "/api/v1/sessions/{id}", "会话状态", (*App).apiHandleSessionStatus, true},
	{"GET", "/api/v1/sessions/{id}/result", "任务结果", apiQuery((*App).apiHandleSessionResult, "runId"), false},
	{"GET", "/api/v1/sessions/{id}/messages", "读取会话消息", (*App).apiHandleSessionMessages, true},
	{"GET", "/api/v1/sessions/{id}/todos", "会话计划", (*App).apiHandleSessionPlan, true},
	{"GET", "/api/v1/sessions/{id}/questions", "待回答问题", (*App).apiHandleSessionQuestions, true},
	{"POST", "/api/v1/sessions/{id}/answers", "回答问题", (*App).apiHandleSessionAnswers, true},
	{"POST", "/api/v1/sessions/{id}/messages", "发送消息", apiQuery((*App).apiHandleSendMessage, "runId"), true},
	{"POST", "/api/v1/sessions/{id}/cancel", "取消运行", apiQuery(apiNoArgs((*App).apiHandleCancelSession), "runId"), true},
	{"POST", "/api/v1/sessions/{id}/compact", "压缩上下文", (*App).apiHandleCompactSession, true},
	{"POST", "/api/v1/sessions/{id}/compact/fast", "快速压缩", apiNoArgs((*App).apiHandleFastCompactSession), true},
	{"GET", "/api/v1/sessions/{id}/context", "上下文用量", (*App).apiHandleSessionContext, true},
	{"GET", "/api/v1/sessions/{id}/usage", "会话与任务 Token 用量", apiQuery((*App).apiHandleSessionUsage, "runId"), true},
	{"POST", "/api/v1/sessions/{id}/release", "释放会话内存", apiNoArgs((*App).apiHandleReleaseSession), false},
	{"DELETE", "/api/v1/sessions/{id}", "删除会话", apiNoArgs((*App).apiHandleDeleteSession), false},
	{"GET", "/api/v1/models", "模型列表", (*App).apiHandleListModels, true},
	{"POST", "/api/v1/models", "保存模型", (*App).apiHandleSaveModel, false},
	{"POST", "/api/v1/models/activate", "切换模型", (*App).apiHandleActivateModel, false},
	{"DELETE", "/api/v1/models/{modelId}", "删除模型", apiNoArgs((*App).apiHandleDeleteModel), false},
	{"GET", "/api/v1/mcp", "MCP 状态", (*App).apiHandleGetMcp, false},
	{"PUT", "/api/v1/mcp/config", "保存 MCP 配置", (*App).apiHandlePutMcpConfig, false},
	{"PUT", "/api/v1/mcp/servers/{name}", "保存单个 MCP 服务器", (*App).apiHandlePutMcpServer, false},
	{"DELETE", "/api/v1/mcp/servers/{name}", "删除单个 MCP 服务器", apiNoArgs((*App).apiHandleDeleteMcpServer), false},
	{"POST", "/api/v1/mcp/reconnect", "重新连接", apiNoArgs((*App).apiHandleReconnectMcp), false},
	{"GET", "/api/v1/skills", "技能列表", (*App).apiHandleListSkills, false},
	{"POST", "/api/v1/skills/refresh", "刷新", apiNoArgs((*App).apiHandleRefreshSkills), false},
	{"GET", "/api/v1/skills/{name}", "技能内容", (*App).apiHandleGetSkill, false},
	{"POST", "/api/v1/skills/{name}/enable", "启用技能", apiNoArgs((*App).apiHandleEnableSkill), false},
	{"POST", "/api/v1/skills/{name}/disable", "停用技能", apiNoArgs((*App).apiHandleDisableSkill), false},
	{"GET", "/api/v1/tools", "工具清单", (*App).apiHandleListTools, false},
	{"GET", "/api/v1/subagents", "子代理运行记录", (*App).apiHandleListSubagents, false},
	{"GET", "/api/v1/workspace", "工作区信息", (*App).apiHandleGetWorkspace, true},
	{"GET", "/api/v1/settings/skill-scan", "技能扫描配置", (*App).apiHandleGetSkillScanConfig, false},
	{"PUT", "/api/v1/settings/skill-scan", "更新技能扫描配置", (*App).apiHandlePutSkillScanConfig, false},
	{"GET", "/api/v1/settings", "运行设置", (*App).apiHandleGetSettings, false},
	{"PUT", "/api/v1/settings", "保存运行设置", (*App).apiHandlePutSettings, false},
	{"GET", "/api/v1/context/settings", "上下文加载", (*App).apiHandleContextSettings, false},
	{"PUT", "/api/v1/context/settings", "保存设置", (*App).apiHandlePutContextSettings, false},
	{"GET", "/api/v1/stats/tokens", "Token 统计", (*App).apiHandleTokenStats, false},
	{"GET", "/api/v1/ssh/servers", "SSH 服务器", apiQuery((*App).apiHandleListSSHServers, "workspace"), true},
	{"POST", "/api/v1/ssh/servers", "保存服务器", (*App).apiHandleSaveSSHServer, false},
	{"DELETE", "/api/v1/ssh/servers/{id}", "删除服务器", apiNoArgs((*App).apiHandleDeleteSSHServer), false},
	{"GET", "/api/v1/ssh/authorizations", "工作区授权", apiQuery((*App).apiHandleGetSSHAuthorizations, "workspace"), true},
	{"PUT", "/api/v1/ssh/authorizations", "工作区授权", apiQuery((*App).apiHandlePutSSHAuthorizations, "workspace"), true},
	{"GET", "/api/v1/services", "后台服务", (*App).apiHandleListServices, false},
	{"POST", "/api/v1/services", "启动服务", (*App).apiHandleStartService, false},
	{"GET", "/api/v1/services/{id}", "服务详情", (*App).apiHandleGetService, false},
	{"POST", "/api/v1/services/{id}/restart", "重启服务", (*App).apiHandleRestartService, false},
	{"GET", "/api/v1/services/{id}/output", "服务输出", (*App).apiHandleServiceOutput, false},
	{"POST", "/api/v1/services/{id}/stop", "停止服务", (*App).apiHandleStopService, false},
	{"GET", "/api/v1/tasks", "定时任务", (*App).apiHandleListTasks, false},
	{"POST", "/api/v1/tasks", "创建任务", (*App).apiHandleCreateTask, false},
	{"GET", "/api/v1/tasks/{id}", "任务详情", (*App).apiHandleGetTask, false},
	{"DELETE", "/api/v1/tasks/{id}", "删除任务", apiNoArgs((*App).apiHandleDeleteTask), false},
}

// APIEndpoints returns a copy containing only public route metadata.
func APIEndpoints() [][3]string {
	out := make([][3]string, 0, len(apiRoutes))
	for _, route := range apiRoutes {
		out = append(out, [3]string{route.method, route.path, route.description})
	}
	return out
}
