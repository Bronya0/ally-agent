// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// 一条内置工具的全部知识只在这里声明一次：执行、模型正文（写进历史、成为下一轮
// 请求前缀）、界面摘要。以前这些散在 executeTool 的 380 行 switch 与
// infra_result.go 的两个 switch 里，同一个工具名要在三处分别维护。
//
// 「能执行、却没投影」或「声明了却没实现」这类半边实现由
// TestEveryBuiltinToolDeclaresItsResultProjection 兜住：新增内置工具必须在这张表
// 里落一条，哪怕结论是「用原始 JSON」。执行体在 tool_exec_specs.go。
//
// 表用小写工具名做键；历史别名（replace_exact、http_request）保留各自投影。
type toolSpec struct {
	execute func(a *App, call toolCall) (data any, warnings []string, err error)
	model   func(name string, result *toolResult, fullJSON string) string
	summary func(result *toolResult) string
	// rawJSON 是说「这条工具的模型正文就该是原始 JSON」，显式写出来而不是
	// 漏登记：契约测试要求每条内置工具至少有 model 或 rawJSON 之一。
	rawJSON bool
	// historyHeaders 是落盘后卡片头的逐条投影（目前只有 read/edit 需要拆成
	// 一行一个文件/一处改动）；返回 nil 表示用格式化正文的第一行。
	historyHeaders func(result *toolResult) []string
}

// toolCall 是一次已经过前缀校验的工具调用：工作区、本轮可用性、截断参数与
// purpose 注入都在 executeTool 里处理完，execute 只需「解码参数 → 干活」。
type toolCall struct {
	ctx       context.Context
	cfg       ConfigState
	sessionID string
	name      string
	args      []byte
}

// toolSpecs 在 init 里填，不用 var 初始化式：表里的执行体会一路调到 executeTool，
// 而那又读这张表，写成初始化式会构成包级初始化循环。
var toolSpecs map[string]toolSpec

func init() {
	toolSpecs = map[string]toolSpec{
		// 本地文件与命令
		"read":               {execute: execBatchRead, model: modelBodyBatchRead, summary: summaryBatchRead, historyHeaders: historyHeadersBatchRead},
		"remote_read":        {execute: execRemoteRead, model: modelBodyBatchRead, summary: summaryBatchRead, historyHeaders: historyHeadersBatchRead},
		"edit":               {execute: execEdit, model: modelBodyMultiEdit, summary: summaryMultiEdit, historyHeaders: historyHeadersMultiEdit},
		"remote_edit":        {execute: execRemoteEdit, model: modelBodyMultiEdit, summary: summaryMultiEdit, historyHeaders: historyHeadersMultiEdit},
		"create":             {execute: execCreate, model: modelBodyEdit, summary: summaryCreated},
		"remote_create_file": {execute: execRemoteCreateFile, model: modelBodyEdit, summary: summaryCreated},
		"delete":             {execute: execDelete, model: modelBodyDelete, summary: summaryDelete},
		"remote_delete_path": {execute: execRemoteDeletePath, model: modelBodyDelete, summary: summaryDelete},
		"command":            {execute: execCommand, model: modelBodyCommand, summary: summaryCommand},
		"remote_run_command": {execute: execRemoteRunCommand, model: modelBodyCommand, summary: summaryCommand},
		"grep":               {model: modelBodyGrep, summary: summaryGrep},
		"list_files":         {execute: execListFiles, model: modelBodyListFiles, summary: summaryListFiles},

		// 旧名字的历史调用：本地编辑工具合并成 edit 之前的两种模式。
		"replace_exact": {model: modelBodyEdit, summary: summaryEditResult},
		"replace_lines": {model: modelBodyEdit, summary: summaryEditResult},

		// 网络
		"fetch":        {execute: execFetch, model: modelBodyFetch},
		"http_request": {execute: execFetch, model: modelBodyFetch},
		"web_fetch":    {execute: execWebFetch, model: modelBodyWebFetch},
		"screenshot":   {execute: execScreenshot, model: modelBodyScreenshot, summary: summaryScreenshot},
		"render_html":  {execute: execRenderHTML, model: modelBodyRenderHTML},

		// 能力类
		"calculate":     {execute: execCalculate, model: modelBodyCalculate, summary: summaryCalculate},
		"suggest":       {execute: execSuggest, model: modelBodySuggest},
		"ask":           {execute: execAsk, model: modelBodyAsk, summary: summaryAsk},
		"plan":          {execute: execPlan, model: modelBodyPlan},
		"micro_compact": {execute: execMicrocompact, model: modelBodyMicrocompact},

		// 改名之前的历史调用：模型照着旧历史发出的旧名字仍要能执行，
		// 否则它会拿到一个「不存在的工具」错误。
		"microcompact":   {execute: execMicrocompact, model: modelBodyMicrocompact},
		"skill":          {execute: execSkill, model: modelBodySkill},
		"subagent":       {execute: execSubagent, model: modelBodySubagent},
		"scheduled_task": {execute: execScheduledTask, model: modelBodyScheduledTask, summary: summaryScheduledTask},
		"wait":           {execute: execWait, model: modelBodyWait, summary: summaryWait},

		// 服务与远端
		"service":         {execute: execService, model: modelBodyService, summary: summaryService},
		"remote_transfer": {execute: execRemoteTransfer, model: modelBodyRemoteTransfer, summary: summaryRemoteTransfer},

		// 结果自带形态、不需要单独投影的：
		// - image_generate/image_edit 只回一行图片引用，交给 history marker。
		// - ssh_cluster 的清单本身就是给模型读的 JSON。
		"image_generate": {execute: execImageTool, model: modelBodyGeneratedImage},
		"image_edit":     {execute: execImageTool, model: modelBodyGeneratedImage},
		"ssh_cluster":    {execute: execSSHCluster, rawJSON: true},
		// 搜索结果就是给模型读的工具清单，模型需要一个一个读参数 schema。
		"toolsearch": {execute: execMcpSearch, rawJSON: true},
		"toolexec":   {execute: execMcpExec},
	}
}

// ── 给模型看的正文 ─────────────────────────────────────────

func modelBodyGeneratedImage(name string, result *toolResult, fullJSON string) string {
	var image GeneratedImage
	if decodeToolData(result.Data, &image) {
		return generatedImageHistoryMarker + image.Ref + fmt.Sprintf(" | size=%dx%d | saved=true | sources=%s", image.Width, image.Height, strconv.Quote(strings.Join(image.Sources, ", ")))
	}
	return modelFallbackResult(name, result.Data, fullJSON)
}

func modelBodyRenderHTML(name string, result *toolResult, fullJSON string) string {
	var r struct {
		Length int
		Title  string
	}
	if decodeToolData(result.Data, &r) {
		return fmt.Sprintf("// render_html | accepted=true | length=%d | title=%q", r.Length, r.Title)
	}
	return modelFallbackResult(name, result.Data, fullJSON)
}

func modelBodySuggest(name string, result *toolResult, fullJSON string) string {
	var r struct{ Items []string }
	if decodeToolData(result.Data, &r) {
		// The chips render from the result data and a successful call ends the
		// run, so nothing ever reads these lines back. Repeating them would store
		// the same text twice in history: once in the call arguments the model
		// wrote, once here.
		return modelResultBody(suggestResultPrefix+strconv.Itoa(len(r.Items)), "")
	}
	return modelFallbackResult(name, result.Data, fullJSON)
}

func modelBodyRemoteTransfer(name string, result *toolResult, fullJSON string) string {
	var r RemoteTransferResult
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	var body strings.Builder
	truncated := false
	for _, file := range r.Files {
		status := "failed"
		if file.OK {
			status = "completed"
		} else if file.Skipped {
			status = "not_transferred"
		}
		fmt.Fprintf(&body, "local=%q remote=%q status=%s bytes=%d", file.LocalPath, file.RemotePath, status, file.TotalBytes)
		if file.Error != "" {
			message, reduced := compactTextForModel(file.Error, compactTextSpec{limit: 1024})
			truncated = truncated || reduced
			fmt.Fprintf(&body, " error=%q", message)
		}
		if file.ErrorCode != "" {
			fmt.Fprintf(&body, " errorCode=%q", file.ErrorCode)
		}
		body.WriteByte('\n')
	}
	header := fmt.Sprintf("// remote_transfer | action=%q | alias=%q | bytes=%d | files=%d | failed=%d | skipped=%d", r.Action, r.Alias, r.TotalBytes, r.FileCount, r.FailedCount, r.SkippedCount)
	if truncated || len(header)+2+body.Len() > maxModelToolOutput {
		header += " | truncated"
	}
	// Clamp the whole rendered result: aliases, paths and quoting can expand it.
	text, _ := compactTextForModel(modelResultBody(header, body.String()), compactTextSpec{limit: maxModelToolOutput, head: modelToolHeadBytes, tail: modelToolTailBytes})
	return text
}

func modelBodyBatchRead(name string, result *toolResult, fullJSON string) string {
	var r BatchReadResult
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderReadResultForModel(r)
}

func modelBodyListFiles(name string, result *toolResult, fullJSON string) string {
	// The UI explorer consumes the full FileEntry structs (name/size/
	// modTime/symlink); the model only needs the tree shape: a plain path
	// list (trailing slash marks directories) below the result metadata.
	var r ListFilesResult
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderListFilesResultForModel(r)
}

func modelBodyScreenshot(name string, result *toolResult, fullJSON string) string {
	// One tool, two result shapes. A capture result carries source; its
	// image travels as an image part injected right after the tool
	// results (collectReadImages), so the model-facing block keeps only
	// the metadata and megabytes of base64 never enter the message
	// history as text. A list result is small and bounded — plain JSON.
	var r ScreenshotResult
	if !decodeToolData(result.Data, &r) || r.Source == "" {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderScreenshotResultForModel(r)
}

func modelBodyMultiEdit(name string, result *toolResult, fullJSON string) string {
	var r MultiEditResult
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderMultiEditResultForModel(r)
}

func modelBodyEdit(name string, result *toolResult, fullJSON string) string {
	var r EditResult
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderEditResultForModel(name, r)
}

func modelBodyCommand(name string, result *toolResult, fullJSON string) string {
	var r CommandResult
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderCommandResultForModel(r)
}

func modelBodyService(name string, result *toolResult, fullJSON string) string {
	// start/stop return ServiceInfo, list returns ServiceListToolResult,
	// read returns ServiceReadResult. Discriminate by concrete type (not
	// JSON reshaping, which would silently succeed for overlapping fields).
	// All three render as plain text; list keeps one summary row per service.
	switch typed := result.Data.(type) {
	case ServiceReadResult:
		return renderServiceReadResultForModel(typed)
	case ServiceListToolResult:
		return renderServiceListResultForModel(typed)
	case ServiceInfo:
		return renderServiceInfoResultForModel(typed)
	}
	return modelFallbackResult(name, result.Data, fullJSON)
}

func modelBodyDelete(name string, result *toolResult, fullJSON string) string {
	var r DeletePathsResult
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderDeleteResultForModel(r)
}

func modelBodyGrep(name string, result *toolResult, fullJSON string) string {
	var r GrepResult
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderGrepResultForModel(r)
}

func modelBodyFetch(name string, result *toolResult, fullJSON string) string {
	if r, ok := result.Data.(WebFetchResult); ok {
		return renderWebFetchResultForModel(r)
	}
	var r HTTPRequestToolResult
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderHTTPResultForModel(r)
}

func modelBodyWebFetch(name string, result *toolResult, fullJSON string) string {
	var r WebFetchResult
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderWebFetchResultForModel(r)
}

func modelBodyCalculate(name string, result *toolResult, fullJSON string) string {
	var r CalculateResult
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderCalculateResultForModel(r)
}

func modelBodyScheduledTask(name string, result *toolResult, fullJSON string) string {
	var r ScheduledTaskToolResult
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderScheduledTaskResultForModel(r)
}

func modelBodyWait(name string, result *toolResult, fullJSON string) string {
	var r WaitResult
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderWaitResultForModel(r)
}

func modelBodyAsk(name string, result *toolResult, fullJSON string) string {
	var r AskResult
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderAskResultForModel(r)
}

func modelBodyPlan(name string, result *toolResult, fullJSON string) string {
	var r struct {
		Plan     []PlanStep `json:"plan"`
		Revision int64      `json:"revision"`
		Action   string     `json:"action"`
	}
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderPlanResultForModel(r.Action, r.Plan, r.Revision)
}

// modelBodyMicrocompact is the body for a context that never applies the trims,
// such as a direct call outside the run loop. Inside a run the loop overwrites
// this message with the real receipt in the same turn, so the model never reads
// the placeholder.
func modelBodyMicrocompact(name string, result *toolResult, fullJSON string) string {
	return "microcompact: queued; nothing was cleared in this context."
}

func modelBodySubagent(name string, result *toolResult, fullJSON string) string {
	var r AgentDelegateResult
	if !decodeToolData(result.Data, &r) {
		return modelFallbackResult(name, result.Data, fullJSON)
	}
	return renderSubagentResultForModel(r)
}

func modelBodySkill(name string, result *toolResult, fullJSON string) string {
	var r struct {
		Loaded  bool   `json:"loaded"`
		Content string `json:"content"`
	}
	if decodeToolData(result.Data, &r) && r.Loaded && r.Content != "" {
		return r.Content
	}
	return modelFallbackResult(name, result.Data, fullJSON)
}

// ── 界面摘要 ───────────────────────────────────────────────

func summaryBatchRead(result *toolResult) string {
	var r BatchReadResult
	if !decodeToolData(result.Data, &r) {
		return ""
	}
	failed := 0
	for _, file := range r.Files {
		if file.Error != "" {
			failed++
		}
	}
	if failed > 0 {
		return fmt.Sprintf("%d files, %d failed", len(r.Files), failed)
	}
	return fmt.Sprintf("%d files", len(r.Files))
}

func summaryMultiEdit(result *toolResult) string {
	var r MultiEditResult
	if decodeToolData(result.Data, &r) {
		return fmt.Sprintf("%d files · +%d -%d", r.FileCount, r.AddedLines, r.RemovedLines)
	}
	return ""
}

func summaryRemoteTransfer(result *toolResult) string {
	var r RemoteTransferResult
	if decodeToolData(result.Data, &r) {
		return r.Summary
	}
	return ""
}

func summaryEditResult(result *toolResult) string {
	var r EditResult
	if !decodeToolData(result.Data, &r) {
		return ""
	}
	parts := []string{}
	if r.AddedLines > 0 {
		parts = append(parts, "+"+strconv.Itoa(r.AddedLines))
	}
	if r.RemovedLines > 0 {
		parts = append(parts, "-"+strconv.Itoa(r.RemovedLines))
	}
	return strings.Join(parts, " ")
}

func summaryGrep(result *toolResult) string {
	var r GrepResult
	if !decodeToolData(result.Data, &r) {
		return ""
	}
	if r.Hits > 0 && r.Hits != r.MatchedLines {
		return fmt.Sprintf("%d hits in %d matching lines", r.Hits, r.MatchedLines)
	}
	return fmt.Sprintf("%d matches", r.MatchedLines)
}

func summaryCommand(result *toolResult) string {
	var r CommandResult
	if !decodeToolData(result.Data, &r) {
		return ""
	}
	exit := fmt.Sprintf("exit %d", r.ExitCode)
	switch {
	case r.RemoteExitUnconfirmed:
		exit = "remote exit unconfirmed"
	case r.TimedOut:
		exit = "timed out"
	case r.Cancelled:
		exit = "cancelled"
	case r.ExitSignal != "":
		exit = "signal " + r.ExitSignal
	}
	if dur := FormatDurationMS(r.DurationMS); dur != "" {
		return exit + " (" + dur + ")"
	}
	return exit
}

func summaryService(result *toolResult) string {
	switch typed := result.Data.(type) {
	case ServiceReadResult:
		return fmt.Sprintf("read %d bytes (status %s)", typed.ReturnedBytes, typed.Status)
	case ServiceListToolResult:
		return fmt.Sprintf("%d service(s), %d active", len(typed.Services), typed.ActiveCount)
	case ServiceInfo:
		if typed.PID > 0 {
			return fmt.Sprintf("%s (pid %d)", typed.Status, typed.PID)
		}
		return typed.Status
	default:
		var r ServiceInfo
		if decodeToolData(result.Data, &r) {
			if r.PID > 0 {
				return fmt.Sprintf("%s (pid %d)", r.Status, r.PID)
			}
			return r.Status
		}
	}
	return ""
}

func summaryWait(result *toolResult) string {
	var r WaitResult
	if decodeToolData(result.Data, &r) {
		return fmt.Sprintf("waited %ds", r.RequestedSeconds)
	}
	return ""
}

func summaryAsk(result *toolResult) string {
	var r AskResult
	if decodeToolData(result.Data, &r) {
		return fmt.Sprintf("answered %d questions", len(r.Answers))
	}
	return ""
}

func summaryScheduledTask(result *toolResult) string {
	var r ScheduledTaskToolResult
	if decodeToolData(result.Data, &r) {
		if r.Task != nil {
			return "created " + r.Task.Name
		}
		if r.Deleted != "" {
			return "deleted " + r.Deleted
		}
		return fmt.Sprintf("%d scheduled tasks", r.Count)
	}
	return ""
}

func summaryListFiles(result *toolResult) string {
	var r ListFilesResult
	if decodeToolData(result.Data, &r) {
		return fmt.Sprintf("%d entries", r.Count)
	}
	return ""
}

func summaryScreenshot(result *toolResult) string {
	// One tool, two result shapes: a list result names its shape with a
	// windows array, a capture result with source.
	var list ListWindowsResult
	if decodeToolData(result.Data, &list) && list.Windows != nil {
		if list.Truncated {
			return fmt.Sprintf("%d of %d windows", len(list.Windows), list.Total)
		}
		return fmt.Sprintf("%d windows", list.Total)
	}
	var r ScreenshotResult
	if decodeToolData(result.Data, &r) {
		switch r.Source {
		case "window":
			return fmt.Sprintf("%dx%d · %q", r.Width, r.Height, r.Title)
		case "region":
			return fmt.Sprintf("%dx%d · region", r.Width, r.Height)
		default:
			return fmt.Sprintf("%dx%d · display %d", r.Width, r.Height, r.Display)
		}
	}
	return ""
}

func summaryCalculate(result *toolResult) string {
	var r CalculateResult
	if decodeToolData(result.Data, &r) {
		return "= " + r.Text
	}
	return ""
}

func summaryCreated(result *toolResult) string { return "created" }

func summaryDelete(result *toolResult) string {
	var r DeletePathsResult
	if decodeToolData(result.Data, &r) {
		if r.FailedCount > 0 {
			return fmt.Sprintf("%d paths, %d failed", len(r.Paths), r.FailedCount)
		}
		if r.AbsentCount == len(r.Paths) {
			return "already absent"
		}
		if len(r.Paths) > 1 {
			return fmt.Sprintf("%d paths", len(r.Paths))
		}
	}
	return "deleted"
}

// ── 历史卡片头 ──────────────────────────────────────

// 落盘时正文被丢掉，只剩这些行头；每行独立成条，卡片才能一行一个文件/一处改动。
func historyHeadersBatchRead(result *toolResult) []string {
	var r BatchReadResult
	if !decodeToolHistoryData(result.Data, &r) {
		return nil
	}
	headers := make([]string, 0, len(r.Missing)+len(r.Files))
	for _, missing := range r.Missing {
		headers = append(headers, firstToolHistoryLine(renderReadResultForModel(BatchReadResult{Missing: []ReadPathStatus{missing}})))
	}
	for _, file := range r.Files {
		file.Content = ""
		headers = append(headers, firstToolHistoryLine(renderReadResultForModel(BatchReadResult{Files: []BatchReadResultItem{file}})))
	}
	return headers
}

func historyHeadersMultiEdit(result *toolResult) []string {
	var r MultiEditResult
	if !decodeToolHistoryData(result.Data, &r) {
		return nil
	}
	// This formatter puts all metadata before its body. Construct the
	// header-only projection from the typed result, never its text.
	r.Summary, r.Validation, r.Warnings = "", "", nil
	text := renderMultiEditResultForModel(r)
	var headers []string
	for line := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(line, "// edit |") {
			headers = append(headers, line)
		}
	}
	return headers
}

// ── 分派 ───────────────────────────────────────────────────

// toolResultSummary 是「结果数据 → 卡片摘要」的唯一入口。
func toolResultSummary(name string, result *toolResult) string {
	if result == nil || result.Data == nil {
		return ""
	}
	if spec, ok := toolSpecs[normalizeToolName(name)]; ok && spec.summary != nil {
		return spec.summary(result)
	}
	return ""
}

// compactToolDataForModel 是「结果数据 → 模型正文」的唯一入口：图片与 MCP 信封
// 在表之前处理，其余查表，没登记的工具沿用原始 JSON。
func compactToolDataForModel(name string, result toolResult, fullJSON string) string {
	name = normalizeToolName(name)
	if name == ptcToolName {
		if r, ok := result.Data.(ptcResult); ok {
			text := fmt.Sprintf("state_reset=%t; nested calls=%d; parallel batches=%d; schema lookups=%d", r.StateReset, len(r.Calls), r.ParallelBatches, r.SchemaLookups)
			text += "; interpreter=" + string(r.Interpreter)
			if r.ImagesOmitted > 0 {
				text += fmt.Sprintf("; images omitted=%d (cell image budget; read fewer images)", r.ImagesOmitted)
			}
			failed := 0
			for _, receipt := range r.Calls {
				if receipt.Outcome != toolSucceeded {
					failed++
				}
			}
			if failed > 0 {
				text += fmt.Sprintf("; non-successful calls=%d (inspect stored tool results before retrying)", failed)
				shown := 0
				for i, receipt := range r.Calls {
					if receipt.Outcome == toolSucceeded {
						continue
					}
					if shown >= 8 {
						text += fmt.Sprintf("\n[%d more non-successful calls]", failed-shown)
						break
					}
					text += fmt.Sprintf("\nCall %d %s: %s %s", i+1, receipt.Name, receipt.Outcome, receipt.Error)
					shown++
				}
			}
			if r.Error != "" {
				text += "\nError: " + r.Error
			}
			if r.Output != "" {
				text += "\n" + r.Output
			}
			return modelFallbackResult(name, nil, text)
		}
	}
	// MCP tool output is third-party text with no producer-side cap; clamp it
	// to the built-in bound so one runaway server cannot flood model context.
	if isMcpToolFunctionName(name) || normalizeToolName(name) == mcpExecName {
		return renderMcpResultForModel(result, fullJSON)
	}
	if spec, ok := toolSpecs[name]; ok && spec.model != nil {
		return spec.model(name, &result, fullJSON)
	}
	return modelFallbackResult(name, result.Data, fullJSON)
}
