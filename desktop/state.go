// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// uiPrefs holds the UI preferences that survive restarts: appearance, rail
// geometry, section folding and the welcome-page avatar. It lives next to the
// agent data directory.
type uiPrefs struct {
	Appearance        string  `json:"appearance,omitempty"`
	Palette           int     `json:"palette"`
	TopNavigation     bool    `json:"topNavigation,omitempty"`
	RailExpanded      bool    `json:"railExpanded"`
	RailWidth         float32 `json:"railWidth"`
	RailWorkspaceOpen bool    `json:"railWorkspaceOpen"`
	// RailGroupOpen remembers which workspaces show their sessions in the rail's
	// tree. A workspace without an entry follows the current one: only the
	// workspace in use is open, so a long history stays a short list.
	RailGroupOpen        map[string]bool `json:"railGroupOpen,omitempty"`
	HideWelcomeAvatar    bool            `json:"hideWelcomeAvatar,omitempty"`
	ShowThinking         bool            `json:"showThinking,omitempty"`
	ShowPromptRail       bool            `json:"showPromptRail"`
	Avatar               string          `json:"avatar"`
	RecentModels         []string        `json:"recentModels"`
	LastToolMode         string          `json:"lastToolMode,omitempty"`
	RecentSubagentModels []string        `json:"recentSubagentModels,omitempty"`
	RecentWorkspaces     []string        `json:"recentWorkspaces,omitempty"`
	TreeWidth            float32         `json:"treeWidth"`
	SeenReleaseNotes     string          `json:"seenReleaseNotes"`
	DismissedUpdateTag   string          `json:"dismissedUpdateTag"`
	// AutostartInitialized gates the one-time default, not the current OS state.
	AutostartInitialized bool   `json:"autostartInitialized"`
	VoiceInputEnabled    bool   `json:"voiceInputEnabled,omitempty"`
	VoiceModelID         string `json:"voiceModelId,omitempty"`
	VoiceHotkey          string `json:"voiceHotkey,omitempty"`
	// CloseToTray parks the window in the tray instead of quitting. It defaults
	// on and is written out either way: `omitempty` would drop an explicit false
	// and read back as the default, so turning it off could never stick.
	CloseToTray bool `json:"closeToTray"`
	// VoiceModifierLeft and VoiceModifierRight decide which physical sides of
	// Ctrl/Alt/Shift/Win satisfy a hotkey modifier. Both are on by default, so a
	// chord never has to pin a side.
	VoiceModifierLeft  bool           `json:"voiceModifierLeft"`
	VoiceModifierRight bool           `json:"voiceModifierRight"`
	VoiceInputDeviceID string         `json:"voiceInputDeviceId,omitempty"`
	Pet                petPreferences `json:"pet"`
}

func defaultPrefs() uiPrefs {
	return uiPrefs{Appearance: "dark", LastToolMode: backend.StandardMode, Palette: defaultPalette, RailWidth: railDefaultWidth, RailWorkspaceOpen: true, ShowPromptRail: true, Avatar: "whale", TreeWidth: treeDefaultWidth, VoiceHotkey: "Alt", VoiceModifierLeft: true, VoiceModifierRight: true, CloseToTray: true, Pet: petPreferences{Enabled: true, Size: 180}}
}

var prefsMu sync.Mutex

func (a *desktop) prefsPath() string {
	if a.core == nil {
		return ""
	}
	dir := a.core.AppDataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "native-ui.json")
}

func (a *desktop) loadPrefs() {
	a.prefs, a.prefsLoadErr = readPrefsFile(a.prefsPath())
	a.welcomeAvatarHidden.Set(a.prefs.HideWelcomeAvatar)
	a.syncThinkingPreview()
	if a.prefsLoadErr != nil {
		log.Print(a.prefsLoadErr)
	}
}

func readPrefsFile(path string) (uiPrefs, error) {
	if path == "" {
		return defaultPrefs(), nil
	}
	data, err := backend.ReadGlobalDocument(path)
	if err != nil {
		// Only a missing file establishes a new installation; other read errors
		// (including a dangling link) must not turn an existing opt-out back on.
		if os.IsNotExist(err) {
			if _, statErr := os.Lstat(path); os.IsNotExist(statErr) {
				return defaultPrefs(), nil
			}
		}
		p := defaultPrefs()
		p.AutostartInitialized = true
		return p, fmt.Errorf("could not load UI preferences; restore access to UI settings and restart Ally before saving: %w", err)
	}
	p := defaultPrefs()
	// Existing records predate the default-on behavior. Keep their OS state,
	// including an explicit opt-out, rather than enabling it during an upgrade.
	p.AutostartInitialized = true
	// Older records infer appearance from the palette when this field is absent.
	p.Appearance = ""
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\ufeff")), &p); err != nil {
		p = defaultPrefs()
		p.AutostartInitialized = true
		return p, fmt.Errorf("could not parse UI preferences; restart after restoring settings: %w", err)
	}
	if p.RailWidth < railMinWidth || p.RailWidth > railMaxWidth {
		p.RailWidth = railDefaultWidth
	}
	if p.TreeWidth < treeMinWidth || p.TreeWidth > treeMaxWidth {
		p.TreeWidth = treeDefaultWidth
	}
	if p.Avatar == "image" {
		p.Avatar = "glm"
	}
	if p.Avatar == "" {
		p.Avatar = "whale"
	}
	// Older builds stored the side inside the hotkey ("RightAlt") and defaulted
	// to a single side; both normalize to the side-less chord plus the global
	// modifier-side preference.
	if hotkey, ok := parseVoiceHotkey(p.VoiceHotkey); ok {
		p.VoiceHotkey = hotkey.String()
	} else {
		p.VoiceHotkey = "Alt"
	}
	if !p.VoiceModifierLeft && !p.VoiceModifierRight {
		p.VoiceModifierLeft, p.VoiceModifierRight = true, true
	}
	p.Pet.normalize()
	p.LastToolMode = backend.NormalizeToolMode(p.LastToolMode)
	p.RecentWorkspaces = workspaceHistoryRoots(p.RecentWorkspaces, nil)
	if len(p.RecentWorkspaces) > maxRecentWorkspaces {
		p.RecentWorkspaces = p.RecentWorkspaces[:maxRecentWorkspaces]
	}
	return p, nil
}

// savePrefs writes an owned snapshot asynchronously. Failures are reported
// without blocking the UI and retained for the quit/update save barrier.
func (a *desktop) savePrefs(notice ...string) <-chan error {
	a.publishViewPrefs()
	if a.prefsGeometryTimer != nil {
		a.prefsGeometryTimer.Stop()
		a.prefsGeometryTimer = nil
	}
	if a.core == nil {
		return nil
	}
	if a.page == "settings" && !a.committingSettings {
		a.prefsPending = true
		return nil
	}
	if err := a.prefsLoadErr; err != nil {
		// There is no queued write to retry. Report the refusal to callers
		// without making the quit/update barrier wait or fail indefinitely.
		a.prefsPending = false
		result := make(chan error, 1)
		result <- err
		return result
	}
	p := a.prefs
	p.RecentModels = append([]string(nil), p.RecentModels...)
	p.RecentSubagentModels = append([]string(nil), p.RecentSubagentModels...)
	p.RecentWorkspaces = append([]string(nil), p.RecentWorkspaces...)
	p.Pet = p.Pet.clone()
	// RailGroupOpen is the one remaining reference field, and the rail rewrites it
	// on the main thread (setRailGroupOpen) while this snapshot is marshalled off
	// it. Copy it here or the encoder races the writer on the same map.
	if p.RailGroupOpen != nil {
		open := make(map[string]bool, len(p.RailGroupOpen))
		for k, v := range p.RailGroupOpen {
			open[k] = v
		}
		p.RailGroupOpen = open
	}
	previous := a.prefsSaveTail
	done := make(chan struct{})
	a.prefsSaveTail = done
	a.prefsPending = false
	result := make(chan error, 1)
	path := a.prefsPath()
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		prefsMu.Lock()
		defer prefsMu.Unlock()
		if path == "" {
			result <- nil
			return
		}
		data, err := json.MarshalIndent(p, "", "  ")
		if err == nil {
			err = backend.WriteGlobalDocument(path, data)
		}
		a.writeFailures.record("prefs", err)
		result <- err
		if a.win != nil {
			a.win.Update(func() {
				if err != nil && a.prefsSaveTail == done {
					a.prefsPending = true
				}
				a.prefsSaveResult(err, notice)
			})
		}
	}()
	return result
}

// Split controls report every drag frame. Save the final geometry after the
// drag settles; any ordinary save or the quit/update barrier also flushes it.
func (a *desktop) scheduleGeometryPrefsSave() {
	if a.core == nil || a.win == nil {
		return
	}
	if a.prefsGeometryTimer != nil {
		a.prefsGeometryTimer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(300*time.Millisecond, func() {
		a.win.Update(func() {
			if a.prefsGeometryTimer != timer {
				return
			}
			a.prefsGeometryTimer = nil
			a.savePrefs()
		})
	})
	a.prefsGeometryTimer = timer
}

// roundStat mirrors one finished turn's numbers shown in the round footer.
type roundStat struct {
	CompletedAt string // RFC3339, including the time zone at completion
	LegacyTime  string // HH:mm from the old web UI
	DurationMS  int64
	// ModelDurationMS sums provider-call time and excludes local tool execution.
	ModelDurationMS int64
	Steps           *int // nil for history saved before step accounting.
	InputTokens     int
	OutputTokens    int
	CacheHit        int
	CacheMiss       int
	Done            bool
	AtReply         bool // Keep the footer here if the run resumes after waiting for children.
}

// retryInfo drives the retry banner above the composer.
type retryInfo struct {
	Attempt     int
	MaxAttempts int
	Error       string
	HTTPStatus  int
	KeyIndex    int
	TotalKeys   int
}

// mentionState holds the @-file menu: entries, loading state and the in-flight
// search cancellation.
type mentionState struct {
	Open    surfaceState
	Index   int
	Entries []backend.WorkspacePathEntry
	Meta    string
	Loading bool
	Cancel  context.CancelFunc
	Seq     int
}

// chatUI is per-conversation, non-persisted UI state. Message content stays in
// conversation.Messages; this only remembers what the reader expanded.
type chatUI struct {
	RoundAt        map[int]int
	roundVersion   uint64
	roundPlacement *ui.Signal[chatRowsKey]
	roundIndices   memoOf[roundIndexKey, []int]
	chatRowsMemo   memoOf[chatRowsKey, []chatRow]
	Round          map[int]*roundStat
	PromptOpen     map[int]bool

	PendingPrompt       bool
	PendingPromptIdx    int
	ToolOpen            map[string]bool
	toolShines          map[int]uikit.ActivityShine
	shineCleanup        time.Time
	groupScroll         map[string]*toolPanelScroll
	commandTrees        map[chatRow]*mountedCommandTree
	CommandDetails      map[string]*commandDetail
	GroupOpen           map[string]bool
	CmdOpen             surfaceState
	CmdIndex            int
	Mention             mentionState
	SessionsOpen        surfaceState
	SessionsIndex       int
	ModelOpen           bool
	ModelSearch         string
	ModelSection        int
	ContextOpen         surfaceState
	PromptPartsOpen     bool // the prompt's sections are detail: folded until the parent row is clicked
	ToolSchemaPartsOpen bool
	ToolUsageOpen       bool
	ExtraRootsOpen      bool
	ToolSettingsOpen    surfaceState
	ToolOverrideDraft   map[string]bool
	ToolDefaults        []string
	Retry               *retryInfo
	attempt             *responseAttempt
	supersededRunIDs    []string // Recent runs whose terminal events may still be queued.
	Git                 backend.GitStatus
	GitLoaded           bool
	gitRefresh          gitRefreshState
	Usage               backend.WorkspaceTokenUsage
	Breakdown           backend.ContextBreakdown
	FooterLoaded        bool
	FooterBusy          bool
	FooterPending       bool
	FooterDirty         bool // unstarted context preview invalidated by a source change
	CompactNote         string
	CompactBusy         bool
	compactResultWait   bool // Until the manual compaction result is applied in the window.
	CompactThinking     int
	AutoCompactInputs   []map[string]any // Non-nil only while an automatic summary is active.
	Search              chatSearch
	activity            *ui.Signal[chatActivity]
	footer              *ui.Signal[uint64]
	pickers             *ui.Signal[uint64]
	plan                viewData[planPanelData]
	card                *activityCard
	planScroll          *ui.ScrollState
	planSeen            []backend.PlanStep
	agents              agentPanel

	attachmentRevision *ui.Signal[uint64]

	DraftValue                         *ui.Signal[string]
	DraftCaret                         int
	caretChange                        *ui.Signal[uint64]
	RestoreCaret                       bool
	PasteImageText                     string
	HistoryIndex                       int
	HistoryDraft                       string
	WorkspaceHistory                   []string
	historyLoading, historyRecall      bool
	Timeline                           *transcriptTimeline
	timelineRows                       chatRowsKey
	ThinkingBytes                      int
	thinkingPreview                    string
	WaitingChildren, ParentInterrupted bool
	// Stream grows the row that is streaming: see appendStreamChunk.
	Stream *streamAccumulator
}

type deletePromptState struct {
	Open         surfaceState
	Conversation *conversation
	MessageIndex int
	History      historyKey
	Request      backend.TruncateSessionHistoryRequest
}

func newChatUI() chatUI {
	card := &activityCard{}
	return chatUI{
		Round:          map[int]*roundStat{},
		roundPlacement: ui.NewSignal(chatRowsKey{}),
		PromptOpen:     map[int]bool{},

		ToolOpen:  map[string]bool{},
		GroupOpen: map[string]bool{},
		card:      card,
		agents:    agentPanel{card: card},

		HistoryIndex: -1,
	}
}

func (t *conversation) uiState() *chatUI {
	if t.UI == nil {
		u := newChatUI()
		t.UI = &u
	}
	return t.UI
}

type proxyView struct {
	status backend.ProxyStatus
	note   string
	busy   bool
}

type apiView struct {
	baseURL, note string
	enabled, busy bool
}

type apiSettingsState struct {
	web      viewData[webViewState]
	webIP    viewValue[string]
	view     viewData[apiView]
	token    viewValue[string]
	port     viewValue[float64]
	baseline *backend.ApiServiceState
	revision uint64
}

// settingsForm holds input drafts and numeric mirrors for the settings tab.
// Config keeps the persisted values; numeric controls bind to float64 fields.
type settingsForm struct {
	headlessShell         *ui.Signal[int]
	AppearanceMode        int
	ProxyModeIndex        int
	Modules               map[string]int
	Tab                   string
	SessionLimitInput     string
	Retries               float64
	Concurrency           float64
	SubagentConcurrency   float64
	CompactTimeout        float64
	Threshold             float64
	ThresholdPercentInput string
	ThresholdMode         string
	ThresholdTokens       float64
	FontMessage           float64
	FontCode              float64
	FontTool              float64
	FontSub               float64
	FontAux               float64
	BgOpacity             float64
	AllowPrivate          bool
	AutoUpdate            bool
	SendSessionID         bool
	SendXSessionID        bool
	Autostart             bool
	Validation            map[string]bool

	proxy viewData[proxyView]
	api   apiSettingsState

	SessionHeaderConfirmOpen  surfaceState
	SessionHeaderToDisable    string
	ContextLoadingConfirmOpen surfaceState
	ContextLoadingToDisable   string
	BackgroundPath            *string
}

func (a *desktop) setProxyModeDraft(mode string) {
	idx := 0
	switch mode {
	case "system":
		idx = 1
	case "manual":
		idx = 2
	}
	if a.configDraft.ProxyMode != mode || a.settings.ProxyModeIndex != idx {
		a.configDraft.ProxyMode, a.settings.ProxyModeIndex = mode, idx
		a.touchUI("settings-network")
	}
}

func (a *desktop) syncSettingsForm() {
	f := &a.settings
	f.AppearanceMode = 0
	if !a.currentPalette().dark {
		f.AppearanceMode = 1
	}
	if a.prefs.Appearance == "auto" {
		f.AppearanceMode = 2
	}
	a.setProxyModeDraft(a.configDraft.ProxyMode)
	cfg := normalizeSettingsConfig(a.configDraft)
	f.Tab = a.settingsTab
	f.SessionLimitInput = fmt.Sprint(cfg.SessionRetentionLimit())
	f.Retries = float64(cfg.LLMRetries)
	f.Concurrency = float64(cfg.ToolConcurrency)
	f.SubagentConcurrency = float64(cfg.SubagentConcurrency)
	f.AllowPrivate = boolValue(cfg.AllowPrivateNetwork)
	f.AutoUpdate = boolValue(cfg.AutoUpdate)
	f.Autostart = a.autostartValue
	f.SendSessionID = cfg.SendSessionIDHeader == nil || *cfg.SendSessionIDHeader
	f.SendXSessionID = cfg.SendXSessionIDHeader == nil || *cfg.SendXSessionIDHeader
	f.CompactTimeout = float64(cfg.CompactTimeoutSeconds)
	f.Threshold = cfg.CompactThreshold
	f.ThresholdPercentInput = formatCompactThresholdPercent(f.Threshold)
	f.ThresholdMode = cfg.CompactThresholdMode
	f.ThresholdTokens = float64(cfg.CompactThresholdTokens)
	f.FontMessage, f.FontCode = cfg.MessageFontSize, cfg.CodeFontSize
	f.FontTool, f.FontSub, f.FontAux = cfg.ToolFontSize, cfg.SubFontSize, cfg.AuxFontSize
	f.BgOpacity = cfg.BackgroundOpacity
	f.Validation = make(map[string]bool, len(settingsValidationBindings))
	for _, lang := range settingsValidationBindings {
		f.Validation[lang.key] = boolValue(*lang.field(&cfg))
	}
	if f.Tab == "" {
		f.Tab = "通用"
	}
	baseline := normalizeSettingsConfig(a.settingsConfigDraft()).Clone()
	a.settingsBase = &baseline
}

func clampView(v, def float64) float64 {
	if v <= 0 {
		return def
	}
	return v
}

// normalizeSettingsConfig maps a saved config onto the values the settings form
// shows. Both the input mirrors and the dirty check treat unset values as
// the same defaults, without changing the raw draft on load.
func normalizeSettingsConfig(cfg backend.ConfigState) backend.ConfigState {
	if cfg.SubagentConcurrency <= 0 {
		cfg.SubagentConcurrency = backend.DefaultSubagentConcurrency
	}
	if cfg.AllowPrivateNetwork == nil {
		cfg.AllowPrivateNetwork = boolPtr(false)
	}
	if cfg.AutoUpdate == nil {
		cfg.AutoUpdate = boolPtr(true)
	}
	for _, lang := range settingsValidationBindings {
		field := lang.field(&cfg)
		if *field == nil {
			*field = boolPtr(false)
		}
	}
	if cfg.CompactThreshold <= 0 {
		cfg.CompactThreshold = 0.6
	}
	if cfg.CompactThresholdMode != backend.CompactThresholdModeTokens {
		cfg.CompactThresholdMode = backend.CompactThresholdModeRatio
	}
	if cfg.CompactThresholdTokens <= 0 {
		cfg.CompactThresholdTokens = backend.DefaultCompactThresholdTokens
	}
	body, code := readingSizes(cfg.MessageFontSize, cfg.CodeFontSize)
	cfg.MessageFontSize, cfg.CodeFontSize = float64(body), float64(code)
	cfg.ToolFontSize = clampView(cfg.ToolFontSize, 15)
	cfg.SubFontSize = clampView(cfg.SubFontSize, 13)
	cfg.AuxFontSize = clampView(cfg.AuxFontSize, 12)
	return cfg
}

type modelListFetch struct {
	busy, failed bool
	note         string
	models       []string
}

type modelBalanceView struct {
	request uint64
	amount  string
}

// modelForm is the chat-model editor dialog state.
type modelForm struct {
	KeyEpoch     int
	AdvancedOpen bool
	Open         surfaceState
	// CloneMode marks a copy of an existing entry: the dialog says so and the
	// save creates a new model instead of overwriting the source.
	CloneMode      bool
	CloneSource    string
	Index          int
	MaxTokensInput string
	ContextInput   string
	Draft          backend.ModelConfig
	Keys           []string
	Headers        string
	Auth           string
	MaxTokens      float64
	Context        float64
	Busy           bool
	fetch          viewData[modelListFetch]
	FetchSeq       uint64
	Providers      []string
	ProviderIdx    int
	TestBusy       viewValue[bool]
	EntryTestBusy  viewMap[backend.ModelIdentity, bool]
	// Balances are read on click, keyed by the model identity. Clearing an
	// entry also retires any request made with the previous credentials.
	entryBalance viewMap[backend.ModelIdentity, modelBalanceView]
	balanceSeq   uint64
}

// mcpForm is the MCP page + server editor state.
type mcpForm struct {
	Search       viewValue[string]
	Busy         viewValue[bool]
	Revision     uint64
	ToolRevision uint64
	EditorOpen   surfaceState
	Editing      string
	Name         string
	Transport    string
	Command      string
	Args         string
	Env          string
	URL          string
	Headers      string
	ToolOpen     map[string]bool
	PoolOpen     surfaceState
	ToolsDirty   bool
	ImportBusy   viewValue[bool]
}

// skillsForm is the skills page + add-skill dialog state.
type skillsForm struct {
	Scan               skillScanEditor
	ScanAgentsDisabled viewValue[bool]
	Search             viewValue[string]
	Source             viewValue[string]
	Active             map[string]bool
	Loading            bool
	LoadRevision       uint64
	ToggleBusy         map[string]bool
	AddOpen            surfaceState
	AddTarget          string
	AddWorkspace       string
	AddName            string
	AddDesc            string
	AddWhen            string
	AddContent         string
	AddBusy            viewValue[bool]
	ViewOpen           surfaceState
	view               viewData[skillDocument]
	ViewRequestSeq     uint64
	ViewMD             *markdown.Options
}

// sshForm is the SSH cluster page + editor dialog state.
type sshForm struct {
	Search          viewValue[string]
	GroupName       viewValue[string]
	EditorOpen      surfaceState
	CloneMode       bool
	CloneSource     string
	ModalTitle      string
	EditingID       string
	OrgGroup        string
	GroupInput      string
	Draft           backend.SSHServerNode
	Port            float64
	Busy            viewValue[bool]
	EditorTestBusy  viewValue[bool]
	EditorTestSeq   uint64
	TestBusy        viewMap[string, bool]
	DeleteID        string
	DeleteOpen      surfaceState
	ImportBusy      bool
	ExportOpen      surfaceState
	ExportGroups    map[string]*bool
	AuthOpen        surfaceState
	AuthOnlyAllowed viewValue[bool]
	AuthGroup       string
	AuthSearch      viewValue[string]
	AuthWorkspace   string
	AuthDraft       map[string]bool
	AuthReady       bool
	AuthBusy        bool
}

// tasksForm is the task center state (tabs, scope, log dialog).
type scheduledTaskChange struct {
	task    backend.ScheduledTask
	deleted bool
}

type serviceChange struct {
	service backend.ServiceInfo
	deleted bool
}

type taskViewData struct {
	services                              []backend.ServiceInfo
	tasks                                 []backend.ScheduledTask
	loading                               bool
	stopBusy, deleteBusy, instructionOpen map[string]bool
}

type taskLogView struct {
	title, meta, body, service string
	complete, truncated        bool
}

type tasksForm struct {
	tab, scope     viewValue[int]
	data           viewData[taskViewData]
	log            viewData[taskLogView]
	detail         viewValue[taskDetailTarget]
	DetailOpen     surfaceState
	serviceDetails map[string]*ui.Signal[bool]
	// ManualPending records a refresh click that arrived while a snapshot was
	// in flight; the completion handler starts that load instead of dropping it.
	ManualPending    bool
	ScheduledChanges map[string]scheduledTaskChange
	ServiceChanges   map[string]serviceChange
	LogOpen          surfaceState
	LogRequestSeq    uint64
}

// pluginsForm is the plugin management state.
type pluginsForm struct {
	Busy       bool
	DeleteID   string
	DeleteOpen surfaceState
	Purge      bool
	Importing  bool
	MenuOpen   map[string]bool
}

type updateStatus struct {
	CanAuto                                                  bool
	State, Tag                                               string
	Progress                                                 float64
	BytesNow, BytesTotal                                     int64
	Error, SettingsNote                                      string
	Busy, CheckBusy, Silent, Cancelling, Applied, RetryApply bool
}

// updateUI owns the running update and its observable status.
type updateUI struct {
	status            viewData[updateStatus]
	Open              surfaceState
	Timer             *time.Timer
	ReleaseOpen       surfaceState
	ReleaseVer        string
	ReleaseBody       string
	ReleaseDialogMD   *markdown.Options
	ReleaseSettingsMD *markdown.Options
}

// fileUI holds explorer-only state that is not part of the workspace files.
type fileUI struct {
	Cut              viewValue[*explorerCut]
	Moving           *explorerCut
	Search           explorerSearch
	TreeSelection    int
	InfoGeneration   uint64
	InfoCancel       context.CancelFunc
	InfoWorkspace    string
	InfoNote         string
	InfoDetails      bool
	InfoOpen         surfaceState
	Info             backend.WorkspaceFileInfo
	InfoPath         string
	InfoBusy         bool
	InfoError        string
	GitOpen          surfaceState
	GitBusy          bool
	GitData          backend.GitDiffResult
	GitTree          []*gitTreeNode
	GitRepo          string
	GitGeneration    uint64
	GitChoice        *ui.Signal[string]
	NewOpen          surfaceState
	NewDir           bool
	NewName          string
	NewParent        string
	Rename           bool
	RenameOf         string
	RenameTo         string
	PromptErr        viewValue[string]
	PromptBusy       viewValue[bool]
	PromptGeneration uint64
	HelpOpen         bool
}

// Confirm helper ----------------------------------------------------------

var _ = s.Transparent

func (a *desktop) prefsSaveResult(err error, notice []string) {
	if err != nil {
		a.notifyError(locales.Text("保存外观偏好失败：") + err.Error())
		return
	}
	if len(notice) > 0 {
		a.notifySuccess(notice[0])
	}
}

// panelScroll is the entry list's scroll state of an open group, kept across
// the rebuilds a tool event causes: without it every event put the reader back
// at the top of the rows they were reading.
type toolPanelScroll struct {
	scroll *ui.ScrollState
	count  int
}

func (st *chatUI) panelScrollState(key string) *toolPanelScroll {
	if st.groupScroll == nil {
		st.groupScroll = map[string]*toolPanelScroll{}
	}
	p := st.groupScroll[key]
	if p == nil {
		p = &toolPanelScroll{scroll: ui.NewScrollState()}
		st.groupScroll[key] = p
	}
	return p
}

func (st *chatUI) panelScroll(key string) *ui.ScrollState { return st.panelScrollState(key).scroll }

// TrackScroll restores the previous offset when a transcript fragment remounts.
// On append, keep a reader who was at the end at the new end instead.
func (st *chatUI) followCommandPanel(key string, count int) {
	p := st.panelScrollState(key)
	if count == p.count {
		return
	}
	pos := ui.Untrack(func() [2]float32 { return [2]float32{p.scroll.Y(), p.scroll.MaxY()} })
	if count > p.count && pos[0] >= pos[1]-0.5 {
		p.scroll.ScrollTo(0, math.MaxFloat32)
	}
	p.count = count
}

// releasePanelScroll forgets a group's offset once the panel is closed.
func (st *chatUI) releasePanelScroll(key string) {
	if st.groupScroll == nil {
		return
	}
	delete(st.groupScroll, key)
	if len(st.groupScroll) == 0 {
		st.groupScroll = nil
	}
}
