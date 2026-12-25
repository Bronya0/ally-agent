// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"ally-dev/internal/tools/imagegen"
	toolshared "ally-dev/internal/tools/shared"
)

// 每个内置工具的执行体只有「解码参数 → 干活」两件事：工作区解析、本轮工具可用性、
// 截断参数拦截、purpose 注入都在 executeTool 的前缀里做完。带副作用的后处理
// （校验附加、缓存失效）留在各自函数里，因为它和这一步的关系只有这里知道。
//
// 登记点在 tool_specs.go 的 toolSpecs 表；契约测试要求每个已声明工具
// 都有实现，漏写会直接红。

func execImageTool(a *App, call toolCall) (any, []string, error) {
	var req imagegen.Request
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	data, err := a.imageWithConfig(call.ctx, call.cfg, call.sessionID, call.name, req)
	return data, warnings, err
}

func execScreenshot(a *App, call toolCall) (any, []string, error) {
	var req ScreenshotRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	data, err := a.screenshotWithConfig(call.ctx, call.cfg, req)
	return data, warnings, err
}

func execListFiles(a *App, call toolCall) (any, []string, error) {
	var req ListFilesRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	req.ModelFacing = true
	data, err := a.listFilesWithConfig(call.cfg, req)
	return data, warnings, err
}

func execEdit(a *App, call toolCall) (any, []string, error) {
	// The model-facing request is the flat FileTextEdits itself: exactly
	// one file per call, path/changes at the top level. Multi-file
	// changes are parallel edit calls in one model response. Truncated
	// arguments never reach here: prepareToolCallsForExecution has
	// already rewritten them to the truncation marker, which fails in
	// executeTool with E_TRUNCATED_ARGS and the model resends the complete call.
	var req FileTextEdits
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	if err := validateModelEditToolRequest([]FileTextEdits{req}); err != nil {
		return nil, warnings, err
	}
	res, err := a.editFilesWithContext(call.ctx, call.cfg, []FileTextEdits{req})
	if err != nil {
		return res, warnings, err
	}
	var data any = attachValidation(res, a.validateChangedFiles(call.ctx, call.cfg, []string{req.Path}))
	a.invalidateWorkspaceMapCache(call.cfg)
	a.invalidateGitStatus(call.cfg.Workspace)
	return data, warnings, nil
}

func execCreate(a *App, call toolCall) (any, []string, error) {
	var req CreateFileRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	var data any
	a.withFileOpsLock(func() {
		if call.ctx.Err() != nil {
			err = codedToolError("E_CANCELLED", call.ctx.Err())
			return
		}
		data, err = a.createFileWithConfig(call.cfg, req)
	})
	if err != nil {
		return data, warnings, err
	}
	data = attachValidation(data, a.validateChangedFiles(call.ctx, call.cfg, []string{req.Path}))
	a.invalidateWorkspaceMapCache(call.cfg)
	a.invalidateGitStatus(call.cfg.Workspace)
	return data, warnings, nil
}

func execDelete(a *App, call toolCall) (any, []string, error) {
	var req DeletePathRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	deletePaths, err := resolveDeletePathList(req.Paths)
	if err != nil {
		return nil, warnings, err
	}
	var data any
	a.withFileOpsLock(func() {
		if call.ctx.Err() != nil {
			err = codedToolError("E_CANCELLED", call.ctx.Err())
			return
		}
		data, err = a.deletePathsWithConfig(call.cfg, deletePaths, req.Recursive)
	})
	if err != nil {
		return data, warnings, err
	}
	a.invalidateWorkspaceMapCache(call.cfg)
	a.invalidateGitStatus(call.cfg.Workspace)
	return data, warnings, nil
}

func execCommand(a *App, call toolCall) (any, []string, error) {
	// A model that passes alias to the local tool means to run remotely. The
	// lenient decoder would only warn about the unknown field and then run the
	// command on this machine, so refuse it and name the right tool. Read the
	// raw value: a non-string alias must not slip through.
	var probe map[string]json.RawMessage
	if json.Unmarshal(call.args, &probe) == nil {
		if raw, ok := probe["alias"]; ok && strings.TrimSpace(string(raw)) != "null" {
			return nil, nil, codedToolError("E_BAD_ARGS", fmt.Errorf("command runs locally and takes no alias (got %s); use remote_run_command for remote work", strings.TrimSpace(string(raw))))
		}
	}
	var req CommandRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	data, err := a.runCommandWithConfig(call.ctx, call.cfg, req)
	return data, warnings, err
}

func execService(a *App, call toolCall) (any, []string, error) {
	var req BackgroundProcessRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	var data any
	action := strings.ToLower(strings.TrimSpace(req.Action))
	switch action {
	case "start":
		data, err = a.startServiceWithConfig(call.ctx, call.cfg, StartServiceRequest{
			Name:        req.Name,
			Description: req.Description,
			Command:     req.Command,
		})
	case "stop":
		if err = a.checkServiceWorkspace(call.cfg, req.ID); err == nil {
			data, err = a.stopService(StopServiceRequest{ID: req.ID})
		}
	case "restart":
		data, err = a.restartServiceWithConfig(call.ctx, call.cfg, req.ID)
	case "list":
		data, err = a.listServicesForTool(call.cfg, req.IncludeFinished)
	case "read":
		if err = a.checkServiceWorkspace(call.cfg, req.ID); err == nil {
			data, err = a.readServiceOutput(ServiceReadRequest{
				ID:        req.ID,
				TailBytes: req.TailBytes,
			})
		}
	default:
		err = codedToolError("E_BAD_BACKGROUND_ACTION", errors.New("action must be start, stop, restart, list, or read"))
	}
	if err == nil && (action == "start" || action == "restart") {
		if info, ok := data.(ServiceInfo); ok && isValidTempWorkspacePath(info.Workspace) {
			warnings = append(warnings, tempWorkspaceServiceNotice)
		}
	}
	return data, warnings, err
}

func execWait(a *App, call toolCall) (any, []string, error) {
	var req WaitRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	data, err := waitWithContext(call.ctx, req)
	return data, warnings, err
}

func execAsk(a *App, call toolCall) (any, []string, error) {
	var req AskRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	if child := delegateAskInvocationFromContext(call.ctx); child != nil {
		data, err := a.executeDelegateAsk(call.ctx, child, req)
		return data, warnings, err
	}
	data, err := a.executeAsk(call.ctx, call.sessionID, req)
	return data, warnings, err
}

func execSuggest(a *App, call toolCall) (any, []string, error) {
	var req struct {
		Items []string `json:"items"`
	}
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	items, _ := normalizeSuggestItems(req.Items)
	if len(items) == 0 {
		return nil, warnings, codedToolError("E_BAD_SUGGEST", errors.New("items must contain at least 1 suggestion with text"))
	}
	return map[string]any{"items": items}, warnings, nil
}

func execScheduledTask(a *App, call toolCall) (any, []string, error) {
	var req ScheduledTaskToolRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	data, err := a.executeScheduledTaskTool(call.cfg, req)
	if err == nil && strings.EqualFold(strings.TrimSpace(req.Action), "create") {
		if result, ok := data.(ScheduledTaskToolResult); ok && result.Task != nil && isValidTempWorkspacePath(result.Task.Workspace) {
			warnings = append(warnings, tempWorkspaceScheduledTaskNotice)
		}
	}
	return data, warnings, err
}

func execFetch(a *App, call toolCall) (any, []string, error) {
	var req HTTPRequestToolRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	if string(req.JSON) == "null" {
		req.JSON = nil
	}
	var data any
	if call.name == "http_request" {
		data, err = a.httpRequestToolWithConfig(call.ctx, call.cfg, req)
	} else {
		data, err = a.fetchToolWithConfig(call.ctx, call.cfg, req)
	}
	if response, ok := data.(HTTPRequestToolResult); err == nil && ok && response.SavedPath != "" {
		a.invalidateWorkspaceMapCache(call.cfg)
		a.invalidateGitStatus(call.cfg.Workspace)
	}
	return data, warnings, err
}

func execWebFetch(a *App, call toolCall) (any, []string, error) {
	var req WebFetchRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	data, err := a.webFetchToolWithConfig(call.ctx, call.cfg, req)
	return data, warnings, err
}

func execSSHCluster(a *App, call toolCall) (any, []string, error) {
	var req SSHClusterRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	data, err := a.executeSSHClusterTool(call.cfg.Workspace, req)
	return data, warnings, err
}

func execRemoteRead(a *App, call toolCall) (any, []string, error) {
	var req RemoteReadFileRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	res, err := a.remoteReadFile(call.ctx, req)
	res.RemoteAlias = strings.TrimSpace(req.Alias)
	return res, warnings, err
}

func execRemoteEdit(a *App, call toolCall) (any, []string, error) {
	// Flat single-file request: target + the same path/changes as
	// local edit. Truncated arguments are rejected upstream the same way
	// as edit (E_TRUNCATED_ARGS marker), so only complete JSON lands here.
	var req RemoteEditRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	if err := validateModelEditToolRequest([]FileTextEdits{req.file()}); err != nil {
		return nil, warnings, err
	}
	res, err := a.remoteEdit(call.ctx, req)
	res.RemoteAlias = strings.TrimSpace(req.Alias)
	return res, warnings, err
}

func execRemoteCreateFile(a *App, call toolCall) (any, []string, error) {
	var req RemoteCreateFileRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	res, err := a.remoteCreateFile(call.ctx, req)
	res.RemoteAlias = strings.TrimSpace(req.Alias)
	return res, warnings, err
}

func execRemoteDeletePath(a *App, call toolCall) (any, []string, error) {
	var req RemoteDeletePathRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	res, err := a.remoteDeletePath(call.ctx, req)
	res.RemoteAlias = strings.TrimSpace(req.Alias)
	return res, warnings, err
}

func execRemoteRunCommand(a *App, call toolCall) (any, []string, error) {
	var req RemoteRunCommandRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	res, err := a.remoteRunCommand(call.ctx, req)
	res.RemoteAlias = strings.TrimSpace(req.Alias)
	return res, warnings, err
}

func execRemoteTransfer(a *App, call toolCall) (any, []string, error) {
	var req RemoteTransferRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	data, err := a.executeRemoteTransfer(call.ctx, req)
	return data, warnings, err
}

func execBatchRead(a *App, call toolCall) (any, []string, error) {
	var req BatchReadRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	data, err := a.batchReadFilesWithContext(call.ctx, call.cfg, req)
	return data, warnings, err
}

func execCalculate(a *App, call toolCall) (any, []string, error) {
	var req CalculateRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	data, err := calculateExpression(req)
	return data, warnings, err
}

func execRenderHTML(a *App, call toolCall) (any, []string, error) {
	var req struct {
		HTML  string `json:"html"`
		Title string `json:"title"`
	}
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	htmlLength := utf8.RuneCountInString(req.HTML)
	switch {
	case strings.TrimSpace(req.HTML) == "":
		return nil, warnings, codedToolError("E_BAD_RENDER_HTML", errors.New("html must not be blank; send the snippet to render"))
	case htmlLength > toolshared.MaxRenderHTMLCharacters:
		return nil, warnings, codedToolError("E_BAD_RENDER_HTML", fmt.Errorf("HTML content exceeds %d character limit", toolshared.MaxRenderHTMLCharacters))
	case utf8.RuneCountInString(req.Title) > toolshared.MaxRenderHTMLTitleChars:
		return nil, warnings, codedToolError("E_BAD_RENDER_HTML", fmt.Errorf("title exceeds %d character limit", toolshared.MaxRenderHTMLTitleChars))
	}
	return map[string]any{
		"accepted": true,
		"length":   htmlLength,
		"title":    req.Title,
	}, warnings, nil
}

func execSubagent(a *App, call toolCall) (any, []string, error) {
	var req AgentDelegateRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	if req.Answer != nil && (req.Action != "send" || req.Task != "") {
		return nil, warnings, codedToolError("E_BAD_ARGS", errors.New("answer requires action=send without task"))
	}
	if !req.spawn() {
		result, err := a.controlDelegate(call.sessionID, req)
		return result, warnings, err
	}
	if req.ID != "" || strings.TrimSpace(req.Task) == "" || strings.TrimSpace(req.Role) == "" {
		return nil, warnings, codedToolError("E_BAD_ARGS", errors.New("spawn requires task and role, without id"))
	}
	if delegateGroupFrom(call.ctx) != nil {
		res, err := a.executeDelegate(call.ctx, call.cfg, call.sessionID, req)
		return res, warnings, err
	}
	if err := a.acquireSubagentSlot(call.ctx); err != nil {
		return nil, warnings, err
	}
	defer a.releaseSubagentSlot()
	subCtx, cancel := context.WithCancel(call.ctx)
	defer cancel()
	res, err := a.executeDelegate(subCtx, call.cfg, call.sessionID, req)
	return res, warnings, err
}

func execPlan(a *App, call toolCall) (any, []string, error) {
	var req PlanRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	data, err := a.handlePlan(call.sessionID, req)
	return data, warnings, err
}

func execSkill(a *App, call toolCall) (any, []string, error) {
	var req struct {
		Skill string `json:"skill"`
		Args  string `json:"args,omitempty"`
	}
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	if scope, ok := call.ctx.Value(delegateSkillScopeKey{}).(delegateSkillScope); ok {
		data, err := a.loadSkillFromDefinitions(scope.skills, req.Skill, req.Args)
		return data, warnings, err
	}
	data, err := a.handleSkillToolCall(call.cfg, call.sessionID, req.Skill, req.Args)
	return data, warnings, err
}

func execMcpSearch(a *App, call toolCall) (any, []string, error) {
	var req mcpSearchRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	data, err := a.searchMcpTools(call.ctx, call.cfg, req)
	return data, warnings, err
}

func execMcpExec(a *App, call toolCall) (any, []string, error) {
	var req mcpExecRequest
	err, warnings := decodeToolArguments(call.name, call.args, &req)
	if err != nil {
		return nil, warnings, err
	}
	data, err := a.execMcpTool(call.ctx, req)
	return data, warnings, err
}
