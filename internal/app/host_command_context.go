// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"ally-dev/locales"
	"errors"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

// Retain only the same bounded string that is appended to the model messages.
// Tool events arrive before a parallel batch has committed its full history.
func (a *App) rememberToolContext(sessionID, callID, content string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.liveToolContext == nil {
		a.liveToolContext = map[string]map[string]string{}
	}
	if a.liveToolContext[sessionID] == nil {
		a.liveToolContext[sessionID] = map[string]string{}
	}
	a.liveToolContext[sessionID][callID] = content
}

// GetCommandContextResult returns the exact projection, including historical placeholders.
func (a *App) GetCommandContextResult(sessionID, callID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(callID) == "" {
		return "", errors.New(locales.Text("缺少会话或命令标识"))
	}
	return a.toolContextResult(sessionID, callID, "当前上下文中已无此命令结果")
}

// GetMCPContextResult never replays a call or follows a path in the server's response.
func (a *App) GetMCPContextResult(sessionID, callID string) (string, error) {
	text, err := a.toolContextResult(sessionID, callID, "当前上下文暂不可用")
	if err != nil {
		return "", err
	}
	if omittedToolResult(text) {
		return "", errors.New(locales.Text("历史结果正文未保存。"))
	}
	return text, nil
}

// Read the retained model projection by call ID, not the frontend snapshot.
func (a *App) toolContextResult(sessionID, callID, missing string) (string, error) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(callID) == "" {
		return "", errors.New(locales.Text(missing))
	}
	if err := a.ensureInitialized(); err != nil {
		return "", err
	}
	a.mu.Lock()
	if live, active := a.liveToolContext[sessionID]; active {
		content, found := live[callID]
		a.mu.Unlock()
		if found {
			return content, nil
		}
		return "", errors.New(locales.Text(missing))
	}
	history, loaded := a.histories[sessionID]
	if loaded {
		content, found := toolContextContent(history, callID)
		a.mu.Unlock()
		if found {
			return content, nil
		}
	} else {
		a.mu.Unlock()
		history, _, _ = a.sessionHistorySnapshot(sessionID)
		if content, found := toolContextContent(history, callID); found {
			return content, nil
		}
	}
	return "", errors.New(locales.Text(missing))
}

func toolContextContent(history []openai.ChatCompletionMessage, callID string) (string, bool) {
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role == openai.ChatMessageRoleTool && history[i].ToolCallID == callID {
			return history[i].Content, true
		}
	}
	return "", false
}

// Called when an active context is built or rewritten by compaction.
func (a *App) syncToolContext(sessionID string, messages []openai.ChatCompletionMessage) {
	results := map[string]string{}
	onDemand := map[string]bool{}
	for _, m := range messages {
		for _, call := range m.ToolCalls {
			if usesToolContextDetail(call.Function.Name) {
				onDemand[call.ID] = true
			}
		}
	}
	for _, m := range messages {
		if m.Role == openai.ChatMessageRoleTool && onDemand[m.ToolCallID] {
			results[m.ToolCallID] = m.Content
		}
	}
	a.mu.Lock()
	if a.liveToolContext == nil {
		a.liveToolContext = map[string]map[string]string{}
	}
	a.liveToolContext[sessionID] = results
	a.mu.Unlock()
}
