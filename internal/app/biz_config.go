// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/textproto"
	"os"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"ally-dev/internal/tools/pathutil"
	"ally-dev/internal/tools/plugin"
	toolshared "ally-dev/internal/tools/shared"

	"golang.org/x/net/http/httpguts"

	openai "github.com/sashabaranov/go-openai"
)

const (
	DefaultToolConcurrency = 4
	MinToolConcurrency     = 1
	MaxToolConcurrency     = 128
	// File reads have a separate, instance-wide IO guard.
	maxConcurrentFileReads     = 16
	DefaultSubagentConcurrency = 4
	MinSubagentConcurrency     = 1
	MaxSubagentConcurrency     = 1000
)

// Zero is an absent legacy value; all execution paths enforce these bounds.
func clampToolConcurrency(value int) int {
	if value == 0 {
		return DefaultToolConcurrency
	}
	return min(MaxToolConcurrency, max(MinToolConcurrency, value))
}

func clampSubagentConcurrency(value int) int {
	if value == 0 {
		return DefaultSubagentConcurrency
	}
	return min(MaxSubagentConcurrency, max(MinSubagentConcurrency, value))
}

// ── Config state ─────────────────────────────────────────────

// Workspace 的默认值刻意留空：空 = 用户从未选择过工作区。首次启动时前端
// 据此落在一个临时工作区 Tab（kind:'temp'，随 Tab/进程销毁），而不是把
// 用户文档目录静默当作工作区。用户经 "+" / 发送时选择器选定真实工作区后，
// config.json 持久化该路径，后续启动恢复它。
func defaultConfigState() ConfigState {
	// 这里不再给顶层模型字段任何默认值：它们由 models[] + lastUsedModel 展开
	// （见 ConfigState 的注释），一条模型都没有时就是空的。前端"未配置模型"
	// 的占位显示由 utils/config.mjs 的 placeholderModel 提供，不进配置。
	cfg := ConfigState{
		LLMRetries:             defaultLLMRetries,
		ToolConcurrency:        DefaultToolConcurrency,
		SubagentConcurrency:    DefaultSubagentConcurrency,
		AllowPrivateNetwork:    boolPtr(true),
		SendSessionIDHeader:    boolPtr(true),
		SendXSessionIDHeader:   boolPtr(true),
		ProxyMode:              proxyModeOff,
		BackgroundOpacity:      defaultBackgroundOpacity,
		CompactThreshold:       defaultCompactThreshold,
		AutoCompactMethod:      autoCompactMethodRecent,
		CompactTimeoutSeconds:  defaultCompactTimeoutSeconds,
		CompactThresholdMode:   CompactThresholdModeRatio,
		CompactThresholdTokens: DefaultCompactThresholdTokens,
	}
	applyConfigFontSizes(&cfg, nil)
	if goruntime.GOOS == "windows" {
		cfg.GitBashPath = resolveGitBashPath("")
	}
	return cfg
}

// detectedGitBashPath 缓存 Windows Git Bash 自动探测结果。mergeConfig 名义
// 上是纯函数却会在每次请求时被 effectiveConfig() 调用，直接探测等于把磁盘
// IO 埋进配置合并热路径；探测只依赖安装环境（不依赖用户配置），进程内
// 缓存一次即可。用户手动设置的 gitBashPath 仍每次校验，不受此缓存影响。
var detectedGitBashPath = sync.OnceValue(func() string {
	path, _ := findWindowsBash("")
	return path
})

// resolveGitBashPath 把用户配置的 gitBashPath 解析为可执行的 shell 路径：
// 手动配置优先且每次校验（用户可能修复路径后立即生效）；未配置时回落到
// 进程内缓存一次的自动探测结果。
func resolveGitBashPath(configured string) string {
	if detected, _ := findWindowsBash(configured); detected != "" {
		return detected
	}
	if strings.TrimSpace(configured) != "" {
		// 用户配置存在但无效：保留原值，让启动警告与设置页能提示修复。
		return configured
	}
	if goruntime.GOOS == "windows" {
		return detectedGitBashPath()
	}
	return ""
}

func resolveConfigLoadPath(configPath string) (string, error) {
	// A dangling link is not a new install. Keep it for when its target returns.
	if _, err := os.Lstat(configPath); err == nil {
		return configPath, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return "", os.ErrNotExist
}

func readConfigFile(path string) (ConfigState, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ConfigState{}, err
	}
	loaded := defaultConfigState()
	if err := json.Unmarshal(bytesTrimUTF8BOM(data), &loaded); err != nil {
		return ConfigState{}, err
	}
	loaded.ToolConcurrency = clampToolConcurrency(loaded.ToolConcurrency)
	loaded.SubagentConcurrency = clampSubagentConcurrency(loaded.SubagentConcurrency)
	return loaded, nil
}

// handleUnreadableConfig returns an error if the original is still in place
// and must not be overwritten by a subsequent save based on fallback defaults.
// Only content that cannot parse is moved aside — leaving a corrupt file in place
// meant the next save overwrote it with defaults, so the user's settings were gone
// for good. A transient read error (EACCES, EMFILE) says nothing about the
// content, so the file stays where a later start can still pick it up. The check
// re-reads the file instead of inspecting the error, because readConfigFile
// deliberately returns a single opaque error. Deliberately package-level and
// lock-free: ensureInitialized holds a.mu here, so logAppError (which takes a.mu)
// would self-deadlock.
func handleUnreadableConfig(path string, cause error) error {
	if data, err := os.ReadFile(path); err != nil || json.Unmarshal(bytesTrimUTF8BOM(data), new(ConfigState)) == nil {
		log.Printf("config file could not be read; leaving it in place: path=%s err=%v cause=%v", path, err, cause)
		return cause
	}
	quarantined := fmt.Sprintf("%s.corrupt-%d", path, time.Now().UnixNano())
	if err := os.Rename(path, quarantined); err != nil {
		log.Printf("config file is invalid and could not be moved aside: path=%s err=%v cause=%v", path, err, cause)
		return err
	}
	log.Printf("config file is invalid; moved aside: path=%s quarantined=%s cause=%v", path, quarantined, cause)
	return nil
}

func appDataDir() string {
	if dir := strings.TrimSpace(os.Getenv("ALLY_DATA_DIR")); dir != "" {
		return dir
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".ally_agent")
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(cfgDir) != "" {
		return filepath.Join(cfgDir, "Ally")
	}
	return ".ally_agent"
}

// AppDataDir returns the absolute path to the data directory this App owns. It
// implements pathutil.Runtime so the path-safety helpers can reach the config
// directory through a host-neutral interface without importing app. A zero-value
// App (tests, early bootstrap) falls back to the process-wide directory.
func (a *App) AppDataDir() string {
	if a != nil && strings.TrimSpace(a.dataDir) != "" {
		return a.dataDir
	}
	return appDataDir()
}

// appPathRuntime is a package-level pathutil.Runtime backed by appDataDir(), the
// process-wide data directory. This is deliberate: the path helpers it serves are
// the safety fence (inside-ally-dir, sensitive-read), and the fence must protect
// the directory the running host actually owns, not whatever directory a single
// App instance was constructed with. App-scoped paths (config, sessions, stats,
// memories, mcp.json) go through (*App).AppDataDir instead.
type appPathRuntime struct{}

func (appPathRuntime) AppDataDir() string { return appDataDir() }

// pathRuntime is the pathutil.Runtime used by the package-level path helpers.
var pathRuntime pathutil.Runtime = appPathRuntime{}

// MemoriesDir returns the absolute path to ~/.ally_agent/memories/.
// Implements memory.Runtime so the memory tool can reach the memories
// directory through the host-neutral interface without importing app.
func (a *App) MemoriesDir() string {
	return filepath.Join(a.AppDataDir(), "memories")
}

// userProfileFileName is the machine-global profile file (how to address the
// user, language, timezone, habits) stripped of anything project-specific. It is
// injected into every request, so it lives next to config.json instead of inside
// the memory index; see buildUserProfilePromptPart.
const userProfileFileName = "USER.md"

// userProfilePath resolves the profile file under this App's data directory.
func (a *App) userProfilePath() string {
	return filepath.Join(a.AppDataDir(), userProfileFileName)
}

// memoriesDir is the app-scoped memories directory. It replaced the
// package-level helper that reached aGlobalApp, so prompt assembly and the
// memory tool now share one explicit owner.
func (a *App) memoriesDir() string {
	return a.MemoriesDir()
}

// ── Skills ───────────────────────────────────────────────

func (a *App) getConfig() (ConfigState, error) {
	return a.GetConfig()
}

// persistableConfig 施加落盘前的四条不变式：悬空身份收敛（展开不出东西的身份等于
// “没有最近使用模型”）+ 派生模型字段清空（磁盘上只留 models[] 与 lastUsedModel）+
// 隐藏页面名单清洗（只留当前接入且可关闭的页面键）+ 禁用插件名单清洗
// （只留合法 id）。落盘路径共用这一份，免得新加的写入方漏掉其中一条。
func persistableConfig(cfg ConfigState) ConfigState {
	cfg = normalizeStoredConfig(cloneConfig(cfg))
	convergeLastUsedModel(&cfg)
	// 派生模型字段不落盘（见 ConfigState 的注释）：读回来时再按身份展开。
	stripModelFields(&cfg)
	cfg.ExtraRoots = nil
	cfg.chatGPTManager = nil
	cfg.DisabledTools = toolshared.SanitizeDisabledTools(cfg.DisabledTools)
	cfg.SubagentDisabledTools = sanitizeSubagentDisabledTools(cfg.SubagentDisabledTools)
	cfg.HiddenModes = sanitizeHiddenModes(cfg.HiddenModes)
	cfg.DisabledPlugins = plugin.NormalizeIDList(cfg.DisabledPlugins)
	return cfg
}

// Fixed-disabled names are never stored as a user choice; turning on a
// tool in this list does not grant a fixed-disabled child capability.
func sanitizeSubagentDisabledTools(names []string) []string {
	return slices.DeleteFunc(toolshared.SanitizeDisabledTools(names), SubagentToolFixedDisabled)
}

// persistConfigFile 把一份配置写进磁盘：目录兜底 + 缩进序列化 + 原子写（临时文件 +
// rename）。这是“配置落盘”的唯一一处：commitConfig 与只改单个字段的写入方
// （禁用技能、背景图、跳过更新）都经由它，所以不会再出现第二种磁盘形状。
func persistConfigFile(path string, cfg ConfigState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicBytes(path, data, 0o600)
}

// commitConfig is the only runtime writer of persisted configuration. Mutators
// receive an owned copy and must not change App state or perform external work.
// Disk writes are serialized without holding the general App lock. A failed
// write leaves both the published config and its derived mirrors unchanged.
func (a *App) commitConfig(mutate func(*ConfigState) error) error {
	a.configWriteMu.Lock()
	contextChanged, scanChanged := false, false
	defer func() {
		a.configWriteMu.Unlock()
		if scanChanged {
			a.emit(SkillScanChangedEvent, nil)
		}
		if contextChanged {
			a.emitContextChange()
		}
	}()
	a.mu.Lock()
	if err := a.configLoadErr; err != nil {
		a.mu.Unlock()
		return fmt.Errorf("settings were not loaded; restore access to config.json and restart Ally before saving: %w", err)
	}
	cfg := cloneConfig(a.config)
	path := a.configPath
	a.mu.Unlock()
	if err := mutate(&cfg); err != nil {
		return err
	}
	cfg = persistableConfig(cfg)
	if err := validateStoredConfig(cfg); err != nil {
		return err
	}
	if err := persistConfigFile(path, cfg); err != nil {
		return err
	}
	a.mu.Lock()
	scanChanged = !slices.Equal(a.config.SkillScanDisabledRules, cfg.SkillScanDisabledRules) || !slices.Equal(a.config.SkillScanExtraDirs, cfg.SkillScanExtraDirs)
	contextChanged = scanChanged || contextInputsChanged(a.config, cfg)
	a.config = cloneConfig(cfg)
	a.subSlots.setLimit(cfg.SubagentConcurrency)
	a.disabledSkills = cloneStringSlice(cfg.DisabledSkills)
	a.mu.Unlock()
	if scanChanged {
		a.clearSkillListCache()
	}
	return nil
}

// Only configuration used by the unstarted request preview belongs here.
func contextInputsChanged(old, next ConfigState) bool {
	return !slices.Equal(old.DisabledContext, next.DisabledContext) ||
		!slices.Equal(old.DisabledTools, next.DisabledTools) ||
		!slices.Equal(old.DisabledSkills, next.DisabledSkills) ||
		old.CustomPrompt != next.CustomPrompt || old.GitBashPath != next.GitBashPath ||
		!reflect.DeepEqual(old.ImageGeneration, next.ImageGeneration)
}

func (a *App) updateConfigAndPersist(mutate func(*ConfigState)) error {
	return a.commitConfig(func(cfg *ConfigState) error { mutate(cfg); return nil })
}

// hideableModes 是允许隐藏的页面键（有序切片）：Agent（chat）与设置（settings）
// 永不隐藏，清洗时丢弃。新增可隐藏页面时需同步原生导航与设置页。
// 有序而不用 map：
// 测试按字面量钉住时不受迭代顺序影响，改名只改这一处。
var hideableModes = []string{"skills", "mcp", "models", "ssh", "tasks", "stats", "plugins"}

// isHideableMode 报告 mode 是否可关闭（chat/settings 与未知键返回 false）。
func isHideableMode(mode string) bool {
	return slices.Contains(hideableModes, mode)
}

// sanitizeHiddenModes 清洗隐藏页面名单：去空白、转小写、去重，只留可关闭的页面键。
// chat 与 settings 永不隐藏，未知键丢弃。nil 输入返回 nil，保持“字段没携带”语义。
func sanitizeHiddenModes(modes []string) []string {
	if modes == nil {
		return nil
	}
	out := make([]string, 0, len(modes))
	seen := map[string]bool{}
	for _, m := range modes {
		m = strings.ToLower(strings.TrimSpace(m))
		if m == "" || seen[m] || !isHideableMode(m) {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out
}

// ── Skills: system prompt metadata injection ──

func mergeConfig(base, overlay ConfigState) ConfigState {
	base = cloneConfig(base)
	overlay = cloneConfig(overlay)
	// 桌面会话携带完整模型快照，空字段也属于当前来源。
	if overlay.Model != "" && overlay.LastUsedModel != nil {
		stripModelFields(&base)
		base.LastUsedModel = overlay.LastUsedModel
	}
	// Explicit API-key snapshots must clear a previously active OAuth identity.
	if overlay.AuthType != "" || overlay.Model != "" {
		base.AuthType = overlay.AuthType
		base.OAuthAccountID = overlay.OAuthAccountID
	}
	if overlay.ProviderName != "" {
		base.ProviderName = overlay.ProviderName
	}
	if overlay.APIFormat != "" {
		base.APIFormat = normalizeAPIFormat(overlay.APIFormat)
	}
	if overlay.BaseURL != "" {
		base.BaseURL = overlay.BaseURL
	}
	if overlay.APIKeys != nil {
		base.APIKeys = normalizeAPIKeys(overlay.APIKeys)
		// 显式清空旧 apiKey,让 syncAPIKeyFields 重新同步:池非空时镜像
		// 第一个条目,池为空时两者都为空(用户清空全部 key 的场景)。
		base.APIKey = ""
	} else if overlay.APIKey != "" {
		// 旧前端只发 apiKey:整体替换 key 池为单 key,避免残留旧池。
		base.APIKey = strings.TrimSpace(overlay.APIKey)
		base.APIKeys = nil
	}
	syncAPIKeyFields(&base)
	if overlay.Model != "" {
		base.Model = overlay.Model
	}
	if overlay.Workspace != "" {
		base.Workspace = overlay.Workspace
	}
	// ExtraRoots 是会话级配置：overlay 非-nil 时整体替换（包括空切片表示"无附加"）。
	// 不写入 ~/.ally_agent/config.json，因为 a.config.ExtraRoots 始终为 nil（仅在
	// 每次 StartChat 时通过 effectiveConfig 透传到 cfg）。
	if overlay.ExtraRoots != nil {
		base.ExtraRoots = cloneStringSlice(overlay.ExtraRoots)
	}
	if overlay.MaxTokens != 0 {
		base.MaxTokens = overlay.MaxTokens
	}
	if overlay.ContextWindow != 0 {
		base.ContextWindow = overlay.ContextWindow
	}
	if overlay.TokenParam != "" {
		base.TokenParam = overlay.TokenParam
	}
	if overlay.CustomPrompt != "" {
		base.CustomPrompt = overlay.CustomPrompt
	}
	if overlay.GitBashPath != "" {
		base.GitBashPath = overlay.GitBashPath
	}
	if overlay.ProxyMode != "" {
		base.ProxyMode = normalizeProxyMode(overlay.ProxyMode)
	}
	if overlay.ProxyURL != "" {
		base.ProxyURL = overlay.ProxyURL
	}
	if overlay.ProxyNoProxy != "" {
		base.ProxyNoProxy = overlay.ProxyNoProxy
	}
	if overlay.ReasoningTag != "" {
		base.ReasoningTag = overlay.ReasoningTag
	}
	// VisionCapable 是三态指针：nil 表示 overlay 未提供该字段并保留 base 的
	// 当前值，true/false 才是显式设置（否则每个不携带该字段的旧版前端都会把
	// 已知的视觉能力抹成“未知”）。
	if overlay.VisionCapable != nil {
		base.VisionCapable = overlay.VisionCapable
	}
	if overlay.ReasoningEffort != "" {
		base.ReasoningEffort = overlay.ReasoningEffort
	}
	if strings.TrimSpace(overlay.UserAgent) != "" {
		base.UserAgent = overlay.UserAgent
	}
	if overlay.SendSessionIDHeader != nil {
		base.SendSessionIDHeader = overlay.SendSessionIDHeader
	}
	if overlay.SendXSessionIDHeader != nil {
		base.SendXSessionIDHeader = overlay.SendXSessionIDHeader
	}
	// CustomHeaders: non-nil overlay replaces the whole map (an explicitly
	// empty map clears the headers); nil means "field absent" and keeps the
	// current value, so legacy round-trips never drop a configured header.
	if overlay.CustomHeaders != nil {
		base.CustomHeaders = normalizeCustomHeaders(overlay.CustomHeaders)
	}
	if overlay.Models != nil {
		base.Models = overlay.Models
	}
	if overlay.VoiceModels != nil {
		base.VoiceModels = normalizeVoiceModels(overlay.VoiceModels)
	}
	if overlay.DisabledSkills != nil {
		base.DisabledSkills = normalizeSkillNameList(overlay.DisabledSkills)
	}
	if overlay.DisabledTools != nil {
		base.DisabledTools = toolshared.SanitizeDisabledTools(overlay.DisabledTools)
	}
	if overlay.SubagentDisabledTools != nil {
		base.SubagentDisabledTools = sanitizeSubagentDisabledTools(overlay.SubagentDisabledTools)
	}
	if overlay.DisabledContext != nil {
		base.DisabledContext = cloneStringSlice(overlay.DisabledContext)
	}
	// DisabledPlugins：non-nil overlay 整体替换（含空切片表示“插件全部启用”）；
	// nil 表示字段没携带，保留 base——否则一次旧前端保存就会把禁用名单洗掉。
	if overlay.DisabledPlugins != nil {
		base.DisabledPlugins = plugin.NormalizeIDList(overlay.DisabledPlugins)
	}
	// HiddenModes：non-nil overlay 整体替换（含空切片表示“全部可见”）；nil 表示
	// 字段没携带，保留 base。赋值前清洗：只留可关闭的页面键，chat 与 settings
	// 永不隐藏，未知键丢弃。
	if overlay.HiddenModes != nil {
		base.HiddenModes = sanitizeHiddenModes(overlay.HiddenModes)
	}
	if overlay.LLMRetries > 0 {
		base.LLMRetries = overlay.LLMRetries
	}
	applyValidationPreferences(&base, &overlay)
	if overlay.AutoUpdate != nil {
		base.AutoUpdate = overlay.AutoUpdate
	}
	if overlay.SkippedUpdates != nil {
		base.SkippedUpdates = cloneStringSlice(overlay.SkippedUpdates)
	}
	// GitHubToken 也走“非空 overlay 胜”的常规口径（与 UserAgent 同）：空 overlay 表示
	// 字段没携带，保留 base，避免旧配置中的 token 在读取或合并时被抹掉；
	// 清空只能经 SaveConfig 的显式写入（那里无条件采信请求值，含空串）。
	if strings.TrimSpace(overlay.GitHubToken) != "" {
		base.GitHubToken = strings.TrimSpace(overlay.GitHubToken)
	}
	// Background image filename is stored verbatim (it is set by
	// SaveBackgroundImage, not by SaveConfig overlay from the frontend).
	// Opacity is normalized and clamped to [0, 1].
	if strings.TrimSpace(overlay.BackgroundImage) != "" {
		base.BackgroundImage = strings.TrimSpace(overlay.BackgroundImage)
	}
	// BackgroundOpacity: overlay wins whenever it is non-zero. A zero overlay
	// means "frontend didn't include the field" (legacy/older build), so we
	// keep whatever was already on base (which itself defaulted to 0.15 in
	// defaultConfigState). This avoids accidentally resetting the user's
	// chosen opacity when an older frontend round-trips a partial config.
	if overlay.BackgroundOpacity != 0 {
		base.BackgroundOpacity = clampBackgroundOpacity(overlay.BackgroundOpacity)
	}
	if strings.TrimSpace(overlay.AutoCompactMethod) != "" {
		base.AutoCompactMethod = overlay.AutoCompactMethod
	}
	base.AutoCompactMethod = normalizeAutoCompactMethod(base.AutoCompactMethod)
	// CompactThreshold: same pattern — zero overlay means "field absent",
	// so base (which defaulted to defaultCompactThreshold) is preserved.
	// Non-zero values are clamped to [0.2, 0.95] so a misconfigured value
	// cannot starve the model of reply budget or trigger thrashing.
	if overlay.CompactThreshold != 0 {
		base.CompactThreshold = clampCompactThreshold(overlay.CompactThreshold)
	}
	if strings.TrimSpace(overlay.CompactThresholdMode) != "" {
		base.CompactThresholdMode = overlay.CompactThresholdMode
	}
	base.CompactThresholdMode = normalizeCompactThresholdMode(base.CompactThresholdMode)
	if overlay.CompactThresholdTokens != 0 {
		base.CompactThresholdTokens = clampCompactThresholdTokens(overlay.CompactThresholdTokens)
	}
	// CompactTimeoutSeconds: same zero-means-absent pattern. Non-zero values
	// are clamped to [30, 3600] so an edit cannot hang the app on compaction
	// forever or choke a legitimately slow long-context provider.
	if overlay.CompactTimeoutSeconds != 0 {
		base.CompactTimeoutSeconds = clampCompactTimeoutSeconds(overlay.CompactTimeoutSeconds)
	}
	applyConfigFontSizes(&base, &overlay)
	if overlay.WindowWidth > 0 && overlay.WindowHeight > 0 {
		base.WindowWidth = overlay.WindowWidth
		base.WindowHeight = overlay.WindowHeight
	}
	if base.APIFormat == "" {
		base.APIFormat = apiFormatOpenAIChat
	}
	// 空值保持为空：base 的模型字段是请求级派生值，没有可展开的模型时就该
	// 缺席（调用方据此报 "model is required"），不能在这里补默认值。
	if base.ReasoningTag != "" {
		base.ReasoningTag = normalizeReasoningTag(base.ReasoningTag)
	}
	if base.ReasoningEffort != "" {
		base.ReasoningEffort = normalizeReasoningEffort(base.ReasoningEffort)
	}
	for i := range base.Models {
		base.Models[i] = normalizeModelEntry(base.Models[i])
	}
	if goruntime.GOOS == "windows" {
		base.GitBashPath = resolveGitBashPath(base.GitBashPath)
	}
	normalizeModelAuth(&base)
	return base
}

func normalizeReasoningTag(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return defaultReasoningTag
	}
	return value
}

// normalizeAPIKeys 归一化 key 池:去除空白、空项并按出现顺序去重。
func normalizeAPIKeys(keys []string) []string {
	out := make([]string, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	return out
}

// syncAPIKeyFields 保持 APIKey 与 APIKeys 的一致性:池非空时 APIKey 镜像
// 第一个条目(最高优先级);池为空但旧 APIKey 存在时用旧值构造池;两者
// 皆空时清空。
func syncAPIKeyFields(cfg *ConfigState) {
	if cfg.AuthType == authChatGPTOAuth {
		normalizeModelAuth(cfg)
		return
	}
	if len(cfg.APIKeys) > 0 {
		cfg.APIKeys = normalizeAPIKeys(cfg.APIKeys)
		cfg.APIKey = cfg.APIKeys[0]
		return
	}
	if k := strings.TrimSpace(cfg.APIKey); k != "" {
		cfg.APIKeys = []string{k}
		cfg.APIKey = k
		return
	}
	cfg.APIKeys = nil
}

// maxCustomHeaders caps the per-model custom header count so a pathological
// config cannot bloat every outbound request.
const maxCustomHeaders = 32

// managedHeaderNames 是 HTTP 传输层自管的头（连接语义、分帧、路由）。配置它们
// 会破坏请求本身，normalizeCustomHeaders 一律丢弃。
var managedHeaderNames = map[string]struct{}{
	"Host":                {},
	"Content-Length":      {},
	"Connection":          {},
	"Transfer-Encoding":   {},
	"Keep-Alive":          {},
	"Proxy-Authenticate":  {},
	"Proxy-Authorization": {},
	"Te":                  {},
	"Trailer":             {},
	"Upgrade":             {},
}

// normalizeCustomHeaders 清洗配置的自定义请求头：键值去除空白、丢弃空项与
// 传输层自管头（Host/Content-Length/Connection 等）、键按 net/http 规则归一化
// （x-api-version → X-Api-Version）并去重（大小写冲突时字典序首个胜出，行为
// 确定）、校验键值合法性（httpguts），最多保留 maxCustomHeaders 条。空结果
// 返回 nil，避免空 map 残留在配置里。它是自定义头的唯一归一化边界：
// mergeConfig 存储、适配器 transport 与请求构造点共用同一份语义。
func normalizeCustomHeaders(headers map[string]string) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make(map[string]string, len(headers))
	for _, raw := range keys {
		key := textproto.CanonicalMIMEHeaderKey(strings.TrimSpace(raw))
		value := strings.TrimSpace(headers[raw])
		if key == "" || value == "" {
			continue
		}
		if _, managed := managedHeaderNames[key]; managed {
			continue
		}
		if !httpguts.ValidHeaderFieldName(key) || !httpguts.ValidHeaderFieldValue(value) {
			continue
		}
		if _, exists := out[key]; exists {
			continue
		}
		if len(out) >= maxCustomHeaders {
			break
		}
		out[key] = value
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// customHeaderNames 返回自定义头键的有序列表，供脱敏视图（本地 API 服务）
// 展示“配置了哪些头”而不泄漏值。
func customHeaderNames(headers map[string]string) []string {
	normalized := normalizeCustomHeaders(headers)
	if normalized == nil {
		return []string{}
	}
	names := make([]string, 0, len(normalized))
	for key := range normalized {
		names = append(names, key)
	}
	sort.Strings(names)
	return names
}

// syncModelAPIKeyFields 是 syncAPIKeyFields 的 ModelConfig 版本。
func syncModelAPIKeyFields(m *ModelConfig) {
	if m.AuthType == authChatGPTOAuth {
		m.ProviderName = chatGPTProviderName
		if m.ContextWindow <= 0 {
			m.ContextWindow = chatGPTContextWindow
		}
		m.APIKey = ""
		m.APIKeys = nil
		m.CustomHeaders = nil
		m.BaseURL = "https://api.openai.com/v1"
		m.APIFormat = apiFormatOpenAIResponses
		return
	}
	if len(m.APIKeys) > 0 {
		m.APIKeys = normalizeAPIKeys(m.APIKeys)
		m.APIKey = m.APIKeys[0]
		return
	}
	if k := strings.TrimSpace(m.APIKey); k != "" {
		m.APIKeys = []string{k}
		m.APIKey = k
		return
	}
	m.APIKeys = nil
}

// resolveKeyPool 返回配置生效的 key 池(按优先级从高到低)。无池时回退到
// 旧 APIKey 字段构造单元素池,保证老配置兼容。
func resolveKeyPool(cfg ConfigState) []string {
	if len(cfg.APIKeys) > 0 {
		return cfg.APIKeys
	}
	if k := strings.TrimSpace(cfg.APIKey); k != "" {
		return []string{k}
	}
	return nil
}

func (a *App) GetConfig() (ConfigState, error) {
	if err := a.ensureInitialized(); err != nil {
		return ConfigState{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return cloneConfig(a.config), nil
}

func (a *App) SaveConfig(req ConfigState) error {
	req = cloneConfig(req)
	return a.saveSettingsConfig(func(current *ConfigState) error {
		*current = settingsConfig(*current, req)
		return nil
	})
}

// saveSettingsConfig shares the config transaction and runtime updates between
// full settings imports and a native page's changes against its opening state.
func (a *App) saveSettingsConfig(update func(*ConfigState) error) error {
	if err := a.ensureInitialized(); err != nil {
		return err
	}
	var cfg ConfigState
	var proxyChanged, allowPrivateChanged bool
	if err := a.commitConfig(func(next *ConfigState) error {
		before := *next
		if err := update(next); err != nil {
			return err
		}
		proxyChanged = normalizeProxyMode(before.ProxyMode) != next.ProxyMode || strings.TrimSpace(before.ProxyURL) != next.ProxyURL || strings.TrimSpace(before.ProxyNoProxy) != next.ProxyNoProxy
		allowPrivateChanged = before.allowPrivateNetworkEnabled() != next.allowPrivateNetworkEnabled()
		cfg = cloneConfig(*next)
		return nil
	}); err != nil {
		return err
	}
	if proxyChanged && a.ctx != nil {
		// Drop cached Transports immediately so idle connections through the
		// old proxy are released instead of lingering up to IdleConnTimeout.
		invalidateProxyTransportCache()
	}
	// 全量重启（连 stdio 服务端一起）而不是只重连 http/sse：私网许可只影响那两种
	// 传输，但重启只有这一条路径，为省一点收益再分叉一条重组逻辑不划算。
	if (proxyChanged || allowPrivateChanged) && a.ctx != nil {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("RestartMcpServers after network config change panicked: %v\n%s", r, debug.Stack())
					a.emit("config:warning", map[string]any{
						"field":   "mcp",
						"message": fmt.Sprintf("MCP servers failed to restart after network config change: %v", r),
					})
				}
			}()
			_ = a.RestartMcpServers()
		}()
	}

	// Validate gitBashPath on Windows: if set but invalid, warn the user.
	if goruntime.GOOS == "windows" && cfg.GitBashPath != "" {
		if info, err := os.Stat(cfg.GitBashPath); err != nil || info.IsDir() {
			a.emit("config:warning", map[string]any{
				"field":   "gitBashPath",
				"message": "The configured Git Bash path does not exist or is a directory. command will fall back to auto-detection or PowerShell.",
			})
		}
	}
	return nil
}

func (a *App) TestModelConnection(model ModelConfig) error {
	cfg := a.configForModelEntry(model)
	// 连接测试只报告第一次响应。默认的重试预算会把一个确定性 400 退避成
	// 半分钟才报错，用户看到的是「点了没反应」；配错 key/地址该立刻说清楚。
	cfg.LLMRetries = 0
	if cfg.Model == "" {
		return errors.New("model is required")
	}
	if !hasModelCredential(cfg) {
		return missingModelCredentialError()
	}
	ctx := context.Background()
	if a.ctx != nil {
		ctx = a.ctx
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	testMaxTokens := cfg.MaxTokens
	if testMaxTokens <= 0 {
		testMaxTokens = defaultMaxTokensForAPIFormat(cfg.APIFormat)
	}
	_, err := a.completeModelText(ctx, cfg, cfg.Model, []openai.ChatCompletionMessage{{
		Role:    openai.ChatMessageRoleUser,
		Content: "Reply only with OK.",
	}}, testMaxTokens)
	return err
}

// ── Effective config ─────────────────────────────────────────

// runtimeConfig applies host defaults to a copy, never to persistable state.
func (a *App) runtimeConfig(cfg ConfigState) ConfigState {
	if a.runtime.workspace != "" {
		cfg.Workspace = a.runtime.workspace
	}
	return cfg
}

func (a *App) effectiveConfig(overlay ConfigState) ConfigState {
	a.mu.Lock()
	base := cloneConfig(a.config)
	a.mu.Unlock()
	return mergeConfig(expandLastUsedModel(a.runtimeConfig(base)), overlay)
}

// ── 最近使用模型（models[] 里的一条）─────────────────────────

// ModelIdentity 记录模型来源：providerName + model id，OAuth 模型另按账号区分，
// 其余按 baseUrl 区分同分组下的不同来源。不复制连接字段与密钥（否则又是第二份
// 会漂移的模型配置）。
type ModelIdentity struct {
	ProviderName   string `json:"providerName,omitempty"`
	Model          string `json:"model"`
	OAuthAccountID string `json:"oauthAccountId,omitempty"`
	BaseURL        string `json:"baseUrl,omitempty"`
}

// normalizeIdentityBaseURL 让同一地址的写法差异（首尾空格、末尾斜杠）不产生
// 第二个来源；空值仍表示未设置（按协议取默认地址）。
func normalizeIdentityBaseURL(value string) string {
	value = strings.TrimSpace(value)
	// 只折叠协议和主机名。保留路径转义、查询参数及用户信息的大小写。
	end := len(value)
	if i := strings.IndexAny(value, "?#"); i >= 0 {
		end = i
	}
	base := strings.TrimRight(value[:end], "/")
	if scheme, rest, ok := strings.Cut(base, "://"); ok {
		authority, _, _ := strings.Cut(rest, "/")
		hostStart := strings.LastIndexByte(authority, '@') + 1
		host := authority[hostStart:]
		if lowerScheme, lowerHost := strings.ToLower(scheme), strings.ToLower(host); lowerScheme != scheme || lowerHost != host {
			base = lowerScheme + "://" + authority[:hostStart] + lowerHost + rest[len(authority):]
		}
	}
	return base + value[end:]
}

// Identity returns the same source identity used by the model registry.
func (m ModelConfig) Identity() ModelIdentity { return identityOfModel(m) }

func identityOfModel(m ModelConfig) ModelIdentity {
	return ModelIdentity{ProviderName: strings.TrimSpace(m.ProviderName), Model: strings.TrimSpace(m.Model), OAuthAccountID: m.OAuthAccountID, BaseURL: normalizeIdentityBaseURL(m.BaseURL)}
}

// migrateLegacyModelFields 把旧版 config.json 的顶层模型字段收敛成新形状：先按身份
// 到 models[] 里反查；反查不到（旧配置的 models[] 为空，或那条模型已被删）而顶层又
// 带着可用密钥时，先把顶层字段物化成一条 preset 再指向它。
//
// 物化这一步不能省：顶层字段只有两个写入方（/api/v1/models/activate，以及 2026-09
// 之前设置页的"使用"按钮），而 stripModelFields 紧跟着就会清空它们、随后任意一次
// 保存都以新形状落盘——不物化等于把用户的模型、地址与密钥一起静默抹掉（文件里没有
// 第二份，也没有备份）。没有密钥时不物化：旧版的顶层字段当年只有配上密钥才跑得
// 通（发送会报缺 key），凭一份空密钥凭空多出一条 preset 只会污染模型列表。
func migrateLegacyModelFields(cfg *ConfigState, legacy ConfigState) {
	identity := ModelIdentity{ProviderName: legacy.ProviderName, Model: legacy.Model, BaseURL: normalizeIdentityBaseURL(legacy.BaseURL)}
	if strings.TrimSpace(identity.Model) == "" {
		return
	}
	if matched := normalizeModelIdentity(cfg.Models, identity); matched != nil {
		cfg.LastUsedModel = matched
		return
	}
	if len(resolveKeyPool(legacy)) == 0 {
		return
	}
	entry := modelEntryFromLegacyFields(legacy)
	cfg.Models = append(cfg.Models, entry)
	migrated := identityOfModel(entry)
	cfg.LastUsedModel = &migrated
}

// modelEntryFromLegacyFields 把旧版顶层模型字段整条搬成一条 preset（字段一对一，
// 密钥池与镜像字段按同一条规则同步）。
func modelEntryFromLegacyFields(legacy ConfigState) ModelConfig {
	entry := ModelConfig{
		ProviderName:    strings.TrimSpace(legacy.ProviderName),
		APIFormat:       normalizeAPIFormat(legacy.APIFormat),
		BaseURL:         strings.TrimSpace(legacy.BaseURL),
		APIKey:          strings.TrimSpace(legacy.APIKey),
		APIKeys:         cloneStringSlice(legacy.APIKeys),
		Model:           strings.TrimSpace(legacy.Model),
		MaxTokens:       legacy.MaxTokens,
		ContextWindow:   legacy.ContextWindow,
		TokenParam:      normalizeTokenParam(legacy.TokenParam),
		CustomHeaders:   normalizeCustomHeaders(legacy.CustomHeaders),
		ReasoningTag:    normalizeReasoningTag(legacy.ReasoningTag),
		ReasoningEffort: normalizeReasoningEffort(legacy.ReasoningEffort),
	}
	if legacy.VisionCapable != nil {
		vision := *legacy.VisionCapable
		entry.VisionCapable = &vision
	}
	syncModelAPIKeyFields(&entry)
	return entry
}

func (a ModelIdentity) Equal(b ModelIdentity) bool { return sameModelIdentity(a, b) }

func sameModelIdentity(a, b ModelIdentity) bool {
	if !sameModelSource(a, b) {
		return false
	}
	// OAuth 模型按账号区分，地址固定由协议决定；旧身份不带 baseUrl 也应命中。
	if a.OAuthAccountID != "" || b.OAuthAccountID != "" {
		return true
	}
	return normalizeIdentityBaseURL(a.BaseURL) == normalizeIdentityBaseURL(b.BaseURL)
}

// sameModelSource 比较加入 baseUrl 之前的身份字段。历史落盘的最近使用、
// 子代理选择和旧任务只带这三项，回退匹配沿用它们。
func sameModelSource(a, b ModelIdentity) bool {
	return strings.EqualFold(strings.TrimSpace(a.ProviderName), strings.TrimSpace(b.ProviderName)) && strings.EqualFold(strings.TrimSpace(a.Model), strings.TrimSpace(b.Model)) && a.OAuthAccountID == b.OAuthAccountID
}

// legacyModelIDIdentity 固定旧版身份 JSON 的字段，老条目的 modelId 由它哈希
// 得到；baseUrl 加入身份后不能改变已经算出来的 ID。
type legacyModelIDIdentity struct {
	ProviderName   string `json:"providerName,omitempty"`
	Model          string `json:"model"`
	OAuthAccountID string `json:"oauthAccountId,omitempty"`
}

// Legacy presets need the same ID even across read-only restarts before the
// next config save. New entries always get a fresh ID, even on name reuse.
func presetID(m ModelConfig) string {
	if m.ModelID != "" || m.Model == "" {
		return m.ModelID
	}
	data, _ := json.Marshal(legacyModelIDIdentity{ProviderName: strings.TrimSpace(m.ProviderName), Model: strings.TrimSpace(m.Model), OAuthAccountID: m.OAuthAccountID})
	sum := sha256.Sum256(data)
	return fmt.Sprintf("m_%x", sum[:12])
}

// Duplicate legacy IDs need a stable replacement before any write-back. Keep
// the original ID for the first entry; later ones can include source identity.
func duplicatePresetID(base string, identity ModelIdentity, sequence int) string {
	data, _ := json.Marshal(struct {
		Base     string
		Identity ModelIdentity
		Sequence int
	}{base, identity, sequence})
	sum := sha256.Sum256(data)
	return fmt.Sprintf("m_%x", sum[:12])
}

// Resolve the preset before a protocol default replaces its empty address.
func (cfg *ConfigState) fillDefaultModelURL() {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		cfg.defaultURLPresetID = activePresetID(*cfg)
		cfg.BaseURL = defaultBaseURLForAPIFormat(cfg.APIFormat)
	}
}

func activePresetID(cfg ConfigState) string {
	if cfg.defaultURLPresetID != "" {
		return cfg.defaultURLPresetID
	}
	identity := ModelIdentity{ProviderName: cfg.ProviderName, Model: cfg.Model, OAuthAccountID: cfg.OAuthAccountID, BaseURL: cfg.BaseURL}
	if i := exactModelIndex(cfg.Models, identity); i >= 0 {
		return presetID(cfg.Models[i])
	}
	return ""
}

func presetIndex(models []ModelConfig, id string) int {
	for i, m := range models {
		if id != "" && presetID(m) == id {
			return i
		}
	}
	return -1
}

func appendModelEntry(cfg *ConfigState, model ModelConfig) string {
	model.ModelID = "m_" + newID()
	cfg.Models = append(cfg.Models, model)
	return model.ModelID
}

// identityPointsToModel 判断一份落盘身份是否指向 models[index]：完整身份精确
// 比较；旧数据没有 baseUrl 时，只有三字段唯一命中该条目才算。
func identityPointsToModel(models []ModelConfig, id ModelIdentity, index int) bool {
	if index < 0 || index >= len(models) {
		return false
	}
	if sameModelIdentity(id, identityOfModel(models[index])) {
		return true
	}
	if normalizeIdentityBaseURL(id.BaseURL) != "" {
		return false
	}
	legacy, ambiguous := legacyModelIndex(models, id)
	return !ambiguous && legacy == index
}

// replaceModelEntry keeps the saved subagent override attached to the entry
// through identity changes in either the native editor or the API.
func replaceModelEntry(cfg *ConfigState, index int, model ModelConfig) {
	previous := cfg.Models[index]
	model.ModelID = presetID(previous)
	if selection := cfg.LastSubagentModel; selection != nil && identityPointsToModel(cfg.Models, selection.Model, index) {
		selection.Model = identityOfModel(model)
	}
	cfg.Models[index] = model
}

func removeModelEntry(cfg *ConfigState, index int) {
	if cfg.LastUsedModel != nil && identityPointsToModel(cfg.Models, *cfg.LastUsedModel, index) {
		cfg.LastUsedModel = nil
	}
	if choice := cfg.LastSubagentModel; choice != nil && identityPointsToModel(cfg.Models, choice.Model, index) {
		cfg.LastSubagentModel = nil
	}
	cfg.Models = append(cfg.Models[:index], cfg.Models[index+1:]...)
}

func exactModelIndex(models []ModelConfig, id ModelIdentity) int {
	for i, m := range models {
		if sameModelIdentity(identityOfModel(m), id) {
			return i
		}
	}
	return -1
}

// legacyModelIndex 按旧三字段身份（providerName + model + OAuth 账号）定位。
// 只有唯一命中才返回条目；同身份已有多个来源时 ambiguous 为 true，不猜。
func legacyModelIndex(models []ModelConfig, id ModelIdentity) (index int, ambiguous bool) {
	index = -1
	for i := range models {
		if !sameModelSource(identityOfModel(models[i]), id) {
			continue
		}
		if index >= 0 {
			return -1, true
		}
		index = i
	}
	return index, false
}

// storedModelIndex 定位落盘时记录的身份：先按完整身份（含 baseUrl）匹配，
// 旧数据没有 baseUrl 时按三字段唯一回退。找不到或有歧义返回 -1。
func storedModelIndex(models []ModelConfig, id ModelIdentity) int {
	if index := exactModelIndex(models, id); index >= 0 {
		return index
	}
	if normalizeIdentityBaseURL(id.BaseURL) != "" {
		return -1
	}
	index, ambiguous := legacyModelIndex(models, id)
	if ambiguous {
		return -1
	}
	return index
}

// modelIndexByIdentity 按身份定位 models[] 里的一条：先 provider + model 全匹配
// （不区分大小写、忽略首尾空格），失败再退一步只按 model id 匹配——用户改了
// provider 标签不该让"最近使用"失效。找不到返回 -1。
func modelIndexByIdentity(models []ModelConfig, id ModelIdentity) int {
	// An empty provider is also a valid identity. Only legacy records that
	// no longer match any entry need the provider-label fallback below.
	if index := exactModelIndex(models, id); index >= 0 {
		return index
	}
	if normalizeIdentityBaseURL(id.BaseURL) == "" {
		if index, ambiguous := legacyModelIndex(models, id); ambiguous {
			return -1
		} else if index >= 0 {
			return index
		}
	}
	model := strings.TrimSpace(id.Model)
	if model == "" {
		return -1
	}
	provider := strings.TrimSpace(id.ProviderName)
	baseURL := normalizeIdentityBaseURL(id.BaseURL)
	fallback := -1
	for i := range models {
		if id.OAuthAccountID != "" && models[i].OAuthAccountID != id.OAuthAccountID {
			continue
		}
		// Older OAuth entries encoded the account in their provider label.
		if id.OAuthAccountID == "" && strings.HasPrefix(provider, "ChatGPT · ") && models[i].OAuthAccountID != strings.TrimPrefix(provider, "ChatGPT · ") {
			continue
		}
		if baseURL != "" && normalizeIdentityBaseURL(models[i].BaseURL) != baseURL {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(models[i].Model), model) {
			continue
		}
		// A renamed provider may fall back only to a unique source. The same
		// model name can now occur at multiple endpoints (or providers).
		if fallback >= 0 {
			return -1
		}
		fallback = i
	}
	return fallback
}

// normalizeModelIdentity 把身份收敛到 models[] 里真实存在的那一条（顺带归一
// provider 写法）；解析不到返回 nil，调用方保留原值。
func normalizeModelIdentity(models []ModelConfig, id ModelIdentity) *ModelIdentity {
	index := modelIndexByIdentity(models, id)
	if index < 0 {
		return nil
	}
	identity := identityOfModel(models[index])
	return &identity
}

// WithChatModel builds a complete session snapshot, including empty fields.
func (cfg ConfigState) WithChatModel(m ModelConfig) ConfigState {
	stripModelFields(&cfg)
	applyModelEntry(&cfg, m)
	id := identityOfModel(m)
	cfg.LastUsedModel = &id
	return cfg
}

// applyModelEntry 把一条模型配置展开到请求级模型字段上。SwitchModel 与
// expandLastUsedModel 共用这一处，避免两处各列一份字段表而漂移。
func applyModelEntry(cfg *ConfigState, m ModelConfig) {
	cfg.defaultURLPresetID = ""
	syncModelAPIKeyFields(&m)
	cfg.AuthType = m.AuthType
	cfg.OAuthAccountID = m.OAuthAccountID
	cfg.ProviderName = strings.TrimSpace(m.ProviderName)
	cfg.APIFormat = normalizeAPIFormat(m.APIFormat)
	cfg.BaseURL = strings.TrimSpace(m.BaseURL)
	cfg.APIKey = strings.TrimSpace(m.APIKey)
	cfg.APIKeys = cloneStringSlice(m.APIKeys)
	cfg.Model = strings.TrimSpace(m.Model)
	cfg.MaxTokens = m.MaxTokens
	// ContextWindow 为 0（旧配置没填）时保持 base 现值；消费方对 0 有自己的
	// 兜底（compactThresholdLimit / 前端显示都按模型条目里的值走）。
	if m.ContextWindow > 0 {
		cfg.ContextWindow = m.ContextWindow
	}
	cfg.TokenParam = m.TokenParam
	cfg.CustomHeaders = normalizeCustomHeaders(m.CustomHeaders)
	cfg.ReasoningTag = normalizeReasoningTag(m.ReasoningTag)
	cfg.VisionCapable = m.VisionCapable
	cfg.ReasoningEffort = normalizeReasoningEffort(m.ReasoningEffort)
	syncAPIKeyFields(cfg)
}

// configForModelEntry 造一份“网络字段取当前配置、模型字段取给定条目”的请求配置。
// 这是从一条 ModelConfig 造请求配置的唯一路径：“测试连接”（TestModelConnection）
// 以前自己手抄一份字段表，加一个模型字段时只有聊天主路径会生效——设置里能配、
// 聊天里也生效，偏偏这条路用不上。
func (a *App) configForModelEntry(model ModelConfig) ConfigState {
	cfg := a.effectiveConfig(ConfigState{})
	// 模型字段整段换掉：applyModelEntry 在条目没填 ContextWindow（0）时会保留
	// 基底现值，而基底那份窗口可能来自另一个模型，所以先清零再套用。
	cfg.ContextWindow = 0
	applyModelEntry(&cfg, model)
	return cfg
}

// expandLastUsedModel 返回把"最近使用模型"展开进模型字段后的配置。没有
// lastUsedModel（或身份已失效）时模型字段保持为空，调用方据此报
// "model is required"。不改动传入的 cfg。
func expandLastUsedModel(cfg ConfigState) ConfigState {
	if cfg.LastUsedModel == nil {
		return cfg
	}
	index := modelIndexByIdentity(cfg.Models, *cfg.LastUsedModel)
	if index < 0 {
		return cfg
	}
	applyModelEntry(&cfg, cfg.Models[index])
	return cfg
}

// stripModelFields 清空请求级模型字段：保证它们既不进 config.json，也不留在
// a.config 里（单一来源是 models[] + lastUsedModel）。
func stripModelFields(cfg *ConfigState) {
	cfg.defaultURLPresetID = ""
	cfg.AuthType = ""
	cfg.OAuthAccountID = ""
	cfg.ProviderName = ""
	cfg.APIFormat = ""
	cfg.BaseURL = ""
	cfg.APIKey = ""
	cfg.APIKeys = nil
	cfg.Model = ""
	cfg.MaxTokens = 0
	cfg.ContextWindow = 0
	cfg.TokenParam = ""
	cfg.CustomHeaders = nil
	cfg.ReasoningTag = ""
	cfg.VisionCapable = nil
	cfg.ReasoningEffort = ""
}

// convergeLastUsedModel 清掉在 models[] 里解析不到的悬空身份：这种身份展开永远落空
// （等价于"没有最近使用模型"），留着还会让界面把"最近使用"指着一条不存在的模型。
// 所有写入方经 commitConfig 收敛；设置保存与局部更新共享这条不变式。
//
// 同一不变式的收敛必须收口在这里给两边共用：只在一边清理，另一边就会把悬空身份落盘，
// 于是 HTTP API 会话与计划任务回落直接报 "model is required"（界面自己因为还有 Tab
// 快照、下次切模型/发送又会重写身份，看不出问题）。
func convergeLastUsedModel(cfg *ConfigState) {
	if cfg.LastUsedModel != nil {
		cfg.LastUsedModel = normalizeModelIdentity(cfg.Models, *cfg.LastUsedModel)
	}
}

// configForWorkspace returns a request-scoped config whose primary workspace is
// explicitly pinned by the caller. UI workspace explorers use this boundary so
// a request cannot accidentally resolve a relative path against another Tab's
// active workspace. An empty workspace preserves the legacy active-config
// behavior used by model-facing tools and compatibility bindings.
func (a *App) configForWorkspace(workspace string) (ConfigState, error) {
	if err := a.ensureInitialized(); err != nil {
		return ConfigState{}, err
	}
	cfg := a.effectiveConfig(ConfigState{})
	if strings.TrimSpace(workspace) == "" {
		return cfg, nil
	}
	root, err := pathutil.RootFromConfig(workspace)
	if err != nil {
		return ConfigState{}, err
	}
	cfg.Workspace = root
	// An explicitly pinned explorer request is confined to this workspace;
	// session-level extra roots must not change its path boundary.
	cfg.ExtraRoots = nil
	return cfg, nil
}

func (a *App) effectiveConfigSafe() ConfigState {
	if err := a.ensureInitialized(); err != nil {
		return defaultConfigState()
	}
	return a.effectiveConfig(ConfigState{})
}

// updateNetworkConfig returns a proxy configuration used only by the
// self-update flow. Updates always prefer the detected system proxy and fall
// back to a direct connection when no usable system/environment proxy exists.
// It intentionally does not mutate or reuse the user's configured proxy mode.
func updateNetworkConfig(cfg ConfigState) ConfigState {
	cfg.ProxyMode = proxyModeSystem
	cfg.ProxyURL = ""
	cfg.ProxyNoProxy = ""
	if !resolveProxy(cfg).status.Enabled {
		cfg.ProxyMode = proxyModeOff
	}
	return cfg
}
