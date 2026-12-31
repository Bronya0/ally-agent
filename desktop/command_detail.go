// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/locales"
	"encoding/json"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"strings"
)

// Project shell, read and MCP payloads before queueing a UI update, not just
// after ingestion. Leave the runtime's original event untouched for other hosts.
func toolEventForDisplay(name string, payload any) any {
	if !strings.HasPrefix(name, "tool:") {
		return payload
	}
	message, ok := payload.(map[string]any)
	if !ok || (!isMCPDisplayTool(message) && toolKind(str(message, "name")) != "command" && !isReadDisplayTool(message)) {
		return payload
	}
	copy := make(map[string]any, len(message))
	for key, value := range message {
		copy[key] = value
	}
	if !retainMCPDisplaySummary(copy) && !isMCPDisplayTool(copy) {
		retainLocalCommandSummary(copy)
		retainReadDisplaySummary(copy)
	}
	return copy
}

// Command and MCP cards share a single row-scoped request lifetime.
type commandDetail struct {
	Index   int
	Loading bool
	MCP     bool
	Text    string
	Result  map[string]any
	Error   string
}

// A transcript owns only header metadata, never a second copy of shell output.
func retainLocalCommandSummary(m map[string]any) {
	name := str(m, "name")
	if name == "" {
		name = str(m, "toolName")
	}
	if toolKind(name) != "command" {
		return
	}
	retainCommandSummary(m)
}

// toolOutcomeSummary retains outcome metadata without keeping output bodies.
// Command cards and local-compaction excerpts use the same projection.
func toolOutcomeSummary(result map[string]any) map[string]any {
	summary := map[string]any{}
	for _, key := range []string{"outcome", "ok", "exitCode", "exitSignal", "remoteExitUnconfirmed", "timedOut", "promotedToService", "cancelled", "durationMs", "elapsedMs", "errorCode"} {
		switch value := result[key].(type) {
		case string, bool, int, int64, float32, float64:
			summary[key] = value
		}
	}
	if text := str(result, "outputWarning"); text != "" {
		summary["outputWarning"] = short(text, 720)
	}
	if text := str(result, "error"); text != "" {
		summary["error"] = short(text, 300)
	}
	return summary
}

func retainCommandSummary(m map[string]any) {
	m["result"] = toolOutcomeSummary(toolResult(m))
	delete(m, "body")
	if text := str(m, "error"); text != "" {
		m["error"] = short(text, 300)
	}
}

func commandContextResult(content string) map[string]any {
	var result map[string]any
	if json.Unmarshal([]byte(content), &result) == nil && result != nil {
		unwrapped := unwrapToolResult(result)
		if commandOutput(unwrapped) == "" && str(unwrapped, "error") != "" {
			unwrapped["_text"] = str(unwrapped, "error")
		}
		return unwrapped
	}
	return map[string]any{"_text": content}
}

func (a *desktop) setContextDetailOpen(t *conversation, index int, key string, open bool) {
	st := t.uiState()
	if !open {
		delete(st.ToolOpen, key)
		delete(st.CommandDetails, key)
		return
	}
	st.ToolOpen[key] = true
	a.loadOpenContextDetail(t, index, key)
}

// Either the click or the final event may arrive first. Only the second loads.
func (a *desktop) loadOpenContextDetail(t *conversation, index int, key string) {
	st := t.uiState()
	if !st.ToolOpen[key] || st.CommandDetails[key] != nil {
		return
	}
	m := t.Messages[index]
	if state := toolState(m); state == "running" || state == "pending" {
		return
	}
	if st.CommandDetails == nil {
		st.CommandDetails = map[string]*commandDetail{}
	}
	detail := &commandDetail{Index: index, Loading: true, MCP: isMCPDisplayTool(m)}
	st.CommandDetails[key] = detail
	if a.core == nil || a.win == nil {
		detail.Loading = false
		detail.Error = locales.Text("当前上下文暂不可用")
		return
	}
	sessionID := t.ID
	read := a.core.GetCommandContextResult
	if detail.MCP {
		read = a.core.GetMCPContextResult
	}
	go func() {
		content, err := read(sessionID, key)
		a.win.Update(func() {
			publishCommandDetail(t, sessionID, key, detail, content, err)
		})
	}()
}

func (a *desktop) contextDetailView(t *conversation, index int, key string, m map[string]any) {
	// The tool is still executing; no stored result exists to load yet.
	state := toolState(m)
	if state == "running" || state == "pending" {
		return
	}
	detail := t.uiState().CommandDetails[key]
	if detail == nil || detail.Error != "" {
		switch {
		case state == "cancelled":
			cancelledResult(a.secondaryInk())
		case state == "error" && toolDiagnostic(m, toolResult(m)) != "":
			a.toolErrorNotice(m, toolResult(m))
		case detail != nil:
			fieldNote(detail.Error, a.secondaryInk())
		default:
			fieldNote(locales.Text("当前上下文暂不可用"), a.secondaryInk())
		}
		return
	}
	if detail.Loading {
		ui.Row().Style(s.Gap(gapField), s.Align(s.Center)).Children(func() {
			ui.Spinner().Style(s.Width(12), s.Height(12))
			ui.Text(locales.Text("正在读取上下文结果…")).Style(s.FontSize(fsSmall), s.TextColor(a.secondaryInk()))
		})
		return
	}

	if detail.MCP {
		ui.ScrollView().Key(key+"-output").Label(locales.Text("工具输出 ")+key).
			Style(s.Width(s.Fill), s.MinWidth(0), s.MaxHeight(240), s.Overflow(s.Scroll)).Children(func() {
			ui.Text(detail.Text).Style(s.Width(s.Fill), s.MinWidth(0), s.FontSize(fsSmall), s.TextColor(a.secondaryInk())).Selectable()
		})
		return
	}
	a.toolBody(t, index, "command", nil, detail.Result, m)
}

func publishCommandDetail(t *conversation, sessionID, key string, detail *commandDetail, content string, err error) bool {
	if t.ID != sessionID || !t.uiState().ToolOpen[key] || t.uiState().CommandDetails[key] != detail {
		return false
	}
	defer t.refreshTranscriptTool(detail.Index, -1)
	detail.Loading = false
	detail.Error = ""
	if err != nil {
		detail.Error = err.Error()
		return true
	}
	if detail.MCP {
		// MCP JSON is user-visible data, not a command envelope. Keep every field.
		detail.Text = mcpDetailText(content)
	} else {
		detail.Result = commandContextResult(content)
	}
	return true
}

func mcpDetailText(content string) string {
	// Hide only a plain receipt. Truncation, error and warning headers matter.
	header, body, _ := strings.Cut(content, "\n\n")
	kind, fields, _ := strings.Cut(header, " | ")
	plain := fields == "" || (strings.HasPrefix(fields, "id=") && !strings.Contains(fields, " | "))
	if plain && (kind == "// mcp" || kind == "// toolsearch") {
		content = body
	}
	if strings.TrimSpace(content) == "" {
		return locales.Text("(没有输出)")
	}
	return content
}

func releaseCommandDetails(t *conversation) {
	st := t.uiState()
	for key := range st.CommandDetails {
		delete(st.ToolOpen, key)
	}
	st.CommandDetails = nil
}

// Context details are loaded on demand from the model history, never cached
// for every row a reader passed. Folded children share the visible card owner.
func (t *conversation) releaseCommandDetailsForRow(owner int) {
	st := t.uiState()
	rows := t.cachedTranscriptRows()
	for key, detail := range st.CommandDetails {
		if detail == nil || rows.toolOwner(detail.Index) == owner {
			delete(st.CommandDetails, key)
			delete(st.ToolOpen, key)
		}
	}
}
