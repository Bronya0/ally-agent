// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

// biz_api.go 实现对外本地 HTTP API 服务（v1）：让其它工具以固定 token 鉴权、
// 调用 Ally 的会话 / 模型 / MCP / skill 能力。整个模块自包含在本文件：
// 设置持久化（~/.ally_agent/api.json）、listener 生命周期、鉴权中间件、
// 路由与全部 handler；宿主启动时恢复已启用的服务。
//
// 设计边界：
//   - 仅绑定 127.0.0.1，不暴露局域网；所有 /api/v1/* 请求都要求
//     Authorization: Bearer <token>（常量时间比较）。
//   - 端口、token 与启用状态持久化；首次安装默认关闭。
//   - handler 只做薄封装：复用既有绑定方法（StartChat / CancelRun /
//     SaveMcpConfig / SwitchModel ...），不重复实现任何业务规则。
//   - App 关闭时 a.ctx 取消，watcher 协程自动停掉 listener；进程退出本身
//     也会释放端口，双保险。

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"ally-dev/internal/tools/pathutil"
	openai "github.com/sashabaranov/go-openai"
)

// apiDefaultPort 是高位冷门默认端口：仅绑定回环地址 + token 鉴权双重边界。
const apiDefaultPort = 47821

// apiSettings 是 api.json 的持久化内容；旧文件缺 enabled 时默认关闭。
type apiSettings struct {
	Enabled bool   `json:"enabled"`
	Port    int    `json:"port"`
	Token   string `json:"token"`
}

// ApiServiceState 是设置页与 API 使用方看到的服务状态。
type ApiServiceState struct {
	Enabled bool   `json:"enabled"`
	Port    int    `json:"port"`
	Token   string `json:"token"`
	Addr    string `json:"addr"`
	BaseURL string `json:"baseUrl"`
}

// ApiSettingsRequest 保存设置：port=0 回落默认端口；token 留空则自动生成。
type ApiSettingsRequest struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
}

// apiServer 持有当前 listener。一个进程只有一个 App 实例，包级单例避免
// 改动 App 结构体；handler 在 Start 时捕获具体 *App。
type apiServer struct {
	web      *webServer // protected by opMu
	opMu     sync.Mutex // 串行化设置与 listener 生命周期，避免并发启停泄漏端口。
	mu       sync.Mutex
	server   *http.Server
	listener net.Listener
	token    string
	port     int
	running  bool
	done     chan struct{}
}

var apiSvc = &apiServer{}

// ── 设置持久化 ──

func apiSettingsPath() string {
	return filepath.Join(appDataDir(), "api.json")
}

func loadApiSettings() (apiSettings, error) {
	settings := apiSettings{Port: apiDefaultPort}
	path := apiSettingsPath()
	data, err := ReadGlobalDocument(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if globalDocumentMigrated(path) {
				return settings, nil
			}
			// A dangling link is not a missing settings file: do not replace it.
			if _, statErr := os.Lstat(path); errors.Is(statErr, os.ErrNotExist) {
				return settings, nil
			}
		}
		return apiSettings{}, fmt.Errorf("read API settings %s: %w", path, err)
	}
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &settings); err != nil {
		return apiSettings{}, fmt.Errorf("parse API settings %s: %w", path, err)
	}
	if settings.Port == 0 {
		settings.Port = apiDefaultPort
	}
	settings.Token = strings.TrimSpace(settings.Token)
	return settings, nil
}

func saveApiSettings(settings apiSettings) error {
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	path := apiSettingsPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return WriteGlobalDocument(path, data)
}

// normalizeApiPort 把端口收敛到合法区间；0/非法值回落默认端口。
func normalizeApiPort(port int) int {
	if port <= 0 {
		return apiDefaultPort
	}
	if port < 1024 || port > 65535 {
		return apiDefaultPort
	}
	return port
}

// generateApiToken 生成 32 位十六进制随机 token。
func generateApiToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate API token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// ── 服务生命周期 ──

// GetApiServiceState 返回当前服务状态与设置，供设置页渲染。
func (a *App) GetApiServiceState() (ApiServiceState, error) {
	if state := runningApiServiceState(); state.Enabled {
		return state, nil
	}
	settings, err := loadApiSettings()
	if err != nil {
		return ApiServiceState{}, err
	}
	return describeApiService(normalizeApiPort(settings.Port), settings.Token, false), nil
}

func runningApiServiceState() ApiServiceState {
	apiSvc.mu.Lock()
	defer apiSvc.mu.Unlock()
	if apiSvc.running {
		return describeApiService(apiSvc.port, apiSvc.token, true)
	}
	return ApiServiceState{}
}

func describeApiService(port int, token string, enabled bool) ApiServiceState {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	return ApiServiceState{Enabled: enabled, Port: port, Token: token, Addr: addr, BaseURL: "http://" + addr}
}

// SaveApiSettings 持久化端口与 token；token 留空自动生成并落盘。服务若在
// 运行中则用新设置重启 listener，返回重启后的状态。
func (a *App) SaveApiSettings(req ApiSettingsRequest) (ApiServiceState, error) {
	apiSvc.opMu.Lock()
	defer apiSvc.opMu.Unlock()
	settings, err := loadApiSettings()
	if err != nil {
		return ApiServiceState{}, err
	}
	previous := settings
	settings.Port = normalizeApiPort(req.Port)
	settings.Token = strings.TrimSpace(req.Token)
	if settings.Token == "" {
		token, err := generateApiToken()
		if err != nil {
			return ApiServiceState{}, err
		}
		settings.Token = token
	}
	if err := saveApiSettings(settings); err != nil {
		return ApiServiceState{}, err
	}
	apiSvc.mu.Lock()
	wasRunning := apiSvc.running
	apiSvc.mu.Unlock()
	if wasRunning {
		webOnly := apiSvc.web != nil && apiSvc.web.startedAPI
		if err := a.startApiListenerLocked(settings); err != nil {
			if restoreErr := saveApiSettings(previous); restoreErr != nil {
				return ApiServiceState{}, errors.Join(err, restoreErr)
			}
			return ApiServiceState{}, err
		}
		if webOnly && apiSvc.web == nil {
			stopApiListenerLocked()
		}
	}
	return a.GetApiServiceState()
}

// SetApiServiceEnabled 开启或停止监听，并保存下次启动时的选择。
func (a *App) SetApiServiceEnabled(enabled bool) (ApiServiceState, error) {
	apiSvc.opMu.Lock()
	defer apiSvc.opMu.Unlock()
	settings, err := loadApiSettings()
	if !enabled {
		state := runningApiServiceState()
		stopApiListenerLocked()
		if err == nil {
			settings.Enabled = false
			err = saveApiSettings(settings)
		}
		if err != nil {
			if state.Enabled {
				state.Enabled = false
				return state, fmt.Errorf("API listener stopped for this run; could not save the disabled setting: %w", err)
			}
			return ApiServiceState{}, err
		}
		return a.GetApiServiceState()
	}
	if err != nil {
		return ApiServiceState{}, err
	}
	// 首次启动可能先保存新 token；端口绑定成功前保留原来的启动偏好。
	if err := a.startApiListenerLocked(settings); err != nil {
		return ApiServiceState{}, err
	}
	settings.Enabled = true
	settings.Token = a.apiToken()
	if err := saveApiSettings(settings); err != nil {
		stopApiListenerLocked()
		return ApiServiceState{}, err
	}
	if apiSvc.web != nil {
		apiSvc.web.startedAPI = false
	}
	return a.GetApiServiceState()
}

// restoreApiService 由宿主生命周期调用；监听失败只记日志，不阻断桌面启动。
func (a *App) restoreApiService() {
	apiSvc.opMu.Lock()
	defer apiSvc.opMu.Unlock()
	settings, err := loadApiSettings()
	if err != nil {
		log.Printf("[api] restore: %v", err)
		return
	}
	if settings.Enabled {
		if err := a.startApiListenerLocked(settings); err != nil {
			log.Printf("[api] restore: %v", err)
		}
	}
}

func (a *App) apiToken() string {
	apiSvc.mu.Lock()
	defer apiSvc.mu.Unlock()
	return apiSvc.token
}

func (a *App) startApiListenerLocked(settings apiSettings) error {
	if err := a.ensureInitialized(); err != nil {
		return err
	}
	if strings.TrimSpace(settings.Token) == "" {
		var err error
		settings.Token, err = generateApiToken()
		if err != nil {
			return err
		}
		if err := saveApiSettings(settings); err != nil {
			return err
		}
	}
	port := normalizeApiPort(settings.Port)

	apiSvc.mu.Lock()
	if apiSvc.running && apiSvc.port == port {
		rotated := apiSvc.token != settings.Token
		apiSvc.token = settings.Token
		apiSvc.mu.Unlock()
		if rotated {
			stopWebLocked()
		}
		return nil
	}
	apiSvc.mu.Unlock()

	handler := a.apiAuthMiddleware(a.apiMux())
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		// 读与空闲也必须有上限，否则本地进程可以慢速占着连接不放。
		// WriteTimeout 故意不设：HandleCompactSession 是同步长调用，
		// 设了会在压缩大会话时提前奶断响应。
		ReadTimeout: 60 * time.Second,
		IdleTimeout: 120 * time.Second,
	}

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("api listen %s: %w", addr, err)
	}
	// 先取得新端口；失败时旧 listener 与 token 继续可用。
	stopApiListenerLocked()
	done := make(chan struct{})

	apiSvc.mu.Lock()
	apiSvc.server = server
	apiSvc.listener = listener
	apiSvc.token = settings.Token
	apiSvc.port = port
	apiSvc.running = true
	apiSvc.done = done
	apiSvc.mu.Unlock()

	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[api] serve: %v", err)
			apiSvc.opMu.Lock()
			apiSvc.mu.Lock()
			current := apiSvc.server == server
			apiSvc.mu.Unlock()
			if current {
				stopApiListenerLocked()
			}
			apiSvc.opMu.Unlock()
		}
	}()

	// a.ctx 在应用关闭时取消，watcher 自动停掉 listener；正常退出时进程
	// 结束本身也会释放端口。
	if a.ctx != nil {
		parent := a.ctx
		go func() {
			select {
			case <-done:
				return
			case <-parent.Done():
			}
			apiSvc.opMu.Lock()
			defer apiSvc.opMu.Unlock()
			apiSvc.mu.Lock()
			current := apiSvc.server == server
			apiSvc.mu.Unlock()
			if current {
				stopApiListenerLocked()
			}
		}()
	}
	return nil
}

func stopApiListenerLocked() { _ = drainApiListenerLocked() }

func drainApiListenerLocked() error {
	webErr := stopWebLocked()
	apiSvc.mu.Lock()
	server := apiSvc.server
	apiSvc.server = nil
	apiSvc.listener = nil
	apiSvc.token = ""
	apiSvc.port = 0
	apiSvc.running = false
	if apiSvc.done != nil {
		close(apiSvc.done)
		apiSvc.done = nil
	}
	apiSvc.mu.Unlock()
	if server == nil {
		return webErr
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		return errors.Join(webErr, err, server.Close())
	}
	return webErr
}

// ── 鉴权 ──

func (a *App) apiAuthMiddleware(next http.Handler) http.Handler {
	return apiAuthWithToken(next, func() string {
		apiSvc.mu.Lock()
		defer apiSvc.mu.Unlock()
		return apiSvc.token
	})
}

func apiAuthWithToken(next http.Handler, getToken func() string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := getToken()
		if token == "" {
			apiWriteError(w, http.StatusServiceUnavailable, "api token is not initialized")
			return
		}
		auth := r.Header.Get("Authorization")
		const prefix = "Bearer "
		if !strings.HasPrefix(auth, prefix) ||
			subtle.ConstantTimeCompare([]byte(strings.TrimSpace(strings.TrimPrefix(auth, prefix))), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="ally-api"`)
			apiWriteError(w, http.StatusUnauthorized, "invalid or missing bearer token")
			return
		}
		limit := int64(4 << 20)
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/sessions/") && strings.HasSuffix(r.URL.Path, "/answers") {
			limit = 56 << 20
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}

// ── 路由 ──

func (a *App) apiMux() *http.ServeMux {
	mux := http.NewServeMux()
	// Keep artifact URLs identical across the desktop host and authenticated API.
	mux.Handle("/generated-images/", GeneratedImageMiddleware(a)(http.NotFoundHandler()))
	a.registerAPI(mux, false)
	return mux
}

type apiWebKey struct{}

func (a *App) registerAPI(mux *http.ServeMux, webOnly bool) {
	for _, route := range apiRoutes {
		if webOnly && !route.web {
			continue
		}
		mux.HandleFunc(route.method+" "+route.path, func(w http.ResponseWriter, r *http.Request) {
			if _, ok := a.apiRuntimeContext(w); !ok {
				return
			}
			// Match LoadSession's identity before looking up live runs, history
			// or receipts. A padded ID must not start a second run for one session.
			if strings.HasPrefix(route.path, "/api/v1/sessions/{id}") {
				id := strings.TrimSpace(r.PathValue("id"))
				if id == "" {
					apiWriteError(w, http.StatusBadRequest, "session id is required")
					return
				}
				r.SetPathValue("id", id)
			}
			if webOnly {
				r = r.WithContext(context.WithValue(r.Context(), apiWebKey{}, true))
			}
			route.handle(a, w, r)
		})
	}
}

// ── JSON 信封 ──

func apiWriteJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func apiWriteOK(w http.ResponseWriter, data any) {
	apiWriteJSON(w, http.StatusOK, map[string]any{"ok": true, "data": data})
}

func apiWriteError(w http.ResponseWriter, status int, message string) {
	apiWriteJSON(w, status, map[string]any{"ok": false, "error": message})
}

func apiDecodeBody(r *http.Request, target any, readable ...string) error {
	decoder := json.NewDecoder(r.Body)
	var raw json.RawMessage
	if err := decoder.Decode(&raw); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("invalid JSON body: expected exactly one JSON value")
	}
	if len(raw) == 0 || raw[0] != '{' {
		return errors.New("invalid JSON body: expected an object")
	}
	if err := apiValidateBodyFields(raw, reflect.TypeOf(target), readable...); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

// apiDecodeOptionalBody 解码可选请求体：空请求体（EOF）保持 target 零值，
// 其余解码错误照常上报。
func apiDecodeOptionalBody(r *http.Request, target any) error {
	if err := apiDecodeBody(r, target); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

// ── Health ──

func (a *App) apiHandleHealth(w http.ResponseWriter, r *http.Request) {
	apiWriteOK(w, map[string]any{"service": "ally-api", "status": "ok"})
}

// apiHandleAIComplete is a tool-free, stateless call through the existing model
// adapters. Its cancellation is scoped to this HTTP request.
func (a *App) apiHandleAIComplete(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ModelID apiModelID `json:"modelId"`
		System  string     `json:"system"`
		Prompt  string     `json:"prompt"`
	}
	if err := apiDecodeBody(r, &body); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Prompt) == "" {
		apiWriteError(w, http.StatusBadRequest, "prompt is required")
		return
	}
	if len(body.Prompt) > 64*1024 || len(body.System) > 64*1024 {
		apiWriteError(w, http.StatusBadRequest, "prompt or system exceeds 64 KiB")
		return
	}
	cfg, err := a.apiModelConfig(body.ModelID)
	if err != nil {
		apiWriteError(w, apiModelErrorStatus(err), err.Error())
		return
	}
	if strings.TrimSpace(cfg.Model) == "" {
		apiWriteError(w, http.StatusBadRequest, "model is required")
		return
	}
	if !hasModelCredential(cfg) {
		apiWriteError(w, http.StatusBadRequest, missingModelCredentialError().Error())
		return
	}
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = defaultMaxTokensForAPIFormat(cfg.APIFormat)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	if a.ctx != nil {
		stop := context.AfterFunc(a.ctx, cancel)
		defer stop()
	}
	messages := make([]openai.ChatCompletionMessage, 0, 2)
	if body.System != "" {
		messages = append(messages, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleSystem, Content: body.System})
	}
	messages = append(messages, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleUser, Content: body.Prompt})
	reply, usage, err := a.completeModelTextWithUsage(ctx, cfg, cfg.Model, messages, cfg.MaxTokens)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
		}
		apiWriteError(w, status, err.Error())
		return
	}
	result := map[string]any{"reply": reply, "promptTokens": 0, "completionTokens": 0, "totalTokens": 0}
	if usage != nil {
		result["promptTokens"] = usage.PromptTokens
		result["completionTokens"] = usage.CompletionTokens
		result["totalTokens"] = usage.PromptTokens + usage.CompletionTokens
	}
	apiWriteOK(w, result)
}

// ── 会话 ──

// apiRequireSession applies the same 404/500 mapping as apiLoadSession for
// handlers that only need the session to exist. It skips rebuilding the
// message list, ContextTokens and the disk mtime, which those callers discard.
func (a *App) apiRequireSession(w http.ResponseWriter, sessionID string) bool {
	_, ok := a.apiSessionWorkspace(w, sessionID)
	return ok
}

// Metadata-only API requests do not need to deserialize the UI or model history.
func (a *App) apiSessionWorkspace(w http.ResponseWriter, id string) (string, bool) {
	if ws, ok := a.lookupSessionWorkspaceOverride(id); ok {
		return ws.workspace, true
	}
	if a.sessionDB != nil {
		if route, ok := a.sessionDB.route(id); ok {
			return route.entry.Workspace, true
		}
		apiWriteError(w, http.StatusNotFound, "session not found")
		return "", false
	}
	snapshot, err := a.LoadSession(id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		}
		apiWriteError(w, status, err.Error())
		return "", false
	}
	return snapshot.Workspace, true
}

// Keep control messages private while retaining their effect on /result.
type apiSessionSnapshot struct {
	SessionSnapshot
	incompleteReplies map[int]bool
	liveRunID         string
	liveFrom          int
}

func (s *apiSessionSnapshot) skipHistoryContext(message openai.ChatCompletionMessage) bool {
	if !isTranscriptContext(message) {
		return false
	}
	if end := len(s.Messages) - 1; end >= 0 && (isCancelledTurnMarker(message) || isIncompleteReplyMarker(message)) && stringValue(s.Messages[end]["role"]) == openai.ChatMessageRoleAssistant {
		if s.incompleteReplies == nil {
			s.incompleteReplies = make(map[int]bool)
		}
		s.incompleteReplies[end] = true
	}
	return true
}

// apiLoadSession keeps metadata from the UI snapshot while reading conversation
// data from backend history. API-only runs do not write UI snapshots.
func (a *App) apiLoadSession(w http.ResponseWriter, sessionID string, web bool) (apiSessionSnapshot, bool) {
	var stored SessionSnapshot
	var history []openai.ChatCompletionMessage
	var present bool
	if a.sessionDB != nil {
		// The response uses provider history whenever a checkpoint exists.
		// Avoid deserializing an entire native UI transcript only to discard it.
		if route, ok := a.sessionDB.route(sessionID); ok && route.hasHistory {
			history, _, _, present = a.sessionHistorySnapshotWithPresence(sessionID)
			if present {
				e := route.entry
				stored = SessionSnapshot{ID: e.ID, Title: e.Title, FirstPrompt: e.FirstPrompt, Workspace: e.Workspace,
					ExtraRoots: e.ExtraRoots, CreatedAt: e.CreatedAt, UpdatedAt: e.UpdatedAt,
					ContextTokens: e.ContextTokens, HasSnapshot: e.HasSnapshot}
			}
		}
	}
	if stored.ID == "" {
		var err error
		stored, err = a.LoadSession(sessionID)
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, os.ErrNotExist) {
				status = http.StatusNotFound
			}
			apiWriteError(w, status, err.Error())
			return apiSessionSnapshot{}, false
		}
		history, _, _, present = a.sessionHistorySnapshotWithPresence(sessionID)
	}
	snapshot := apiSessionSnapshot{SessionSnapshot: stored}
	history = sanitizeHistoryMessages(history)
	// A valid empty checkpoint can precede the desktop snapshot write after
	// truncation. A missing or unreadable checkpoint cannot override that snapshot.
	if present && len(history) == 0 {
		snapshot.Messages = []map[string]any{}
		snapshot.ContextTokens = 0
	}
	if len(history) > 0 {
		snapshot.Messages = make([]map[string]any, 0, len(history))
		run, start := a.liveHistoryTask(sessionID, history)
		for i, message := range history {
			if i == start {
				snapshot.liveRunID, snapshot.liveFrom = run, len(snapshot.Messages)
			}
			if web && message.Role == noticeRole && len(snapshot.Messages) > 0 {
				if stats := webTurnStats(message.Content); stats != nil {
					snapshot.Messages[len(snapshot.Messages)-1]["turn"] = stats
				}
			}
			if snapshot.skipHistoryContext(message) {
				continue
			}
			if entries, packed := decodeFastCompactHistory(message); packed {
				for _, entry := range entries {
					if snapshot.skipHistoryContext(openai.ChatCompletionMessage{Role: entry.Role, Content: entry.Content}) {
						continue
					}
					if row := legacySessionMessageRow(entry); row != nil {
						snapshot.Messages = append(snapshot.Messages, row)
					}
				}
				continue
			}
			content := message.Content
			if content == "" && len(message.MultiContent) > 0 {
				content = textFromMultiContent(message.MultiContent)
			}
			item := map[string]any{"role": message.Role, "content": content, "done": true}
			if message.ToolCallID != "" {
				item["toolCallId"] = message.ToolCallID
			}
			if len(message.ToolCalls) > 0 {
				calls := make([]map[string]any, 0, len(message.ToolCalls))
				for _, call := range message.ToolCalls {
					calls = append(calls, map[string]any{"id": call.ID, "name": call.Function.Name, "arguments": call.Function.Arguments})
				}
				item["toolCalls"] = calls
			}
			snapshot.Messages = append(snapshot.Messages, item)
		}
		snapshot.ContextTokens = estimateTokensFromMessages(history)
		if updated := a.sessionHistoryModTime(sessionID).UnixMilli(); updated > snapshot.UpdatedAt {
			snapshot.UpdatedAt = updated
		}
	}
	return snapshot, true
}

func (a *App) apiHandleListSessions(w http.ResponseWriter, r *http.Request) {
	var entries []SessionIndexEntry
	var err error
	query := r.URL.Query()
	switch {
	case query.Get("indexOnly") == "true":
		entries, err = a.ListSessionIndex()
	case !query.Has("indexOnly") || query.Get("indexOnly") == "false":
		entries, err = a.repairSessionIndex(r.Context())
	default:
		apiWriteError(w, 400, "indexOnly must be true or false")
		return
	}
	if err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.mu.Lock()
	type runningSession struct{ id, model, effort string }
	active := make(map[string]runningSession, len(a.runSessions))
	for runID, sessionID := range a.runSessions {
		cfg := a.sessionModelConfigs[sessionID]
		active[sessionID] = runningSession{runID, cfg.modelID, cfg.reasoningEffort}
	}
	a.mu.Unlock()
	web, _ := r.Context().Value(apiWebKey{}).(bool)
	wsFilter := pathutil.NormalizeWorkspacePath(query.Get("workspace"))
	out := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		if wsFilter != "" && entry.Workspace != wsFilter {
			continue
		}
		run := active[entry.ID]
		item := map[string]any{
			"id":               entry.ID,
			"title":            entry.Title,
			"firstPrompt":      entry.FirstPrompt,
			"workspace":        entry.Workspace,
			"createdAt":        entry.CreatedAt,
			"updatedAt":        entry.UpdatedAt,
			"messageCount":     entry.MessageCount,
			"contextTokens":    entry.ContextTokens,
			"hasSnapshot":      entry.HasSnapshot,
			"running":          run.id != "",
			"runId":            run.id,
			"waitingForAnswer": a.waitingForAnswer(entry.ID, run.id),
		}
		if web {
			item["temporary"] = isValidTempWorkspacePath(entry.Workspace)
		}
		if run.id != "" {
			item["runningModel"], item["runningEffort"] = run.model, run.effort
		}
		out = append(out, item)
	}
	apiWriteOK(w, map[string]any{"sessions": out, "count": len(out)})
}

func (a *App) apiHandleCreateSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Temporary  bool     `json:"temporary"`
		Title      string   `json:"title"`
		Workspace  string   `json:"workspace"`
		ExtraRoots []string `json:"extraRoots"`
	}
	// 空请求体也允许：全部字段走默认值。
	if err := apiDecodeOptionalBody(r, &body); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	body.Workspace = pathutil.NormalizeWorkspacePath(body.Workspace)
	if body.Temporary {
		if body.Workspace != "" || len(body.ExtraRoots) != 0 {
			apiWriteError(w, http.StatusBadRequest, "temporary conflicts with workspace or extraRoots")
			return
		}
		dir, err := a.CreateTempWorkspace()
		if err != nil {
			apiWriteError(w, http.StatusInternalServerError, err.Error())
			return
		}
		body.Workspace = dir
	} else if body.Workspace == "" {
		cfg, err := a.getConfig()
		if err != nil {
			apiWriteError(w, http.StatusInternalServerError, err.Error())
			return
		}
		body.Workspace = pathutil.NormalizeWorkspacePath(a.runtimeConfig(cfg).Workspace)
	}
	if strings.TrimSpace(body.Title) == "" {
		body.Title = workspaceBaseLabel(body.Workspace)
	}
	now := time.Now().UnixMilli()
	entry := SessionSnapshot{
		ID:         newID(),
		Title:      normalizeSessionIndexTitle(body.Title),
		Workspace:  body.Workspace,
		ExtraRoots: normalizeExtraRoots(body.ExtraRoots),
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	// Persist the workspace even if this session ages out of the bounded index before its first turn.
	if err := a.SaveSession(entry); err != nil {
		if body.Temporary {
			_ = a.DeleteTempWorkspace(entry.Workspace)
		}
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.notifyNativeSessionIndex()
	a.RetryFailedMcpServers()
	apiWriteOK(w, map[string]any{
		"id":         entry.ID,
		"title":      entry.Title,
		"workspace":  entry.Workspace,
		"extraRoots": entry.ExtraRoots,
		"createdAt":  entry.CreatedAt,
	})
}

// workspaceBaseLabel 用工作区目录名做默认会话标题；空工作区给通用名。
func workspaceBaseLabel(workspace string) string {
	workspace = strings.TrimRight(strings.TrimSpace(workspace), `/\`)
	if workspace == "" {
		return "Session"
	}
	if index := strings.LastIndexAny(workspace, `/\`); index >= 0 {
		return workspace[index+1:]
	}
	return workspace
}

func (a *App) apiHandleSessionStatus(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	snapshot, state, ok := a.apiStableSessionSnapshot(w, sessionID)
	if !ok {
		return
	}
	record, ok := a.apiReadOutcome(w, sessionID, state)
	if !ok {
		return
	}
	runID, running, queued, outcome, compacting := state.runID, state.runID != "", state.queued, record.Outcome, state.compacting
	// API 会话不带 Tab 模型 overlay，下一回合用的就是配置里展开出来的
	// "最近使用模型"（见 ConfigState.LastUsedModel）。
	model, provider, modelID := state.model, state.provider, state.modelID
	if !running {
		cfg := a.effectiveConfigSafe()
		model, provider, modelID = cfg.Model, cfg.ProviderName, activePresetID(cfg)
	}
	apiWriteOK(w, map[string]any{
		"id":               snapshot.ID,
		"title":            snapshot.Title,
		"workspace":        snapshot.Workspace,
		"extraRoots":       normalizeExtraRoots(snapshot.ExtraRoots),
		"createdAt":        snapshot.CreatedAt,
		"updatedAt":        snapshot.UpdatedAt,
		"messageCount":     len(snapshot.Messages),
		"contextTokens":    snapshot.ContextTokens,
		"running":          running,
		"runId":            runID,
		"compacting":       compacting,
		"lastRunId":        outcome.RunID,
		"lastRunStatus":    outcome.Status,
		"lastRunError":     outcome.Error,
		"queuedMessages":   queued,
		"waitingForAnswer": a.waitingForAnswer(sessionID, runID),
		"model":            model,
		"modelProvider":    provider,
		"modelId":          modelID,
	})
}

func (a *App) apiHandleSendMessage(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	var body struct {
		Message           string             `json:"message"`
		Attachments       []AttachmentInput  `json:"attachments"`
		ModelID           apiModelID         `json:"modelId"`
		ReasoningEffort   apiReasoningEffort `json:"reasoningEffort,omitempty"`
		SubagentModelID   apiModelID         `json:"subagentModelId"`
		AskTimeoutSeconds *int               `json:"askTimeoutSeconds"`
		TimeoutSeconds    *int               `json:"timeoutSeconds"`
	}
	if err := apiDecodeBody(r, &body); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	message := strings.TrimSpace(body.Message)
	if body.AskTimeoutSeconds != nil && (*body.AskTimeoutSeconds < 0 || *body.AskTimeoutSeconds > 86400) {
		apiWriteError(w, http.StatusBadRequest, "askTimeoutSeconds must be between 0 and 86400")
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	query := r.URL.Query()
	if len(key) > 128 || key != "" && query.Has("runId") {
		apiWriteError(w, 400, "use a key of at most 128 bytes for new tasks only")
		return
	}
	if body.TimeoutSeconds != nil && (*body.TimeoutSeconds < 1 || *body.TimeoutSeconds > 86400) {
		apiWriteError(w, 400, "timeoutSeconds must be between 1 and 86400")
		return
	}
	a.mu.Lock()
	runID := a.activeRunForSession(sessionID)
	if query.Has("runId") && (runID == "" || runID != query.Get("runId")) {
		a.mu.Unlock()
		apiWriteError(w, 409, "run is no longer active")
		return
	}
	if (runID == "" || key != "") && !a.beginSessionMutationLocked(sessionID, false) {
		a.mu.Unlock()
		apiWriteError(w, 409, "session is changing; retry with the same key")
		return
	}
	a.mu.Unlock()
	if runID != "" && key == "" {
		if body.TimeoutSeconds != nil || body.AskTimeoutSeconds != nil || body.ModelID != "" || body.SubagentModelID != "" || body.ReasoningEffort != "" {
			apiWriteError(w, http.StatusConflict, "model and timeout options require an idle session")
			return
		}
		if message == "" && len(body.Attachments) == 0 {
			apiWriteError(w, http.StatusBadRequest, "message is required")
			return
		}
		if err := a.InjectRunMessage(runID, message, body.Attachments...); err != nil {
			apiWriteError(w, http.StatusConflict, err.Error())
			return
		}
		a.emitQueuedAPIInput(sessionID, runID, message)
		apiWriteOK(w, map[string]any{"runId": runID, "queued": true})
		return
	}
	runID, err := func() (string, error) {
		published := false
		defer func() {
			if !published {
				a.endSessionMutation(sessionID)
			}
		}()
		record, err := a.readAPIRun(sessionID)
		if err != nil {
			return "", fmt.Errorf("%w: %v", errRunStorage, err)
		}
		if prior, err := record.reserveKey(key, body); prior != "" || err != nil {
			return prior, err
		}
		if runID != "" {
			return "", errSessionBusy
		}
		record.Input, record.Attachments = message, body.Attachments
		var timeout time.Duration
		if body.TimeoutSeconds != nil {
			timeout = time.Duration(*body.TimeoutSeconds) * time.Second
		}
		workspace, ok := a.lookupSessionWorkspaceOverride(sessionID)
		if !ok {
			snapshot, err := a.LoadSession(sessionID)
			if err != nil {
				return "", fmt.Errorf("load session: %w", err)
			}
			workspace = sessionWorkspaceOverride{workspace: snapshot.Workspace, extraRoots: snapshot.ExtraRoots}
		}
		if message == "" && len(body.Attachments) == 0 {
			return "", errors.New("message is required")
		}
		cfg, err := a.apiModelConfig(body.ModelID)
		if err != nil {
			return "", err
		}
		if body.ReasoningEffort != "" {
			cfg.ReasoningEffort = string(body.ReasoningEffort)
		}
		var subagent *subagentModelForRun
		if body.SubagentModelID != "" {
			index := presetIndex(cfg.Models, string(body.SubagentModelID))
			if index < 0 {
				return "", fmt.Errorf("subagentModelId: %w", errModelNotFound)
			}
			subagent = &subagentModelForRun{model: cfg.Models[index]}
		}
		cfg.Workspace = workspace.workspace
		cfg.ExtraRoots = cloneStringSlice(workspace.extraRoots)
		var askTimeout *time.Duration
		if body.AskTimeoutSeconds != nil {
			timeout := time.Duration(*body.AskTimeoutSeconds) * time.Second
			askTimeout = &timeout
		}
		started, err := a.startChatWithConfig(ChatRequest{
			SessionID:   sessionID,
			Message:     message,
			Attachments: body.Attachments,
			apiRun:      &record,
			runTimeout:  timeout,
			askTimeout:  askTimeout,
		}, cfg, subagent)
		published = err == nil
		return started, err
	}()
	if err != nil {
		status := apiModelErrorStatus(err)
		switch {
		case errors.Is(err, errRunLimit):
			status = http.StatusTooManyRequests
		case errors.Is(err, errAppStopping):
			status = http.StatusServiceUnavailable
		case errors.Is(err, errRunStorage):
			status = http.StatusInternalServerError
		case errors.Is(err, errIdempotencyConflict), errors.Is(err, errSessionBusy), errors.Is(err, errSessionCompacting):
			status = http.StatusConflict
		case errors.Is(err, os.ErrNotExist):
			status = http.StatusNotFound
		}
		apiWriteError(w, status, err.Error())
		return
	}
	apiWriteOK(w, map[string]any{"runId": runID, "queued": false})
}

func (a *App) apiHandleCancelSession(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if !a.apiRequireSession(w, sessionID) {
		return
	}
	// Capture the cancel function with its identity. A delayed request must
	// never cancel a successor run or a new manual compaction.
	a.mu.Lock()
	runID := a.activeRunForSession(sessionID)
	cancel := a.runs[runID]
	compact := a.compactingCancels[sessionID]
	a.mu.Unlock()
	if r.URL.Query().Has("runId") && (runID == "" || r.URL.Query().Get("runId") != runID) {
		apiWriteError(w, http.StatusConflict, "run is no longer active")
		return
	}
	if compact != nil {
		compact()
		apiWriteOK(w, map[string]any{"wasRunning": true, "compacting": true})
		return
	}
	if cancel == nil {
		apiWriteOK(w, map[string]any{"wasRunning": false})
		return
	}
	cancel()
	apiWriteOK(w, map[string]any{"wasRunning": true, "runId": runID})
}

// apiHandleSessionResult reads the backend checkpoint, never a stale UI snapshot.
func (a *App) apiHandleSessionResult(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	state := a.apiSessionReadState(sessionID)
	record, ok := a.apiReadOutcome(w, sessionID, state)
	if !ok {
		return
	}
	outcome := record.Outcome
	if r.URL.Query().Has("runId") {
		if expected := r.URL.Query().Get("runId"); expected == "" || expected != outcome.RunID {
			if !a.apiRequireSession(w, sessionID) {
				return
			}
			apiWriteError(w, http.StatusConflict, "run is no longer available in this session")
			return
		}
	}
	if outcome.RunID != "" {
		if state.compacting && !r.URL.Query().Has("runId") {
			outcome.Status = "compacting"
		}
		data := map[string]any{
			"sessionId": sessionID, "runId": outcome.RunID, "status": outcome.Status,
			"result": outcome.Reply, "error": outcome.Error, "updatedAt": outcome.UpdatedAt,
			"waitingForAnswer": a.waitingForAnswer(sessionID, outcome.RunID),
		}
		if outcome.Status == "interrupted" {
			data["input"] = record.Input
			data["attachments"] = append([]AttachmentInput{}, record.Attachments...)
		}
		apiWriteOK(w, data)
		return
	}
	// Observe idle before loading history: releaseRun removes the live run only
	// after finishRun's final history/index writes, so done cannot carry an older
	// read.
	snapshot, state, ok := a.apiStableSessionSnapshot(w, sessionID)
	if !ok {
		return
	}
	if state.outcome.RunID != "" || state.changing {
		apiWriteError(w, 409, "session changed while reading; retry the request")
		return
	}
	runID, running, outcome, compacting := state.runID, state.runID != "", state.outcome, state.compacting
	if outcome.UpdatedAt > snapshot.UpdatedAt {
		snapshot.UpdatedAt = outcome.UpdatedAt
	}
	status := outcome.Status
	if status == "" {
		status = "done"
	}
	if running {
		status = "running"
	} else if compacting {
		status = "compacting"
	} else {
		runID = outcome.RunID
	}
	result := ""
	for i := len(snapshot.Messages) - 1; i >= 0; i-- {
		message := snapshot.Messages[i]
		if strings.TrimSpace(stringValue(message["role"])) != openai.ChatMessageRoleAssistant {
			continue
		}
		if snapshot.incompleteReplies[i] {
			continue
		}
		// The desktop puts failed starts in the transcript, not in a run checkpoint.
		if failed, _ := message["error"].(bool); failed {
			continue
		}
		if done, exists := message["done"].(bool); exists && !done {
			continue
		}
		content := strings.TrimSpace(stringValue(message["content"]))
		if content == "" {
			continue
		}
		if !a.apiHistoryMessageIsFinal(sessionID, snapshot.Messages, i) {
			continue
		}
		result = content
		break
	}
	apiWriteOK(w, map[string]any{
		"sessionId":        snapshot.ID,
		"status":           status,
		"runId":            runID,
		"error":            outcome.Error,
		"result":           result,
		"waitingForAnswer": a.waitingForAnswer(sessionID, runID),
		"updatedAt":        snapshot.UpdatedAt,
	})
}

// API history has typed calls, JSON snapshots have untyped calls, and legacy
// compacted history keeps only the following tool cards. In all three cases the
// preceding assistant text is a preamble, except for a successful sole suggest.
func (a *App) apiHistoryMessageIsFinal(sessionID string, messages []map[string]any, i int) bool {
	var next map[string]any
	if i+1 < len(messages) {
		next = messages[i+1]
	}
	var call map[string]any
	var count int
	switch calls := messages[i]["toolCalls"].(type) {
	case []map[string]any:
		count = len(calls)
		if count == 1 {
			call = calls[0]
		}
	case []any:
		count = len(calls)
		if count == 1 {
			call, _ = calls[0].(map[string]any)
		}
	}
	if count > 0 {
		return count == 1 && a.apiSuggestSucceeded(sessionID, stringValue(call["name"]), stringValue(call["id"]), next)
	}
	if stringValue(next["role"]) != "tool_call" {
		return true
	}
	if i+2 < len(messages) && stringValue(messages[i+2]["role"]) == "tool_call" {
		return false
	}
	return a.apiSuggestSucceeded(sessionID, stringValue(next["name"]), stringValue(next["toolCallId"]), next)
}

// A successful sole suggest call ends a run with the answer in the same message.
// Match its result before treating the accompanying text as a completed reply.
func (a *App) apiSuggestSucceeded(sessionID, name, id string, next map[string]any) bool {
	if normalizeToolName(name) != "suggest" || id == "" || stringValue(next["toolCallId"]) != id {
		return false
	}
	switch stringValue(next["role"]) {
	case "tool_call":
		if normalizeToolName(stringValue(next["name"])) != "suggest" {
			return false
		}
		status := stringValue(next["status"])
		if status == "success" {
			return true
		}
		if packed, _ := next["fastCompacted"].(bool); status != "unknown" || !packed {
			return false
		}
		// Older compacted records can retain the exact successful result header
		// without a status. Consume the purpose as a field, not as header text.
		prefix := fastCompactRecordMarker
		if purpose := stringValue(next["purpose"]); purpose != "" {
			prefix += "目的：" + purpose + "\n"
		}
		countText, ok := strings.CutPrefix(stringValue(next["body"]), prefix+suggestResultPrefix)
		count, err := strconv.Atoi(countText)
		return ok && err == nil && count > 0 && strconv.Itoa(count) == countText
	case openai.ChatMessageRoleTool:
	default:
		return false
	}
	result := openai.ChatCompletionMessage{ToolCallID: id, Content: stringValue(next["content"])}
	statuses := a.reasoningStash.toolStatuses(openAIResponsesPromptCacheKey(sessionID))
	if failed, known := statuses[toolStatusIdentity(result)]; known {
		return !failed
	}
	// Older histories can carry the formatted tool result without the status ledger.
	return strings.HasPrefix(result.Content, suggestResultPrefix)
}

// ── 模型 ──

// ── MCP ──

func (a *App) apiHandleGetMcp(w http.ResponseWriter, r *http.Request) {
	servers := a.GetMcpServers()
	if servers == nil {
		servers = []map[string]any{}
	}
	config, err := a.GetMcpConfig()
	if err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	apiWriteOK(w, map[string]any{"servers": servers, "config": config})
}

// apiHandlePutMcpConfig 用原始 mcp.json 文本整体替换并应用（保存 +
// ReconcileMcpServers，只重连增删改的服务器，与设置页行为一致）。
func (a *App) apiHandlePutMcpConfig(w http.ResponseWriter, r *http.Request) {
	// config 是文档（docs/api.md）里的必填字段：空 body 不能被读成“清空所有
	// 服务器”。SaveMcpConfig 会把空串归一成 {"mcpServers":{}}，那会整份覆盖
	// mcp.json 并断开所有 live 连接——客户端拿 GET 的响应原样 PUT、或发一个
	// 缺字段的对象，就会静默丢掉全部配置。
	var body struct {
		Config *string `json:"config"`
	}
	if err := apiDecodeBody(r, &body, "servers"); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.Config == nil || strings.TrimSpace(*body.Config) == "" {
		apiWriteError(w, http.StatusBadRequest, "config is required: send the complete mcp.json text, an empty body would wipe every configured server")
		return
	}
	if err := a.SaveMcpConfig(*body.Config); err != nil {
		status := http.StatusInternalServerError
		var invalid mcpConfigValidationError
		if errors.As(err, &invalid) {
			status = http.StatusBadRequest
		}
		apiWriteError(w, status, err.Error())
		return
	}
	if err := a.ReconcileMcpServers(); err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	apiWriteOK(w, map[string]any{"applied": true})
}

func (a *App) apiHandlePutMcpServer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Config json.RawMessage `json:"config"`
	}
	if err := apiDecodeBody(r, &body); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	name := r.PathValue("name")
	if err := validateMcpServerConfig(name, body.Config); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	a.apiApplyMcpServerConfig(w, name, body.Config)
}

func (a *App) apiHandleDeleteMcpServer(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if strings.TrimSpace(name) == "" {
		apiWriteError(w, http.StatusBadRequest, "MCP server name is required")
		return
	}
	a.apiApplyMcpServerConfig(w, name, nil)
}

func (a *App) apiApplyMcpServerConfig(w http.ResponseWriter, name string, entry json.RawMessage) {
	if err := a.saveMcpServerConfig(name, entry); err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := a.ReconcileMcpServers(); err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	apiWriteOK(w, map[string]any{"name": name, "applied": true})
}

// ── Skills ──

func (a *App) apiHandleListSkills(w http.ResponseWriter, r *http.Request) {
	state, err := a.GetSkillState()
	if err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	a.apiWriteSkills(w, state)
}

func (a *App) apiWriteSkills(w http.ResponseWriter, state SkillState) {
	enabled := make(map[string]struct{})
	for _, name := range state.Active {
		enabled[name] = struct{}{}
	}
	out := make([]map[string]any, 0, len(state.Skills))
	for _, skill := range state.Skills {
		_, isEnabled := enabled[skill.Name]
		out = append(out, map[string]any{
			"name":        skill.Name,
			"description": skill.Description,
			"source":      skill.Source,
			"type":        skill.Type,
			"whenToUse":   skill.WhenToUse,
			"enabled":     isEnabled,
		})
	}
	apiWriteOK(w, map[string]any{"skills": out, "count": len(out)})
}

// apiFindSkill 按名（大小写不敏感）查 skill；不存在返回 404。
func (a *App) apiFindSkill(w http.ResponseWriter, name string) (SkillDefinition, bool) {
	skills, err := a.ListSkills()
	if err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return SkillDefinition{}, false
	}
	for _, skill := range skills {
		if strings.EqualFold(skill.Name, name) {
			return skill, true
		}
	}
	apiWriteError(w, http.StatusNotFound, fmt.Sprintf("skill not found: %s", name))
	return SkillDefinition{}, false
}

func (a *App) apiHandleEnableSkill(w http.ResponseWriter, r *http.Request) {
	skill, ok := a.apiFindSkill(w, r.PathValue("name"))
	if !ok {
		return
	}
	if err := a.enableSkill(skill.Name); err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	apiWriteOK(w, map[string]any{"name": skill.Name, "enabled": true})
}

func (a *App) apiHandleDisableSkill(w http.ResponseWriter, r *http.Request) {
	skill, ok := a.apiFindSkill(w, r.PathValue("name"))
	if !ok {
		return
	}
	if err := a.DeactivateSkill(skill.Name); err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	apiWriteOK(w, map[string]any{"name": skill.Name, "enabled": false})
}

func (a *App) apiHandleGetSkill(w http.ResponseWriter, r *http.Request) {
	skill, ok := a.apiFindSkill(w, r.PathValue("name"))
	if !ok {
		return
	}
	content, err := readSkillContent(skill)
	if err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	apiWriteOK(w, map[string]any{
		"name":        skill.Name,
		"description": skill.Description,
		"source":      skill.Source,
		"content":     content,
	})
}

// ── 会话扩展：完整消息、待办、压缩、删除 ──

// Expose only the display fields of a completedTurnNotice to the Web transcript.
func webTurnStats(content string) map[string]string {
	text, ok := strings.CutPrefix(content, completedRunMarker)
	if !ok || !strings.HasSuffix(text, "]") {
		return nil
	}
	fields := strings.Split(strings.TrimSuffix(text, "]"), " | ")
	if len(fields) != 4 {
		return nil
	}
	input, output, ok := strings.Cut(fields[3], " input / ")
	if !ok || !strings.HasSuffix(output, " output tokens") {
		return nil
	}
	steps, _, _ := strings.Cut(fields[2], " ")
	return map[string]string{"time": fields[0], "duration": fields[1], "steps": steps,
		"input": input, "output": strings.TrimSuffix(output, " output tokens")}
}

// apiHandleSessionMessages 返回会话完整 UI 快照（含工具卡等展示字段），
// 供外部工具取全量上下文。
func (a *App) apiHandleSessionMessages(w http.ResponseWriter, r *http.Request) {
	web, _ := r.Context().Value(apiWebKey{}).(bool)
	snapshot, ok := a.apiLoadSession(w, r.PathValue("id"), web)
	if !ok {
		return
	}
	if snapshot.Messages == nil {
		snapshot.Messages = []map[string]any{}
	}
	// Execution facts belong to the result body, since call IDs can recur.
	metadata := a.reasoningStash.toolHistoryMetadata(openAIResponsesPromptCacheKey(snapshot.ID))
	for _, row := range snapshot.Messages {
		if web && row["role"] == "user" {
			if prompt, name := splitHistoryAttachments(stringValue(row["content"])); name != "" {
				row["content"], row["hasAttachments"] = prompt, true
			}
		}
		if row["role"] != "tool" || len(metadata) == 0 {
			continue
		}
		id, _ := row["toolCallId"].(string)
		content, _ := row["content"].(string)
		if meta, ok := metadata[toolStatusIdentity(openai.ChatCompletionMessage{ToolCallID: id, Content: content})]; ok {
			row["purpose"], row["status"] = meta.Purpose, meta.Status
			if meta.DurationMS > 0 {
				row["durationMs"] = meta.DurationMS
			}
		}
	}
	result := map[string]any{
		"id":            snapshot.ID,
		"title":         snapshot.Title,
		"workspace":     snapshot.Workspace,
		"createdAt":     snapshot.CreatedAt,
		"updatedAt":     snapshot.UpdatedAt,
		"contextTokens": snapshot.ContextTokens,
		"messages":      snapshot.Messages,
	}
	if web && snapshot.liveRunID != "" {
		result["liveRunId"], result["liveFrom"] = snapshot.liveRunID, snapshot.liveFrom
	}
	apiWriteOK(w, result)
}

func (a *App) apiHandleSessionPlan(w http.ResponseWriter, r *http.Request) {
	if !a.apiRequireSession(w, r.PathValue("id")) {
		return
	}
	apiWriteOK(w, map[string]any{"todos": a.GetPlan(r.PathValue("id"))})
}

func (p *pendingAsk) openFor(sessionID string) bool {
	return p != nil && p.sessionID == sessionID && !p.submitted && (p.ctx == nil || p.ctx.Err() == nil)
}

func (a *App) waitingForAnswer(sessionID, runID string) bool {
	if runID == "" {
		return false
	}
	a.askMu.Lock()
	defer a.askMu.Unlock()
	for _, p := range a.pendingAsks {
		if p.openFor(sessionID) && p.runID == runID {
			return true
		}
	}
	return false
}

func (a *App) apiHandleSessionQuestions(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if !a.apiRequireSession(w, sessionID) {
		return
	}
	questions := make([]map[string]any, 0)
	a.askMu.Lock()
	for id, pending := range a.pendingAsks {
		if pending.openFor(sessionID) {
			item := map[string]any{"askId": id, "runId": pending.runID, "request": pending.request}
			if pending.ctx != nil {
				if deadline, ok := pending.ctx.Deadline(); ok {
					item["deadlineAt"] = deadline.UnixMilli()
				}
			}
			questions = append(questions, item)
		}
	}
	a.askMu.Unlock()
	apiWriteOK(w, map[string]any{"questions": questions})
}

func (a *App) apiHandleSessionAnswers(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("id")
	if !a.apiRequireSession(w, sessionID) {
		return
	}
	var body AskSubmitRequest
	if err := apiDecodeBody(r, &body); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	a.askMu.Lock()
	pending := a.pendingAsks[strings.TrimSpace(body.AskID)]
	belongs := pending != nil && pending.sessionID == sessionID
	a.askMu.Unlock()
	if !belongs {
		apiWriteError(w, http.StatusNotFound, "pending question not found in this session")
		return
	}
	if body.SessionID != "" && strings.TrimSpace(body.SessionID) != sessionID {
		apiWriteError(w, http.StatusBadRequest, "sessionId does not match request path")
		return
	}
	body.SessionID = sessionID
	if err := a.SubmitAskResponse(body); err != nil {
		// The question may close between the ownership check and submission.
		status := http.StatusBadRequest
		switch toolErrorCode(err) {
		case "E_ASK_NOT_FOUND", "E_ASK_CANCELLED":
			status = http.StatusNotFound
		}
		apiWriteError(w, status, err.Error())
		return
	}
	apiWriteOK(w, map[string]any{"submitted": true})
}

// apiHandleCompactSession 压缩会话历史（同步调用：等 LLM 总结完成才返回；
// 客户端断开连接即取消总结调用）。
func (a *App) apiHandleCompactSession(w http.ResponseWriter, r *http.Request) {
	if !a.apiRequireSession(w, r.PathValue("id")) {
		return
	}
	var body struct {
		Instruction string `json:"instruction"`
	}
	if err := apiDecodeOptionalBody(r, &body); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	// 本地 HTTP API 没有 Tab 上下文，overlay 传空：模型选择回落会话冻结记录 /
	// 持久化配置（GUI 侧走 App.CompactSession 并带上当前 Tab 的模型）。
	result, err := a.compactSession(r.Context(), r.PathValue("id"), body.Instruction, ConfigState{})
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errSessionRunning) || errors.Is(err, errSessionCompacting) {
			status = http.StatusConflict
		} else if errors.Is(err, errAppStopping) {
			status = http.StatusServiceUnavailable
		}
		apiWriteError(w, status, err.Error())
		return
	}
	apiWriteOK(w, result)
}

func (a *App) apiHandleReleaseSession(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !a.apiRequireSession(w, id) {
		return
	}
	a.apiWriteSessionRelease(w, a.ReleaseSession(id), "released")
}

func (a *App) apiHandleDeleteSession(w http.ResponseWriter, r *http.Request) {
	a.apiWriteSessionRelease(w, a.DeleteSession(r.PathValue("id")), "deleted")
}

func (a *App) apiWriteSessionRelease(w http.ResponseWriter, err error, action string) {
	if err != nil {
		if errors.Is(err, errSessionBusy) || errors.Is(err, errSessionRunning) || errors.Is(err, errSessionCompacting) {
			apiWriteError(w, http.StatusConflict, err.Error())
			return
		}
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	apiWriteOK(w, map[string]any{action: true})
}

// ── 工具清单 / 子代理 / 工作区 ──

func (a *App) apiHandleListTools(w http.ResponseWriter, r *http.Request) {
	tools := a.ListTools()
	if tools == nil {
		tools = []ToolDefinitionSummary{}
	}
	apiWriteOK(w, map[string]any{"tools": tools, "count": len(tools)})
}

func (a *App) apiHandleListSubagents(w http.ResponseWriter, r *http.Request) {
	runs := a.GetSubagents()
	if runs == nil {
		runs = []*SubagentRun{}
	}
	apiWriteOK(w, map[string]any{"subagents": runs, "count": len(runs)})
}

// apiHandleGetWorkspace 返回当前工作区配置（脱敏：不含任何 key）。
func (a *App) apiHandleGetWorkspace(w http.ResponseWriter, r *http.Request) {
	cfg, err := a.getConfig()
	if err != nil {
		apiWriteError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfg = a.runtimeConfig(cfg)
	apiWriteOK(w, map[string]any{
		"workspace":  cfg.Workspace,
		"extraRoots": normalizeExtraRoots(cfg.ExtraRoots),
	})
}

// ── 后台服务 / 计划任务 ──

func (a *App) apiHandleListServices(w http.ResponseWriter, r *http.Request) {
	apiWriteOK(w, a.ListServices())
}

func (a *App) apiHandleServiceOutput(w http.ResponseWriter, r *http.Request) {
	output, err := a.GetServiceOutput(r.PathValue("id"))
	if err != nil {
		if errors.Is(err, errServiceNotFound) {
			apiWriteError(w, http.StatusNotFound, err.Error())
			return
		}
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	apiWriteOK(w, output)
}

func (a *App) apiHandleStopService(w http.ResponseWriter, r *http.Request) {
	var body struct{}
	if err := apiDecodeOptionalBody(r, &body); err != nil {
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	info, err := a.StopService(StopServiceRequest{
		ID: r.PathValue("id"),
	})
	if err != nil {
		if errors.Is(err, errServiceNotFound) {
			apiWriteError(w, http.StatusNotFound, err.Error())
			return
		}
		apiWriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	apiWriteOK(w, info)
}

func (a *App) apiHandleListTasks(w http.ResponseWriter, r *http.Request) {
	manager, err := a.scheduledTaskManager()
	if err != nil {
		apiWriteError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	tasks := manager.list()
	apiWriteOK(w, map[string]any{"tasks": tasks, "count": len(tasks)})
}

func (a *App) apiHandleDeleteTask(w http.ResponseWriter, r *http.Request) {
	manager, err := a.scheduledTaskManager()
	if err != nil {
		apiWriteError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err := manager.delete(r.PathValue("id")); err != nil {
		status := http.StatusInternalServerError
		if toolErrorCode(err) == "E_SCHEDULED_TASK_NOT_FOUND" {
			status = http.StatusNotFound
		}
		apiWriteError(w, status, err.Error())
		return
	}
	apiWriteOK(w, map[string]any{"deleted": true})
}

// RunPrintAPIToken is the explicit local operator command. It never starts an
// instance, generates a new token, nor changes persisted settings.
func RunPrintAPIToken() int {
	attachHeadlessConsole()
	settings, err := loadApiSettings()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if settings.Token == "" {
		fmt.Fprintln(os.Stderr, "No saved API token; start Ally first.")
		return 1
	}
	fmt.Fprintln(os.Stdout, settings.Token)
	return 0
}
