// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"

	"time"
	"unicode/utf8"

	"ally-dev/internal/chatgpt"
	"ally-dev/internal/tools/imagegen"
	"ally-dev/internal/tools/pathutil"
	"ally-dev/internal/tools/schemautil"
	toolshared "ally-dev/internal/tools/shared"
	"ally-dev/internal/tools/sshclient"
	"ally-dev/internal/tools/toolcall"

	openai "github.com/sashabaranov/go-openai"
)

const (
	appName = "Ally"
	// Provider defaults (defaultBaseURL / defaultReasoningTag) live in
	// prov_model.go with the rest of the endpoint and reasoning dialect
	// configuration. The model itself has no default: it always comes from the
	// models[] entries.
	maxReadFileBytes     = 32 * 1024 * 1024
	maxReadPreviewBytes  = 16 * 1024
	maxToolOutput        = 128 * 1024
	maxFinishedSubagents = 50
	maxSubagentToolCalls = 100
	// maxModelToolOutput 是「原始工具输出」进模型上下文的预算，消费者是第三方 MCP
	// 文本与命令输出：超限时留头 modelToolHeadBytes、尾 modelToolTailBytes，中间以省略
	// 标记替换。它和 maxToolOutput(128KB) 是两条线：后者管内存储存（界面滚动缓冲与
	// 落盘 spill），前者只管模型看到的正文。字面量在 toolshared，command 的 schema
	// 引同一常量，模型读到的数字不会和实际收到的不一致。
	maxModelToolOutput      = toolshared.MaxModelToolOutput
	maxModelWebOutput       = 96 * 1024
	maxCodeGraphPromptBytes = 8 * 1024
	// modelToolHeadBytes / modelToolTailBytes 是 maxModelToolOutput 被突破时保留的
	// 头尾：开头有命令回显与构建起点，结尾有退出前真正的报错。
	modelToolHeadBytes  = 4 * 1024
	modelToolTailBytes  = 8 * 1024
	maxModelGrepMatches = 200
	// Paths have their own rendered-byte budget, including repeated flat rows.
	// One oversized path is retained intact to guarantee pagination progress.
	maxModelGrepPathBytes = 16 * 1024
	// maxModelGrepTextBytes bounds the combined size of per-line text
	// previews in grep lines mode (on top of the per-line 500-char cap from
	// the grep tool), so worst-case minified hits cannot flood model context.
	maxModelGrepTextBytes = 32 * 1024
	maxAgentSteps         = 9999
	// runInputBufferSize is the per-run capacity of the injected-message queue
	// (InjectRunMessage). The buffered channel plus non-blocking drain keeps
	// injection off the chat hot path; a full queue fails the call instead of
	// blocking the frontend.
	runInputBufferSize = 32
	defaultLLMRetries  = 6
	defaultShellLimit  = 120
	defaultHTTPTimeout = 60
	maxWaitSeconds     = toolshared.MaxWaitSeconds
	// Response-size bounds shared with the built-in tool schemas: the schema is
	// the contract the model reads, so both sides read one definition.
	maxHTTPBodyBytes                 = toolshared.MaxHTTPBodyBytes
	defaultHTTPMaxBody               = toolshared.DefaultHTTPMaxBody
	defaultWebFetchBody              = toolshared.DefaultWebFetchBody
	maxHTTPJSONPreview               = 24 * 1024
	httpRateDelay                    = 1 * time.Second
	defaultHTTPUA                    = "AllyAgent/1.0 (+user-controlled desktop app)"
	workspaceMapDepth                = 3
	workspaceMapLimit                = 320
	workspaceMapTTL                  = 30 * time.Second
	workspacePathIndexTTL            = 10 * time.Minute
	workspacePathTruncatedRefreshTTL = 60 * time.Minute
	workspacePathIndexBuildTimeout   = 8 * time.Second
	workspacePathIndexMaxEntries     = 50000
	workspacePathSearchDefaultLimit  = 30
	workspacePathSearchMaxLimit      = 80
	memoryIndexLimit                 = 200
	maxAttachmentText                = 200 * 1024
	// maxReadImageBytes caps image files that the read tool will inline as a
	// base64 data URL for multimodal model input. Base64 inflates by ~33%, and
	// Anthropic's per-image limit is 5MB of base64 data, so the raw cap is
	// 3.5MB (~4.7MB base64) to stay safe across all providers.
	maxReadImageBytes = 3 * 1024 * 1024
	// Background image storage. Bytes are written to
	// ~/.ally_agent/background.<ext> so config.json stays small; the
	// filename is stored in ConfigState.BackgroundImage.
	backgroundImageMaxBytes  = 12 * 1024 * 1024
	defaultBackgroundOpacity = 0.15
	defaultCompactThreshold  = 0.6
	// defaultMessageFontSize is the default font size (px) for AI message
	// bodies and the welcome greeting. Zero means "use default" so legacy
	// config.json without the field migrates transparently.
	defaultMessageFontSize = 15.5
	// defaultCodeFontSize / defaultToolFontSize / defaultSubFontSize /
	// defaultAuxFontSize are the default UI font sizes (px) for code content,
	// tool cards, secondary text, and auxiliary text. Zero means "use default"
	// for each (legacy config migrates transparently).
	defaultCodeFontSize = 14
	defaultToolFontSize = 15
	defaultSubFontSize  = 13
	defaultAuxFontSize  = 12
)

// effectiveUserAgent returns the User-Agent string to send on outbound HTTP
// requests. If the user has configured a custom UA in settings, it is used
// as-is; otherwise the built-in default is returned. The result is never
// empty, so callers can safely assign it to a request header.
func effectiveUserAgent(cfg ConfigState) string {
	if ua := strings.TrimSpace(cfg.UserAgent); ua != "" {
		return ua
	}
	return defaultHTTPUA
}

// clampBackgroundOpacity bounds an explicit value. Missing disk fields receive
// their defaults before decoding, so zero remains a valid stored value.
func clampBackgroundOpacity(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

var (
	pythonRuntimeOnce sync.Once
	pythonRuntimeLine string
)

type workspaceMapCacheEntry struct {
	content     string
	generatedAt time.Time
}

// gitStatusCacheEntry caches a GitStatus result with a short TTL so that
// rapid consecutive GetGitStatus calls (workspace switch + run:done) don't
// each spawn 2 git subprocesses.
type gitStatusCacheEntry struct {
	status      GitStatus
	generatedAt time.Time
}

type skillListCacheEntry struct {
	skills      []SkillDefinition
	generatedAt time.Time
}

// App is the Wails-bound application module.
type App struct {
	sessionContextSettings map[string]contextSettingsSnapshot
	runtime                runtimeLifecycle
	stopping               bool // guarded by mu; rejects work during graceful shutdown

	chatGPT *chatgpt.Manager // guarded by mu; initialized lazily, no credential IO at startup
	ctx     context.Context
	events  eventSink

	// wails is the desktop host adapter injected by SetApp/SetWindow; nil in
	// tests and headless embeddings. Concrete Wails v3 types live only in
	// host_desktop.go so core Agent code never imports the Wails runtime.
	wails *wailsAppHandle

	configWriteMu sync.Mutex // serializes config transactions; acquire before mu
	mu            sync.Mutex
	config        ConfigState
	configPath    string
	// pluginMu 串行化插件的安装/删除/启停。安装不是原子操作（挪旧版本到 .old → 新内容
	// rename 上位），两条导入并发跑时第二次会先 RemoveAll 掉第一次刚挪过去的备份、随后
	// rename 失败滚进回滚分支——只有串行能把这一串变成原子的。持锁期间只调不会再拿
	// pluginMu 的助手（它们内部拿 a.mu，顺序恒为 pluginMu → a.mu，不存在反向等待）。
	pluginMu    sync.Mutex
	runs        map[string]context.CancelFunc
	runSessions map[string]string
	// runInputs queues user messages injected into a live run (runID → buffered
	// channel). runChat drains it at the top of every agent step so injected
	// messages enter the model context only after the current tool batch
	// completes, and they are persisted with the rest of the run history.
	runInputs map[string]chan runInput
	// compactingSessions holds the session IDs with a compaction LLM call in
	// flight. Compaction is a session-scoped operation, so the composer run
	// indicator and the /compact guard must be keyed per session instead of
	// being process-global state.
	compactingSessions map[string]struct{}
	// compactingCancels holds the cancel function of each in-flight manual
	// compaction so ESC (CancelCompaction) can abort the summary LLM call
	// instead of waiting out the full timeout.
	compactingCancels map[string]context.CancelFunc
	// compactFailures counts consecutive failed compaction attempts per session.
	// The threshold tier is re-evaluated at the top of every agent step, so
	// without this count one persistent failure pays for a fresh long-context
	// summary request on every remaining step of the run; the tier stops once the
	// count reaches maxConsecutiveCompactFailures (overflow recovery is never
	// blocked by it). Any successful compaction clears the entry.
	compactFailures      map[string]int
	historiesDir         string
	sessionsDir          string
	histories            map[string][]openai.ChatCompletionMessage
	liveCommandContext   map[string]map[string]string // model projection only, while tools/run are in flight
	sessionMu            sync.Mutex
	sessionIndexRevision uint64 // guarded by sessionMu; rejects stale background repairs
	initialized          bool
	disabledSkills       []string
	mcpManager           *McpManager
	mcpConfigMu          sync.Mutex // serializes MCP config read/merge/write transactions
	// mcpRestartMu 串行化 MCP 全量重启（RestartMcpServers）：网络配置变更可能
	// 从后台连发两次，无互斥时第二次会把第一次还在 StartAll 里的新 manager
	// Shutdown 掉——commit 核对虽能自愈，整轮拨号却白跑。重启耗时可达分钟级，
	// 与 a.mu 分开（绝不能拿 a.mu 当闸）。mcpManager 指针本身的读写由 a.mu
	// 守护，统一走 activeMcpManager。
	mcpRestartMu  sync.Mutex
	plans         map[string][]PlanStep // sessionID → the plan's steps
	planRevisions map[string]int64
	// sessionWorkspaceMaps freezes the workspace map bytes per session
	// (sessionID → map text) so the request prefix stays byte-stable across
	// runs and provider prompt cache survive; guarded by mu (declared in
	// biz_workspace.go with the workspace cache fields). A successful compaction
	// drops it (refreshSessionPromptPrefix).
	sessionWorkspaceMaps map[string]string

	// sessionSystemPrompts freezes the system prompt parts per session
	// (sessionID → parts; joined into the system message at request time). The
	// prompt embeds live disk sources (memory index, project lessons, AGENTS.md,
	// CODEGRAPH.md, skill listing) that can change mid-conversation when the
	// agent itself writes them (e.g. recording a lesson after fixing a pitfall);
	// rebuilding per run would silently invalidate the entire prompt-cache
	// prefix on every such write. Freezing at the session's first request makes
	// the prefix byte-stable for the session lifetime; changes take effect in new
	// sessions — or immediately after a compaction, which drops this snapshot
	// (refreshSessionPromptPrefix) because it rewrote the history anyway. Guarded
	// by mu.
	sessionSystemPrompts map[string][]systemPromptPart
	// Skill loading uses the same definitions frozen with the prompt metadata.
	sessionSkills map[string][]SkillDefinition

	// frozenTurnNotices records, per session, the turn-notice states frozen into
	// sessionSystemPrompts: what the model was told in the system prompt (kind id → state).
	// Same lifecycle as that snapshot (refreshSessionPromptPrefix drops both).
	// Guarded by mu.
	frozenTurnNotices map[string]map[string]string

	// sessionToolsets freezes the protocol built-in tool schemas at the first
	// request. The live MCP catalog travels in runtime messages. Successful
	// compaction drops the snapshot through refreshSessionPromptPrefix.
	// Guarded by mu.
	sessionToolsets map[string][]openai.Tool

	// sessionWorkspaces records the workspace each session's runs actually
	// used (sessionID → workspace), written by StartChat. It is the first
	// priority in sessionContextConfig: temp sessions have no session-index
	// entry before their first completed run, so the index-only resolution
	// silently counted them against the persisted chat workspace (the previous
	// chat Tab) and the footer showed that Tab's stats. Guarded by mu.
	sessionWorkspaces map[string]string

	// sessionExtraRoots holds each session's currently effective extra write
	// roots (sessionID → roots). StartChat seeds it from the request overlay and
	// the composer panel publishes every add/remove through SetSessionExtraRoots
	// the moment it happens; runChat reads it per tool batch. A run's cfg is a
	// start-of-run snapshot, so without this record a root added while the run
	// was paused (e.g. the model waiting in ask) took effect only in the next
	// run — the fence kept refusing writes into the directory the user had just
	// approved. Guarded by mu.
	sessionExtraRoots map[string][]string

	// sessionModelConfigs freezes the model-facing connection fields each
	// session's runs actually used (sessionID → fields), written by StartChat
	// from the request overlay. Chat Tabs select models purely in frontend
	// state: the overlay (model, base URL, key pool, custom headers, ...) only
	// reaches the backend per StartChat and never persists into a.config, so
	// session-level LLM calls that sample the persisted config — manual
	// compaction (compactSession), the local HTTP API compact endpoint — would
	// summarize with the DEFAULT model's credentials and silently drop the
	// Tab's custom headers whenever the Tab model differs from the persisted
	// default. Resolution mirrors sessionContextConfig: in-memory record first,
	// a.config fallback for sessions that predate the record. Guarded by mu.
	sessionModelConfigs map[string]sessionModelConfig
	// Last outcome per session, exposed by HTTP polling until the next run.
	// Guarded by mu; released with the rest of the session's runtime state.
	sessionRunOutcomes map[string]sessionRunOutcome

	askMu       sync.Mutex
	pendingAsks map[string]*pendingAsk

	// sshCredentials caches SSH passwords/key paths in memory for the TTL
	// window. It is filled from the cluster inventory (ssh_clusters.json, edited
	// in the SSH cluster manager) when a remote tool targets a registered alias;
	// keys are lowercase user@host[:port]. See orch_ssh_cluster.go.
	sshCredentials *sshCredentialCache
	sshPool        *sshclient.Pool

	// sshKnownHostsPath 覆盖 SSH 主机指纹记录文件的位置；为空时用系统默认的
	// ~/.ssh/known_hosts。存在的意义是让测试能在临时目录里跑完整的
	// 连接/替换/重连链路，而不去读写用户真实的 known_hosts。
	sshKnownHostsPath string

	sshClustersMu         sync.RWMutex
	sshClusters           map[string]SSHServerNode // keyed by stable node ID; alias is only a lookup/display name
	sshWorkspaceAllowedMu sync.RWMutex
	sshWorkspaceAllowed   map[string]map[string]bool // workspace -> node ID -> allowed

	// remoteReadBatchFn overrides the multi-file read_batch ssh session for
	// tests; nil means the real remoteReadRawBatch implementation runs. See
	// orch_remote.go.
	remoteReadBatchFn func(ctx context.Context, rt remoteTarget, paths []string) ([]remoteReadBatchItem, []string, error)

	subRuns   map[string]*SubagentRun // subId → run
	subRunsMu sync.Mutex
	subSem    chan struct{} // concurrency limiter (cap 4)
	fileOpsMu sync.Mutex    // serializes write ops (edit, create, delete) to prevent lost updates

	gitDiffMu     sync.Mutex
	gitDiffCancel context.CancelFunc
	gitDiffRunID  int64

	// updateMu protects operation ownership and the cancellable download.
	// updateRunGate closes the race between registering a run and stopping all
	// runs for an installation. It is never held during process shutdown.
	updateRunGate         sync.RWMutex
	updateMu              sync.Mutex
	updateCancel          context.CancelFunc
	updateOperation       string
	updateCancelRequested bool

	// gitStatusCache memoizes the last GetGitStatus result for a short TTL
	// so that rapid consecutive calls (e.g. workspace switch + run:done)
	// don't each spawn 2 git subprocesses. Keyed by workspace path.
	gitStatusCacheMu  sync.Mutex
	gitStatusCache    map[string]gitStatusCacheEntry
	gitStatusInFlight map[string]chan struct{}
	gitStatusEpoch    map[string]uint64
	gitRepoDiscovery  map[string]gitRepoDiscoveryEntry

	skillCacheMu    sync.Mutex
	skillCache      map[string]skillListCacheEntry
	skillScans      map[string]chan struct{} // guarded by skillCacheMu
	skillCacheEpoch uint64

	// workspaceCaches owns all workspace-map / path-index memoization state
	// (TTL, version, in-flight rebuilds). The concrete type lives in
	// biz_workspace.go next to the cache logic, so this struct stays slim.
	workspaceCaches *workspaceCacheHolder

	httpRateMu   sync.Mutex
	httpLastHost map[string]time.Time

	// dataDir is the data directory this App owns: config, sessions, histories,
	// stats, memories, plugins and the ChatGPT store all resolve under it.
	// Production sets it from appDataDir(); tests inject a t.TempDir so a run
	// never reads or writes the user's real ~/.ally_agent and can be parallel.
	dataDir string

	// Optional scheduler for deterministic retry tests. Set before starting runs;
	// nil uses the production timer and preserves Retry-After/backoff policy.
	retryWait func(context.Context, time.Duration) error

	// liveBreakdown caches the full token-count breakdown for active sessions.
	// Updated by runChat each agent step. Maps sessionID → ContextBreakdown.
	liveBreakdown      map[string]ContextBreakdown
	frozenPrefixStats  map[string]frozenPrefixStats
	historyCacheStates map[string]*historyCacheState

	// contextAnchors holds each session's provider-reported context size: the
	// prompt+completion tokens of its most recent request plus the conversation
	// messages that request covered. Every other figure in this file is a text
	// estimate; the anchor replaces the estimate for everything the provider
	// actually counted (see resolveContextAnchor). Guarded by mu.
	contextAnchors map[string]contextAnchor

	// workspaceTokenUsage accumulates model-reported usage for this app run.
	// Maps normalized workspace path → WorkspaceTokenUsage.
	workspaceTokenUsage map[string]WorkspaceTokenUsage

	servicesStartMu sync.Mutex // serializes service publication with shutdown snapshots
	servicesMu      sync.Mutex
	services        map[string]*managedService
	finishedQueue   []string // finished services, oldest first, capped at maxFinishedServices

	keyStateMu   sync.Mutex
	keyCooldowns map[string]time.Time // endpoint\x00key → cooldown until

	scheduledMu sync.Mutex
	scheduled   *scheduledTaskManager

	// stats asynchronously records LLM token usage for the stats dashboard.
	// Its bounded non-blocking queue keeps telemetry off the chat hot path;
	// persistence runs on its own goroutine.
	stats *statsRecorder

	// errorLogger records ERROR-level events to ~/.ally_agent/logs/error.log
	// (set via SetErrorLogger). Backend panics and frontend-reported errors
	// share this single on-disk channel. nil until InitErrorLogger succeeds.
	errorLogger *slog.Logger

	// reasoningStash holds per-session provider reasoning replay payloads
	// (Anthropic thinking signatures, Responses encrypted reasoning items).
	// Responses can restore native items from protected model history.
	reasoningStash    *reasoningStash
	modelHistoryCodec *modelHistoryCodec

	fileReadSlots chan struct{}

	// contextLocks holds one request-prefix baseline per session id
	// (sessionContextLock in biz_context_lock.go): the fingerprint of the last
	// request each lane sent, so a later change to an already-sent prefix is
	// reported instead of silently costing the provider's prompt cache.
	// Memory-only, and dropped when history is rewritten or the session is
	// released. a.mu guards the map; each lock guards its own
	// entries, because hashing must never run under a.mu.
	contextLocks map[string]*sessionContextLock
}

func NewApp() *App {
	return newAppState(appDataDir())
}

func newAppState(dataDir string) *App {
	a := &App{
		dataDir:            dataDir,
		chatGPT:            chatgpt.New(filepath.Join(dataDir, "chatgpt"), chatgpt.NewSystemProtector()),
		runs:               map[string]context.CancelFunc{},
		runSessions:        map[string]string{},
		runInputs:          map[string]chan runInput{},
		compactingSessions: map[string]struct{}{},
		compactingCancels:  map[string]context.CancelFunc{},
		compactFailures:    map[string]int{},
		histories:          map[string][]openai.ChatCompletionMessage{},
		fileReadSlots:      make(chan struct{}, maxToolConcurrency),
		contextLocks:       map[string]*sessionContextLock{},
		plans:              map[string][]PlanStep{},
		planRevisions:      map[string]int64{},
		// sessionWorkspaces 记录每个会话 run 实际使用的 workspace（见
		// StartChat 的写入点）：临时工作区会话在首次 run 完成前没有会话索引
		// 条目，sessionContextConfig 若只回退 a.config 会把上下文统计算到
		// 上一个 chat Tab 的工作区上。run 路径写入后它成为内存级第一优先。
		sessionWorkspaces:    map[string]string{},
		sessionExtraRoots:    map[string][]string{},
		sessionModelConfigs:  map[string]sessionModelConfig{},
		sessionRunOutcomes:   map[string]sessionRunOutcome{},
		sessionSystemPrompts: map[string][]systemPromptPart{},
		frozenTurnNotices:    map[string]map[string]string{},
		sessionToolsets:      map[string][]openai.Tool{},
		pendingAsks:          map[string]*pendingAsk{},
		sshCredentials:       newSSHCredentialCache(),
		sshPool:              sshclient.NewPool(),
		sshClusters:          map[string]SSHServerNode{},
		sshWorkspaceAllowed:  map[string]map[string]bool{},
		subRuns:              map[string]*SubagentRun{},
		subSem:               make(chan struct{}, 4),
		gitStatusCache:       map[string]gitStatusCacheEntry{},
		gitStatusInFlight:    map[string]chan struct{}{},
		gitStatusEpoch:       map[string]uint64{},
		gitRepoDiscovery:     map[string]gitRepoDiscoveryEntry{},
		skillCache:           map[string]skillListCacheEntry{},
		skillScans:           map[string]chan struct{}{},
		workspaceCaches:      newWorkspaceCacheHolder(),
		httpLastHost:         map[string]time.Time{},
		liveBreakdown:        map[string]ContextBreakdown{},
		frozenPrefixStats:    map[string]frozenPrefixStats{},
		historyCacheStates:   map[string]*historyCacheState{},
		contextAnchors:       map[string]contextAnchor{},
		workspaceTokenUsage:  map[string]WorkspaceTokenUsage{},
		services:             map[string]*managedService{},
		keyCooldowns:         map[string]time.Time{},
		stats:                newStatsRecorder(filepath.Join(dataDir, statsSubDir)),
		reasoningStash:       newReasoningStash(),
		modelHistoryCodec:    newModelHistoryCodec(),
	}
	return a
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ConfigState stores provider, workspace and runtime settings.
type ModelConfig struct {
	AuthType       string `json:"authType,omitempty"`
	OAuthAccountID string `json:"oauthAccountId,omitempty"`
	DisplayName    string `json:"displayName,omitempty"`
	ProviderName   string `json:"providerName"`
	APIFormat      string `json:"apiFormat"`
	BaseURL        string `json:"baseUrl"`
	APIKey         string `json:"apiKey"`
	// APIKeys is the ordered API key pool for this model. The first key has
	// the highest priority: it is used while it works; when it fails, the
	// next key takes over. APIKey stays in sync with the first entry for
	// backward compatibility with older configs and frontends.
	APIKeys       []string `json:"apiKeys,omitempty"`
	Model         string   `json:"model"`
	MaxTokens     int      `json:"maxTokens"`
	ContextWindow int      `json:"contextWindow"`
	ReasoningTag  string   `json:"reasoningTag,omitempty"`
	// VisionCapable reports whether the model accepts image input. Tri-state on
	// purpose: nil ("unknown") keeps today's behaviour and sends images as-is;
	// false downgrades them to a text placeholder before the request is built
	// (pi: transform-messages.ts downgradeUnsupportedImages, gated on
	// model.input). The model catalog fills it where the provider declares its
	// input modalities.
	VisionCapable *bool `json:"visionCapable,omitempty"`
	// TokenParam selects which token-limit field the OpenAI Chat adapter
	// sends: "auto"/"max_tokens" -> max_tokens (broadest compatibility),
	// "max_completion_tokens" -> max_completion_tokens (official OpenAI
	// o-series / newer GPT models that reject the legacy field). "omit" lets
	// Chat and Responses use the upstream default. Anthropic always sends a limit.
	TokenParam string `json:"tokenParam,omitempty"`
	// ReasoningEffort selects the thinking-strength level sent to the
	// provider: "" / "auto" sends nothing and keeps the provider default;
	// otherwise "low"/"medium"/"high"/"xhigh"/"max" is sent unchanged
	// through the adapter (OpenAI reasoning_effort / reasoning.effort or
	// Anthropic output_config.effort without enabling thinking blocks).
	// "auto" is the safe default because not every model accepts the
	// parameter and value sets differ across providers.
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	// CustomHeaders are extra HTTP headers sent with every model API request
	// for this entry (gateway auth, relay-specific requirements). They are
	// applied after the adapter's built-in headers, so entries here may
	// override Authorization / User-Agent; transport-managed headers (Host,
	// Content-Length, ...) are dropped by normalizeCustomHeaders. Activating
	// the entry mirrors the map to ConfigState.CustomHeaders.
	CustomHeaders map[string]string `json:"customHeaders,omitempty"`
}

type ConfigState struct {
	chatGPTManager *chatgpt.Manager // request-only backend dependency, excluded from JSON
	AuthType       string           `json:"authType,omitempty"`
	OAuthAccountID string           `json:"oauthAccountId,omitempty"`
	// 下面这组模型字段是**请求级派生值**：config.json 只存 models[] + lastUsedModel，
	// 它们由 effectiveConfig 按身份展开填充（expandLastUsedModel），落盘前由
	// stripModelFields 清空。保留 JSON 标签是因为请求 overlay（前端 Tab 快照）
	// 走同一个结构体传这些字段。除 SwitchModel / SaveConfig 外，不要直接读写
	// a.config 的这组字段——它恒为空。
	// 全部带 omitempty：清空后这些键彻底不出现在 config.json 与 Wails 的
	// GetConfig 结果里（请求 overlay 是前端自己构造的 JSON，不受影响）。
	ProviderName string `json:"providerName,omitempty"`
	APIFormat    string `json:"apiFormat,omitempty"`
	BaseURL      string `json:"baseUrl,omitempty"`
	APIKey       string `json:"apiKey,omitempty"`
	// APIKeys is the ordered API key pool; see ModelConfig.APIKeys.
	APIKeys []string `json:"apiKeys,omitempty"`
	Model   string   `json:"model,omitempty"`
	// Workspace 不是模型字段：它同时是设置项与运行时的请求上下文。
	Workspace     string   `json:"workspace"`
	ExtraRoots    []string `json:"extraRoots,omitempty"`
	MaxTokens     int      `json:"maxTokens,omitempty"`
	ContextWindow int      `json:"contextWindow,omitempty"`
	TokenParam    string   `json:"tokenParam,omitempty"`
	CustomPrompt  string   `json:"customPrompt"`
	// AllowPrivateNetwork is a pointer only so the load path can tell an explicit
	// false (the user turned the SSRF guard off) from a field a legacy config.json
	// never carried; nil means "never set" and must not open the guard (see
	// allowPrivateNetworkEnabled). Request-level overlays cannot change it because
	// mergeConfig does not carry the field.
	AllowPrivateNetwork *bool  `json:"allowPrivateNetwork,omitempty"`
	GitBashPath         string `json:"gitBashPath"`
	ProxyMode           string `json:"proxyMode,omitempty"`
	ProxyURL            string `json:"proxyUrl,omitempty"`
	ProxyNoProxy        string `json:"proxyNoProxy,omitempty"`
	UserAgent           string `json:"userAgent,omitempty"`
	// Nil keeps automatic session-affinity headers enabled for legacy configs.
	SendSessionIDHeader  *bool  `json:"sendSessionIdHeader,omitempty"`
	SendXSessionIDHeader *bool  `json:"sendXSessionIdHeader,omitempty"`
	ReasoningTag         string `json:"reasoningTag,omitempty"`
	// VisionCapable mirrors ModelConfig.VisionCapable for the effective request
	// config; see that field for the tri-state contract.
	VisionCapable   *bool  `json:"visionCapable,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	// CustomHeaders mirrors the active model entry's extra HTTP headers
	// (see ModelConfig.CustomHeaders); SwitchModel keeps the two in sync.
	CustomHeaders   map[string]string      `json:"customHeaders,omitempty"`
	Models          []ModelConfig          `json:"models,omitempty"`
	ImageGeneration *ImageGenerationConfig `json:"imageGeneration,omitempty"`
	// VoiceModels is a separate registry for speech-to-text providers. It is not
	// mixed into chat/image models: each entry can target a local OpenAI-compatible
	// ASR server or a remote multipart transcription API.
	VoiceModels []VoiceModelConfig `json:"voiceModels,omitempty"`
	// LastUsedModel 是最近一次使用的模型**身份**（providerName + model id，
	// 不复制连接字段与密钥）。它是新 Tab 的模型种子，也是 HTTP API 会话的模型来源：
	// 加载/生效时按身份在 models[] 里找到那一条并展开成请求级模型配置。由前端切
	// 模型/发送时写回，或由 /api/v1/models/activate 写入；身份在 models[] 里找不到
	// （未配置 / 预设已删）等价于"没有模型"。计划任务的 LLM 委托不用它：任务在创建
	// 时把自己的模型身份存进任务记录（见 ScheduledTask.Model）。
	LastUsedModel  *ModelIdentity `json:"lastUsedModel,omitempty"`
	DisabledSkills []string       `json:"disabledSkills,omitempty"`
	// DisabledTools lists built-in tools the user turned off in Settings →
	// General → Context loading. Disabled names are dropped from the tool
	// schemas injected for NEW sessions (sessionToolsets freezes a session's
	// set at its first request, so existing sessions keep what they were
	// frozen with); MCP tools are never covered by this list. The local
	// read/edit/create/delete/command core is protected: the Settings UI
	// offers no switch and the filter/sanitizers refuse those names.
	DisabledTools   []string `json:"disabledTools,omitempty"`
	DisabledContext []string `json:"disabledContext,omitempty"`
	// DisabledPlugins 是用户在插件页关掉的插件 id。被禁用的插件从侧栏消失且不可
	// 进入（页面可见性判定与隐藏页面同源）。清洗收口在 persistableConfig，所以
	// 每条落盘路径共用同一条规则；加载侧直接读配置，不另设内存镜像。
	DisabledPlugins []string `json:"disabledPlugins,omitempty"`
	// HiddenModes lists mode-rail pages the user hid in Settings →
	// Advanced → Page visibility. Values are supported mode keys (skills, mcp,
	// models, ssh, tasks, stats, plugins); chat and settings are never hidden — the
	// sanitizer drops them. The frontend filters the sider menu and bounces
	// an open page that gets hidden back to a visible one; no other
	// behavior keys off this list.
	HiddenModes     []string `json:"hiddenModes,omitempty"`
	LLMRetries      int      `json:"llmRetries"`
	ToolConcurrency int      `json:"toolConcurrency"`
	// AutoValidation* are nil for legacy configs (treated as disabled).
	// Post-write checks only run for languages the user explicitly enabled
	// in Settings.
	AutoValidationPython     *bool `json:"autoValidationPython,omitempty"`
	AutoValidationGo         *bool `json:"autoValidationGo,omitempty"`
	AutoValidationJavaScript *bool `json:"autoValidationJavaScript,omitempty"`
	AutoValidationTypeScript *bool `json:"autoValidationTypeScript,omitempty"`
	AutoValidationVue        *bool `json:"autoValidationVue,omitempty"`
	AutoValidationJava       *bool `json:"autoValidationJava,omitempty"`
	AutoValidationJSON       *bool `json:"autoValidationJson,omitempty"`
	AutoValidationYAML       *bool `json:"autoValidationYaml,omitempty"`
	AutoValidationXML        *bool `json:"autoValidationXml,omitempty"`
	// AutoUpdate is a pointer so that an absent field in legacy config.json
	// is treated as "default on" rather than "off". Only an explicit false
	// disables automatic background downloads.
	AutoUpdate *bool `json:"autoUpdate,omitempty"`
	// SkippedUpdates records release tags the user chose to skip. They are
	// excluded from automatic download until the user clears them.
	SkippedUpdates []string `json:"skippedUpdates,omitempty"`
	// GitHubToken is retained for compatibility with existing configurations.
	// Self-updates use Atom and release download URLs without API authentication.
	GitHubToken string `json:"githubToken,omitempty"`
	// BackgroundImage is the filename of the user-uploaded chat background
	// image stored under ~/.ally_agent/. Empty means no custom background.
	// The actual bytes live on disk so config.json stays small; the frontend
	// resolves it to a file:// URL via GetBackgroundImageURL.
	BackgroundImage string `json:"backgroundImage,omitempty"`
	// BackgroundOpacity controls how strongly the custom background image
	// shows through the chat area. 0 = invisible, 1 = fully opaque. Clamped
	// to [0, 1] on save; the frontend default is 0.15 (faint silhouette).
	BackgroundOpacity float64 `json:"backgroundOpacity"`
	// WindowWidth / WindowHeight remember the user's manual window size.
	// Zero means "no saved size yet": the window starts at a golden-ratio
	// share of the primary screen (61.8% x 61.8%) and the size is saved
	// after the first user-driven resize.
	WindowWidth  int `json:"windowWidth,omitempty"`
	WindowHeight int `json:"windowHeight,omitempty"`
	// CompactThresholdMode selects ratio (default) or an absolute token count.
	CompactThresholdMode string `json:"compactThresholdMode,omitempty"`
	// CompactThreshold is the context-usage fraction used in ratio mode.
	// Zero means "use default" so legacy configs migrate transparently.
	CompactThreshold float64 `json:"compactThreshold,omitempty"`
	// CompactThresholdTokens is used only in tokens mode; zero uses the default.
	CompactThresholdTokens int `json:"compactThresholdTokens,omitempty"`
	// AutoCompactMethod selects threshold compaction: recent (default) or summary.
	// Provider context overflow still uses a full LLM summary for recovery.
	AutoCompactMethod string `json:"autoCompactMethod,omitempty"`
	// CompactTimeoutSeconds bounds the compaction LLM call (summary request).
	// Zero means "use default" so legacy configs migrate transparently; the
	// effective value is exposed via clampCompactTimeoutSeconds().
	CompactTimeoutSeconds int `json:"compactTimeoutSeconds,omitempty"`
	// MessageFontSize is the AI message body / welcome greeting font size in
	// px. Zero means "use default" (15.5); the effective value is exposed via
	// clampMessageFontSize and applied by the frontend as a CSS variable.
	MessageFontSize float64 `json:"messageFontSize,omitempty"`
	// CodeFontSize / ToolFontSize / SubFontSize / AuxFontSize are the UI
	// font sizes (px) for code content, tool cards, secondary text, and
	// auxiliary text. Zero means "use default"; the frontend applies them
	CodeFontSize float64 `json:"codeFontSize,omitempty"`
	ToolFontSize float64 `json:"toolFontSize,omitempty"`
	SubFontSize  float64 `json:"subFontSize,omitempty"`
	AuxFontSize  float64 `json:"auxFontSize,omitempty"`
	// noAdapterRetry 是进程内非序列化标记:多 key 模式下置 true,让适配器
	// 内部关闭退避重试,由 streamModelResponse 的外层循环统一承担重试与
	// 故障切换,避免 N 个 key × 适配器重试组合爆炸。
	noAdapterRetry          bool
	responsesPromptCacheKey string // nonserialized, session/run-local prompt-cache route
	// reasoningScope is the nonserialized replay-ledger scope of this run; empty
	// means "same as the cache route". A sub-agent run sets its own run-local
	// scope because the ledger replaces a turn by its first tool-call id, and two
	// concurrent runs can mint the same id (see reasoningReplayKey).
	reasoningScope string
}

// clampMessageFontSize normalizes the message font size (px). Zero (field
// absent in legacy config) falls back to the default; values outside the
// readable range are clamped to [12, 24].
func clampMessageFontSize(v float64) float64 {
	if v <= 0 {
		return defaultMessageFontSize
	}
	if v < 12 {
		return 12
	}
	if v > 24 {
		return 24
	}
	return v
}

// clampFontSize normalizes a UI font size (px): zero (field absent in legacy
// config) falls back to def, then clamps to [min, max].
func clampFontSize(v, def, min, max float64) float64 {
	if v <= 0 {
		return def
	}
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

// autoUpdateEnabled returns true unless AutoUpdate was explicitly set to false.
// Legacy config.json without the field defaults to enabled.
func (c ConfigState) autoUpdateEnabled() bool {
	if c.AutoUpdate != nil {
		return *c.AutoUpdate
	}
	return true
}

// allowPrivateNetworkEnabled reports whether the http tools may reach private
// addresses. A nil value (a ConfigState that never carried the field) denies:
// the zero value must not be able to open the guard. defaultConfigState and the
// config.json load path are the only places that set it.
func (c ConfigState) allowPrivateNetworkEnabled() bool {
	return boolDefault(c.AllowPrivateNetwork, false)
}

type ToolDefinitionSummary struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Server      string `json:"server,omitempty"`
	// Enabled reports whether a built-in is injected or an MCP tool is enabled.
	// AvailabilityReason explains why an image tool cannot be turned on yet.
	Enabled            bool   `json:"enabled"`
	Protected          bool   `json:"protected"`
	AvailabilityReason string `json:"availabilityReason,omitempty"`
}

type ChatMessageInput struct {
	Role        string            `json:"role"`
	Content     string            `json:"content"`
	Attachments []AttachmentInput `json:"attachments,omitempty"`
}

type AttachmentInput struct {
	ID        string `json:"id,omitempty"`
	Name      string `json:"name"`
	Type      string `json:"type,omitempty"`
	Size      int64  `json:"size,omitempty"`
	Kind      string `json:"kind,omitempty"`
	DataURL   string `json:"dataUrl,omitempty"`
	ImageRef  string `json:"imageRef,omitempty"`
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Error     string `json:"error,omitempty"`
	FilePath  string `json:"filePath,omitempty"`
}

type ChatRequest struct {
	SessionID   string             `json:"sessionId"`
	Message     string             `json:"message"`
	Messages    []ChatMessageInput `json:"messages"`
	Attachments []AttachmentInput  `json:"attachments,omitempty"`
	Config      ConfigState        `json:"config"`
	// HTTP callers have no frontend to persist the session list metadata.
	syncSessionIndex bool
}

type ListFilesRequest struct {
	// Workspace is used by the UI explorer to pin the request to a Tab's
	// workspace. Model-facing list_files calls leave it empty and use the
	// active runtime configuration.
	Workspace      string `json:"workspace,omitempty"`
	Path           string `json:"path"`
	MaxDepth       int    `json:"maxDepth"`
	Limit          int    `json:"limit"`
	IncludeHidden  bool   `json:"includeHidden"`
	IncludeIgnored bool   `json:"includeIgnored"`
	// ModelFacing selects model-facing limits and hidden/ignored defaults.
	// The UI explorer leaves it false. It cannot be set through tool JSON.
	ModelFacing bool `json:"-"`
}

type WorkspacePathRequest struct {
	Workspace string `json:"workspace"`
	Path      string `json:"path"`
}

type FileEntry struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Dir     bool   `json:"dir"`
	Size    int64  `json:"size"`
	ModTime string `json:"modTime"`
	// Symlink marks symlink entries. WalkDir never follows links, so these
	// render as leaves; the UI uses the flag to label them honestly.
	Symlink bool `json:"symlink,omitempty"`
	// MoreFiles marks the "+N more files" placeholder in model-facing listings.
	// Its Path is a non-resolvable "parent/+more" marker.
	MoreFiles int `json:"moreFiles,omitempty"`
}

type ListFilesResult struct {
	Entries   []FileEntry `json:"entries"`
	Count     int         `json:"count"`
	Truncated bool        `json:"truncated"`
}

type WorkspacePathSearchRequest struct {
	// Workspace pins the search root. UI workspace explorers pass the active
	// Tab's path so background browsing does not search the active chat
	// workspace. An empty value preserves the legacy active-config behavior.
	Workspace string `json:"workspace,omitempty"`
	Query     string `json:"query"`
	Limit     int    `json:"limit"`
	Force     bool   `json:"force"`
}

type WorkspacePathEntry struct {
	Path string `json:"path"`
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
}

type WorkspacePathSearchResult struct {
	Entries       []WorkspacePathEntry `json:"entries"`
	Count         int                  `json:"count"`
	Total         int                  `json:"total"`
	Truncated     bool                 `json:"truncated"`
	IndexVersion  int64                `json:"indexVersion"`
	IndexedAt     string               `json:"indexedAt"`
	BuildDuration int64                `json:"buildDurationMs"`
	Source        string               `json:"source"`
}

type ReadFileRequest struct {
	Path          string `json:"path"`
	StartLine     int    `json:"startLine"`
	EndLine       int    `json:"endLine,omitempty"`
	LineCount     int    `json:"lineCount"`
	ContextBefore int    `json:"contextBefore,omitempty"`
	ContextAfter  int    `json:"contextAfter,omitempty"`
}

type ReadFileResult struct {
	Path                  string   `json:"path"`
	Content               string   `json:"content"`
	RawContent            string   `json:"-"`
	Text                  string   `json:"text,omitempty"`
	Kind                  string   `json:"kind,omitempty"`
	ContentFormat         string   `json:"contentFormat,omitempty"`
	Type                  string   `json:"type,omitempty"`
	Editable              bool     `json:"editable"`
	StartLine             int      `json:"startLine"`
	EndLine               int      `json:"endLine"`
	NextStartLine         int      `json:"nextStartLine,omitempty"`
	TotalLines            int      `json:"totalLines"`
	SHA256                string   `json:"sha256"`
	Size                  int64    `json:"size"`
	LineEnding            string   `json:"lineEnding"`
	Truncated             bool     `json:"truncated"`
	TruncatedLines        []int    `json:"truncatedLines,omitempty"`
	TruncatedLinesOmitted bool     `json:"truncatedLinesOmitted,omitempty"`
	RangeStatus           string   `json:"rangeStatus,omitempty"`
	EmptyRange            bool     `json:"emptyRange,omitempty"`
	Sheets                []string `json:"sheets,omitempty"`
	// DataURL is set only for image files: a data:image/<mime>;base64,... URL
	// used to inject the picture into multimodal model context.
	DataURL string `json:"dataUrl,omitempty"`
}

type CreateFileRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Path      string `json:"path"`
	Content   string `json:"content"`
	Overwrite bool   `json:"overwrite"`
}

type CreateDirectoryRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Path      string `json:"path"`
}

// RenamePathRequest renames one workspace entry in place. NewName is a bare path
// segment (no separators): the destination is always the source's parent
// directory plus that name, so the entry can not be moved out of its directory.
type RenamePathRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Path      string `json:"path"`
	NewName   string `json:"newName"`
}

// CopyFilesIntoWorkspaceRequest is the UI file-transfer payload: absolute
// source paths from native drag-and-drop or the clipboard plus a workspace-relative
// destination directory ("" = workspace root).
type CopyFilesIntoWorkspaceRequest struct {
	Workspace string   `json:"workspace,omitempty"`
	TargetDir string   `json:"targetDir,omitempty"`
	Sources   []string `json:"sources"`
	// FilesOnly skips directories for clipboard pastes; drag-and-drop keeps its existing behavior.
	FilesOnly bool `json:"filesOnly,omitempty"`
}

type CopyFilesIntoWorkspaceResult struct {
	TargetDir string            `json:"targetDir"`
	Copied    []string          `json:"copied"`
	Failed    []CopyFileFailure `json:"failed,omitempty"`
}

type CopyFileFailure struct {
	Source string `json:"source"`
	Error  string `json:"error"`
}

type DeletePathRequest struct {
	Workspace string   `json:"workspace,omitempty"`
	Paths     []string `json:"paths"`
	Recursive bool     `json:"recursive"`
}

// DeleteResult 是单个路径的删除结果，也就是一次调用里的一个结果槽。
// OK 是这一条到底成不成，与信封的 ok 不是一回事：一次调用里可以有的成、有的
// 败，信封仍是 ok=true（与批量 read 的隔离契约一致）。
type DeleteResult struct {
	Deleted      string `json:"deleted"`
	Path         string `json:"path"`
	ResolvedPath string `json:"resolvedPath,omitempty"`
	Kind         string `json:"kind"`
	Recursive    bool   `json:"recursive"`
	RemovedFiles int    `json:"removedFiles"`
	RemovedDirs  int    `json:"removedDirs"`
	RemovedBytes int64  `json:"removedBytes"`
	WasSymlink   bool   `json:"wasSymlink"`
	// Absent 报「这条路径本来就不存在」：删除的目的已经达成，所以它 OK=true、
	// 既不算成功也不算失败（两个计数都不含它），模型据此知道不必重试。
	Absent    bool   `json:"absent,omitempty"`
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty"`
	ErrorCode string `json:"errorCode,omitempty"`
}

// DeletePathsResult 是一次删除调用的结果。本地 delete 与远端 remote_delete_path
// 共用同一个形状：单路径调用就是一个单槽批量，不存在第二份契约。整批无法判定
// （路径不合法、越界、重复、包含、超过条数上限）时不返回结果而是直接报错——那时
// 一条路径也没动；能返回结果就意味着执行阶段已经逐条进行过了。
type DeletePathsResult struct {
	// RemoteAlias is set only by remote_delete_path.
	RemoteAlias  string         `json:"remoteAlias,omitempty"`
	Paths        []DeleteResult `json:"paths"`
	DeletedCount int            `json:"deletedCount"`
	FailedCount  int            `json:"failedCount"`
	// AbsentCount 是「本来就不存在」的槽数（见 DeleteResult.Absent）：它们既没
	// 成也没败，单独报出来才不会让 deleted=0 看起来像什么都没发生。
	AbsentCount int `json:"absentCount,omitempty"`
}

type CommandRequest struct {
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type StartServiceRequest struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description"`
	Command     string `json:"command"`
}

type StopServiceRequest struct {
	ID string `json:"id"`
}

type BackgroundProcessRequest struct {
	IncludeFinished bool   `json:"includeFinished,omitempty"`
	Action          string `json:"action"`
	Name            string `json:"name,omitempty"`
	Description     string `json:"description,omitempty"`
	Command         string `json:"command,omitempty"`
	ID              string `json:"id,omitempty"`
	TailBytes       int    `json:"tailBytes,omitempty"`
}

// ServiceReadRequest is the model-facing read payload for the service tool.
type ServiceReadRequest struct {
	ID        string `json:"id"`
	TailBytes int    `json:"tailBytes,omitempty"`
}

type WaitRequest struct {
	Seconds int    `json:"seconds"`
	Reason  string `json:"reason"`
}

type WaitResult struct {
	RequestedSeconds int    `json:"requestedSeconds"`
	ElapsedMS        int64  `json:"elapsedMs"`
	Reason           string `json:"reason"`
	Completed        bool   `json:"completed"`
}

type AskOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Recommended bool   `json:"recommended"`
}

type AskQuestion struct {
	ID       string      `json:"id"`
	Question string      `json:"question"`
	Options  []AskOption `json:"options"`
}

type AskRequest struct {
	Questions []AskQuestion `json:"questions"`
}

type AskSubmittedAnswer struct {
	QuestionID        string   `json:"questionId"`
	SelectedOptionIDs []string `json:"selectedOptionIds"`
	CustomText        string   `json:"customText,omitempty"`
	Images            []string `json:"images,omitempty"`
	ImageNames        []string `json:"imageNames,omitempty"`
}

type AskSubmitRequest struct {
	AskID     string               `json:"askId"`
	SessionID string               `json:"sessionId"`
	Answers   []AskSubmittedAnswer `json:"answers"`
}

type AskResolvedSelection struct {
	OptionID    string `json:"optionId,omitempty"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
	Custom      bool   `json:"custom,omitempty"`
}

type AskResolvedAnswer struct {
	QuestionID string                 `json:"questionId"`
	Question   string                 `json:"question"`
	Selections []AskResolvedSelection `json:"selections"`
	ImageCount int                    `json:"imageCount,omitempty"`
	Images     []string               `json:"-"`
	ImageNames []string               `json:"imageNames,omitempty"`
}

type AskResult struct {
	AskID   string              `json:"askId"`
	Answers []AskResolvedAnswer `json:"answers"`
}

type pendingAsk struct {
	sessionID string
	request   AskRequest
	answers   chan AskResult
	mu        sync.Mutex
	cancelled bool
}

type toolExecutionMeta struct {
	runID         string
	sessionID     string
	toolBatchID   string
	toolCallIndex int
	toolCallID    string
	toolName      string
	toolArgs      string
}

type toolExecutionMetaContextKey struct{}

type ServiceInfo struct {
	ID              string `json:"id"`
	Workspace       string `json:"workspace"`
	Name            string `json:"name,omitempty"`
	Description     string `json:"description,omitempty"`
	Command         string `json:"command"`
	Cwd             string `json:"cwd"`
	PID             int    `json:"pid"`
	Status          string `json:"status"`
	StartedAt       int64  `json:"startedAt"`
	StoppedAt       int64  `json:"stoppedAt,omitempty"`
	ExitCode        int    `json:"exitCode,omitempty"`
	OutputTail      string `json:"outputTail,omitempty"`
	OutputBytes     int64  `json:"outputBytes,omitempty"`
	OutputTruncated bool   `json:"outputTruncated,omitempty"`
	Error           string `json:"error,omitempty"`
	// Promoted 标记该服务由超时命令收编而来（而非 service start 启动），
	// 任务中心据此显示“超时转后台”徽标。
	Promoted       bool `json:"promoted,omitempty"`
	TimeoutSeconds int  `json:"timeoutSeconds,omitempty"`
}

type ServiceListResult struct {
	Services []ServiceInfo `json:"services"`
}

type ServiceOutputResult struct {
	ID        string `json:"id"`
	Output    string `json:"output"`
	Bytes     int64  `json:"bytes"`
	Truncated bool   `json:"truncated"`
}

type CommandResult struct {
	// RemoteAlias names the SSH host this result came from; empty for a local
	// command. Remote and local commands share one renderer, so this is the
	// only thing that lets a later replay say which machine produced the output.
	RemoteAlias          string `json:"remoteAlias,omitempty"`
	Command              string `json:"command"`
	Cwd                  string `json:"cwd"`
	Shell                string `json:"shell"`
	ShellPath            string `json:"shellPath"`
	Output               string `json:"output"`
	OutputFilePath       string `json:"outputFilePath,omitempty"`
	OutputFileIncomplete bool   `json:"outputFileIncomplete,omitempty"`
	OutputWarning        string `json:"outputWarning,omitempty"`
	// OutputFileBytes 是截断落盘文件的字节体积，让模型在读全量前能
	// 自行判断是否分段读取。仅 OutputFilePath 非空时有意义。
	OutputFileBytes int64 `json:"outputFileBytes,omitempty"`
	ExitCode        int   `json:"exitCode"`
	TimedOut        bool  `json:"timedOut"`
	Cancelled       bool  `json:"cancelled"`
	DurationMS      int64 `json:"durationMs"`
	Truncated       bool  `json:"truncated"`
	// PromotedToService 标记命令超时后已收编为后台服务：进程未死、端口未
	// 释放，模型应改用 service 工具交互而不是重跑命令。
	PromotedToService bool `json:"promotedToService,omitempty"`
}

type HTTPRequestToolRequest struct {
	Method              string            `json:"method"`
	URL                 string            `json:"url"`
	Headers             map[string]string `json:"headers,omitempty"`
	Body                string            `json:"body,omitempty"`
	JSON                json.RawMessage   `json:"json,omitempty"`
	SaveTo              string            `json:"saveTo,omitempty"`
	Overwrite           bool              `json:"overwrite,omitempty"`
	Timeout             int               `json:"timeout,omitempty"`
	MaxBytes            int               `json:"maxBytes,omitempty"`
	FollowRedirects     *bool             `json:"followRedirects,omitempty"`
	AllowPrivateNetwork *bool             `json:"allowPrivateNetwork,omitempty"`
	InsecureSkipVerify  *bool             `json:"insecureSkipVerify,omitempty"`
	// AllowedHosts 是主机白名单（插件 HTTP 代理专用），刻意标记 json:"-"：任何
	// JSON 入口（模型工具调用、本地 HTTP API）都无法设置它，只有编排层在代码里
	// 赋值。非空即接管请求目标判定——名单外的目标（含重定向后的目标）直接拒绝。
	AllowedHosts []string `json:"-"`
}

type HTTPRequestToolResult struct {
	Method        string            `json:"method"`
	URL           string            `json:"url"`
	FinalURL      string            `json:"finalUrl"`
	Status        int               `json:"status"`
	StatusText    string            `json:"statusText"`
	Headers       map[string]string `json:"headers"`
	ContentType   string            `json:"contentType"`
	Body          string            `json:"body,omitempty"`
	BodyBase64    string            `json:"bodyBase64,omitempty"`
	BodyEncoding  string            `json:"bodyEncoding"`
	JSON          any               `json:"json,omitempty"`
	JSONPreview   string            `json:"jsonPreview,omitempty"`
	JSONTruncated bool              `json:"jsonTruncated,omitempty"`
	BytesRead     int               `json:"bytesRead"`
	Truncated     bool              `json:"truncated"`
	DurationMS    int64             `json:"durationMs"`
	Redirects     []string          `json:"redirects,omitempty"`
	SavedPath     string            `json:"savedPath,omitempty"`
}

type WebFetchRequest struct {
	URL                 string            `json:"url"`
	Format              string            `json:"format,omitempty"`
	Headers             map[string]string `json:"headers,omitempty"`
	Timeout             int               `json:"timeout,omitempty"`
	MaxBytes            int               `json:"maxBytes,omitempty"`
	MaxChars            int               `json:"maxChars,omitempty"`
	AllowPrivateNetwork *bool             `json:"allowPrivateNetwork,omitempty"`
	InsecureSkipVerify  *bool             `json:"insecureSkipVerify,omitempty"`
}

type WebFetchLink struct {
	Text string `json:"text"`
	URL  string `json:"url"`
}

type WebFetchResult struct {
	URL         string            `json:"url"`
	FinalURL    string            `json:"finalUrl"`
	Status      int               `json:"status"`
	StatusText  string            `json:"statusText"`
	Headers     map[string]string `json:"headers,omitempty"`
	Redirects   []string          `json:"redirects,omitempty"`
	Title       string            `json:"title,omitempty"`
	Text        string            `json:"text"`
	ContentType string            `json:"contentType"`
	Links       []WebFetchLink    `json:"links,omitempty"`
	BytesRead   int               `json:"bytesRead"`
	Truncated   bool              `json:"truncated"`
	DurationMS  int64             `json:"durationMs"`
}

type RemoteReadFileRequest struct {
	Alias string                 `json:"alias"`
	Files []BatchReadFileRequest `json:"files"`
}

// RemoteEditRequest is the flat model-facing remote_edit request: exactly one
// file per call, path/changes at the top level under the SSH alias —
// the same shape local edit uses, with an SSH server `alias` and absolute path.
// Multi-file changes are parallel remote_edit calls in one model response.
type RemoteEditRequest struct {
	Alias   string       `json:"alias"`
	Path    string       `json:"path"`
	Changes []TextChange `json:"changes"`
}

func (req RemoteEditRequest) file() FileTextEdits {
	return FileTextEdits{Path: req.Path, Changes: req.Changes}
}

type RemoteCreateFileRequest struct {
	Alias     string `json:"alias"`
	Path      string `json:"path"`
	Content   string `json:"content"`
	Overwrite bool   `json:"overwrite"`
	Mkdirs    bool   `json:"-"`
}

type RemoteDeletePathRequest struct {
	Alias     string   `json:"alias"`
	Paths     []string `json:"paths"`
	Recursive bool     `json:"recursive"`
}

type RemoteRunCommandRequest struct {
	Alias   string `json:"alias"`
	Command string `json:"command"`
	Timeout int    `json:"timeout,omitempty"`
	Shell   string `json:"shell,omitempty"`
}

type remoteTarget struct {
	poolKey     string
	poolVersion uint64
	Raw         string
	Host        string
	Port        string
	credential  *sshCredentialEntry
}

type remoteRawFile struct {
	Path         string
	Data         []byte
	RawData      []byte // original encoding; nil only in legacy in-memory callers
	ReadOnlyTail bool
	Size         int64
	Mode         int
	ModTime      string
	LineEnding   string
}

func (f remoteRawFile) rawBytes() []byte {
	if f.RawData != nil {
		return f.RawData
	}
	return f.Data
}

type GitRepoItem struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Branch   string `json:"branch"`
	Ahead    int    `json:"ahead"`
	Behind   int    `json:"behind"`
	Added    int    `json:"added"`
	Modified int    `json:"modified"`
	Deleted  int    `json:"deleted"`
}

type GitStatus struct {
	Added       int           `json:"added"`
	Modified    int           `json:"modified"`
	Deleted     int           `json:"deleted"`
	Ahead       int           `json:"ahead"`
	Behind      int           `json:"behind"`
	IsRepo      bool          `json:"isRepo"`
	IsMultiRepo bool          `json:"isMultiRepo"`
	Branch      string        `json:"branch"`
	Repos       []GitRepoItem `json:"repos,omitempty"`
}

type GitDiffFile struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	Diff      string `json:"diff"`
	Added     int    `json:"added"`
	Deleted   int    `json:"deleted"`
	Truncated bool   `json:"truncated"`
	Binary    bool   `json:"binary"`
	Error     string `json:"error,omitempty"`
}

type GitDiffResult struct {
	IsRepo    bool          `json:"isRepo"`
	Branch    string        `json:"branch"`
	Files     []GitDiffFile `json:"files"`
	Truncated bool          `json:"truncated"`
	Error     string        `json:"error,omitempty"`
}

type EditResult struct {
	// RemoteAlias is set only by the remote file tools.
	RemoteAlias       string   `json:"remoteAlias,omitempty"`
	Path              string   `json:"path"`
	BeforeSHA256      string   `json:"beforeSha256"`
	AfterSHA256       string   `json:"afterSha256"`
	BeforeBytes       int      `json:"beforeBytes"`
	AfterBytes        int      `json:"afterBytes"`
	Replacements      int      `json:"-"`
	AddedLines        int      `json:"addedLines"`
	RemovedLines      int      `json:"removedLines"`
	LineEnding        string   `json:"lineEnding"`
	Summary           string   `json:"summary"`
	Diff              string   `json:"diff,omitempty"`
	FirstChanged      int      `json:"firstChangedLine,omitempty"`
	LastChanged       int      `json:"lastChangedLine,omitempty"`
	Warnings          []string `json:"warnings,omitempty"`
	Classification    string   `json:"classification,omitempty"`
	ChangedLinesBlock string   `json:"changedLinesBlock,omitempty"`
	// Created is set only by create: true when the file did not exist before,
	// false when an existing file was overwritten. nil for non-create tools.
	Created *bool `json:"created,omitempty"`
	// CreatedDirs lists parent directories newly created by this call (outermost
	// first, workspace-relative when inside the primary workspace), only when
	// non-empty.
	CreatedDirs []string `json:"createdDirs,omitempty"`
	// Validation is a concise post-write syntax/compile check for the model.
	// It is intentionally a string so the model can act on it without another
	// nested result schema.
	Validation string `json:"validation,omitempty"`
}

type FileTextEdits struct {
	Path    string       `json:"path"`
	Changes []TextChange `json:"changes"`
}

// TextChange is one model-facing replacement. newText is a plain string, and the
// declaration marks it required: an empty string legitimately means "delete this
// text", so an omitted key would otherwise decode to the same value and delete
// content without a word. The argument gate enforces the declaration before the
// edit handler runs (see TestEditRejectsChangeWithoutNewText).
type TextChange struct {
	OldText    string `json:"oldText"`
	NewText    string `json:"newText"`
	ReplaceAll bool   `json:"replaceAll,omitempty"`
}

type MultiEditResult struct {
	// RemoteAlias is set only by remote_edit.
	RemoteAlias  string       `json:"remoteAlias,omitempty"`
	Files        []EditResult `json:"files"`
	FileCount    int          `json:"fileCount"`
	Replacements int          `json:"-"`
	AddedLines   int          `json:"addedLines"`
	RemovedLines int          `json:"removedLines"`
	Warnings     []string     `json:"warnings,omitempty"`
	Summary      string       `json:"summary"`
	Diff         string       `json:"diff,omitempty"`
	Validation   string       `json:"validation,omitempty"`
}

type SkillDefinition struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Path        string `json:"path"`
	Dir         string `json:"dir"`
	Type        string `json:"type"`
	WhenToUse   string `json:"whenToUse"`
	// embeddedContent holds the full skill body for built-in skills embedded
	// into the binary via go:embed. When non-empty, readers must use it
	// directly instead of os.ReadFile(Path). Not serialized to JSON.
	embeddedContent string
}

// BatchReadRequest carries per-file paths and optional line ranges.
type BatchReadRequest struct {
	Files []BatchReadFileRequest `json:"files"`
}

type BatchReadFileRequest struct {
	Path      string `json:"path"`
	StartLine int    `json:"startLine,omitempty"`
	EndLine   int    `json:"endLine,omitempty"`
	// TailLines is the model-facing "last N lines" form; resolveReadStartLine
	// folds it into a negative StartLine before the preview pipeline runs, so a
	// tail read has one implementation (see orch_read.go).
	TailLines int `json:"tailLines,omitempty"`
}

type BatchReadResultItem struct {
	Req                   ReadFileRequest `json:"-"`
	Path                  string          `json:"path"`
	Content               string          `json:"content"`
	Text                  string          `json:"text,omitempty"`
	Kind                  string          `json:"kind,omitempty"`
	ContentFormat         string          `json:"contentFormat,omitempty"`
	Type                  string          `json:"type,omitempty"`
	Editable              bool            `json:"editable"`
	StartLine             int             `json:"startLine"`
	EndLine               int             `json:"endLine"`
	NextStartLine         int             `json:"nextStartLine,omitempty"`
	Size                  int64           `json:"size"`
	TotalLines            int             `json:"totalLines"`
	LineEnding            string          `json:"lineEnding"`
	Truncated             bool            `json:"truncated"`
	TruncatedLines        []int           `json:"truncatedLines,omitempty"`
	TruncatedLinesOmitted bool            `json:"truncatedLinesOmitted,omitempty"`
	RangeStatus           string          `json:"rangeStatus,omitempty"`
	EmptyRange            bool            `json:"emptyRange,omitempty"`
	Error                 string          `json:"error,omitempty"`
	ErrorCode             string          `json:"errorCode,omitempty"`
	// DataURL is set only for image files: a data:image/<mime>;base64,... URL
	// used to inject the picture into multimodal model context.
	DataURL string `json:"dataUrl,omitempty"`
}

type BatchReadResult struct {
	// RemoteAlias is set only by remote_read.
	RemoteAlias string                `json:"remoteAlias,omitempty"`
	Files       []BatchReadResultItem `json:"files"`
	Missing     []ReadPathStatus      `json:"missing,omitempty"`
}

type ReadPathStatus struct {
	Path      string `json:"path"`
	ErrorCode string `json:"errorCode"`
}

type DocumentReadRequest struct {
	Path string `json:"path"`
}

type DocumentReadResult struct {
	Path string `json:"path"`
}

type PlanStep struct {
	Title  string `json:"title"`
	Status string `json:"status"` // pending, in_progress, done
}

// PlanRequest is the plan tool's input. The model never writes a status: a call
// either lays the plan out or reports how far the work got, and every status
// follows from the position that call leaves the plan on: the steps it reported
// are done, the step after them is current, the ones behind that wait their turn.
// Exactly one source may be effective per call; with none of them the call only
// reads back.
type PlanRequest struct {
	// Steps starts or replaces the whole plan: step titles in order, the first
	// one becoming the current step.
	Steps *[]string `json:"steps,omitempty"`
	// Finish reports where the work got to: a step title means "this step and
	// every step before it are done" — the step after it becomes current, and a
	// title naming the last step ends the plan, every step done.
	Finish *PlanFinish `json:"finish,omitempty"`
}

// PlanFinish is finish's shape: the title of the step the work reached. The zero
// value counts as absent — a blank title is not a source — matching how the rest
// of the tool surface treats "0 or empty means not sent". A shape the schema
// refuses (a number, a boolean, an object) decodes to that same zero value
// instead of failing here, so the declaration gate is the layer that reports it,
// by name and with the keys the tool does accept.
type PlanFinish struct {
	Title string // finish: "<step title>" — the work reached this step.
}

func (f *PlanFinish) UnmarshalJSON(data []byte) error {
	if f == nil {
		return nil
	}
	var title string
	if json.Unmarshal(data, &title) == nil {
		f.Title = title
	}
	return nil
}

type AgentDelegateRequest struct {
	Task         string `json:"task"`
	Role         string `json:"role"`
	CleanContext bool   `json:"cleanContext,omitempty"`
	MaxSteps     int    `json:"maxSteps,omitempty"`
	description  string // Internal label for scheduled runs.
	tools        []openai.Tool
}

type AgentDelegateResult struct {
	AgentID     string   `json:"agentId"`
	Role        string   `json:"role"`
	Status      string   `json:"status"`
	StopReason  string   `json:"stopReason,omitempty"`
	Steps       int      `json:"steps"`
	Summary     string   `json:"summary"`
	FilesRead   []string `json:"filesRead,omitempty"`
	FilesEdited []string `json:"filesEdited,omitempty"`
	Error       string   `json:"error,omitempty"`
}

// SubagentRun tracks a running/complete sub-agent instance.
type SubagentRun struct {
	ID                                       string                    `json:"id"`
	Name                                     string                    `json:"name,omitempty"`
	SessionID                                string                    `json:"sessionId,omitempty"`
	Description                              string                    `json:"description"`
	Profile                                  string                    `json:"profile"`
	Role                                     string                    `json:"role,omitempty"`
	Status                                   string                    `json:"status"` // running, completed, failed
	StopReason                               string                    `json:"stopReason,omitempty"`
	Steps                                    int                       `json:"steps"`
	Summary                                  string                    `json:"summary,omitempty"`
	FilesRead                                []string                  `json:"filesRead,omitempty"`
	FilesEdited                              []string                  `json:"filesEdited,omitempty"`
	Error                                    string                    `json:"error,omitempty"`
	ToolCalls                                []SubToolEvent            `json:"toolCalls,omitempty"`
	BlackboardSent                           int                       `json:"blackboardSent,omitempty"`
	BlackboardReceived                       int                       `json:"blackboardReceived,omitempty"`
	BlackboardEvents                         []SubagentBlackboardEvent `json:"blackboardEvents,omitempty"`
	blackboardSentSeq, blackboardReceivedSeq int64
	StartTime                                int64 `json:"startTime"`
	InputTokens                              int   `json:"inputTokens,omitempty"`
	OutputTokens                             int   `json:"outputTokens,omitempty"`
	TotalTokens                              int   `json:"totalTokens,omitempty"`
	// CacheHitTokens/CacheMissTokens accumulate the provider-reported prompt-cache
	// split across the run's steps, so the inline card can show the same hit rate
	// the parent run's stats line shows. CacheWriteTokens stays out: it is already
	// inside miss (see modelUsage).
	CacheHitTokens  int `json:"cacheHitTokens,omitempty"`
	CacheMissTokens int `json:"cacheMissTokens,omitempty"`
	// ContextTokens is the prompt-token count of the latest model turn: how big
	// this sub-agent's context is right now. InputTokens sums every step and so
	// cannot answer that.
	ContextTokens int `json:"contextTokens,omitempty"`
}

const MaxSubagentBlackboardEvents = 32

// SubagentBlackboardEvent is a bounded display preview, not model context.
// Received means a successful model turn consumed the delivery; sent only means
// publication succeeded, even if the destination is queued or never starts.
type SubagentBlackboardEvent struct {
	Direction string `json:"direction"`
	Seq       int64  `json:"seq"`
	From      string `json:"from"`
	To        string `json:"to"`
	Type      string `json:"type"`
	ReplyTo   int64  `json:"replyTo,omitempty"`
	Body      string `json:"body"`
	At        int64  `json:"at"`
	Truncated bool   `json:"truncated,omitempty"`
}

// SubToolEvent records a single tool invocation inside a sub-agent.
type SubToolEvent struct {
	ToolCallID string `json:"toolCallId"`
	Name       string `json:"name"`
	Args       string `json:"args"`
	Status     string `json:"status"` // running, success, error
	Summary    string `json:"summary,omitempty"`
	DurationMS int64  `json:"durationMs,omitempty"`
}

func (a *App) ensureInitialized() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.initialized {
		return nil
	}

	cfgDir := a.AppDataDir()
	a.configPath = filepath.Join(cfgDir, "config.json")
	a.historiesDir = filepath.Join(cfgDir, "histories")
	a.sessionsDir = filepath.Join(cfgDir, "sessions")
	os.MkdirAll(a.historiesDir, 0755)
	os.MkdirAll(a.sessionsDir, 0755)
	os.MkdirAll(a.memoriesDir(), 0755)

	a.config = defaultConfigState()

	if loadPath, err := resolveConfigLoadPath(a.configPath); err == nil {
		var loaded ConfigState
		if loaded, err = readConfigFile(loadPath); err == nil {
			a.config = loadedConfig(loaded)
			tokenParamsMigrated := false
			for i, model := range loaded.Models {
				if model.TokenParam != a.config.Models[i].TokenParam {
					tokenParamsMigrated = true
					break
				}
			}
			if tokenParamsMigrated || loaded.Model != "" || loaded.APIKey != "" || len(loaded.APIKeys) > 0 {
				if err := persistConfigFile(a.configPath, a.config); err != nil {
					return fmt.Errorf("migrate model configuration: %w", err)
				}
			}
		} else {
			// 内容坏掉的配置不能留在原地：这次用了默认值，之后任意一次保存都会把
			// 默认值写回同一个文件，用户的原设置就永久消失了。改名保留 + 记一行
			// 日志，至少还能手工捞回来（瞬时 I/O 错误不算，见 handleUnreadableConfig）。
			handleUnreadableConfig(loadPath, err)
		}
	}
	a.disabledSkills = normalizeSkillNameList(a.config.DisabledSkills)
	a.config.DisabledSkills = cloneStringSlice(a.disabledSkills)
	_ = a.loadSSHClusters()
	a.initialized = true
	return nil
}

func (a *App) StartChat(req ChatRequest) (string, error) {
	if err := a.ensureInitialized(); err != nil {
		return "", err
	}
	cfg := a.effectiveConfig(req.Config)
	return a.startChatWithConfig(req, cfg)
}

// startChatWithConfig accepts a fully resolved config, including an API request's
// model selection. Re-merging it would inherit empty fields from another model.
func (a *App) startChatWithConfig(req ChatRequest, cfg ConfigState) (string, error) {
	a.updateRunGate.RLock()
	defer a.updateRunGate.RUnlock()
	if a.updateBlocksRuns() {
		return "", errors.New("an update is being installed; restart before starting another task")
	}
	cfg.APIFormat = normalizeAPIFormat(cfg.APIFormat)
	if strings.TrimSpace(cfg.Model) == "" {
		return "", errors.New("model is required")
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.BaseURL = defaultBaseURLForAPIFormat(cfg.APIFormat)
	}
	if !hasModelCredential(cfg) {
		return "", missingModelCredentialError()
	}
	if strings.TrimSpace(cfg.Workspace) == "" {
		return "", errors.New("workspace is required")
	}
	// 与 SelectWorkspace 同一条底线：根工作区让所有边界检查形同虚设，手改
	// 配置文件也绕不过这一道（运行入口再拦一次）。
	if pathutil.IsSystemRootPath(cfg.Workspace) {
		return "", errors.New("系统根目录不能用作工作区：整个磁盘都会变成 Agent 的可写范围，请选择一个具体的项目目录")
	}

	runID := newID()
	a.mu.Lock()
	parent := a.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	if a.stopping || parent.Err() != nil {
		a.mu.Unlock()
		cancel()
		return "", errAppStopping
	}
	// 同一会话同时只允许一个活跃 run：并发 run 会交叉执行 saveHistory，
	// 破坏模型上下文的消息顺序。前端在运行中的追问已走 InjectRunMessage
	// 注入路径，不会触发本守卫；这是对其它事件下游（如网络端 sink）的
	// 纵深防御，与 releaseSession 的活跃 run 检查保持对称。
	if req.SessionID != "" && a.activeRunForSession(req.SessionID) != "" {
		a.mu.Unlock()
		cancel()
		return "", errSessionBusy
	}
	if _, compacting := a.compactingSessions[req.SessionID]; compacting {
		a.mu.Unlock()
		cancel()
		return "", errSessionCompacting
	}
	// Reserve the run before publishing its workspace/model so a rejected
	// concurrent request cannot overwrite the active run's frozen context.
	modelChanged := false
	if req.SessionID != "" {
		prev, hasPrev := a.sessionModelConfigs[req.SessionID]
		modelChanged = hasPrev && isCrossModelSwitch(prev, cfg)
		a.sessionWorkspaces[req.SessionID] = strings.TrimSpace(cfg.Workspace)
		a.sessionModelConfigs[req.SessionID] = sessionModelConfigFrom(cfg)
	}
	a.sessionRunOutcomes[req.SessionID] = sessionRunOutcome{RunID: runID, Status: "running"}
	a.runs[runID] = cancel
	a.runSessions[runID] = req.SessionID
	a.runInputs[runID] = make(chan runInput, runInputBufferSize)
	a.mu.Unlock()
	if req.SessionID != "" {
		a.publishSessionExtraRoots(req.SessionID, cfg.ExtraRoots)
		if modelChanged {
			a.stripSessionReasoning(req.SessionID)
		}
	}

	go a.runChat(ctx, runID, req, cfg)
	return runID, nil
}

// Session runtime errors. biz_api.go maps these via errors.Is to HTTP 409;
// the text stays part of the contract (saved histories/tests reference it),
// but classification now goes through the sentinel, not substring matching.
var (
	errAppStopping       = errors.New("application is shutting down")
	errSessionBusy       = errors.New("session already has an active run")
	errSessionRunning    = errors.New("session is still running")
	errSessionCompacting = errors.New("session is compacting")
)

type sessionRunOutcome struct {
	RunID     string
	Status    string
	Error     string
	UpdatedAt int64
}

// activeRunForSession returns the runID of the active run for a session under
// the assumption that a.mu is already held by the caller. This is the single
// source for "does this session have a live run" — call sites must not
// re-scan runSessions values themselves.
// Precondition: caller holds a.mu.
func (a *App) activeRunForSession(sessionID string) string {
	for runID, activeSessionID := range a.runSessions {
		if activeSessionID == sessionID {
			return runID
		}
	}
	return ""
}

func (a *App) CancelRun(runID string) error {
	a.mu.Lock()
	cancel := a.runs[runID]
	a.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	return nil
}

// runOutcome is how a run finished. A return branch only records it; finishRun
// is the one place that saves, syncs, reports and releases.
type runOutcome struct {
	kind    string         // "done", "cancelled" or "error"
	message string         // error text; empty on success
	extra   map[string]any // extra event fields such as stopReason
}

// event names the end event this outcome emits.
func (o runOutcome) event() string {
	if o.kind == "done" {
		return "run:done"
	}
	return "run:error"
}

// runFinish is what finishRun needs beyond the run's final history and outcome.
type runFinish struct {
	ctx       context.Context
	runID     string
	sessionID string
	workspace string
	started   time.Time
	syncIndex bool

	handoffPath     string
	handoffQuestion string
	handoffReply    string
}

// finishRun is the single end-of-run exit: one line per step, in the order the
// steps depend on each other. Independent steps run concurrently.
func (a *App) finishRun(f runFinish, messages []openai.ChatCompletionMessage, outcome runOutcome) {
	// Stop admission before checkpointing. Inputs accepted before an error or
	// cancellation still belong in history, even if the model never saw them.
	inputs := a.drainRunInputs(f.runID, true)
	if len(inputs) > 0 && len(messages) == 0 {
		messages = a.loadSessionHistoryCopy(f.sessionID)
	}
	for _, input := range inputs {
		messages = appendUserMessageWithAttachments(messages, input.Text, input.Attachments)
	}
	if len(inputs) > 0 && outcome.kind == "done" {
		outcome.kind, outcome.message = "error", "run ended before processing queued messages"
	}
	// History: the final version on success, the checkpoint save otherwise.
	var historyErr, indexErr error
	if outcome.kind == "done" || len(sanitizeHistoryMessages(messages)) > 0 {
		historyErr = a.saveHistory(f.sessionID, messages)
	}
	// These three read the saved history and touch different state: run them
	// together instead of one after another. Persistence errors reach the outcome.
	runParallel("run finish",
		func() { a.restoreSavedHistoryBreakdown(f.sessionID) },
		func() { indexErr = a.syncRunSessionIndex(f.sessionID, f.syncIndex) },
		func() { a.invalidateGitStatus(f.workspace) },
	)
	if err := errors.Join(historyErr, indexErr); err != nil {
		message := "save session checkpoint: " + err.Error()
		if outcome.message != "" {
			message = outcome.message + "; " + message
		}
		outcome.kind, outcome.message = "error", message
	}
	if outcome.kind == "done" {
		a.finishWorkspaceHandoff(f)
	}
	// These stay in order: record the result, announce it, then free the run.
	a.recordRunOutcome(f.runID, f.sessionID, outcome)
	a.emitRunEnd(f, outcome)
	a.clearLiveCommandContext(f.sessionID)
	a.releaseRun(f.runID)
	// The usage sample belongs to this run: write it now instead of waiting for
	// a timer to rewrite the day file while nothing new happened.
	a.stats.flushNow()
}

// syncRunSessionIndex refreshes the index only for runs without a UI writer.
func (a *App) syncRunSessionIndex(sessionID string, needed bool) error {
	if !needed {
		return nil
	}
	if err := a.syncSessionIndexFromHistory(sessionID); err != nil {
		a.logAppError("session index sync failed", "sessionId", sessionID, "error", err.Error())
		return err
	}
	return nil
}

// recordRunOutcome keeps the result that /result and status queries read.
func (a *App) recordRunOutcome(runID, sessionID string, outcome runOutcome) {
	a.mu.Lock()
	a.sessionRunOutcomes[sessionID] = sessionRunOutcome{
		RunID: runID, Status: outcome.kind, Error: outcome.message, UpdatedAt: time.Now().UnixMilli(),
	}
	a.mu.Unlock()
}

// clearLiveCommandContext drops the command context the next run rebuilds.
func (a *App) clearLiveCommandContext(sessionID string) {
	a.mu.Lock()
	delete(a.liveCommandContext, sessionID)
	a.mu.Unlock()
}

// emitRunEnd sends run:done or run:error with this run's duration and usage.
func (a *App) emitRunEnd(f runFinish, outcome runOutcome) {
	payload := make(map[string]any, len(outcome.extra)+6)
	for key, value := range outcome.extra {
		payload[key] = value
	}
	payload["runId"] = f.runID
	payload["status"] = outcome.kind
	payload["sessionId"] = f.sessionID
	payload["workspace"] = f.workspace
	payload["durationMs"] = time.Since(f.started).Milliseconds()
	if outcome.message != "" {
		payload["error"] = outcome.message
	}
	publishRunModelUsage(f.ctx, payload)
	a.emit(outcome.event(), payload)
}

// releaseRun drops live registrations after finishRun has stopped input admission.
func (a *App) releaseRun(runID string) {
	a.mu.Lock()
	delete(a.runs, runID)
	delete(a.runSessions, runID)
	delete(a.runInputs, runID)
	a.mu.Unlock()
}

type runInput struct {
	Text        string
	Attachments []AttachmentInput
}

// InjectRunMessage queues text and attachments into a live run. The model sees
// them at the next agent step, after the current tool batch finishes. It returns
// an error when the run no longer exists or the queue is full.
func (a *App) InjectRunMessage(runID string, text string, attachments ...AttachmentInput) error {
	text = strings.TrimSpace(text)
	if text == "" && len(attachments) == 0 {
		return errors.New("message is required")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	ch := a.runInputs[runID]
	if ch == nil {
		return errors.New("run not found or already finished")
	}
	select {
	case ch <- runInput{Text: text, Attachments: append([]AttachmentInput(nil), attachments...)}:
		return nil
	default:
		return fmt.Errorf("run message queue is full (limit %d)", runInputBufferSize)
	}
}

// drainPendingInputs non-blockingly takes every queued injected message for a
// run, in arrival order.
func (a *App) drainPendingInputs(runID string) []runInput {
	return a.drainRunInputs(runID, false)
}

func (a *App) drainRunInputs(runID string, stop bool) []runInput {
	a.mu.Lock()
	defer a.mu.Unlock()
	ch := a.runInputs[runID]
	if stop {
		delete(a.runInputs, runID)
	}
	if ch == nil {
		return nil
	}
	var out []runInput
	for {
		select {
		case text := <-ch:
			out = append(out, text)
		default:
			return out
		}
	}
}

// The final empty-queue check and closing admission share InjectRunMessage's
// lock. A racing send either enters the next step or gets a retryable conflict.
func (a *App) closeRunInputIfEmpty(runID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.runInputs[runID]) != 0 {
		return false
	}
	delete(a.runInputs, runID)
	return true
}

// appendPendingRunInputs gives queued attachments the same durable editing
// references as an ordinary send, before appending their model-facing messages.
// It returns the latest consumed user input, or nil if the queue was empty.
// On a save failure, keep all original inputs in the run's checkpoint history.
func (a *App) appendPendingRunInputs(runID, sessionID string, cfg ConfigState, messages []openai.ChatCompletionMessage) ([]openai.ChatCompletionMessage, *runInput, error) {
	inputs := a.drainPendingInputs(runID)
	if len(inputs) == 0 {
		return messages, nil, nil
	}
	var err error
	if cfg.ImageGeneration != nil && cfg.ImageGeneration.Enabled {
		req := ChatRequest{SessionID: sessionID, Messages: make([]ChatMessageInput, len(inputs))}
		for i, input := range inputs {
			req.Messages[i] = ChatMessageInput{Role: openai.ChatMessageRoleUser, Content: input.Text, Attachments: input.Attachments}
		}
		err = a.persistRunImageAttachments(&req, runID)
		if err == nil {
			for i := range inputs {
				inputs[i].Attachments = req.Messages[i].Attachments
			}
		}
	}
	for _, input := range inputs {
		messages = appendUserMessageWithAttachments(messages, input.Text, input.Attachments)
	}
	return messages, &inputs[len(inputs)-1], err
}

// ReleaseSession releases backend-only state while preserving persisted history.
func (a *App) ReleaseSession(sessionID string) error {
	return a.releaseSession(sessionID, false)
}

// DeleteSession releases backend state and removes persisted history.
func (a *App) DeleteSession(sessionID string) error {
	return a.releaseSession(sessionID, true)
}

func (a *App) releaseSession(sessionID string, deleteHistory bool) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return errors.New("session id is required")
	}
	a.mu.Lock()
	if a.activeRunForSession(sessionID) != "" {
		a.mu.Unlock()
		return errSessionRunning
	}
	// A compaction in flight is about to saveHistory: releasing the session
	// underneath it would drop the summary on the floor and could write into
	// a freshly-created session reusing the same id.
	if _, compacting := a.compactingSessions[sessionID]; compacting {
		a.mu.Unlock()
		return errSessionCompacting
	}
	delete(a.histories, sessionID)
	delete(a.liveCommandContext, sessionID)
	delete(a.historyCacheStates, sessionID)
	delete(a.frozenPrefixStats, sessionID)
	delete(a.plans, sessionID)
	delete(a.planRevisions, sessionID)
	delete(a.liveBreakdown, sessionID)
	delete(a.sessionWorkspaceMaps, sessionID)
	delete(a.sessionSystemPrompts, sessionID)
	delete(a.sessionContextSettings, sessionID)
	delete(a.sessionSkills, sessionID)
	delete(a.sessionToolsets, sessionID)
	delete(a.sessionWorkspaces, sessionID)
	delete(a.sessionExtraRoots, sessionID)
	delete(a.sessionModelConfigs, sessionID)
	delete(a.sessionRunOutcomes, sessionID)
	delete(a.contextAnchors, sessionID)
	delete(a.compactFailures, sessionID)
	delete(a.contextLocks, sessionID)
	a.mu.Unlock()

	// Provider reasoning artifacts (thinking signatures, encrypted reasoning)
	// belong to turns that no longer exist once the session is released.
	a.reasoningStash.clearSession(sessionID)

	a.subRunsMu.Lock()
	for id, run := range a.subRuns {
		if run != nil && run.SessionID == sessionID && run.Status != "running" {
			delete(a.subRuns, id)
		}
	}
	a.subRunsMu.Unlock()

	if deleteHistory {
		if err := a.deleteSessionRecords(sessionID); err != nil {
			return err
		}
		// Generated images and persisted reference-image copies live in a
		// per-session directory; deleting only the snapshots would leave them
		// unreachable on disk forever.
		imageDir := filepath.Join(a.imagesDir(), imageSessionKey(sessionID))
		if err := removeAllWithinBase(a.imagesDir(), imageDir); err != nil {
			return err
		}
	}
	return nil
}

// sessionModelConfig is the frozen set of model-facing connection fields a
// session's runs actually used, captured at StartChat. Each Tab keeps its own
// model snapshot in memory and only ships it with a StartChat request (the
// persisted config stores just models[] + the last-used identity), so
// session-level LLM calls outside a run (manual compaction) must replay these
// fields instead of re-deriving them from the persisted config.
type sessionModelConfig struct {
	authType       string
	oauthAccountID string
	providerName   string
	apiFormat      string
	baseURL        string
	apiKey         string
	apiKeys        []string
	model          string
	maxTokens      int
	contextWindow  int
	customHeaders  map[string]string
	tokenParam     string
	reasoningTag   string
	visionCapable  *bool
}

// sessionModelConfigFrom snapshots the model-facing fields of cfg. Values are
// already normalized by StartChat (effectiveConfig + normalizeAPIFormat).
func sessionModelConfigFrom(cfg ConfigState) sessionModelConfig {
	return sessionModelConfig{
		authType:       cfg.AuthType,
		oauthAccountID: cfg.OAuthAccountID,
		providerName:   cfg.ProviderName,
		apiFormat:      cfg.APIFormat,
		baseURL:        cfg.BaseURL,
		apiKey:         cfg.APIKey,
		apiKeys:        cloneStringSlice(cfg.APIKeys),
		model:          cfg.Model,
		maxTokens:      cfg.MaxTokens,
		contextWindow:  cfg.ContextWindow,
		customHeaders:  normalizeCustomHeaders(cfg.CustomHeaders),
		tokenParam:     cfg.TokenParam,
		reasoningTag:   cfg.ReasoningTag,
		visionCapable:  cfg.VisionCapable,
	}
}

// apply overlays the frozen session fields onto base (the current persisted
// config, which carries the up-to-date workspace, compaction settings, proxy
// and token-accounting context). Empty model in the record keeps base's
// fields: sessions that predate the record (or tests) fall back gracefully.
func (m sessionModelConfig) apply(base ConfigState) ConfigState {
	if m.model == "" {
		return base
	}
	out := base
	out.AuthType = m.authType
	out.OAuthAccountID = m.oauthAccountID
	out.ProviderName = m.providerName
	out.APIFormat = m.apiFormat
	out.BaseURL = m.baseURL
	out.APIKey = m.apiKey
	out.APIKeys = cloneStringSlice(m.apiKeys)
	out.Model = m.model
	out.MaxTokens = m.maxTokens
	out.ContextWindow = m.contextWindow
	out.CustomHeaders = m.customHeaders
	out.TokenParam = m.tokenParam
	out.ReasoningTag = m.reasoningTag
	out.VisionCapable = m.visionCapable
	return out
}

// sessionModelConfigFor returns the frozen model fields recorded by the
// session's StartChat calls. Lazy-nil guard on the map read is not needed
// (nil map reads are safe), but callers write only through StartChat which
// lazily initializes under a.mu.
func (a *App) sessionModelConfigFor(sessionID string) sessionModelConfig {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return sessionModelConfig{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessionModelConfigs[sessionID]
}

// isCrossModelSwitch reports whether prev and curr represent different models,
// providers, or protocols such that cross-model reasoning replay must be dropped.
func isCrossModelSwitch(prev sessionModelConfig, curr ConfigState) bool {
	if prev.model == "" || curr.Model == "" {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(prev.model), strings.TrimSpace(curr.Model)) {
		return true
	}
	if normalizeAPIFormat(prev.apiFormat) != normalizeAPIFormat(curr.APIFormat) {
		return true
	}
	if prev.providerName != "" && curr.ProviderName != "" && !strings.EqualFold(strings.TrimSpace(prev.providerName), strings.TrimSpace(curr.ProviderName)) {
		return true
	}
	if prev.baseURL != "" && curr.BaseURL != "" && strings.TrimSpace(prev.baseURL) != strings.TrimSpace(curr.BaseURL) {
		return true
	}
	return false
}

// stripSessionReasoning strips reasoning content and signatures from in-memory history
// and the protocol replay stash when a model switch occurs.
func (a *App) stripSessionReasoning(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	a.mu.Lock()
	hist, ok := a.histories[sessionID]
	var cloned []openai.ChatCompletionMessage
	if ok && len(hist) > 0 {
		a.histories[sessionID] = stripReasoningContent(hist)
		a.historyCacheStateLocked(sessionID).revision++
		cloned = cloneChatMessages(a.histories[sessionID])
	}
	delete(a.contextAnchors, sessionID)
	a.mu.Unlock()

	if a.reasoningStash != nil {
		a.reasoningStash.clearReasoningScope(openAIResponsesPromptCacheKey(sessionID))
	}

	if len(cloned) > 0 {
		bd := computeLiveBreakdown(cloned)
		a.finalizeSessionBreakdown(sessionID, &bd, cloned)
		a.mu.Lock()
		a.liveBreakdown[sessionID] = bd
		a.mu.Unlock()
	}
}

func (a *App) runChat(ctx context.Context, runID string, req ChatRequest, cfg ConfigState) {
	ctx = withUsageIdentity(ctx, req.SessionID, runID)
	// One redial attempt per turn for MCP servers whose connection was lost.
	// It is non-blocking and coalesced per server, so a run never waits on a
	// dial, and a tool call that already failed is never re-sent on its behalf.
	a.RetryFailedMcpServers()
	a.mu.Lock()
	_, sessionStarted := a.sessionContextSettings[req.SessionID]
	a.mu.Unlock()
	cfg = a.contextSettingsForSession(req.SessionID, cfg, true)
	ctx, closeBlackboard := newRunBlackboard(ctx)
	ctx = withModelRunUsage(ctx)
	ctx, finishPerf := beginPerfRun(ctx, runID)
	defer finishPerf()
	sessionID := req.SessionID
	cfg.responsesPromptCacheKey = openAIResponsesPromptCacheKey(sessionID)
	// end records how this run finished (see runOutcome). Interrupted runs
	// (ESC/cancel, provider errors, stop reasons, step limits) fall through to
	// the same checkpoint save, so work completed before the interruption
	// survives into the next request.
	var messages []openai.ChatCompletionMessage
	end := runOutcome{kind: "error"}
	startTime := time.Now()
	// End-of-run plan check: planUnreportedWork is set by a batch that did work
	// (a file mutation or a command) while the plan did not move, and cleared by
	// any batch that moved the plan. planChecked keeps the check to one extra
	// round per run, so a model that declines to report is never asked twice.
	planUnreportedWork := false
	planChecked := false
	// The check asks one question, so it rides exactly one request and never
	// enters messages: appended there it would be saved with the history and
	// resent for the rest of the session's life — one fixed-size user message
	// per run that did work, i.e. a few thousand dead tokens after a few dozen
	// runs. messages therefore stays strictly monotonic, and the check still
	// reaches the model (see requestMessages below).
	var planCheckRequest *openai.ChatCompletionMessage
	finish := runFinish{
		ctx: ctx, runID: runID, sessionID: sessionID, workspace: cfg.Workspace,
		started: startTime, syncIndex: req.syncSessionIndex,
	}
	defer func() {
		closeBlackboard() // The synchronous tool/child execution barrier has drained.
		// Every end-of-run step lives in finishRun: nothing else may run after
		// it, so an interrupted run cannot leave the session half-written.
		a.finishRun(finish, messages, end)
	}()
	// Panic 兜底：runChat 在独立 goroutine 里运行，逃逸的 panic 会直接击穿
	// 整个桌面进程。这里把它转换成常规 run:error 结束路径。注册在上面的清理
	// defer 之后（LIFO 先执行），panic 在进入清理前就被拦下，部分历史检查点
	// 照常落盘、run 注册照常释放。
	defer func() {
		if r := recover(); r != nil {
			a.logAppError("runChat panicked", "runId", runID, "panic", fmt.Sprintf("%v", r), "stack", string(debug.Stack()))
			end = runOutcome{kind: "error", message: fmt.Sprintf("agent 内部错误: %v", r)}
		}
	}()

	var handoff string
	handoff, finish.handoffPath = a.beginWorkspaceHandoff(req, cfg, runID, !sessionStarted)
	handoffEstimate := estimateTokensFromText(handoff)
	if len(req.Messages) == 0 {
		finish.handoffQuestion = req.Message
	}
	appendPendingInputs := func() (bool, error) {
		next, latest, err := a.appendPendingRunInputs(runID, sessionID, cfg, messages)
		messages = next
		if latest != nil {
			finish.handoffQuestion = latest.Text
		}
		return latest != nil, err
	}
	a.emit("run:start", map[string]any{"runId": runID, "sessionId": sessionID})

	if cfg.ImageGeneration != nil && cfg.ImageGeneration.Enabled {
		if err := a.persistRunImageAttachments(&req, runID); err != nil {
			end = runOutcome{kind: "error", message: err.Error()}
			return
		}
	}
	messages = a.buildMessages(req, cfg, a.listCachedSkillsForConfig(cfg))
	a.beginHistoryTask(sessionID, messages)
	if err := a.waitForSessionMcp(ctx, runID, sessionID); err != nil {
		kind := "error"
		if ctx.Err() != nil {
			kind = "cancelled"
		}
		end = runOutcome{kind: kind, message: err.Error()}
		return
	}
	// Keep the tool list stable until successful compaction rebuilds the prefix.
	// Recount the exact list together with its execution availability then.
	tools := a.buildToolsForSession(sessionID, cfg)
	ctx = withBuiltinToolAvailability(ctx, tools)
	toolEventMeta := func(name string) map[string]any { return a.toolEventMeta(ctx, name) }
	toolSchemaTokens := estimateToolSchemaTokens(tools)
	breakdownAcc := newLiveBreakdownAccumulator(messages)

	a.syncCommandContext(sessionID, messages)
	handoffAvailable := func() bool {
		_, err := os.Stat(a.sessionHandoffPath(sessionID))
		return err == nil
	}
	syncBreakdown := func(msgs []openai.ChatCompletionMessage, resetAcc bool) ContextBreakdown {
		if resetAcc {
			a.syncCommandContext(sessionID, msgs)
			breakdownAcc.reset(msgs)
			if handoff != "" && !handoffAvailable() {
				handoff = ""
			}
		}
		b := breakdownAcc.update(msgs)
		b.ToolSchemas = toolSchemaTokens
		b.SystemPrompt, _, _ = a.sessionPrefixBreakdown(sessionID, cfg, nil)
		b.hasRequestContext = true
		if handoff != "" && automaticContextFits(ctx, msgs, len(handoff)) {
			b.WorkspaceHandoff = handoffEstimate
		}
		a.finalizeSessionBreakdown(sessionID, &b, msgs)
		a.mu.Lock()
		previous := a.liveBreakdown[sessionID]
		a.liveBreakdown[sessionID] = b
		a.mu.Unlock()
		if previous.WorkspaceHandoff != b.WorkspaceHandoff {
			a.emit("run:context", map[string]any{"runId": runID, "sessionId": sessionID})
		}
		return b
	}

	for step := 0; step < maxAgentSteps; step++ {
		sanitizedThisStep := false
		overflowCompacted := false
		select {
		case <-ctx.Done():
			// 记录用户主动取消标记，让下一轮模型能区分"用户中断"与
			// provider 报错等其他原因导致的未完成回合。
			messages = append(messages, cancelledTurnMarker())
			end = runOutcome{kind: "cancelled", message: "已取消"}
			return
		default:
		} // Inject user messages queued while this run was working: they wait
		// for the current tool batch to complete and enter the context here,
		// right before the next model request, so the model sees them in the
		// following turn. They are persisted with the rest of the history.
		injected, inputErr := appendPendingInputs()
		if inputErr != nil {
			end = runOutcome{kind: "error", message: inputErr.Error()}
			return
		}
		if injected {
			// Frontend boundary: the queued message has now entered the model
			// context. The UI may close out the previous assistant message so
			// the next response starts on a fresh one.
			a.emit("run:inject", map[string]any{"runId": runID, "sessionId": sessionID})
		}
		messages = a.ensureMcpCatalog(ctx, cfg, messages)
		// Update live breakdown for context display (includes all tool calls/results)
		bd := syncBreakdown(messages, false)

		// Auto-compact: when context usage exceeds the selected ratio or absolute
		// token threshold, compact history. Threshold uses only usedTokens
		// (not usedTokens + maxTokens) so it reflects actual context state
		// instead of pre-reserving a fixed reply budget. The threshold is
		// configurable via Settings → General (default ratio, 60%); legacy config
		// without the field migrates to the default through mergeConfig.
		compactThreshold := compactThresholdLimit(cfg)
		if bd.Total > compactThreshold {
			// compactRunHistory selects the configured threshold strategy. A local
			// rewrite is accepted only when its estimate drops below half;
			// otherwise it falls back to a full summary before sending the request.
			if newMessages, payload, compactErr := a.compactRunHistory(ctx, cfg, sessionID, compactReasonThreshold, req, messages, bd.Total); compactErr == nil {
				tools = a.buildToolsForSession(sessionID, cfg)
				ctx = withBuiltinToolAvailability(ctx, tools)
				toolSchemaTokens = estimateToolSchemaTokens(tools)
				messages = a.ensureMcpCatalog(ctx, cfg, newMessages)
				bd = syncBreakdown(messages, true)
				a.emit("run:compacted", payload)
			} else if !isCompactSkip(compactErr) {
				failure := map[string]any{"sessionId": sessionID, "error": compactErr.Error()}
				if a.compactFailureCount(sessionID) >= maxConsecutiveCompactFailures {
					// 熔断已生效：阈值档从下一次判断起不再尝试（见 compactRunHistory），
					// 用户不自己动手的话上下文只会继续涨。
					failure["error"] = fmt.Sprintf("%v；连续 %d 次自动压缩失败，已暂停自动压缩，请手动 /compact、删除部分历史或改用窗口更大的模型", compactErr, maxConsecutiveCompactFailures)
				}
				a.emit("run:compacted", failure)
			}
		}

		messages = appendRunStatus(messages, step, bd.Total, cfg, 0, 0)
		requestMessages := messages
		requestTrigger := "agent_step"
		if planChecked {
			requestTrigger = "plan_check_followup"
		}
		if planCheckRequest != nil {
			requestTrigger = "plan_check"
			// Tail-appended on a copy: the host question is for this one request
			// only, so the persisted history never carries it.
			requestMessages = append(append(make([]openai.ChatCompletionMessage, 0, len(messages)+1), messages...), *planCheckRequest)
			planCheckRequest = nil
		}

		toolCalls := []openai.ToolCall{}
		var modelResp *modelStreamResult
		var toolProgress *toolCallProgressTracker
		var toolBatchID string
		var err error
		// 一步内的适配器重试、换 key、上下文恢复和整轮重试共用预算。
		maxTurnRetries := effectiveLLMRetries(cfg)
		retryCtx := withModelRetryBudget(ctx, cfg)
		retryCtx = context.WithValue(retryCtx, modelRetryRecoveryKey{}, func() bool {
			_, changed := repairRequestMessages(messages)
			return changed
		})
		for {
			toolCalls = []openai.ToolCall{}
			toolBatchID = fmt.Sprintf("%d", step)
			emittedEvents := false
			streamDeltas := newRunStreamDeltaEmitter(runID, sessionID, a.emitMap())
			// Only the headless network API consumes reasoning text. Desktop
			// keeps its existing length-only events and avoids buffering it.
			_, streamDeltas.includeReasoning = a.events.(*networkEventSink)
			toolProgress = newToolCallProgressTracker()
			// 前缀冻结核：发之前与同一泳道上一次的指纹对一次，任何"改掉了已经发出去的
			// 那段"都会留下一条可定位的记录（见 biz_context_lock.go）。只记录，不改请求
			// 内容、也不拦请求。
			//
			// 量的是 messages 而不是 requestMessages：计划催报那条宿主消息只活一次请求，
			// 计入基线会让下一轮（历史照常增长、催报已消失）在重叠段上撞出一次假漂移。
			// 指纹的职责是盯住"持久化的那段被谁改了"，一次性消息按定义不在其列。
			a.noteRequestPrefix(sessionID, contextLockLaneChat, cfg, messages, tools)
			wireCtx, wireMessages := retryCtx, requestMessages
			if bd.WorkspaceHandoff > 0 {
				// Source deletion can remove the captured handoff between requests.
				if handoffAvailable() {
					wireCtx, wireMessages = withWorkspaceHandoff(retryCtx, requestMessages, handoff)
				} else {
					handoff = ""
					bd = syncBreakdown(messages, false)
				}
			}
			modelResp, err = a.streamModelResponse(perfReason(wireCtx, requestTrigger), cfg, cfg.Model, wireMessages, tools, func(event modelStreamEvent) {
				if event.ContentDelta != "" || event.ReasoningDelta != "" {
					emittedEvents = true
					streamDeltas.add(event.ContentDelta, event.ReasoningDelta)
				}
				if event.Retry != nil {
					streamDeltas.flush()
					a.emit("run:retry", map[string]any{
						"runId": runID, "sessionId": sessionID,
						"attempt":     event.Retry.Attempt,
						"maxAttempts": event.Retry.MaxAttempts,
						"error":       event.Retry.Error,
						"httpStatus":  event.Retry.HTTPStatus,
						"waitMs":      event.Retry.WaitMS,
						"keyIndex":    event.Retry.KeyIndex,
						"totalKeys":   event.Retry.TotalKeys,
					})
				}
				if event.Image != nil && event.Image.DataURL != "" {
					emittedEvents = true
					streamDeltas.flush()
					a.emitStreamImage(runID, sessionID, cfg.Model, event.Image)
				}
				if event.ToolCalls != nil {
					emittedEvents = true
					streamDeltas.flush()
					toolCalls = cloneToolCalls(event.ToolCalls)
					for _, toolEvent := range toolProgress.events(runID, sessionID, toolBatchID, toolCalls, toolEventMeta) {
						a.emit(toolEvent.Name, toolEvent.Payload)
					}
				}
			})
			streamDeltas.flush()
			// Provider-declared terminal failures (for example finish_reason=length)
			// are reported below with their usage intact. Only a nominally valid
			// response with no visible output enters the transient retry path.
			if err == nil && modelResponseStopError(cfg, modelResp) == nil {
				err = emptyModelResponseError(modelResp)
			}
			if err == nil {
				break
			}
			if errors.Is(err, context.Canceled) {
				messages = append(messages, cancelledTurnMarker())
				end = runOutcome{kind: "cancelled", message: "已取消"}
				return
			}
			if hasModelRetry(retryCtx) && isProvider400Error(err) && !sanitizedThisStep {
				sanitizedThisStep = true
				if isAnthropicSignatureRejectionError(err) {
					takeModelRetry(retryCtx)
					retryCtx = context.WithValue(retryCtx, modelRetryRecoveryKey{}, nil)
					requestTrigger = "signature_recovery"
					a.reasoningStash.clearReasoningScope(reasoningReplayScope(cfg))
					messages = stripReasoningContent(messages)
					requestMessages = messages
					bd = syncBreakdown(messages, true)
					a.emit("run:retry", map[string]any{"runId": runID, "sessionId": sessionID, "attempt": 1, "maxAttempts": 1, "httpStatus": retryHTTPStatus(err), "reason": "reasoning signature cleared after provider 400"})
					continue
				}
				// 修复只清洗历史：开头的系统段是这份请求自己的（见
				// sanitizeRequestMessages），丢了它整轮就没有任何规则可依。
				repaired, changed := repairRequestMessages(messages)
				if changed {
					takeModelRetry(retryCtx)
					retryCtx = context.WithValue(retryCtx, modelRetryRecoveryKey{}, nil)
					requestTrigger = "history_recovery"
					messages = repaired
					requestMessages = messages
					bd = syncBreakdown(messages, true)
					a.emit("run:retry", map[string]any{"runId": runID, "sessionId": sessionID, "attempt": 1, "maxAttempts": 1, "httpStatus": retryHTTPStatus(err), "reason": "context sanitized after provider 400"})
					continue
				}
			}
			// 上下文超窗是确定性失败：同一份历史再发多少次都是同一个 400
			// (shouldRetryLLMError 对 llmErrorKindContextTooLong 返回 false)。
			// 这里忽略阈值强制压缩一次再发(pi 的 overflow recovery:
			// reason="overflow" + willRetry)，压缩后请求不再超窗、run 得以继续。
			// 压缩本身也失败时(压缩请求用同一份历史、同一个模型，超窗时它同样会
			// 失败)把两条原因一起报出来，用户才知道只能删历史自救。
			if hasModelRetry(retryCtx) && shouldRecoverContextOverflow(err, emittedEvents, overflowCompacted) {
				takeModelRetry(retryCtx)
				overflowCompacted = true
				requestTrigger = "overflow_recovery"
				newMessages, payload, compactErr := a.compactRunHistory(ctx, cfg, sessionID, compactReasonOverflow, req, messages, bd.Total)
				if compactErr != nil {
					end = runOutcome{kind: "error", message: fmt.Sprintf("%v；上下文超出模型窗口且压缩失败(%v)，请删除部分历史或改用窗口更大的模型后重试", err, compactErr)}
					return
				}
				tools = a.buildToolsForSession(sessionID, cfg)
				ctx = withBuiltinToolAvailability(ctx, tools)
				retryCtx = context.WithValue(ctx, modelRetryBudgetKey{}, retryCtx.Value(modelRetryBudgetKey{}))
				retryCtx = context.WithValue(retryCtx, modelRetryRecoveryKey{}, nil)
				toolSchemaTokens = estimateToolSchemaTokens(tools)
				messages = a.ensureMcpCatalog(ctx, cfg, newMessages)
				bd = syncBreakdown(messages, true)
				messages = appendRunStatus(messages, step, bd.Total, cfg, 0, 0)
				requestMessages = messages
				a.emit("run:compacted", payload)
				continue
			}
			// 轮次重试接管流中断或空响应，继续消耗同一份预算。
			if !hasModelRetry(retryCtx) || !retryModelTurn(err, emittedEvents) {
				// 上游模型服务的报错带来源标记，界面据此提示"这是服务方返回的错误"，
				// 与 Ally 自身的报错区分开(见 upstreamError)。
				end = runOutcome{kind: "error", message: err.Error()}
				if isUpstreamError(err) {
					end.extra = map[string]any{"errorSource": upstreamErrorSource}
				}
				return
			}
			retryNum, _, _ := takeModelRetry(retryCtx)
			wait := llmRetryDelayForError(retryNum, err)
			notePerfRetry(ctx, err, wait)
			requestTrigger = "turn_retry"
			a.emit("run:retry", map[string]any{
				"runId": runID, "sessionId": sessionID, "attempt": retryNum,
				"maxAttempts": maxTurnRetries, "error": err.Error(), "httpStatus": retryHTTPStatus(err), "waitMs": wait,
				"reason": "stream_interrupted", "discardCurrentResponse": true,
			})
			if waitErr := a.waitLLMRetry(ctx, wait); waitErr != nil {
				messages = append(messages, cancelledTurnMarker())
				end = runOutcome{kind: "cancelled", message: "已取消"}
				return
			}
		}

		content := modelResp.Content
		reasoning := modelResp.Reasoning
		// Keep the provider-facing history valid even when a streamed tool call
		// ended mid-JSON: truncated arguments are rewritten to the explicit
		// truncation marker for both replay and execution.
		var toolExecutionArgs []string
		toolCalls, toolExecutionArgs = prepareToolCallsForExecution(modelResp.ToolCalls)
		if len(toolCalls) > 0 && toolProgress != nil {
			for _, toolEvent := range toolProgress.forceEvents(runID, sessionID, toolBatchID, toolCalls, toolEventMeta) {
				a.emit(toolEvent.Name, toolEvent.Payload)
			}
		}
		fallbackOutput := 0
		if modelResp.Usage == nil || modelResp.Usage.CompletionTokens <= 0 {
			fallbackOutput = estimateCompletionTokens(content, reasoning, toolCalls)
		}
		// One entry point for both accounting sinks: the footer running total and the
		// token dashboard consume this same event (see recordLLMUsage).
		a.recordLLMUsageContext(ctx, cfg.Model, cfg.Workspace, modelResp.Usage, fallbackOutput)
		if stopErr := modelResponseStopError(cfg, modelResp); stopErr != nil {
			if content != "" || reasoning != "" {
				messages = append(messages, openai.ChatCompletionMessage{
					Role:             openai.ChatMessageRoleAssistant,
					Content:          content,
					ReasoningContent: reasoning,
				})
				a.recordContextAnchor(sessionID, messages, modelResp.Usage)
			}
			end = runOutcome{kind: "error", message: stopErr.Error(), extra: map[string]any{"stopReason": modelResp.StopReason}}
			return
		}
		if len(toolCalls) == 0 {
			if content != "" {
				messages = append(messages, openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, Content: content, ReasoningContent: reasoning})
				a.recordContextAnchor(sessionID, messages, modelResp.Usage)
			}
			// The model stopped calling tools, but the user may have just
			// injected a message: take the queue once more and continue for
			// another step so the model actually sees it, instead of ending
			// the run with the injection still queued.
			injected, inputErr := appendPendingInputs()
			if inputErr != nil {
				end = runOutcome{kind: "error", message: inputErr.Error()}
				return
			}
			if injected {
				a.emit("run:inject", map[string]any{"runId": runID, "sessionId": sessionID})
				continue
			}
			// The run did work the plan never moved for: one host message, once
			// per run, asks the model to report where the work actually got to.
			// The model is the only party that knows which steps it passed, so
			// nothing is inferred and the plan is never rewritten here.
			if !planChecked && planUnreportedWork {
				if marker, ok := a.planCheckMarker(sessionID); ok {
					planChecked = true
					planCheckRequest = &marker
					continue
				}
			}
			// finishRun saves this history, then emits run:done.
			if !a.closeRunInputIfEmpty(runID) {
				continue
			}
			finish.handoffReply = content
			end = runOutcome{kind: "done"}
			return
		}

		mintMissingToolCallIDs(runID, toolCalls)
		for _, event := range toolProgress.forceEvents(runID, sessionID, toolBatchID, toolCalls, toolEventMeta) {
			a.emit(event.Name, event.Payload)
		}
		messages = append(messages, openai.ChatCompletionMessage{
			Role:             openai.ChatMessageRoleAssistant,
			Content:          content,
			ReasoningContent: reasoning,
			ToolCalls:        toolCalls,
		})
		a.recordContextAnchor(sessionID, messages, modelResp.Usage)

		// Stage scheduling is shared with sub-agents; results stay in call order.
		type toolOutcome struct {
			index     int
			callID    string
			name      string
			result    toolResult
			json      string
			modelJSON string
			duration  int64
		}

		// The plan revision before the batch runs: a batch that moved the plan is
		// current again by definition, which is what clears the flag below.
		batchPlanRevision := a.planRevisionFor(sessionID)
		totalCalls := len(toolCalls)
		outcomes := make([]toolOutcome, totalCalls)
		// Tools run against the session's live extra roots: cfg is a start-of-run
		// snapshot, so a directory the user added (or removed) while the run was
		// paused would otherwise be judged against the old list and only take
		// effect in the next run.
		toolCfg := a.cfgWithLiveExtraRoots(sessionID, cfg)
		toolConflicts := detectToolBatchConflicts(toolCfg, toolCalls, toolPurposeFields(ctx))
		blackboardNames, toolConflicts := a.reserveBlackboardDelegates(ctx, toolCfg, toolCalls, toolConflicts)

		// emitOutcome pushes a single tool's result/error to the frontend as
		// soon as that tool finishes, instead of waiting for the whole batch.
		// The Wails emit chain is concurrency-safe (notifyLock + windowthread
		// serialization) and the frontend locates cards by
		// runId:toolBatchId:toolCallIndex, so out-of-order emits land
		// correctly. messages append stays ordered below.
		emitOutcome := func(o toolOutcome) {
			if o.result.OK {
				a.emit("tool:result", mergeToolEventMeta(map[string]any{"runId": runID, "sessionId": sessionID, "toolBatchId": toolBatchID, "toolCallIndex": o.index, "toolCallId": o.callID, "name": o.name, "result": o.json, "durationMs": o.duration}, mcpExecEventMeta(o.name, toolCalls[o.index].Function.Arguments)))
			} else {
				a.emit("tool:error", mergeToolEventMeta(map[string]any{"runId": runID, "sessionId": sessionID, "toolBatchId": toolBatchID, "toolCallIndex": o.index, "toolCallId": o.callID, "name": o.name, "error": o.result.Error, "errorCode": o.result.ErrorCode, "durationMs": o.duration}, mcpExecEventMeta(o.name, toolCalls[o.index].Function.Arguments)))
			}
		}

		executeCall := func(callCtx context.Context, idx int, c openai.ToolCall) toolResult {
			executionArgs := c.Function.Arguments
			if idx < len(toolExecutionArgs) && toolExecutionArgs[idx] != "" {
				executionArgs = toolExecutionArgs[idx]
			}
			toolCtx := context.WithValue(callCtx, toolExecutionMetaContextKey{}, toolExecutionMeta{
				runID: runID, sessionID: sessionID, toolBatchID: toolBatchID,
				toolCallIndex: idx, toolCallID: c.ID, toolName: c.Function.Name, toolArgs: c.Function.Arguments,
			})
			toolCtx = withBlackboardReservation(toolCtx, blackboardNames[idx])
			return a.executeTool(toolCtx, toolCfg, sessionID, c.Function.Name, []byte(executionArgs))
		}
		publishCall := func(idx int, c openai.ToolCall, r toolResult, duration int64) {
			releaseBlackboardReservation(ctx, blackboardNames[idx])
			rj, _ := json.Marshal(r)
			fullJSON := string(rj)
			o := toolOutcome{index: idx, callID: c.ID, name: c.Function.Name, result: r, json: fullJSON, modelJSON: compactToolResultForModel(c.Function.Name, r, fullJSON), duration: duration}
			if c.Function.Name == "command" || c.Function.Name == "Bash" {
				a.rememberCommandContext(sessionID, c.ID, o.modelJSON)
			}
			outcomes[idx] = o
			emitOutcome(o)
		}
		a.executeStagedToolBatch(ctx, toolCfg, toolCalls, toolConflicts, executeCall, publishCall, a.executeLocalEditToolBatch)

		// Did this batch do work the plan does not reflect? A batch that moved the
		// plan answers that itself; only work done without a plan write leaves
		// something for the end-of-run check to ask about.
		if a.planRevisionFor(sessionID) != batchPlanRevision {
			planUnreportedWork = false
		} else {
			for _, o := range outcomes {
				if o.result.OK && toolDidPlanWork(o.name) {
					planUnreportedWork = true
					break
				}
			}
		}

		// Append tool results to the model message history in tool-call
		// order. Emitting already happened per-tool as each finished.
		// Read-image injection messages now persist for the whole session
		// (memory only; the disk copy flattens them in saveHistory), so the
		// model keeps seeing images it read and the prefix stays stable.
		for _, o := range outcomes {
			messages = append(messages, openai.ChatCompletionMessage{
				Role:       openai.ChatMessageRoleTool,
				ToolCallID: o.callID,
				Content:    o.modelJSON,
			})
			call := toolCalls[o.index]
			meta := toolHistoryMetadataFor(call, toolPurposeFields(ctx)[normalizeToolName(call.Function.Name)], o.result, o.modelJSON)
			a.reasoningStash.recordToolStatus(reasoningReplayScope(cfg), messages[len(messages)-1], o.result, meta)
		}
		// Inject image files read by this tool batch into multimodal model
		// context (read of a .png/.jpg/... returns a base64 DataURL). The
		// user message sits right after the tool results, which keeps the
		// Anthropic tool-result/user pairing valid and gives all adapters a
		// user turn to attach the images to.
		var readImages []readImageCandidate
		for _, o := range outcomes {
			readImages = append(readImages, collectReadImages(o.name, &o.result)...)
		}
		if imgMsg := readImageInjectionMessage(readImages); imgMsg != nil {
			messages = append(messages, *imgMsg)
		}

		// A successful sole `suggest` call ends the run: its chips render
		// under the last assistant message, so issuing another model step
		// would only invite trailing content after them. Failed or
		// batch-conflicted suggest calls keep the loop running so the
		// model can recover from the error. The end-of-run plan check is
		// deliberately absent for the same reason: its round would land
		// after the chips.
		if len(outcomes) == 1 && outcomes[0].name == "suggest" && outcomes[0].result.OK {
			injected, inputErr := appendPendingInputs()
			if inputErr != nil {
				end = runOutcome{kind: "error", message: inputErr.Error()}
				return
			}
			if injected {
				a.emit("run:inject", map[string]any{"runId": runID, "sessionId": sessionID})
				continue
			}
			// finishRun saves this history, then emits run:done.
			if !a.closeRunInputIfEmpty(runID) {
				continue
			}
			finish.handoffReply = content
			end = runOutcome{kind: "done"}
			return
		}
	}
	end = runOutcome{kind: "error", message: "达到最大 agent 步数，已停止"}
	return
}

// Static tool schemas live in internal/tools/shared. These wrappers keep the
// orchestration and existing package-level tests independent from that layout.
func chatTools() []openai.Tool {
	return toolshared.Builtins()
}
func rawFunctionTool(name, description string, parameters map[string]any) openai.Tool {
	return toolshared.RawFunction(name, description, parameters)
}
func normalizeToolName(name string) string { return toolshared.NormalizeName(name) }

// withFileOpsLock runs fn while holding the file-operation mutex, the single
// serialization point for every workspace write (model tools, UI bindings).
// The unlock is deferred instead of written by hand after the call:
// executeTool converts a handler panic into a tool error, so a hand-written
// Unlock is skipped on exactly that path — the mutex would then stay locked
// forever and every later write, editor save, and UI binding would queue behind
// it until the process restarts.
func (a *App) withFileOpsLock(fn func()) {
	a.fileOpsMu.Lock()
	defer a.fileOpsMu.Unlock()
	fn()
}

func (a *App) executeTool(ctx context.Context, cfg ConfigState, sessionID, name string, args []byte) (result toolResult) {
	// Recheck when each call actually starts, including calls queued behind
	// an ask or another stage of the same batch. Batch config can be stale.
	cfg = a.cfgWithLiveExtraRoots(sessionID, cfg)
	// Tool handlers resolve workspace-relative paths and SSH authorization
	// against this call's workspace. Scheduled tasks have no session meta, so
	// the context is the only place that carries it.
	ctx = withToolWorkspace(ctx, cfg.Workspace)
	finishPerfTool := startPerfTool(ctx, name, args)
	defer finishPerfTool()
	// Registered before the panic guard so it runs after it: a panic becomes a
	// normal error result, and this record then carries it like any other failure.
	defer func() {
		if !result.OK {
			a.logToolFailure(sessionID, name, args, result)
		}
	}()
	// Tool execution digests model-controlled JSON and is the single choke
	// point for the main loop, sub-agents, and scheduled tasks. A panic in
	// any handler would otherwise crash the whole desktop app — and in the
	// tool worker it would otherwise crash the process and leave the
	// deferred checkpoint save with dangling tool_calls. Convert panics into
	// a normal tool error so the agent loop keeps running.
	defer func() {
		if r := recover(); r != nil {
			a.logAppError("executeTool panicked", "tool", name, "panic", fmt.Sprintf("%v", r), "stack", string(debug.Stack()))
			result = toolErrorResult(codedToolError("E_TOOL_PANIC", fmt.Errorf("tool %s crashed internally: %v", name, r)))
		}
	}()
	// decodeJSON unmarshals args into v and reports whatever the model got
	// wrong. Returns (error, warnings) where warnings are finished model-facing
	// notices: auto-repair notes when the model emitted JSON-encoded strings
	// where arrays/objects belong (e.g. {"files":"[{...}]"}), plus the argument
	// keys the tool does not declare.
	//
	// For a built-in tool the payload is then checked against its declared
	// schema (the gate below): that declaration is what the model was shown, so
	// a bad value is a model bug that must fail here, naming the field, instead
	// of reaching a handler that never promised to check it. Undeclared keys are
	// the exception: they are dropped with a warning because no handler reads
	// them.
	decodeJSON := func(v any) (error, []string) { return decodeToolArguments(name, args, v) }

	// Normalize once at the boundary: lower-case and trim surrounding
	// whitespace. There is no alias table behind it (shared.NormalizeName); MCP
	// tools (mcp__*) pass through unchanged because their sanitized names are
	// already lowercase.
	name = normalizeToolName(name)
	if toolshared.IsBuiltinTool(name) && builtinToolDisabled(ctx, cfg, name) {
		return toolErrorResult(codedToolError("E_TOOL_DISABLED", fmt.Errorf("工具 %q 已禁用，请勿再次调用该工具。", name)))
	}

	// 截断参数的 tool call 一律不执行：normalizeToolCalls 把流式截断的
	// arguments 替换成了 {"allyTruncatedArguments":true}。直接执行会让 MCP
	// 工具收到垃圾参数并报错，错误结果进历史后可能毒化会话。直接返回
	// 截断错误，让模型重新调用。
	if toolcall.IsTruncatedArguments(string(args)) {
		return toolErrorResult(codedToolError("E_TRUNCATED_ARGS",
			fmt.Errorf("tool arguments were truncated during streaming; please re-send the call with complete parameters (merge small changes, split large edits into separate calls)")))
	}

	args = prepareToolPurpose(ctx, name, args)

	var data any
	var err error
	// Lenient decode: unknown argument keys and auto-repaired argument values
	// are collected across the switch and reported once on the successful
	// result envelope instead of failing the whole call. Missing/invalid
	// required parameters still fail loudly.
	var argWarnings []string

	switch name {
	case "image_generate", "image_edit":
		var req imagegen.Request
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			data, err = a.imageWithConfig(ctx, cfg, sessionID, name, req)
		}
	case "screenshot":
		var req ScreenshotRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			data, err = a.screenshotWithConfig(ctx, cfg, req)
		}
	case "list_files":
		var req ListFilesRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			req.ModelFacing = true
			data, err = a.listFilesWithConfig(cfg, req)
		}
	case "edit":
		// The model-facing request is the flat FileTextEdits itself: exactly
		// one file per call, path/changes at the top level. Multi-file
		// changes are parallel edit calls in one model response. Truncated
		// arguments never reach this case: prepareToolCallsForExecution has
		// already rewritten them to the truncation marker, which fails above
		// with E_TRUNCATED_ARGS and the model resends the complete call.
		var req FileTextEdits
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			err = validateModelEditToolRequest([]FileTextEdits{req})
		}
		if err == nil {
			data, err = a.editFilesWithContext(ctx, cfg, []FileTextEdits{req})
			if err == nil {
				data = attachValidation(data, a.validateChangedFilesForCall(ctx, cfg, []string{req.Path}))
				a.invalidateWorkspaceMapCache(cfg)
				a.invalidateGitStatus(cfg.Workspace)
			}
		}
	case "create":
		var req CreateFileRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			a.withFileOpsLock(func() { data, err = a.createFileWithConfig(cfg, req) })
			if err == nil {
				data = attachValidation(data, a.validateChangedFilesForCall(ctx, cfg, []string{req.Path}))
				a.invalidateWorkspaceMapCache(cfg)
				a.invalidateGitStatus(cfg.Workspace)
			}
		}
	case "delete":
		var req DeletePathRequest
		err, argWarnings = decodeJSON(&req)
		var deletePaths []string
		if err == nil {
			deletePaths, err = resolveDeletePathList(req.Paths)
		}
		if err == nil {
			a.withFileOpsLock(func() { data, err = a.deletePathsWithConfig(cfg, deletePaths, req.Recursive) })
			if err == nil {
				a.invalidateWorkspaceMapCache(cfg)
				a.invalidateGitStatus(cfg.Workspace)
			}
		}
	case "command":
		var req CommandRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			data, err = a.runCommandWithConfig(ctx, cfg, req)
			if err == nil {
				a.invalidateWorkspaceMapCache(cfg)
			}
		}
	case "service":
		var req BackgroundProcessRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			switch strings.ToLower(strings.TrimSpace(req.Action)) {
			case "start":
				data, err = a.startServiceWithConfig(ctx, cfg, StartServiceRequest{
					Name:        req.Name,
					Description: req.Description,
					Command:     req.Command,
				})
			case "stop":
				if err = a.checkServiceWorkspace(cfg, req.ID); err == nil {
					data, err = a.stopService(StopServiceRequest{ID: req.ID})
				}
			case "restart":
				data, err = a.restartServiceWithConfig(ctx, cfg, req.ID)
			case "list":
				data, err = a.listServicesForTool(cfg, req.IncludeFinished)
			case "read":
				if err = a.checkServiceWorkspace(cfg, req.ID); err == nil {
					data, err = a.readServiceOutput(ServiceReadRequest{
						ID:        req.ID,
						TailBytes: req.TailBytes,
					})
				}
			default:
				err = codedToolError("E_BAD_BACKGROUND_ACTION", errors.New("action must be start, stop, restart, list, or read"))
			}
		}
	case "wait":
		var req WaitRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			data, err = waitWithContext(ctx, req)
		}
	case "ask":
		var req AskRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			data, err = a.executeAsk(ctx, sessionID, req)
		}
	case "suggest":
		var req struct {
			Items []string `json:"items"`
		}
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			items, _ := normalizeSuggestItems(req.Items)
			if len(items) == 0 {
				err = codedToolError("E_BAD_SUGGEST", errors.New("items must contain at least 1 suggestion with text"))
			} else {
				data = map[string]any{"items": items}
			}
		}
	case "scheduled_task":
		var req ScheduledTaskToolRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			data, err = a.executeScheduledTaskTool(cfg, req)
		}
	case "fetch", "http_request":
		var req HTTPRequestToolRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			normalized, repaired := normalizeJSONBodyArg(req.JSON)
			req.JSON = normalized
			if repaired {
				argWarnings = append(argWarnings, "参数 json 应为 JSON 对象，却收到了带引号的字符串，已自动修复并照常执行；后续调用请直接传 JSON 对象，不要序列化成字符串。")
			}
		}
		if err == nil {
			if name == "http_request" {
				data, err = a.httpRequestToolWithConfig(ctx, cfg, req)
			} else {
				data, err = a.fetchToolWithConfig(ctx, cfg, req)
			}
			if response, ok := data.(HTTPRequestToolResult); err == nil && ok && response.SavedPath != "" {
				a.invalidateWorkspaceMapCache(cfg)
				a.invalidateGitStatus(cfg.Workspace)
			}
		}
	case "web_fetch":
		var req WebFetchRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			data, err = a.webFetchToolWithConfig(ctx, cfg, req)
		}
	case "ssh_cluster":
		var req SSHClusterRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			data, err = a.executeSSHClusterTool(cfg.Workspace, req)
		}
	case "remote_read":
		var req RemoteReadFileRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			res, rerr := a.remoteReadFile(ctx, req)
			res.RemoteAlias = strings.TrimSpace(req.Alias)
			data, err = res, rerr
		}
	case "remote_edit":
		// Flat single-file request: target + the same path/changes as
		// local edit. Truncated arguments are rejected upstream the same way
		// as edit (E_TRUNCATED_ARGS marker), so only complete JSON lands here.
		var req RemoteEditRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			err = validateModelEditToolRequest([]FileTextEdits{req.file()})
		}
		if err == nil {
			res, rerr := a.remoteEdit(ctx, req)
			res.RemoteAlias = strings.TrimSpace(req.Alias)
			data, err = res, rerr
		}
	case "remote_create_file":
		var req RemoteCreateFileRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			res, rerr := a.remoteCreateFile(ctx, req)
			res.RemoteAlias = strings.TrimSpace(req.Alias)
			data, err = res, rerr
		}
	case "remote_delete_path":
		var req RemoteDeletePathRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			res, rerr := a.remoteDeletePath(ctx, req)
			res.RemoteAlias = strings.TrimSpace(req.Alias)
			data, err = res, rerr
		}
	case "remote_run_command":
		var req RemoteRunCommandRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			res, rerr := a.remoteRunCommand(ctx, req)
			res.RemoteAlias = strings.TrimSpace(req.Alias)
			data, err = res, rerr
		}
	case "remote_transfer":
		var req RemoteTransferRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			data, err = a.executeRemoteTransfer(ctx, req)
		}
	case "read":
		var reqBR BatchReadRequest
		err, argWarnings = decodeJSON(&reqBR)
		if err == nil {
			data, err = a.batchReadFilesWithContext(ctx, cfg, reqBR)
		}

	case "calculate":
		var reqCalc CalculateRequest
		err, argWarnings = decodeJSON(&reqCalc)
		if err == nil {
			data, err = calculateExpression(reqCalc)
		}
	case "render_html":
		var req struct {
			HTML  string `json:"html"`
			Title string `json:"title"`
		}
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			htmlLength := utf8.RuneCountInString(req.HTML)
			switch {
			case strings.TrimSpace(req.HTML) == "":
				err = codedToolError("E_BAD_RENDER_HTML", errors.New("html must not be blank; send the snippet to render"))
			case htmlLength > toolshared.MaxRenderHTMLCharacters:
				err = codedToolError("E_BAD_RENDER_HTML", fmt.Errorf("HTML content exceeds %d character limit", toolshared.MaxRenderHTMLCharacters))
			case utf8.RuneCountInString(req.Title) > toolshared.MaxRenderHTMLTitleChars:
				err = codedToolError("E_BAD_RENDER_HTML", fmt.Errorf("title exceeds %d character limit", toolshared.MaxRenderHTMLTitleChars))
			default:
				data = map[string]any{
					"accepted": true,
					"length":   htmlLength,
					"title":    req.Title,
				}
			}
		}
	case "subagent":
		var adReq AgentDelegateRequest
		err, argWarnings = decodeJSON(&adReq)
		if err == nil {
			err = a.acquireSubagentSlot(ctx)
			if err == nil {
				defer a.releaseSubagentSlot()
				subCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				res, delegateErr := a.executeDelegate(subCtx, cfg, sessionID, adReq)
				if delegateErr != nil {
					err = delegateErr
				} else {
					data = res
				}
			}
		}
	case "plan":
		var tReq PlanRequest
		err, argWarnings = decodeJSON(&tReq)
		if err == nil {
			data, err = a.handlePlan(sessionID, tReq)
		}
	case "skill":
		var skReq struct {
			Skill string `json:"skill"`
			Args  string `json:"args,omitempty"`
		}
		err, argWarnings = decodeJSON(&skReq)
		if err == nil {
			data, err = a.handleSkillToolCall(cfg, sessionID, skReq.Skill, skReq.Args)
		}
	case mcpSearchName:
		var req mcpSearchRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			data, err = a.searchMcpTools(ctx, cfg, req)
		}
	case mcpExecName:
		var req mcpExecRequest
		err, argWarnings = decodeJSON(&req)
		if err == nil {
			data, err = a.execMcpTool(ctx, req)
		}
	default:
		err = fmt.Errorf("unknown tool: %s", name)
	}
	if err != nil {
		return toolErrorResult(err)
	}
	return toolResult{OK: true, Data: data, Warnings: argWarnings}
}

// normalizeSuggestItems trims, drops blanks, clips each item to the declared
// length and keeps at most the declared count. changed reports whether the input
// had to be repaired, so an untouched call is not rewritten.
func normalizeSuggestItems(items []string) ([]string, bool) {
	out := make([]string, 0, len(items))
	changed := false
	for _, item := range items {
		text, clipped := clipDisplayText(item, toolshared.MaxSuggestItemChars)
		changed = changed || clipped
		if text == "" {
			// A blank chip would become an empty user message when clicked.
			changed = true
			continue
		}
		out = append(out, text)
	}
	if len(out) > toolshared.MaxSuggestItems {
		out = out[:toolshared.MaxSuggestItems]
		changed = true
	}
	return out, changed
}

// clipDisplayText trims s and cuts it to limit runes, ending a cut string with an
// ellipsis so the shortened text does not read as a typo.
func clipDisplayText(s string, limit int) (string, bool) {
	trimmed := strings.TrimSpace(s)
	runes := []rune(trimmed)
	if len(runes) <= limit {
		return trimmed, trimmed != s
	}
	return string(runes[:limit-1]) + "…", true
}

// repairDisplayBounds clamps arguments whose declared limit is presentational, so
// a chip or a card label one character over the limit does not take the whole
// call away. Content bounds keep the gate's refusal: cutting a command, an edit
// body or a prompt would change what the tool does.
func repairDisplayBounds(name string, raw []byte) ([]byte, bool) {
	switch name {
	case "suggest":
		return repairSuggestArgs(raw)
	case "ask":
		return repairAskArgs(raw)
	}
	return raw, false
}

// repairSuggestArgs rewrites `items` only, so an undeclared argument still
// reaches the gate instead of being dropped here.
func repairSuggestArgs(raw []byte) ([]byte, bool) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(raw, &payload); err != nil {
		return raw, false
	}
	rawItems, ok := payload["items"]
	if !ok {
		return raw, false
	}
	var items []string
	if err := json.Unmarshal(rawItems, &items); err != nil {
		return raw, false
	}
	normalized, changed := normalizeSuggestItems(items)
	// Nothing usable is left: let the gate name the problem instead of hiding it.
	if !changed || len(normalized) == 0 {
		return raw, false
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return raw, false
	}
	payload["items"] = encoded
	fixed, err := json.Marshal(payload)
	if err != nil {
		return raw, false
	}
	return fixed, true
}

// repairAskArgs clips what an ask card shows: the question and each option's
// label and description. Ids stay untouched, since the answer resolver matches
// on them.
func repairAskArgs(raw []byte) ([]byte, bool) {
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return raw, false
	}
	changed := false
	questions, _ := payload["questions"].([]any)
	for _, rawQuestion := range questions {
		question, ok := rawQuestion.(map[string]any)
		if !ok {
			continue
		}
		if text, ok := question["question"].(string); ok {
			if clipped, c := clipDisplayText(text, toolshared.MaxAskQuestionChars); c {
				question["question"] = clipped
				changed = true
			}
		}
		options, _ := question["options"].([]any)
		for _, rawOption := range options {
			option, ok := rawOption.(map[string]any)
			if !ok {
				continue
			}
			for field, limit := range map[string]int{
				"label":       toolshared.MaxAskOptionLabelChars,
				"description": toolshared.MaxAskOptionDescriptionChars,
			} {
				text, ok := option[field].(string)
				if !ok {
					continue
				}
				if clipped, c := clipDisplayText(text, limit); c {
					option[field] = clipped
					changed = true
				}
			}
		}
	}
	if !changed {
		return raw, false
	}
	fixed, err := json.Marshal(payload)
	if err != nil {
		return raw, false
	}
	return fixed, true
}

func waitWithContext(ctx context.Context, req WaitRequest) (WaitResult, error) {
	reason := strings.TrimSpace(req.Reason)
	if req.Seconds < 1 || req.Seconds > maxWaitSeconds {
		return WaitResult{}, codedToolError("E_BAD_WAIT", fmt.Errorf("seconds must be between 1 and %d", maxWaitSeconds))
	}
	if reason == "" {
		return WaitResult{}, codedToolError("E_BAD_WAIT", errors.New("reason is required"))
	}
	if utf8.RuneCountInString(reason) > 200 {
		return WaitResult{}, codedToolError("E_BAD_WAIT", errors.New("reason must be at most 200 characters"))
	}
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now()
	timer := time.NewTimer(time.Duration(req.Seconds) * time.Second)
	defer timer.Stop()
	select {
	case <-timer.C:
		return WaitResult{RequestedSeconds: req.Seconds, ElapsedMS: time.Since(started).Milliseconds(), Reason: reason, Completed: true}, nil
	case <-ctx.Done():
		return WaitResult{}, codedToolError("E_WAIT_CANCELLED", errors.New("wait was cancelled"))
	}
}

func validateAskRequest(req AskRequest) error {
	if len(req.Questions) < 1 || len(req.Questions) > 5 {
		return codedToolError("E_BAD_ASK", errors.New("questions must contain between 1 and 5 items"))
	}
	questionIDs := map[string]bool{}
	for qi, question := range req.Questions {
		question.ID = strings.TrimSpace(question.ID)
		if question.ID == "" || utf8.RuneCountInString(question.ID) > 64 {
			return codedToolError("E_BAD_ASK", fmt.Errorf("question %d requires an id of at most 64 characters", qi+1))
		}
		if questionIDs[question.ID] {
			return codedToolError("E_BAD_ASK", fmt.Errorf("duplicate question id: %s", question.ID))
		}
		questionIDs[question.ID] = true
		if strings.TrimSpace(question.Question) == "" {
			return codedToolError("E_BAD_ASK", fmt.Errorf("question %s requires non-empty text", question.ID))
		}
		if len(question.Options) < 2 || len(question.Options) > 6 {
			return codedToolError("E_BAD_ASK", fmt.Errorf("question %s must provide between 2 and 6 options", question.ID))
		}
		optionIDs := map[string]bool{}
		recommended := 0
		for oi, option := range question.Options {
			option.ID = strings.TrimSpace(option.ID)
			if option.ID == "" || utf8.RuneCountInString(option.ID) > 64 {
				return codedToolError("E_BAD_ASK", fmt.Errorf("question %s option %d requires an id of at most 64 characters", question.ID, oi+1))
			}
			if optionIDs[option.ID] {
				return codedToolError("E_BAD_ASK", fmt.Errorf("question %s has duplicate option id %s", question.ID, option.ID))
			}
			optionIDs[option.ID] = true
			if strings.TrimSpace(option.Label) == "" || strings.TrimSpace(option.Description) == "" {
				return codedToolError("E_BAD_ASK", fmt.Errorf("question %s option %s requires label and description", question.ID, option.ID))
			}
			if option.Recommended {
				recommended++
			}
		}
		// recommended 变为可选，不再强求 recommended == 1，允许 0、1 或多个推荐项
	}
	return nil
}

// fillAskIDs gives every question and option an id when the model left it out.
// Only the model-facing ask can be incomplete (the internal approval gates build
// their own ids), and a generated id never collides with one already present.
// Ids are plumbing: the UI echoes them back and the answer resolver matches on
// them, so nothing the model must reason about depends on their value.
func fillAskIDs(req AskRequest) AskRequest {
	// Work on copies: a slice header is passed by value but its elements are not, so
	// filling in place would mutate the caller's request as a hidden side effect.
	questions := make([]AskQuestion, len(req.Questions))
	copy(questions, req.Questions)
	for i := range questions {
		options := make([]AskOption, len(questions[i].Options))
		copy(options, questions[i].Options)
		questions[i].Options = options
	}
	req.Questions = questions

	// Ids are plumbing (the UI echoes them back and the answer resolver matches on
	// them), so the model does not have to invent them: fill in whatever it left
	// empty before validating the complete request. "Empty" means blank after
	// trimming, exactly as validateAskRequest decides it, so the two cannot
	// disagree about which ids still need filling; supplied ids are normalized to
	// the trimmed form that gets emitted and echoed back.
	questionIDs := map[string]bool{}
	for _, question := range req.Questions {
		if id := strings.TrimSpace(question.ID); id != "" {
			questionIDs[id] = true
		}
	}
	for i := range req.Questions {
		id := strings.TrimSpace(req.Questions[i].ID)
		if id == "" {
			id = freeAskID("q", i+1, questionIDs)
		}
		req.Questions[i].ID = id
		questionIDs[id] = true
		optionIDs := map[string]bool{}
		for _, option := range req.Questions[i].Options {
			if id := strings.TrimSpace(option.ID); id != "" {
				optionIDs[id] = true
			}
		}
		for j := range req.Questions[i].Options {
			id := strings.TrimSpace(req.Questions[i].Options[j].ID)
			if id == "" {
				id = freeAskID("o", j+1, optionIDs)
			}
			req.Questions[i].Options[j].ID = id
			optionIDs[id] = true
		}
	}
	return req
}

// freeAskID returns prefix+n, or prefix+n_k when that id is already taken.
func freeAskID(prefix string, n int, taken map[string]bool) string {
	candidate := fmt.Sprintf("%s%d", prefix, n)
	for k := 2; taken[candidate]; k++ {
		candidate = fmt.Sprintf("%s%d_%d", prefix, n, k)
	}
	return candidate
}

func (a *App) executeAsk(ctx context.Context, sessionID string, req AskRequest) (AskResult, error) {
	// The model is not asked to invent ids any more; fill in whatever it left empty
	// before validating the complete request.
	req = fillAskIDs(req)
	if err := validateAskRequest(req); err != nil {
		return AskResult{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	askID := newID()
	pending := &pendingAsk{sessionID: sessionID, request: req, answers: make(chan AskResult, 1)}
	a.askMu.Lock()
	a.pendingAsks[askID] = pending
	a.askMu.Unlock()
	defer func() {
		a.askMu.Lock()
		if a.pendingAsks[askID] == pending {
			delete(a.pendingAsks, askID)
		}
		a.askMu.Unlock()
	}()

	payload := map[string]any{"askId": askID, "sessionId": sessionID, "questions": req.Questions}
	if meta, ok := ctx.Value(toolExecutionMetaContextKey{}).(toolExecutionMeta); ok {
		payload["runId"] = meta.runID
		payload["toolBatchId"] = meta.toolBatchID
		payload["toolCallIndex"] = meta.toolCallIndex
		payload["toolCallId"] = meta.toolCallID
	}
	a.emit("ask:ready", payload)

	select {
	case result := <-pending.answers:
		return result, nil
	case <-ctx.Done():
		pending.mu.Lock()
		pending.cancelled = true
		pending.mu.Unlock()
		a.emit("ask:closed", map[string]any{"askId": askID, "sessionId": sessionID})
		return AskResult{}, codedToolError("E_ASK_CANCELLED", errors.New("ask was cancelled"))
	}
}

func resolveAskSubmission(askID string, req AskRequest, submitted []AskSubmittedAnswer) (AskResult, error) {
	if len(submitted) != len(req.Questions) {
		return AskResult{}, codedToolError("E_BAD_ASK_ANSWER", errors.New("every question requires an answer"))
	}
	answersByQuestion := make(map[string]AskSubmittedAnswer, len(submitted))
	for _, answer := range submitted {
		if _, exists := answersByQuestion[answer.QuestionID]; exists {
			return AskResult{}, codedToolError("E_BAD_ASK_ANSWER", fmt.Errorf("duplicate answer for question %s", answer.QuestionID))
		}
		answersByQuestion[answer.QuestionID] = answer
	}
	result := AskResult{AskID: askID, Answers: make([]AskResolvedAnswer, 0, len(req.Questions))}
	totalImages := 0
	for _, question := range req.Questions {
		submittedAnswer, ok := answersByQuestion[question.ID]
		if !ok {
			return AskResult{}, codedToolError("E_BAD_ASK_ANSWER", fmt.Errorf("missing answer for question %s", question.ID))
		}
		options := make(map[string]AskOption, len(question.Options))
		for _, option := range question.Options {
			options[option.ID] = option
		}
		resolved := AskResolvedAnswer{QuestionID: question.ID, Question: question.Question}
		totalImages += len(submittedAnswer.Images)
		if totalImages > 8 {
			return AskResult{}, codedToolError("E_BAD_ASK_ANSWER", errors.New("at most 8 images are allowed"))
		}
		for _, image := range submittedAnswer.Images {
			if !validImageDataURL(image) || attachmentImageDataURLBytes(image) > maxAttachmentImageBytes {
				return AskResult{}, codedToolError("E_BAD_ASK_ANSWER", errors.New("invalid or oversized image"))
			}
			if _, err := base64.StdEncoding.DecodeString(strings.SplitN(image, ",", 2)[1]); err != nil {
				return AskResult{}, codedToolError("E_BAD_ASK_ANSWER", errors.New("invalid image encoding"))
			}
			resolved.Images = append(resolved.Images, image)
		}
		resolved.ImageCount = len(resolved.Images)
		if len(submittedAnswer.ImageNames) != 0 && len(submittedAnswer.ImageNames) != len(resolved.Images) {
			return AskResult{}, codedToolError("E_BAD_ASK_ANSWER", errors.New("image names must match images"))
		}
		resolved.ImageNames = append([]string(nil), submittedAnswer.ImageNames...)
		selected := map[string]bool{}
		for _, optionID := range submittedAnswer.SelectedOptionIDs {
			if selected[optionID] {
				continue
			}
			option, exists := options[optionID]
			if !exists {
				return AskResult{}, codedToolError("E_BAD_ASK_ANSWER", fmt.Errorf("question %s has unknown option %s", question.ID, optionID))
			}
			selected[optionID] = true
			resolved.Selections = append(resolved.Selections, AskResolvedSelection{
				OptionID: option.ID, Label: option.Label, Description: option.Description, Recommended: option.Recommended,
			})
		}
		if custom := strings.TrimSpace(submittedAnswer.CustomText); custom != "" {
			resolved.Selections = append(resolved.Selections, AskResolvedSelection{Label: custom, Custom: true})
		}
		if len(resolved.Selections) == 0 && len(resolved.Images) == 0 {
			return AskResult{}, codedToolError("E_BAD_ASK_ANSWER", fmt.Errorf("question %s requires at least one selected or custom answer", question.ID))
		}
		result.Answers = append(result.Answers, resolved)
	}
	return result, nil
}

func (a *App) SubmitAskResponse(req AskSubmitRequest) error {
	askID := strings.TrimSpace(req.AskID)
	if askID == "" {
		return codedToolError("E_BAD_ASK_ANSWER", errors.New("askId is required"))
	}
	a.askMu.Lock()
	pending := a.pendingAsks[askID]
	a.askMu.Unlock()
	if pending == nil {
		return codedToolError("E_ASK_NOT_FOUND", errors.New("ask request is no longer pending"))
	}
	if req.SessionID != "" && req.SessionID != pending.sessionID {
		return codedToolError("E_BAD_ASK_ANSWER", errors.New("sessionId does not match the pending ask request"))
	}
	result, err := resolveAskSubmission(askID, pending.request, req.Answers)
	if err != nil {
		return err
	}
	pending.mu.Lock()
	defer pending.mu.Unlock()
	if pending.cancelled {
		return codedToolError("E_ASK_CANCELLED", errors.New("ask was cancelled"))
	}
	select {
	case pending.answers <- result:
		return nil
	default:
		return codedToolError("E_ASK_ALREADY_SUBMITTED", errors.New("ask response was already submitted"))
	}
}

func (a *App) ListFiles(req ListFilesRequest) (ListFilesResult, error) {
	cfg, err := a.configForWorkspace(req.Workspace)
	if err != nil {
		return ListFilesResult{}, err
	}
	return a.listFilesWithConfig(cfg, req)
}

func (a *App) SearchWorkspacePaths(req WorkspacePathSearchRequest) (WorkspacePathSearchResult, error) {
	cfg, err := a.configForWorkspace(req.Workspace)
	if err != nil {
		return WorkspacePathSearchResult{}, err
	}
	return a.searchWorkspacePaths(cfg, req)
}

func (a *App) CreateFile(req CreateFileRequest) (EditResult, error) {
	cfg, err := a.configForWorkspace(req.Workspace)
	if err != nil {
		return EditResult{}, err
	}
	// UI 直调的写操作与模型侧文件变更共用 fileOpsMu 串行化（对齐 executeTool），
	// 避免用户与 Agent 同时写同一路径时丢失更新。
	a.fileOpsMu.Lock()
	defer a.fileOpsMu.Unlock()
	result, err := a.createFileWithConfig(cfg, req)
	if err == nil {
		a.invalidateWorkspaceMapCache(cfg)
		a.invalidateGitStatus(cfg.Workspace)
	}
	return result, err
}

func (a *App) CreateDirectory(req CreateDirectoryRequest) error {
	cfg, err := a.configForWorkspace(req.Workspace)
	if err != nil {
		return err
	}
	a.fileOpsMu.Lock()
	defer a.fileOpsMu.Unlock()
	err = a.createDirectoryWithConfig(cfg, req)
	if err == nil {
		a.invalidateWorkspaceMapCache(cfg)
		a.invalidateGitStatus(cfg.Workspace)
	}
	return err
}

// RenamePath renames a workspace file or directory (explorer context menu; not a
// model tool). The returned string is the new workspace-relative, slash-separated
// path, so the UI does not have to derive it a second time.
func (a *App) RenamePath(req RenamePathRequest) (string, error) {
	cfg, err := a.configForWorkspace(req.Workspace)
	if err != nil {
		return "", err
	}
	// 与 CreateFile / DeletePath 共用 fileOpsMu（对齐 executeTool 的写路径），
	// 避免用户改名与 Agent 写同一路径时互相踩踏。
	a.fileOpsMu.Lock()
	defer a.fileOpsMu.Unlock()
	renamed, err := a.renamePathWithConfig(cfg, req)
	if err != nil {
		return "", err
	}
	a.invalidateWorkspaceMapCache(cfg)
	a.invalidateGitStatus(cfg.Workspace)
	return renamed, nil
}

func (a *App) DeletePath(req DeletePathRequest) error {
	cfg, err := a.configForWorkspace(req.Workspace)
	if err != nil {
		return err
	}
	// 这条入口不走工具闸门，所以空项与条数上限在这里再判一次：判据与工具调用
	// 路径是同一份（resolveDeletePathList）。
	paths, err := resolveDeletePathList(req.Paths)
	if err != nil {
		return err
	}
	a.fileOpsMu.Lock()
	defer a.fileOpsMu.Unlock()
	result, err := a.deletePathsWithConfig(cfg, paths, req.Recursive)
	if err != nil {
		return err
	}
	// 执行阶段的失败在工具调用里是按槽位上报的（模型要看是哪一条），而这条入口
	// 的契约是 error：不把失败槽转成错误，UI 会把「删失败」当成功吞掉。
	if summary := deletePathsFailureSummary(result); summary != "" {
		return errors.New(summary)
	}
	a.invalidateWorkspaceMapCache(cfg)
	a.invalidateGitStatus(cfg.Workspace)
	return nil
}

// CopyFilesIntoWorkspace copies files/directories from the system file manager
// or clipboard into a workspace directory (a UI operation, not a model tool).
// FilesOnly skips directories for file clipboard operations. TargetDir is
// workspace-relative ("" = workspace root). Name conflicts get "name (N)"
// copies instead of overwriting.
func (a *App) CopyFilesIntoWorkspace(req CopyFilesIntoWorkspaceRequest) (CopyFilesIntoWorkspaceResult, error) {
	cfg, err := a.configForWorkspace(req.Workspace)
	if err != nil {
		return CopyFilesIntoWorkspaceResult{}, err
	}
	a.fileOpsMu.Lock()
	defer a.fileOpsMu.Unlock()
	result, err := a.copyFilesIntoWorkspaceWithConfig(cfg, req)
	if err == nil {
		a.invalidateWorkspaceMapCache(cfg)
		a.invalidateGitStatus(cfg.Workspace)
	}
	return result, err
}

// ReadClipboardFiles returns the absolute file/folder paths currently on the
// system clipboard (Explorer/Finder Ctrl+C), or an empty list when the
// clipboard holds no file list. Used by the explorer's paste-into-workspace
// flow; the MyGo adapter lives in host_clipboard.go.
func (a *App) ReadClipboardFiles() ([]string, error) {
	return clipboardFiles()
}

// SwitchModel 把 models[index] 记为"最近使用模型"（HTTP API 的
// POST /api/v1/models/activate 就是它；界面侧在切模型/发送时写回同一个身份）。
// 模型字段不落盘，只存身份，读回来时由 expandLastUsedModel 展开。
func (a *App) SwitchModel(index int) error {
	if err := a.ensureInitialized(); err != nil {
		return err
	}
	return a.commitConfig(func(cfg *ConfigState) error {
		if index < 0 || index >= len(cfg.Models) {
			return fmt.Errorf("model index out of range: %d", index)
		}
		identity := identityOfModel(cfg.Models[index])
		cfg.LastUsedModel = &identity
		return nil
	})
}

// collectValidJSONFields returns a set of valid JSON field names from the
// target struct's JSON tags. It traverses the struct recursively to handle
// embedded structs and pointers. The input v must be a pointer to a struct.
func collectValidJSONFields(v any) map[string]struct{} {
	result := make(map[string]struct{})
	val := reflect.ValueOf(v)
	if val.Kind() == reflect.Ptr {
		val = val.Elem()
	}
	if val.Kind() != reflect.Struct {
		return result
	}
	typ := val.Type()
	for i := 0; i < val.NumField(); i++ {
		field := typ.Field(i)
		if field.PkgPath != "" && !field.Anonymous { // unexported, skip
			continue
		}
		tag := field.Tag.Get("json")
		if tag == "" || tag == "-" {
			continue
		}
		// json tag format: "name,omitempty" or just "name"
		name := strings.Split(tag, ",")[0]
		if name != "" {
			result[name] = struct{}{}
		}
		// Handle embedded structs recursively
		if field.Anonymous {
			var embeddedVal reflect.Value
			if val.Field(i).Kind() == reflect.Ptr {
				if val.Field(i).IsNil() {
					continue
				}
				embeddedVal = val.Field(i).Elem()
			} else {
				embeddedVal = val.Field(i)
			}
			if embeddedVal.Kind() == reflect.Struct {
				for k := range collectValidJSONFields(embeddedVal.Addr().Interface()) {
					result[k] = struct{}{}
				}
			}
		}
	}
	return result
}

// maxToolArgRepairRounds bounds the auto-repair loop for model-emitted tool
// arguments. Each round repairs one reported field path; chained mistakes
// (e.g. "files" emitted as a string whose items also encode "changes" as a
// string) need one round per layer.
const maxToolArgRepairRounds = 4

// repairToolArgJSON fixes common model JSON mistakes in tool arguments,
// guided by the *json.UnmarshalTypeError field path: a field expected to be
// a JSON array/object was emitted as a quoted JSON string, or a single
// object was emitted where an array is expected. Only values named by the
// type error are rewritten, so legitimate string arguments are never touched.
func repairToolArgJSON(args []byte, typeErr *json.UnmarshalTypeError) ([]byte, bool) {
	if typeErr == nil || typeErr.Field == "" {
		return nil, false
	}
	// encoding/json reports array indices as numeric path segments
	// ("files.0.changes"). Drop them: the same encoding mistake usually
	// repeats across array items, so the repair applies to every element.
	var path []string
	for _, seg := range strings.Split(typeErr.Field, ".") {
		if seg == "" {
			return nil, false
		}
		if _, err := strconv.Atoi(seg); err == nil {
			continue
		}
		path = append(path, seg)
	}
	if len(path) == 0 {
		return nil, false
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(args, &root); err != nil {
		return nil, false
	}
	wantSlice := typeErr.Type != nil && typeErr.Type.Kind() == reflect.Slice
	if !repairJSONFieldAtPath(root, path, wantSlice) {
		return nil, false
	}
	out, err := json.Marshal(root)
	if err != nil {
		return nil, false
	}
	return out, true
}

// repairHTTPRequestJSONArg unwraps a double-encoded string in the "json"
// parameter of http_request so the schema validator sees the native JSON value
// rather than rejecting a string.
func repairHTTPRequestJSONArg(args []byte) ([]byte, bool) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(args, &root); err != nil {
		return args, false
	}
	raw, ok := root["json"]
	if !ok {
		return args, false
	}
	fixed, changed := repairJSONLeaf(raw, false)
	if !changed {
		return args, false
	}
	root["json"] = fixed
	out, err := json.Marshal(root)
	if err != nil {
		return args, false
	}
	return out, true
}

// repairJSONFieldAtPath walks the dotted field path through nested objects
// and arrays of objects (the same field name applies to every element) and
// repairs the leaf value. Reports whether anything changed.
func repairJSONFieldAtPath(obj map[string]json.RawMessage, path []string, wantSlice bool) bool {
	raw, ok := obj[path[0]]
	if !ok {
		return false
	}
	if len(path) == 1 {
		fixed, changed := repairJSONLeaf(raw, wantSlice)
		if changed {
			obj[path[0]] = fixed
		}
		return changed
	}
	// Nested object: descend one segment.
	var nested map[string]json.RawMessage
	if err := json.Unmarshal(raw, &nested); err == nil {
		if repairJSONFieldAtPath(nested, path[1:], wantSlice) {
			if out, err := json.Marshal(nested); err == nil {
				obj[path[0]] = out
				return true
			}
		}
		return false
	}
	// Array of objects: the remaining path applies to every element.
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err != nil {
		return false
	}
	changed := false
	for i, el := range arr {
		var item map[string]json.RawMessage
		if json.Unmarshal(el, &item) != nil {
			continue
		}
		if repairJSONFieldAtPath(item, path[1:], wantSlice) {
			if out, err := json.Marshal(item); err == nil {
				arr[i] = out
				changed = true
			}
		}
	}
	if changed {
		if out, err := json.Marshal(arr); err == nil {
			obj[path[0]] = out
			return true
		}
	}
	return false
}

// repairJSONLeaf rewrites one value: a quoted string whose content is itself
// valid JSON array/object text becomes the decoded value (wrapped in an
// array when a slice is expected), and a bare object becomes a one-element
// array when a slice is expected.
func repairJSONLeaf(raw json.RawMessage, wantSlice bool) (json.RawMessage, bool) {
	trim := bytes.TrimSpace(raw)
	var s string
	if err := json.Unmarshal(trim, &s); err == nil {
		inner := strings.TrimSpace(s)
		if !strings.HasPrefix(inner, "[") && !strings.HasPrefix(inner, "{") {
			return raw, false
		}
		if !json.Valid([]byte(inner)) {
			return raw, false
		}
		if wantSlice && strings.HasPrefix(inner, "{") {
			inner = "[" + inner + "]"
		}
		return json.RawMessage(inner), true
	}
	if wantSlice && bytes.HasPrefix(trim, []byte("{")) {
		return append(append([]byte("["), trim...), ']'), true
	}
	return raw, false
}

// Sub-agent frontend bindings (GetSubagents, cloneSubagentRun) moved to
// orch_subagent.go.

// violationPath names an ignored key the way the model wrote it: the enclosing
// object path plus the key, so a typo nested in an array item is not reported as
// if it were top level.
func violationPath(v schemautil.Violation) string {
	if v.Path == "" {
		return v.UnsupportedKey
	}
	return v.Path + "." + v.UnsupportedKey
}

// toolArgDecodeError renders a failed tool-argument decode for the model. The
// declared schema is the only source that names the problem in the model's own
// vocabulary ("changes[0].oldText: must be string, got number"); the
// raw encoding/json error is never echoed because it names internal Go structs
// ("FileTextEdits.changes.0.oldText of type string") and carries no code.
// The schema gate further down never sees this failure — decoding runs first —
// so the code has to be attached here.
func toolArgDecodeError(name string, args []byte, err error) error {
	if schema, ok := toolshared.BuiltinSchema(name); ok {
		violations := schemautil.ValidateArgs(schema, args)
		fatal := make([]schemautil.Violation, 0, len(violations))
		for _, violation := range violations {
			if violation.UnsupportedKey == "" {
				fatal = append(fatal, violation)
			}
		}
		if len(fatal) > 0 {
			return codedToolError("E_BAD_ARGS", fmt.Errorf("invalid arguments for %s: %s", name, schemautil.DescribeViolations(fatal)))
		}
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) && typeErr.Field != "" {
		return codedToolError("E_BAD_ARGS", fmt.Errorf("invalid arguments for %s: %s must be %s, got %s; correct that field and call again", name, typeErr.Field, goJSONTypeName(typeErr.Type), typeErr.Value))
	}
	return codedToolError("E_BAD_ARGS", fmt.Errorf("invalid arguments for %s: arguments do not match the declared schema", name))
}

// goJSONTypeName names the JSON type a Go decode target expects, for the rare
// tool with no declared schema (MCP targets decode into a map instead).
func goJSONTypeName(t reflect.Type) string {
	for t != nil && t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t == nil {
		return "the declared type"
	}
	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.String:
		return "a string"
	case reflect.Bool:
		return "a boolean"
	case reflect.Slice, reflect.Array:
		return "an array"
	case reflect.Map, reflect.Struct:
		return "an object"
	}
	return "the declared type"
}

func decodeToolArguments(name string, args []byte, v any) (error, []string) {
	// Missing arguments decode as an empty object so the gate reports the
	// absent required parameters explicitly instead of letting the handler
	// run on zero values.
	rawArgs := args
	if len(bytes.TrimSpace(rawArgs)) == 0 {
		rawArgs = []byte("{}")
	}
	// Parse the raw JSON to a map to detect extra keys.
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(rawArgs, &rawMap); err != nil {
		// Only an unexpected end is evidence of a cut-off stream. Unknown
		// fields, wrong types, and other complete-JSON schema errors used to
		// be mislabeled as truncation, making small oldText/legacy oldString
		// calls look as if they had exhausted max_tokens.
		if isIncompleteStreamJSON(err) {
			if name == "edit" || name == "replace_exact" || name == "replace_lines" || name == "remote_edit" {
				return fmt.Errorf("tool arguments JSON was truncated (output cut off or stream interrupted). Resend complete JSON with focused oldText/newText changes; include enough source context to make each target unique: %w", err), nil
			}
			return fmt.Errorf("tool arguments JSON was truncated (output cut off or stream interrupted): %w", err), nil
		}
		return toolArgDecodeError(name, rawArgs, err), nil
	}
	schema, builtin := toolshared.BuiltinSchema(name)
	cur := rawArgs
	var ignored []string
	if builtin && schema["additionalProperties"] == false {
		properties, _ := schema["properties"].(map[string]any)
		for key := range rawMap {
			if _, known := properties[key]; !known {
				delete(rawMap, key)
				ignored = append(ignored, key)
			}
		}
		if len(ignored) > 0 {
			// Filter before Go's case-insensitive struct decode can bind an
			// undeclared key. Preserve raw values such as the fetch JSON body.
			var filtered bytes.Buffer
			filtered.WriteByte('{')
			for key, value := range rawMap {
				if filtered.Len() > 1 {
					filtered.WriteByte(',')
				}
				quoted, _ := json.Marshal(key)
				filtered.Write(quoted)
				filtered.WriteByte(':')
				filtered.Write(value)
			}
			filtered.WriteByte('}')
			cur = filtered.Bytes()
			sort.Strings(ignored)
		}
	}
	// Decode into the target, repairing double-encoded values as needed.
	var repairedFields []string
	if name == "fetch" || name == "http_request" {
		if fixed, ok := repairHTTPRequestJSONArg(cur); ok {
			cur = fixed
			repairedFields = append(repairedFields, "json")
		}
	}
	for round := 0; ; round++ {
		err := json.Unmarshal(cur, v)
		if err == nil {
			break
		}
		var typeErr *json.UnmarshalTypeError
		if !errors.As(err, &typeErr) || round >= maxToolArgRepairRounds {
			return toolArgDecodeError(name, cur, err), nil
		}
		fixed, ok := repairToolArgJSON(cur, typeErr)
		if !ok {
			return toolArgDecodeError(name, cur, err), nil
		}
		cur = fixed
		repairedFields = append(repairedFields, typeErr.Field)
	}
	// Display-only bounds are clamped instead of refused (see
	// repairDisplayBounds). This runs after the type repair, so a stringified
	// payload is already an array here, and the re-decode hands the handler the
	// clipped text the gate is about to approve.
	if fixed, ok := repairDisplayBounds(name, cur); ok {
		cur = fixed
		if err := json.Unmarshal(cur, v); err != nil {
			return toolArgDecodeError(name, cur, err), nil
		}
	}
	var warnings []string
	if len(repairedFields) > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"参数 %s 的格式有误（应为 JSON 数组/对象，却收到了带引号的字符串），已自动修复并照常执行；后续调用请直接传 JSON 数组或对象，不要序列化成字符串。",
			strings.Join(repairedFields, ", ")))
	}
	// Schema gate: validate the repaired payload so the stringified-array
	// repair above still lands, and so every keyword the declaration uses
	// (required, ranges, patterns, enum, const) is enforced exactly as written.
	//
	// Undeclared keys never reach a handler, so they are collected into one
	// warning: refusing the call cost a round trip for a value nothing reads.
	// A removed constraint cannot silently widen a write either, because the
	// required fields it should have narrowed (oldText) still have to match.
	if builtin {
		violations := schemautil.ValidateArgs(schema, cur)
		fatal := make([]schemautil.Violation, 0, len(violations))
		for _, violation := range violations {
			if violation.UnsupportedKey == "" {
				fatal = append(fatal, violation)
				continue
			}
			ignored = append(ignored, violationPath(violation))
		}
		if len(fatal) > 0 {
			return codedToolError("E_BAD_ARGS", fmt.Errorf("invalid arguments for %s: %s", name, schemautil.DescribeViolations(fatal))), nil
		}
		if len(ignored) > 0 {
			warnings = append(warnings, fmt.Sprintf("以下参数不被该工具支持，已忽略：%s", strings.Join(ignored[:min(len(ignored), schemautil.MaxReportedViolations)], ", ")))
		}
		return nil, warnings
	}
	// No declared schema (MCP tools, legacy aliases): keep the tolerant
	// path. Only top-level extra keys are visible without a schema, which is
	// why this check reads the target struct's tags. Repair only rewrites
	// values, never keys, so the original rawMap stays authoritative here.
	validFields := collectValidJSONFields(v)
	extraFields := make([]string, 0, len(rawMap))
	for k := range rawMap {
		if _, ok := validFields[k]; !ok {
			extraFields = append(extraFields, k)
		}
	}
	if len(extraFields) > 0 {
		warnings = append(warnings, fmt.Sprintf("以下参数不被该工具支持，已忽略：%s", strings.Join(extraFields, ", ")))
	}
	return nil, warnings
}
