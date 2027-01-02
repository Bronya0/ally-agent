// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/pluginhost"
	"ally-dev/desktop/uikit"
	toolshared "ally-dev/internal/tools/shared"
	"ally-dev/locales"
	"ally-dev/resources"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/protocol"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/google/uuid"
)

// Set by local development builds to make packaged binaries easy to identify.
var buildTime string

type conversation struct {
	ToolMode                                          string
	ToolOverrides                                     map[string]bool
	toolModeRevision                                  uint64
	ptcProbe                                          *ptcProbeRequest
	editorTabID                                       string // stable top-level slot, independent of conversation ID
	ID, Workspace, Title, Draft, RunID, Model, Status string
	ModelRef                                          *backend.ModelIdentity
	Reasoning                                         string
	SubagentModel                                     *backend.SubagentModelSelection
	ContextTokens                                     int
	Messages                                          []map[string]any
	Busy                                              bool
	startSequence                                     uint64
	deletingHistory                                   bool
	forkingHistory                                    bool
	trayOutcome                                       string
	CancelRequested, hardCancelRequested              bool
	Created                                           int64
	SnapshotQueued                                    bool
	ExtraRoots                                        []string
	snapshotHadDraft                                  bool
	savedState                                        *sessionSaveState
	snapshotWrite, rootsWrite                         *sessionWriteTicket
	PendingAttachments                                []backend.AttachmentInput
	AttachmentLoading                                 bool
	AttachmentImages                                  map[string]*ui.Bitmap
	PendingAttachmentImages                           map[string]*ui.Bitmap
	AttachmentImageVersions                           map[string]uint64
	attachmentDecodes                                 map[string]attachmentSource
	AttachmentImageJobs                               int
	AttachmentImagesNeedReload                        bool
	ask                                               *ui.Signal[*askForm]
	MD                                                map[int]*markdown.Options

	Expanded map[int]bool
	UI       *chatUI
	// historyStarts holds the transcript's block starts for historyRev, so a
	// frame asks once per change instead of once per row. See blockStarts.
	historyStarts memoOf[historyBlocksKey, []int]
	historyRows   memoOf[historyKey, *transcriptRows]
	historyRev    uint64
	historyEpoch  uint64
	messageLookup transcriptLookup
	// rowKeys memoizes the identity strings a frame builds for this
	// conversation's rows: each depends only on its prefix and index, and a
	// frame builds one per visible row, every frame.
	rowKeys map[rowKey]string
}

type workspaceFile struct {
	Path, Version  string
	Editor         *editor.State
	PreviewPath    string
	PreviewHTML    string
	PreviewError   string
	Assist         *editorAssistIndex
	Saving         viewValue[bool]
	MarkupPreview  bool
	loadFailed     bool // No source to render: retry must reread the file.
	discardPending bool
	// MD holds the native markdown preview state so a re-render keeps the
	// parse and layout it already did.
	MD *markdown.Options
	// mdSource caches the preview text of one buffer revision, so a rebuild does
	// not copy the whole document again.
	mdSourceBuffer  *editor.Buffer
	mdSourceVersion uint64
	mdSourceText    string
	// mdThemeKey names the palette and font sizes MD was configured for.
	mdThemeKey string
	mdFindJump int // synthetic anchor valid only during a find jump
}

type desktop struct {
	confirmation             uikit.Confirmation
	contextToolsOpen         bool
	contextSubagentToolsOpen bool
	builtinToolSearch        string
	subagentToolSearch       string
	memoryDiagnosticBusy     bool
	pluginHost               *pluginhost.Host
	pluginThemePalette       pluginhost.Palette
	pluginTheme              pluginhost.Theme
	pluginThemeReady         bool
	pluginSyncKey            pluginHostSyncKey
	pluginSyncReady          bool
	pluginsRevision          uint64
	pluginIndex              memoOf[uint64, pluginModeIndex]
	previews                 previewPool
	mermaidFullscreen        *mermaidFullscreen
	mermaidThemes            map[string]bool
	previewRequests          []previewRequest
	previewTimer             *time.Timer
	previewTimerDeadline     time.Time
	previewGeneration        uint64
	memoryReleasedAt         time.Time
	chatBackground           viewValue[chatBackgroundView]
	customAvatar             *ui.Bitmap
	customAvatarAvailable    bool
	customAvatarBusy         bool
	avatarChoice             *ui.Signal[string]
	avatarStyle              string
	avatarPoses              map[string]*ui.Bitmap
	avatarLoadID             uint64
	pet                      petRuntime
	configSaveTail           chan struct{}
	pendingSubagentModel     *subagentModelWrite
	writeFailures            windowWriteFailures
	prefsSaveTail            chan struct{}
	prefsLoadErr             error // Do not persist fallback preferences over an unread file.
	prefsGeometryTimer       *time.Timer
	prefsPending             bool
	committingSettings       bool
	lastCompletionNotice     time.Time
	completionNotices        map[string]bool
	completionNoticeOrder    []string
	focus                    *ui.Signal[string]

	notifications []queuedNotice
	noticeReady   *ui.Signal[uint64]

	viewRevisions                 map[string]*ui.Signal[uint64]
	route                         *ui.Signal[desktopRoute]
	viewTabs                      viewData[[]*conversation]
	viewPrefs                     viewPreferences
	pageScroll                    *ui.ScrollState
	pagePane                      pagePane
	noticeDeadlines               map[string]time.Time
	noticeRecent                  map[string]time.Time
	noticeSequence                uint64
	petals                        viewValue[bool]
	welcomeAvatarHidden           viewValue[bool]
	ShowAllMessages               bool
	modelSearch                   viewValue[string]
	modelTab                      *ui.Signal[int]
	modelProvider                 viewValue[string]
	modelProviderPreset           string
	modelProviderModel            string
	sshAllowed                    map[string][]string
	prefs                         uiPrefs
	toolModeChoice                uint64
	toolModeRemembered            uint64
	autoAppearance                autoAppearanceState
	settings                      settingsForm
	heartbeat                     heartbeatDialogState
	modelForm                     modelForm
	mcpF                          mcpForm
	skillsF                       skillsForm
	sshF                          sshForm
	tasksF                        tasksForm
	pluginsF                      pluginsForm
	versionLabel                  string
	version                       string
	upd                           updateUI
	filesF                        fileUI
	statsChart                    statsBarsData
	subRuns                       map[string]*backend.SubagentRun
	railExpanded                  bool
	plugins                       []backend.PluginInfo
	pluginBusy                    bool
	pluginSeq                     uint64
	pluginDelete                  *backend.PluginInfo
	pluginDeleteOpen, pluginPurge bool
	pluginGroupOpen               map[string]bool
	fileExpanded                  *ui.Set[string]
	fileSelected                  *ui.Signal[string]
	filesVersion                  *ui.Signal[uint64]
	fileIndex                     explorerIndex
	fileRoot                      string
	fileChildren                  map[string][]backend.FileEntry
	fileLoading                   map[string]*explorerFolderRead
	fileScroll                    *ui.ScrollState
	workspaceTrees                map[string]*explorerTreeState
	openSessions                  map[string]*conversation
	attachmentImageCacheSessions  []string
	attachmentImageJobSessions    map[*conversation]struct{}
	// imagePreview is the picture opened from a message, at most one at a time.
	imagePreview           *imagePreview
	imagePreviewDecodeSlot chan struct{}
	// tabStrips keeps one scroll position and one press per tab strip, by id
	// (see tabStrip): a strip's offset has to live in app state for the wheel to
	// move it, and its press outlives a frame.
	tabStrips             map[string]*tabStrip
	mcpSummary            string
	builtinToolCount      int
	toolInventory         []backend.ToolDefinitionSummary
	mcpServers            []map[string]any
	mcpTab, mcpNameFilter string
	mcpEditor, mcpBusy    bool
	mcpServerNames        []string
	sshServers            []backend.SSHServerNode
	sshDraft              backend.SSHServerNode
	sshPort               float64
	sshEditing            bool

	taskTab, taskScope, taskLog, taskLogTitle string
	stats                                     backend.TokenStatsResult
	configDraft                               backend.ConfigState
	settingsBase                              *backend.ConfigState
	settingsLoadSequence                      uint64
	settingsSaveSequence                      uint64
	settingsInFlight                          *settingsCommit
	settingsTab                               string
	settingsRetries, settingsConcurrency      float64
	settingsAllowPrivate                      bool
	autostartValue                            bool

	core                                                *backend.App
	win                                                 *mygo.Window
	windowExpanded                                      viewValue[bool]
	tray                                                *uikit.TrayHost
	ready, closing, quitReady, confirmingClose          bool
	quitDrain                                           *quitTranscriptDrain
	mainWindowHidden                                    bool
	page, filter                                        string
	config                                              backend.ConfigState
	tabs                                                []*conversation
	active                                              int
	sessions                                            []backend.SessionIndexEntry
	explorer                                            bool
	startupError                                        string
	startupInProgress                                   bool
	dataUpgrade                                         viewValue[string]
	dataUpgradeProgress                                 viewValue[backend.MigrationProgress]
	startupExtrasPending                                bool
	files                                               []backend.FileEntry
	workspaceFiles                                      map[string]*workspaceFile // currently selected file by workspace
	editorDocumentsByTab                                map[string]map[string]*workspaceFile
	editorStates                                        map[string]*workspaceEditorState
	editorFileLoads                                     map[string]*pendingEditorFileLoad
	workspacePreview                                    workspacePreviewLifecycle
	media                                               workspaceMediaState
	mediaPlayback                                       map[string]*workspaceMediaState
	fileEpoch                                           int
	modelSaving                                         viewValue[bool]
	modelSelectionRevision                              uint64
	modelKeys                                           []string
	modelHeaders, modelBody                             string
	modelAuthChoice                                     string
	modelMaxTokens, modelContextWindow                  float64
	modelPrevious                                       *backend.ModelIdentity
	modelBaseline                                       *backend.ModelConfig
	oauth                                               *oauthState
	imageModels                                         *imageModelsState
	voiceModels                                         *voiceModelsState
	voiceInput                                          voiceInputRuntime
	voiceInputDevices                                   []voiceCaptureDevice
	voiceInputDevicesBusy                               bool
	voiceInputDevicesError                              string
	voiceInputDevicesScanned                            bool
	voiceHotkeyCapturing                                bool
	voiceHotkeyPreviewParts                             []string
	voiceHotkeyCaptureStop                              func()
	voiceHotkeyCaptureTimer                             *time.Timer
	hotkeyMemo                                          hotkeyMemo
	modelDraft                                          backend.ModelConfig
	modelEdit                                           int
	mcpText, configText, infoText, skillText, skillName string
	skills                                              []backend.SkillDefinition
	skillsWorkspace                                     string
	pageEpoch                                           int
	sessionNavigationSequence                           uint64
	pendingSessionOpenID                                string
	persistTails                                        map[string]chan struct{}
	sessionIndexRevision                                uint64
	sshAuthTail                                         chan struct{}
	sshRefreshSeq                                       uint64
	sshRefreshPending                                   map[string]bool
	deletePrompt                                        *deletePromptState
	sessionRename                                       sessionRenameState

	// mcpServersRev is the revision of the status list below. The list is replaced
	// as a whole on every update, so bumping it with the replacement is enough for
	// the per-row lookups to see a new index.
	mcpServersRev uint64
	mcpStatusMemo memoOf[uint64, map[string]map[string]any]

	// Session and workspace menu data is rebuilt only when the session index
	// or explicit workspace visits change, rather than on every frame.
	sessRev            uint64
	sessionDeleting    map[string]bool
	workspaceVisitsRev uint64
	wsRootsMemo        memoOf[workspaceHistoryKey, []string]
	wsSessionMemo      memoOf[uint64, *workspaceSessionIndex]
	// hiddenWorkspaces keeps a deleted workspace out of the history while a tab
	// still shows it: activating that tab re-registers the visit, so deleting the
	// history of the workspace in use looked like it had not worked. Adding the
	// workspace again clears the mark, and it lives no longer than the window.
	hiddenWorkspaces map[string]bool
	// Only workspaces explicitly expanded via More own an inner scroll state.
	railSessionLists map[string]*ui.ScrollState
	railTreeScroll   *ui.ScrollState
	railListKey      railListIdentity
	// The rail's tree filters in place: the query lives here so it survives
	// rebuilt rows, and the scan of the sessions runs once per query.
	railWSSearch   railSearchState
	railSessFilter memoOf[railSessionFilterKey, []backend.SessionIndexEntry]
	// Folder disclosure is local to each mounted group, not a tree input.
	railTreeMemo memoOf[railTreeKey, railTree]

	// The rail shows at most one flyout. A clicked group stays pinned; otherwise
	// its hover target carries forward to the next build unless dismissed.

	// holdPlace asks the transcript list to keep its place for one layout: a
	// fold clicked in a row changes its height, and following the end would
	// otherwise carry the row clicked up the screen.
}

// Run starts the native desktop host and its Agent runtime.
func Run() {
	if runScreenshotCaptureHelper() {
		return
	}
	if handled, err := backend.RunUpdateRelaunchHelper(os.Args[1:]); handled {
		if err != nil {
			log.Print(err)
		}
		return
	}
	applyMemorySoftLimit()
	a := &desktop{startupInProgress: true, core: backend.NewApp(), page: "chat", modelEdit: -1, explorer: true, subRuns: map[string]*backend.SubagentRun{}, prefs: defaultPrefs(), sshAllowed: map[string][]string{}}
	mygo.App.OnSecondInstance(func([]string, string) { a.showMainWindow() })
	// MyGo keys its single-instance handoff by the application name. Include the
	// data-directory identity for the lock, then restore the visible app name.
	mygo.App.SetName(singleInstanceLockName(a.core.AppDataDir()))
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	mygo.App.SetName("Ally Native")
	if err := a.core.LockNativeDataDirectory(); err != nil {
		log.Print(err)
		return
	}
	if a.core.NativeDataUpgradePending() {
		a.dataUpgrade.Set(dataUpgradeRunning)
	} else if err := a.core.PrepareNativePreferences(); err != nil {
		log.Print(err)
		return
	}
	if logger, _, err := backend.InitErrorLogger(); err == nil {
		a.core.SetErrorLogger(logger)
	} else {
		log.Printf("initialize error log: %v", err)
	}
	// The menu is the macOS one: a menu accelerator is handled before the window
	// sees the press, so Cmd+W had to move off Close Window. Elsewhere MyGo's
	// default menu stays installed instead of being replaced by nil.
	if menu := appMenu(); menu != nil {
		mygo.App.SetMenu(menu)
	}
	if err := protocol.HandleFunc("ally-preview", servePreviewDocument); err != nil {
		log.Fatal(err)
	}
	// The legacy preferences are safe to read for initial appearance. During
	// migration the window only mounts the upgrade view; no write actions exist.
	a.loadPrefs()
	var prepared <-chan error
	if a.dataUpgrade.Peek() == "" {
		// Normal launches only load database metadata. Overlap that mandatory
		// work with avatar and native-window construction; the first-time
		// migration still waits on its dedicated upgrade screen below.
		done := make(chan error, 1)
		prepared = done
		go func() { done <- a.core.PrepareNativeDataUpgrade(context.Background()) }()
		a.prepareAvatar()
	}
	a.pet.lastActivity = time.Now()
	mygo.App.WhenReady(func() {
		a.versionLabel = "Ally Native"
		if v := strings.TrimSpace(mygo.App.Version()); v != "" {
			a.version = v
			a.versionLabel = "Ally Native · " + v
		}
		if buildTime != "" {
			a.versionLabel += locales.Text(" · 构建于 ") + strings.Replace(buildTime, "T", " ", 1)
		}
		a.refreshAutoAppearance(time.Now())
		a.syncNativeAppearance()
		opts := mygo.WindowOptions{
			Title: "Ally", Width: 1280, Height: 850, MinWidth: 900, MinHeight: 620,
			StateKey: "ally-native-main", TitleBarStyle: mygo.TitleBarHidden,
			TitleBarHeight: headerBarHeight,
			Hidden:         true, BackgroundColor: fmt.Sprintf("#%02x%02x%02x", a.currentPalette().bg.R, a.currentPalette().bg.G, a.currentPalette().bg.B), Content: ui.View(a.startupView),
		}
		// macOS keeps the native traffic lights over the hidden title bar, so
		// the header reserves their room instead of hiding them. Elsewhere the
		// header draws its own window buttons and the system ones stay hidden.
		if runtime.GOOS != "darwin" {
			opts.HideWindowButtons = true
		} else {
			// AppKit's own inset leaves the lights near the top of the 44px bar,
			// which reads as too high: put the top of the 16px buttons 14px down
			// so their center meets the bar's at 22. The same figure makes the
			// bar mygo reports exactly as tall as the header.
			opts.TrafficLightPosition = &mygo.Point{X: 14, Y: (headerBarHeight - 16) / 2}
		}
		a.win = mygo.NewWindow(opts)
		publishWindowExpanded := func() {
			a.windowExpanded.Set(a.win.IsMaximized() || a.win.IsFullScreen())
		}
		publishWindowExpanded()
		a.win.OnMaximize(publishWindowExpanded)
		a.win.OnUnmaximize(publishWindowExpanded)
		a.win.OnEnterFullScreen(publishWindowExpanded)
		a.win.OnLeaveFullScreen(publishWindowExpanded)
		a.win.OnHide(func() {
			a.mainWindowHidden = true
			a.releaseHiddenWindowResources()
			a.releaseMemory()
		})
		a.win.OnShow(func() {
			publishWindowExpanded()
			a.mainWindowShown()
		})
		// Hiding or minimizing keeps preview pages and playback positions intact.
		a.win.OnMinimize(func() {
			a.hideFilePreview()
			a.syncPluginHostVisibility(true)
			a.releaseMemory()
		})
		a.win.OnRestore(func() {
			a.syncPluginHostVisibility(a.mainWindowHidden)
			a.resumeWorkspaceFilePreview()
			a.schedulePreviewSync()
		})
		mygo.App.OnDidBecomeActive(mygo.ClearNotifications)
		// Clicking the Dock icon reopens the app. The close button hides the window
		// rather than quitting, so without this the icon does nothing and the tray
		// is the only way back. hasVisibleWindows counts the pet window too, so
		// decide on the main window itself: a minimized window stays visible and
		// AppKit's default brings it back.
		mygo.App.OnActivate(func(bool) {
			if a.win == nil || a.win.IsVisible() {
				return
			}
			a.showMainWindow()
		})
		// Match the retained title-bar pixel and suppress the DWM outline before
		// showing the window, so its first visible frame already has the right colors.
		configureWindowFrame(a.win, a.currentPalette().headerColor())
		a.core.SetNativeWindow(a.win)
		a.win.OnClose(func(e *mygo.CloseEvent) {
			if a.quitReady {
				return
			}
			if a.dataUpgrade.Peek() == dataUpgradeRunning {
				e.PreventDefault()
				return
			}
			if a.dataUpgrade.Peek() == dataUpgradeFailed {
				a.quitReady = true
				mygo.App.Quit()
				return
			}
			if a.startupInProgress {
				e.PreventDefault()
				return
			}
			if !a.quitReady {
				e.PreventDefault()
				if a.closeHidesToTray() {
					a.win.Hide()
				} else {
					a.shutdown()
				}
			}
		})
		mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
			if a.dataUpgrade.Peek() == dataUpgradeRunning {
				if !e.SessionEnding {
					e.PreventDefault()
				}
				return
			}
			if a.dataUpgrade.Peek() == dataUpgradeFailed {
				return
			}
			if a.quitReady {
				return
			}
			if a.startupInProgress {
				if !e.SessionEnding {
					e.PreventDefault()
				}
				return
			}
			if e.SessionEnding {
				// Logout, restart and shutdown end the process as soon as this
				// listener returns, so the barrier cannot wait in a worker: write
				// the drafts, settings and preferences here. closing also keeps
				// the window handlers from starting a quit the session cannot run.
				a.closing = true
				if err := a.flushWindowWritesNow(sessionEndWriteTimeout); err != nil {
					log.Printf("session end flush: %v", err)
				}
				return
			}
			e.PreventDefault()
			a.shutdown()
		})
		startDesktop := func() {
			if len(os.Args) > 1 && os.Args[1] == "--smoke" {
				time.AfterFunc(4*time.Second, func() { a.win.Update(func() { log.Print("native window startup verified"); a.shutdown() }) })
			}
			a.loadReleaseNotes()
			a.pluginHost = pluginhost.New(a.core, a.win, func(message, kind string) {
				if !a.closing {
					a.queueNotice(message, kind)
				}
			})
			a.startAutoAppearance()
			prefs := a.prefs
			go func() {
				avatarPath := filepath.Join(a.core.AppDataDir(), "native-avatar")
				_, avatarErr := os.Stat(avatarPath)
				var err error
				if prepared != nil {
					err = <-prepared
				}
				if err == nil {
					err = a.core.StartNative(context.Background(), a.onEvent)
				}
				if err != nil {
					log.Printf("start runtime: %v", err)
					a.win.Update(func() { a.finishStartupError(locales.Text("启动失败：") + err.Error()) })
					return
				}
				cfg, err := a.core.GetConfig()
				if err != nil {
					log.Printf("load startup config: %v", err)
					a.win.Update(func() { a.finishStartupError(locales.Text("读取配置失败：") + err.Error()) })
					return
				}
				// Settings reads the current OS value on entry. Only the first
				// launch needs to apply the default before accepting edits.
				var autostart, autostartInitialized bool
				var autostartErr error
				if !prefs.AutostartInitialized {
					autostart, autostartInitialized, autostartErr = initializeAutostart(a.core, false)
				}
				sessions, revision, _ := a.core.SessionIndexSnapshot()
				workspace := startupWorkspace(prefs.RecentWorkspaces, sessions, cfg.Workspace)
				if workspace == "" {
					// Resolve the first temporary workspace before publishing the
					// ready route: a ready chat must have its initial tab.
					workspace, err = a.core.CreateTempWorkspace()
					if err != nil {
						a.win.Update(func() {
							a.finishStartupError(locales.Text("启动失败：") + err.Error())
						})
						return
					}
				}
				tools := a.core.ListBuiltinTools()
				servers := a.core.GetMcpServers()
				a.win.Update(func() {
					a.config = cfg
					a.syncChatBackground()
					a.prefs.RecentModels = normalizeRecentModels(cfg.Models, a.prefs.RecentModels)
					a.prefs.RecentSubagentModels = normalizeRecentModels(cfg.Models, a.prefs.RecentSubagentModels)
					a.configDraft = cfg.Clone()
					a.autostartValue = autostart
					if autostartInitialized && !a.prefs.AutostartInitialized {
						a.prefs.AutostartInitialized = true
						a.savePrefs()
					}
					if autostartErr != nil {
						a.notifyError(locales.Text("初始化开机自启失败：") + autostartErr.Error())
					}
					a.syncNativeAppearance()
					a.customAvatarAvailable = avatarErr == nil
					a.toolInventory = tools
					a.builtinToolCount = enabledBuiltinToolCount(tools)
					a.setMCPServers(servers)
					a.applySessionIndex(sessions, revision)
					a.syncSettingsForm()
					a.ready = true
					a.startupInProgress = false
					// Tab activation already loads skills and context in the
					// background. Do not scan them before mounting the composer.
					a.newConversation(workspace)
					a.publishRoute()
					a.startupExtrasPending = true
					if a.installedRelease() {
						go a.core.ConfirmUpdateStartup()
					}
					a.scheduleUpdateCheck(10 * time.Second)
				})
			}()
			if icon, err := resources.Assets.ReadFile("icon.png"); err == nil {
				if err := configureWindowIcon(a.win, icon); err != nil {
					log.Printf("window icon unavailable: %v", err)
				}
				if trayIcon, template, err := systemTrayIcon(); err == nil {
					if err := a.createSystemTray(trayIcon, template); err != nil {
						log.Printf("system tray unavailable: %v", err)
					}
				} else {
					log.Printf("system tray icon unavailable: %v", err)
				}
			} else {
				log.Printf("system tray icon unavailable: %v", err)
			}
		}
		a.win.OnReadyToShow(func() {
			a.showMainWindow()
			if a.closing || a.quitReady {
				return
			}
			if a.dataUpgrade.Peek() != dataUpgradeRunning {
				startDesktop()
				return
			}
			go func() {
				err := a.core.PrepareNativeDataUpgrade(context.Background(), func(progress backend.MigrationProgress) {
					a.win.Update(func() { a.dataUpgradeProgress.Set(progress) })
				})
				a.win.Update(func() {
					if err != nil {
						log.Printf("data format upgrade: %v", err)
						a.startupInProgress = false
						a.startupError = locales.Text("数据格式升级失败：") + err.Error()
						a.dataUpgrade.Set(dataUpgradeFailed)
						return
					}
					a.loadPrefs()
					a.prepareAvatar()
					a.refreshAutoAppearance(time.Now())
					a.syncNativeAppearance()
					a.dataUpgrade.Set("")
					startDesktop()
				})
			}()
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func (a *desktop) finishStartupError(message string) {
	a.startupInProgress = false
	a.startupError = message
	a.publishRoute()
}

// Optional native resources are warmed only after the first usable chat frame.
func (a *desktop) startDesktopExtras() {
	if a.closing || a.quitReady {
		return
	}
	a.loadTaskCenter()
	a.refreshPlugins()
	prefs := a.prefs
	if prefs.Avatar != "eye" && prefs.Avatar != "custom" {
		id := a.avatarLoadID
		go func() {
			poses := decodeAvatarPoses(prefs.Avatar, avatarRemaining)
			a.win.Update(func() {
				if a.closing || id != a.avatarLoadID {
					releaseAvatarPoses(poses)
					return
				}
				for key, bm := range poses {
					a.avatarPoses[key] = bm
				}
				a.avatarArtReady()
			})
		}()
	}
	if voiceInputSupported() && a.prefs.VoiceInputEnabled {
		a.refreshVoiceInputDevices()
		a.configureVoiceInput()
	}
	if a.prefs.Pet.Enabled {
		a.openPet()
	}
	a.maybeShowReleaseNotes()
}

// closeHidesToTray reports whether the window's close button parks the app in the
// tray instead of quitting. With no tray there is nothing to restore the window
// from, so the button quits; otherwise the preference decides.
func (a *desktop) closeHidesToTray() bool {
	return a.tray != nil && a.prefs.CloseToTray
}

func (a *desktop) shutdown() {
	if a.startupInProgress || a.dataUpgrade.Peek() == dataUpgradeRunning {
		return
	}
	if a.dataUpgrade.Peek() == dataUpgradeFailed {
		a.quitReady = true
		mygo.App.Quit()
		return
	}
	if a.tray != nil {
		a.tray.CloseMenu()
	}
	if a.closing || a.confirmingClose {
		return
	}
	if a.upd.status.peek().installing() && !a.upd.status.peek().Applied {
		a.notify(locales.Text("正在准备更新，请等待完成"))
		return
	}
	if a.upd.status.peek().Applied && a.upd.status.peek().State == "restarting" {
		// The updater already flushed after ApplyUpdate stopped all runs.
		a.closing = true
		a.finishQuit()
		return
	}
	// A cancellable prompt is not shutdown: streaming and terminal events
	// must still reach the live window until the user actually confirms.
	a.confirmingClose = true
	a.prepareWindowClose(func() {
		a.confirmingClose = false
		a.closing = true
		a.closeVoiceInput()
		a.drainQuitTranscripts(a.finishShutdown)
	}, func() { a.confirmingClose = false })
}

// Both normal quit and updating check editor changes before replacing files.
func (a *desktop) prepareWindowClose(proceed, cancel func()) {
	waitForHistory := func(t *conversation) bool {
		if t == nil || !t.deletingHistory {
			return false
		}
		cancel()
		a.notify(locales.Text("正在处理历史，请稍后退出"))
		return true
	}
	for _, t := range a.tabs {
		if waitForHistory(t) {
			return
		}
	}
	for _, t := range a.openSessions {
		if waitForHistory(t) {
			return
		}
	}
	files := a.allWorkspaceFiles()
	for _, file := range files {
		if file.Saving.Peek() {
			cancel()
			a.notify(locales.Text("文件正在保存，请稍后退出"))
			return
		}
	}
	for _, file := range files {
		if file.Editor != nil && file.Editor.Buffer.Modified() {
			a.confirmation.Ask(a.win, locales.Text("未保存的文件"), locales.Text("存在未保存的文件修改"), locales.Text("退出会放弃这些修改。"), locales.Text("取消"), locales.Text("放弃并退出"), func(ok bool, err error) {
				if err != nil {
					a.notifyError(err.Error())
				}
				if !ok {
					cancel()
					return
				}
				proceed()
			})
			return
		}
	}
	proceed()
}
func (a *desktop) finishShutdown() {
	a.flushWindowWrites(func(err error) {
		if err != nil {
			a.abortNormalQuit(locales.Text("保存失败，窗口保持打开：") + err.Error())
			return
		}
		a.finishQuit()
	})
}

func (a *desktop) finishQuit() {
	a.closeVoiceInput()
	a.stopAutoAppearance()
	a.stopUpdateChecks()
	a.closePet()
	keepSessions := make([]string, 0, len(a.tabs)+len(a.openSessions))
	for _, t := range a.tabs {
		if t != nil {
			keepSessions = append(keepSessions, t.ID)
		}
	}
	for id := range a.openSessions {
		keepSessions = append(keepSessions, id)
	}
	go func() {
		if err := a.core.ShutdownNative(keepSessions...); err != nil {
			log.Printf("shutdown: %v", err)
		}
		a.win.Update(func() {
			a.discardAttachmentImagesOnShutdown()
			a.releaseWorkspaceFiles()
			a.releaseAllHTMLPreviews()
			if a.pluginHost != nil {
				a.pluginHost.Close()
			}
			a.quitReady = true
			mygo.App.Quit()
		})
	}()
}
func (a *desktop) current() *conversation {
	if a.active < 0 || a.active >= len(a.tabs) {
		return nil
	}
	return a.tabs[a.active]
}
func (a *desktop) newConversation(workspace string) {
	if a.closing || a.quitReady {
		return
	}
	defer a.publishRoute()
	sequence := a.beginSessionNavigation()
	if a.page == "models" {
		a.cancelOAuthWhenLeaving()
	}
	if workspace == "" {
		go func() {
			root, err := a.core.CreateTempWorkspace()
			a.win.Update(func() { a.finishTempConversation(sequence, root, err) })
		}()
		return
	}

	if a.page == "settings" {
		a.commitSettingsOnLeave()
	}
	hadTabs := len(a.tabs) > 0
	t := a.freshConversation(workspace)
	if hadTabs && a.core != nil && t.ToolMode != backend.ChatMode {
		a.core.RetryFailedMcpServers()
	}
	a.focusValue().Set(t.ID)
	a.appendWorkspaceTab(t)
	a.refreshNativeTray()
	a.page = "chat"
	a.activateTab(len(a.tabs) - 1)
	a.refreshFiles()
	a.refreshSessionFooter(t)
	a.refreshGit(t)
	if hadTabs {
		a.releaseMemory()
	}
}

func (a *desktop) finishTempConversation(sequence uint64, root string, err error) {
	if !a.ownsSessionNavigation(sequence) {
		a.discardUnopenedTempWorkspace(root)
		return
	}
	if err != nil {
		a.notifyError(err.Error())
		return
	}
	a.newConversation(root)
}

// Only pass a workspace created for this request, not an existing session root.
func (a *desktop) discardUnopenedTempWorkspace(root string) {
	if root != "" {
		go func() {
			if err := a.core.DeleteTempWorkspace(root); err != nil {
				log.Printf("retire unused session workspace: %v", err)
			}
		}()
	}
}

func (a *desktop) freshConversation(workspace string) *conversation {
	t := &conversation{ID: uuid.NewString(), Workspace: workspace, Title: locales.Text("新对话"), ToolMode: backend.NormalizeToolMode(a.prefs.LastToolMode), Created: time.Now().UnixMilli(), MD: map[int]*markdown.Options{}, Expanded: map[int]bool{}}
	if a.config.LastUsedModel != nil {
		for _, model := range a.config.Models {
			if sameModelIdentity(modelIdentity(model), *a.config.LastUsedModel) {
				t.Model = modelOption(model)
				t.ModelRef = modelIdentityPtr(model)
				t.Reasoning = model.ReasoningEffort
				break
			}
		}
	}
	if t.Reasoning == "" {
		t.Reasoning = "auto"
	}
	t.SubagentModel = a.subagentModelDefault()
	return t
}

func (a *desktop) rememberSession(t *conversation) {
	if t == nil {
		return
	}
	// Closing/replacing a tab retires any queued Python probe. Reopening
	// the same cached conversation must not send its old queued draft.
	if t.ptcProbe != nil {
		t.ptcProbe = nil
		t.publishFooter()
	}
	releaseCommandDetails(t)
	if a.openSessions == nil {
		a.openSessions = map[string]*conversation{}
	}
	// A closed, never-sent draft otherwise has no history entry. Publish
	// its first snapshot so the user can reopen it during this session,
	// not just after the quit-time save. Existing snapshots already have
	// a history entry and remain in openSessions with any newer draft.
	if a.core != nil && !t.Busy && len(t.Messages) == 0 && t.Draft != "" && !t.SnapshotQueued {
		a.persist(t)
	}
	if !t.Busy && len(t.PendingAttachments) == 0 {
		t.MD = nil

		a.releaseAttachmentImages(t)
		a.forgetAttachmentImageCache(t.ID)
	}
	// Keep only the most recent disposable transcript. Unsaved input, pending
	// or failed snapshots, and running work must survive for another save.
	for id, old := range a.openSessions {
		if old != t && !old.Busy && !old.deletingHistory && old.Draft == "" && len(old.PendingAttachments) == 0 && !old.AttachmentLoading {
			a.persistClearedDraft(old)
			if !old.sessionWritesUnsaved() {
				delete(a.openSessions, id)
			}
		}
	}
	a.openSessions[t.ID] = t
}

func (a *desktop) newSession() {
	if a.closing {
		return
	}
	defer a.publishRoute()
	if a.page == "models" {
		a.cancelOAuthWhenLeaving()
	}
	t := a.current()
	if t == nil {
		return
	}
	if a.page == "settings" {
		a.commitSettingsOnLeave()
	}
	next := a.freshConversation(t.Workspace)
	next.Model = t.Model
	next.ModelRef = modelIdentityCopy(t.ModelRef)
	next.Reasoning = t.Reasoning
	if a.core != nil && next.ToolMode != backend.ChatMode {
		a.core.RetryFailedMcpServers()
	}
	next.ToolOverrides = maps.Clone(t.ToolOverrides)
	if a.core != nil {
		_ = a.core.SetSessionToolOverrides(next.ID, next.ToolOverrides)
	}
	a.focusValue().Set(next.ID)
	keepInTabs := t.Busy || t.uiState().CompactBusy || t.hasPendingInput()
	if keepInTabs {
		// Active runs need their event target. An unsent draft can have no
		// history entry yet, and pending attachments live only in memory.
		a.appendWorkspaceTab(next)
	} else {
		a.rememberSession(t)
		a.replaceWorkspaceTabSession(a.active, next)
	}
	a.refreshNativeTray()
	a.page = "chat"
	if keepInTabs {
		a.activateTab(len(a.tabs) - 1)
	} else {
		a.activateTab(a.active)
		a.revealCurrentChat()
	}
	a.notifySuccess(locales.Text("已新建会话"))
	if a.win != nil {
		a.refreshSessionFooter(next)
		a.refreshGit(next)
	}
	a.releaseMemory()
}

func modelLabel(p, m string) string {
	if p == "" {
		return m
	}
	return p + " / " + m
}

// notify is called on the UI thread; the view drains the queue into the
// window's toast service so background work never captures a UI context.
func (a *desktop) notify(message string)        { a.queueNotice(message, "info") }
func (a *desktop) notifyError(message string)   { a.queueNotice(message, "error") }
func (a *desktop) notifySuccess(message string) { a.queueNotice(message, "success") }
func (a *desktop) queueNotice(message, kind string) {
	message = locales.Text(message)
	if message == "" {
		return
	}
	now := time.Now()
	if a.noticeRecent == nil {
		a.noticeRecent = map[string]time.Time{}
	}
	for key, deadline := range a.noticeRecent {
		if !now.Before(deadline) {
			delete(a.noticeRecent, key)
		}
	}
	dedupeKey := kind + "\x00" + message
	if deadline := a.noticeRecent[dedupeKey]; now.Before(deadline) {
		return
	}
	a.noticeSequence++
	deadline := now.Add(allyNoticeDuration)
	a.noticeRecent[dedupeKey] = deadline
	item := queuedNotice{toast: ui.Toast{ID: fmt.Sprintf("ally-notice-%d", a.noticeSequence), Title: message, Type: kind}, deadline: deadline}
	if len(a.notifications) >= 8 {
		a.notifications = a.notifications[1:]
	}
	a.notifications = append(a.notifications, item)
	if a.noticeReady != nil {
		a.noticeReady.Set(a.noticeSequence)
	}
}

func (a *desktop) fail(err error) {
	if err != nil {
		a.win.Update(func() { a.notifyError(err.Error()) })
	}
}

// job runs work off the UI thread and reports the failure it meets. A success
// shows only the notice the caller names: opening a folder or cancelling a run
// speaks for itself, and a default "操作完成" there told the user nothing.
func (a *desktop) job(work func() error, notice ...string) {
	go func() {
		err := work()
		a.win.Update(func() {
			if err != nil {
				a.notifyError(err.Error())
				return
			}
			if len(notice) > 0 {
				a.notifySuccess(notice[0])
			}
		})
	}()
}
func (a *desktop) chooseWorkspace() {
	go func() {
		p, e := a.core.SelectWorkspace()
		if e != nil {
			a.fail(e)
			return
		}
		if p != "" {
			a.win.Update(func() { a.showWorkspaceVisit(p); a.config.Workspace = p; a.newConversation(p) })
		}
	}()
}

// inject delivers a follow-up into the live run instead of starting a new one:
// the backend queues it and the model picks it up at the next agent step, so a
// running conversation accepts more input, including attachments.
func (a *desktop) inject(t *conversation, text string) bool {
	if a.upd.status.peek().installing() || a.upd.status.peek().Applied {
		return false
	}
	if text == "" && len(t.PendingAttachments) == 0 {
		return false
	}
	if t.RunID == "" {
		a.notifyError(locales.Text("本轮正在启动，请稍后再追加"))
		return false
	}
	attachments := append([]backend.AttachmentInput(nil), t.PendingAttachments...)
	if err := a.core.InjectRunMessage(t.RunID, text, attachments...); err != nil {
		a.notifyError(locales.Text("追加失败：") + err.Error())
		return false
	}
	display := text
	if display == "" && len(attachments) > 0 {
		display = locales.Text("附件：") + attachments[0].Name
	}
	displayAttachments := attachmentDisplayRows(attachments)
	invalidateChatSearch(t)
	row := map[string]any{"role": "user", "content": display, "attachments": displayAttachments}
	t.Messages = append(t.Messages, row)
	if t.UI != nil && t.UI.AutoCompactInputs != nil {
		t.UI.AutoCompactInputs = append(t.UI.AutoCompactInputs, row)
	}
	t.PendingAttachments = nil
	defer t.publishActivity()
	t.PendingAttachmentImages = nil
	a.loadSentAttachmentImages(t, attachments)
	t.setDraft("")
	t.Status = locales.Text("已追加，本轮继续执行…")
	followLatest(t)
	a.persist(t)
	return true
}

// chatConfig carries only the Tab's choices. The backend combines them with
// current saved settings before freezing a new session's context and tools.
// Summary compaction also needs this model overlay for a restored session.
func (a *desktop) chatConfig(t *conversation) (backend.ConfigState, bool) {
	// Always send the session's list, including an explicit empty list. A new
	// run publishes this config as its live roots and must not erase UI grants.
	cfg := backend.ConfigState{Workspace: t.Workspace, ExtraRoots: append([]string{}, t.ExtraRoots...)}
	model, found := modelEntryForRef(a.config, t.ModelRef, t.Model)
	if !found {
		return cfg, false
	}
	cfg = cfg.WithChatModel(model)
	if t.Reasoning != "" {
		cfg.ReasoningEffort = t.Reasoning
	}
	return cfg, cfg.Model != ""
}

func (a *desktop) send(t *conversation, text string) bool {
	return a.sendWithPTCAdmission(t, text, false)
}

// Only a PTC send passes the extra asynchronous Python check. Returning false
// while the check is pending keeps the native editor/command picker intact.
func (a *desktop) sendWithPTCAdmission(t *conversation, text string, ptcChecked bool) bool {
	text = strings.TrimSpace(text)
	if (text == "" && len(t.PendingAttachments) == 0) || t.AttachmentLoading || !a.ready || a.closing || a.upd.status.peek().installing() || a.upd.status.peek().Applied {
		return false
	}
	if t.deletingHistory || a.sessionDeleting[t.ID] {
		return false
	}
	if t.ptcProbe != nil {
		a.notify(locales.Text("正在检查 Python 3…"))
		return false
	}
	if t.Busy {
		return a.inject(t, text)
	}
	if t.UI != nil && t.UI.CompactBusy {
		return false // Keep the draft and attachments while manual compaction owns the session.
	}
	if t.Model == "" {
		a.notifyError(locales.Text("请先在模型页面配置并选择模型"))
		return false
	}
	cfg, found := a.chatConfig(t)
	if !found {
		a.notifyError(locales.Text("所选模型已不存在，请重新选择"))
		return false
	}
	attachments := append([]backend.AttachmentInput(nil), t.PendingAttachments...)
	var restore *ptcSendRestore
	if backend.NormalizeToolMode(t.ToolMode) == backend.PTCMode {
		if !ptcChecked && a.core != nil {
			a.beginPTCProbe(t, &ptcProbeRequest{send: true, text: text, draft: t.Draft, mode: backend.PTCMode, model: t.Model, modelRef: modelIdentityCopy(t.ModelRef), attachments: attachments})
			return false
		}
		// StartChat checks Python again at admission. The tiny race between
		// the two checks must not lose a user's submitted input.
		restore = &ptcSendRestore{index: len(t.Messages), title: t.Title, draft: t.Draft, text: text, attachments: attachments, images: t.PendingAttachmentImages}
	}
	display := text
	if display == "" && len(attachments) > 0 {
		display = locales.Text("附件：") + attachments[0].Name
	}
	if len(t.Messages) == 0 {
		t.Title = short(display, 64)
	}
	displayAttachments := attachmentDisplayRows(attachments)
	invalidateChatSearch(t)
	t.Messages = append(t.Messages, map[string]any{"role": "user", "content": display, "attachments": displayAttachments})
	t.PendingAttachments = nil
	defer t.publishActivity()
	t.PendingAttachmentImages = nil
	a.loadSentAttachmentImages(t, attachments)
	a.setConversationBusy(t, true)
	t.trayOutcome = ""
	a.refreshNativeTray()
	t.setDraft("")
	t.Status = locales.Text("正在连接模型…")
	followLatest(t)
	a.persist(t)
	req := backend.ChatRequest{SessionID: t.ID, Message: text, Attachments: attachments, Config: cfg, SubagentModel: t.SubagentModel, ToolMode: t.ToolMode, ToolOverrides: maps.Clone(t.ToolOverrides)}
	t.startSequence++
	sequence := t.startSequence
	go func() {
		id, err := a.core.StartChat(req)
		a.win.Update(func() { a.finishChatStart(t, sequence, id, err, restore) })
	}()
	return true
}

type ptcSendRestore struct {
	index              int
	title, draft, text string
	attachments        []backend.AttachmentInput
	images             map[string]*ui.Bitmap
}

func (a *desktop) finishChatStart(t *conversation, sequence uint64, id string, err error, restore ...*ptcSendRestore) {
	if errors.Is(err, backend.ErrPTCUnavailable) {
		a.notifyError(locales.Text("PTC 模式需要本机 Python 3。"))
	} else if err != nil {
		a.notifyError(err.Error())
	}
	// Only an unacknowledged local send owns this callback. An API run can
	// win admission, or an entire turn can finish before StartChat returns.
	if sequence != t.startSequence || !t.Busy || t.RunID != "" {
		return
	}
	if err != nil {
		a.setConversationBusy(t, false)
		if errors.Is(err, backend.ErrPTCUnavailable) && len(restore) > 0 && restore[0] != nil {
			saved := restore[0]
			// Only this pending send owns its optimistic user row. If another
			// draft was typed, leave it alone and retain the failed prompt as
			// a visible record rather than overwriting the user's newer text.
			if t.Draft == "" && saved.index >= 0 && len(t.Messages) == saved.index+1 && str(t.Messages[saved.index], "role") == "user" {
				t.Messages = t.Messages[:saved.index]
				t.Title = saved.title
				draft := saved.draft
				if draft == "" {
					draft = saved.text
				}
				t.setDraft(draft)
				for _, att := range saved.attachments {
					t.cancelAttachmentDecode(att.ID)
					delete(t.AttachmentImages, att.ID)
					// Retire any decode result posted before cancellation.
					if t.AttachmentImageVersions != nil {
						t.AttachmentImageVersions[att.ID]++
					}
				}
				invalidateChatSearch(t)
				resetTranscriptTail(t, saved.index)
				followLatest(t)
			} else {
				invalidateChatSearch(t)
				t.Messages = append(t.Messages, map[string]any{"role": "assistant", "content": locales.Text("PTC 模式需要本机 Python 3。"), "error": true})
			}
			// Merge rather than replace any attachments queued while the
			// rejected admission was pending.
			t.PendingAttachments = append(slices.Clone(saved.attachments), t.PendingAttachments...)
			if len(saved.images) > 0 {
				images := maps.Clone(saved.images)
				maps.Copy(images, t.PendingAttachmentImages)
				t.PendingAttachmentImages = images
			}
			t.publishActivity()
			t.Status = locales.Text("PTC 模式需要本机 Python 3。")
			t.trayOutcome = "error"
			a.refreshNativeTray()
			t.publishChatRows()
			a.persist(t)
			if a.current() == t {
				a.focusValue().Set(t.ID)
			}
			return
		}
		t.trayOutcome = "error"
		a.refreshNativeTray()
		t.Status = err.Error()
		invalidateChatSearch(t)
		t.Messages = append(t.Messages, map[string]any{"role": "assistant", "content": err.Error(), "error": true})
		t.publishChatRows()
		a.persist(t)
		return
	}
	t.RunID = id
	a.dispatchPendingConversationCancel(t)
}

func snapshotForPersistence(t *conversation) (backend.SessionSnapshot, error) {
	// Detach the JSON-shaped transcript before the asynchronous save. Copying
	// maps/slices directly avoids encoding and decoding the entire conversation
	// on every persisted UI event. Unusual values still use a JSON round-trip so
	// the snapshot keeps the old normalization behavior for them.
	var msgs []map[string]any
	if t.Messages != nil {
		msgs = make([]map[string]any, len(t.Messages))
		active := make(map[snapshotCloneVisit]struct{})
		for i, message := range t.Messages {
			if message == nil {
				continue
			}
			messageCopy := message
			var detachedResult map[string]any
			// Drop transient tool output before recursively copying it. This only
			// mutates the shallow copy; the live transcript remains unchanged.
			mcp := isMCPDisplayTool(message)
			if mcp || toolshared.OmitToolResultOnDisk(toolMessageName(message)) {
				messageCopy = maps.Clone(message)
				if (mcp && retainMCPDisplaySummary(messageCopy)) || (!mcp && retainSnapshotToolSummary(messageCopy)) {
					// The projection already owns its metadata maps and slices.
					// Clone the remaining message fields only once.
					detachedResult = messageCopy["result"].(map[string]any)
					delete(messageCopy, "result")
				}
			}
			clear(active)
			var cloned any
			var err error
			if detachedResult != nil {
				// messageCopy already owns its top-level map. Clone its remaining
				// values in place rather than allocating a second map per tool.
				active[snapshotCloneVisit{kind: reflect.Map, ptr: reflect.ValueOf(message).Pointer()}] = struct{}{}
				for key, value := range messageCopy {
					messageCopy[key], err = cloneSnapshotJSONValue(value, 1, active)
					if err != nil {
						break
					}
				}
				cloned = messageCopy
			} else {
				cloned, err = cloneSnapshotJSONValue(messageCopy, 0, active)
			}
			if err != nil {
				// A failed clone is not an empty conversation. Keep the disk copy.
				return backend.SessionSnapshot{ID: t.ID}, fmt.Errorf("snapshot message %d: %w", i+1, err)
			}
			msgs[i], _ = cloned.(map[string]any)
			delete(msgs[i], compactionDisplayKey)
			if detachedResult != nil {
				msgs[i]["result"] = detachedResult
			}
		}
	}
	msgs = slices.DeleteFunc(msgs, pendingDelegateNotice)
	// Stored image references are durable; avoid copying large base64 payloads
	// into every snapshot once the backend confirms the image was saved.
	for _, m := range msgs {
		for _, att := range messageAttachmentList(m) {
			if str(att, "imageRef") != "" {
				delete(att, "dataUrl")
			}
		}
	}
	var detached []map[string]any
	if t.UI != nil {
		for _, row := range t.UI.agents.detachedRows(t.Messages) {
			clone, err := cloneSnapshotJSONValue(row, 0, make(map[snapshotCloneVisit]struct{}))
			if err != nil {
				return backend.SessionSnapshot{ID: t.ID}, fmt.Errorf("snapshot subagent %s: %w", str(row, "subId"), err)
			}
			data := clone.(map[string]any)
			delete(data, "_edits")
			detached = append(detached, data)
		}
	}
	return backend.SessionSnapshot{ID: t.ID, ToolMode: backend.NormalizeToolMode(t.ToolMode), ToolOverrides: maps.Clone(t.ToolOverrides), Title: t.Title, Draft: t.Draft, Workspace: t.Workspace, ExtraRoots: slices.Clone(t.ExtraRoots), CreatedAt: t.Created, UpdatedAt: time.Now().UnixMilli(), ContextTokens: t.ContextTokens, HasSnapshot: true, Messages: msgs, DetachedSubagents: detached}, nil
}

const maxSnapshotCloneDepth = 10_000

type snapshotCloneVisit struct {
	kind reflect.Kind
	ptr  uintptr
}

// cloneSnapshotJSONValue detaches the generic JSON values used by transcript
// messages. The bounded recursion also turns cycles into the same all-or-none
// snapshot failure the previous JSON marshal path produced.
func cloneSnapshotJSONValue(value any, depth int, active map[snapshotCloneVisit]struct{}) (any, error) {
	if depth > maxSnapshotCloneDepth {
		return nil, fmt.Errorf("session snapshot nesting exceeds %d", maxSnapshotCloneDepth)
	}
	switch value := value.(type) {
	case map[string]any:
		if value == nil {
			return map[string]any(nil), nil
		}
		visit := snapshotCloneVisit{kind: reflect.Map, ptr: reflect.ValueOf(value).Pointer()}
		if _, exists := active[visit]; exists {
			return nil, fmt.Errorf("session snapshot contains a cycle")
		}
		active[visit] = struct{}{}
		defer delete(active, visit)
		mapCopy := make(map[string]any, len(value))
		for key, nested := range value {
			cloned, err := cloneSnapshotJSONValue(nested, depth+1, active)
			if err != nil {
				return nil, err
			}
			mapCopy[key] = cloned
		}
		return mapCopy, nil
	case []any:
		return cloneSnapshotJSONArray(value, depth, active)
	case []map[string]any:
		return cloneSnapshotJSONArray(value, depth, active)
	case nil, bool, string:
		return value, nil
	case time.Time:
		// MarshalText validates the same RFC3339 constraints as MarshalJSON,
		// without a JSON encoder/decoder round-trip for every running tool.
		text, err := value.MarshalText()
		if err != nil {
			return nil, err
		}
		return string(text), nil
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, fmt.Errorf("session snapshot contains a non-finite number")
		}
		return value, nil
	case int:
		return float64(value), nil
	case int8:
		return float64(value), nil
	case int16:
		return float64(value), nil
	case int32:
		return float64(value), nil
	case int64:
		return float64(value), nil
	case uint:
		return float64(value), nil
	case uint8:
		return float64(value), nil
	case uint16:
		return float64(value), nil
	case uint32:
		return float64(value), nil
	case uint64:
		return float64(value), nil
	default:
		data, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		var cloned any
		if err := json.Unmarshal(data, &cloned); err != nil {
			return nil, err
		}
		return cloned, nil
	}
}

// Snapshot arrays accept either source slice shape but always write []any.
func cloneSnapshotJSONArray[T any](value []T, depth int, active map[snapshotCloneVisit]struct{}) (any, error) {
	if value == nil {
		return []any(nil), nil
	}
	visit := snapshotCloneVisit{kind: reflect.Slice, ptr: reflect.ValueOf(value).Pointer()}
	if len(value) > 0 {
		if _, exists := active[visit]; exists {
			return nil, fmt.Errorf("session snapshot contains a cycle")
		}
		active[visit] = struct{}{}
		defer delete(active, visit)
	}
	sliceCopy := make([]any, len(value))
	for i, nested := range value {
		cloned, err := cloneSnapshotJSONValue(nested, depth+1, active)
		if err != nil {
			return nil, err
		}
		sliceCopy[i] = cloned
	}
	return sliceCopy, nil
}

// An empty draft can still be a change. Flush it before evicting the
// conversation: the window's final save can no longer see it afterwards.
func (a *desktop) persistClearedDraft(t *conversation) {
	if t.snapshotHadDraft && t.Draft == "" {
		a.persist(t)
	}
}

// Every queued write owns its own ticket. Finishing an earlier attempt must
// not make a newer in-memory edit safe to evict.
type sessionWriteTicket struct {
	durable atomic.Bool
	pending atomic.Pointer[backend.SessionSnapshot]
}

// Only queued writes may share rows. Both snapshots are already detached from
// the UI, and SaveSession treats the message maps as read-only. Compare the
// actual projected values: even an old tool row can change during a run.
func (t *conversation) queueSnapshot(s *backend.SessionSnapshot) *sessionWriteTicket {
	if t.snapshotWrite != nil {
		if prior := t.snapshotWrite.pending.Load(); prior != nil {
			for i, row := range s.Messages[:min(len(s.Messages), len(prior.Messages))] {
				if snapshotValuesEqual(row, prior.Messages[i]) {
					s.Messages[i] = prior.Messages[i]
				}
			}
		}
	}
	t.snapshotWrite = new(sessionWriteTicket)
	t.snapshotWrite.pending.Store(s)
	return t.snapshotWrite
}

// The snapshot clone already rejected cycles. Preserve nil vs empty containers
// and signed zero, which have distinct JSON representations.
func snapshotValuesEqual(x, y any) bool {
	switch a := x.(type) {
	case map[string]any:
		b, ok := y.(map[string]any)
		return ok && (a == nil) == (b == nil) && maps.EqualFunc(a, b, snapshotValuesEqual)
	case []any:
		b, ok := y.([]any)
		return ok && (a == nil) == (b == nil) && slices.EqualFunc(a, b, snapshotValuesEqual)
	case float64:
		b, ok := y.(float64)
		return ok && math.Float64bits(a) == math.Float64bits(b)
	case float32:
		b, ok := y.(float32)
		return ok && math.Float32bits(a) == math.Float32bits(b)
	case nil, bool, string, int, int64:
		return x == y
	}
	return false
}

func (t *sessionWriteTicket) unsaved() bool { return t != nil && !t.durable.Load() }

func (t *conversation) sessionWritesUnsaved() bool {
	return t.snapshotWrite.unsaved() || t.rootsWrite.unsaved()
}

func (a *desktop) persist(t *conversation) {
	if a.sessionDeleting[t.ID] {
		return
	}
	t.SnapshotQueued = true
	t.snapshotHadDraft = t.Draft != ""
	s, captureErr := snapshotForPersistence(t)
	write, roots := t.queueSnapshot(&s), t.rootsWrite
	t.rememberSaveState()
	id := t.ID
	a.queueSessionWrite(id, "session:"+id, func() error {
		defer write.pending.Store(nil)
		if captureErr != nil {
			return captureErr
		}
		if err := a.core.SaveSession(s); err != nil {
			return err
		}
		// A complete save covers the roots too. The reverse is not true.
		a.writeFailures.record("session-roots:"+id, nil)
		if roots != nil {
			roots.durable.Store(true)
		}
		write.durable.Store(true)
		return nil
	})
}

func (a *desktop) persistSessionExtraRoots(t *conversation) {
	write := new(sessionWriteTicket)
	t.rootsWrite = write
	id, roots := t.ID, slices.Clone(t.ExtraRoots)
	a.queueSessionWrite(id, "session-roots:"+id, func() error {
		if err := a.core.SaveSessionExtraRoots(id, roots); err != nil {
			return err
		}
		write.durable.Store(true)
		return nil
	})
}

// Reserve the tails on the UI thread. A multi-session deletion waits for
// exactly its targets, while independent sessions never queue behind each other.
func (a *desktop) reserveSessionWrites(ids ...string) ([]<-chan struct{}, chan struct{}) {
	if a.persistTails == nil {
		a.persistTails = make(map[string]chan struct{})
	}
	// Closed tails need not survive the next reservation.
	for id, tail := range a.persistTails {
		select {
		case <-tail:
			delete(a.persistTails, id)
		default:
		}
	}
	previous := make([]<-chan struct{}, 0, len(ids))
	done := make(chan struct{})
	for _, id := range ids {
		if tail := a.persistTails[id]; tail != nil && tail != done {
			previous = append(previous, tail)
		}
		a.persistTails[id] = done
	}
	return previous, done
}

func waitSessionWrites(tails []<-chan struct{}) {
	for _, tail := range tails {
		<-tail
	}
}

// Grant edits and snapshots for the same session must reach disk in order.
func (a *desktop) queueSessionWrite(id, resource string, write func() error) {
	previous, done := a.reserveSessionWrites(id)
	closing := a.closing
	go func() {
		defer close(done)
		waitSessionWrites(previous)
		err := write()
		a.writeFailures.record(resource, err)
		// The quit barrier reports errors and reloads the index once on abort.
		if a.win == nil || closing {
			return
		}
		if err != nil {
			a.fail(err)
			return
		}
		a.publishSavedSessionIndex()
	}()
}

func (a *desktop) publishSavedSessionIndex() {
	if list, revision, err := a.core.SessionIndexSnapshot(); err == nil {
		a.win.Update(func() { a.applySessionIndex(list, revision) })
	}
}

func (a *desktop) openSession(id string) {
	if a.closing || a.quitReady || a.sessionDeleting[id] {
		return
	}
	sequence := a.beginSessionNavigation()
	if a.page == "models" {
		a.cancelOAuthWhenLeaving()
	}
	for i, t := range a.tabs {
		if t.ID == id {
			if a.page == "settings" {
				a.commitSettingsOnLeave()
			}
			a.activateSessionTab(i)
			return
		}
	}
	if t := a.openSessions[id]; t != nil {
		if a.cachedSessionNeedsTempWorkspace(t) {
			a.pendingSessionOpenID = id
			a.restoreSessionTempWorkspace(sequence, backend.SessionSnapshot{}, t)
			return
		}
		a.showSession(t)
		return
	}
	a.pendingSessionOpenID = id
	// An immediate reopen must not outrun an evicted draft's write.
	previous := a.persistTails[id]
	go func() {
		if previous != nil {
			<-previous
		}
		s, err := a.core.LoadSession(id)
		// Only replace a cleaned temporary workspace. Never silently route a
		// missing project to a different directory.
		if err == nil && (s.Workspace == "" || tempWorkspace(s.Workspace)) {
			if info, statErr := os.Stat(s.Workspace); statErr != nil || !info.IsDir() {
				a.win.Update(func() { a.restoreSessionTempWorkspace(sequence, s, nil) })
				return
			}
		}
		a.win.Update(func() { a.finishSessionOpen(sequence, s, err) })
	}()
}

// A cached temporary session can outlive the directory owned by its tabs.
// Closing the last such tab also schedules asynchronous deletion: do not
// reopen that same root even before the deletion has actually completed.
func (a *desktop) cachedSessionNeedsTempWorkspace(t *conversation) bool {
	if t.Workspace == "" {
		return true
	}
	if !tempWorkspace(t.Workspace) {
		return false
	}
	for _, tab := range a.tabs {
		if sameWorkspace(tab.Workspace, t.Workspace) {
			info, err := os.Stat(t.Workspace)
			return err != nil || !info.IsDir()
		}
	}
	return true
}

func (a *desktop) restoreSessionTempWorkspace(sequence uint64, s backend.SessionSnapshot, cached *conversation) {
	if !a.ownsSessionNavigation(sequence) || a.win == nil || a.core == nil {
		return
	}
	go func() {
		root, err := a.core.CreateTempWorkspace()
		a.win.Update(func() { a.finishRestoredSessionTempWorkspace(sequence, s, cached, root, err) })
	}()
}

// Both cold and cached sessions use the same navigation ownership and cleanup
// lifecycle. The cached instance must survive; its unsent attachments and
// newer draft do not necessarily exist in the persisted snapshot.
func (a *desktop) finishRestoredSessionTempWorkspace(sequence uint64, s backend.SessionSnapshot, cached *conversation, root string, err error) {
	if !a.ownsSessionNavigation(sequence) {
		a.discardUnopenedTempWorkspace(root)
		return
	}
	if cached == nil {
		s.Workspace = root
		a.finishSessionOpen(sequence, s, err)
		return
	}
	a.pendingSessionOpenID = ""
	if err != nil {
		a.notifyError(err.Error())
		return
	}
	cached.Workspace = root
	a.showSession(cached)
	// Update an existing history entry to the replacement root. No attachment
	// persistence policy changes; pending attachments stay on the cached tab.
	if cached.SnapshotQueued {
		a.persist(cached)
	}
}

func (a *desktop) finishSessionOpen(sequence uint64, s backend.SessionSnapshot, err error) {
	if !a.ownsSessionNavigation(sequence) {
		return
	}
	a.pendingSessionOpenID = ""
	if err != nil {
		a.notifyError(err.Error())
		return
	}
	t := a.conversationFromSnapshot(s)
	for _, message := range t.Messages {
		if str(message, "role") == "tool_call" || str(message, "toolCallId") != "" {
			normalizeToolMessage(message)
		}
		normalizeLoadedCancellation(message)
		prepareCompactionDisplay(message)
		if !retainMCPDisplaySummary(message) && !isMCPDisplayTool(message) {
			retainSnapshotToolSummary(message)
		}
		retainCreateDisplayPreview(message)
	}
	restoreRoundStats(t)
	a.showSession(t)
}

func (a *desktop) conversationFromSnapshot(s backend.SessionSnapshot) *conversation {
	t := a.freshConversation(s.Workspace)
	t.ID, t.Title, t.Created, t.Messages, t.ContextTokens = s.ID, s.Title, s.CreatedAt, s.Messages, s.ContextTokens
	t.ExtraRoots = slices.Clone(s.ExtraRoots)
	t.ToolMode = backend.NormalizeToolMode(s.ToolMode)
	t.ToolOverrides = backend.NormalizeToolOverrides(s.ToolOverrides)
	if a.core != nil {
		if err := a.core.SetSessionToolOverrides(t.ID, t.ToolOverrides); err != nil {
			log.Printf("restore session tool overrides: %v", err)
		}
	}
	t.setDraft(s.Draft)
	t.SnapshotQueued = true
	t.snapshotHadDraft = s.Draft != ""
	t.uiState().agents.restore(t.Messages, s.DetachedSubagents, true)
	if s.HasSnapshot {
		t.rememberSaveState()
	}
	return t
}

func (a *desktop) activateSessionTab(index int) {
	a.page = "chat"
	a.activateTab(index)
	a.revealCurrentChat()
	a.refreshFiles()
	a.refreshSessionFooter(a.current())
	a.refreshGit(a.current())
}

func (a *desktop) showSession(next *conversation) {
	defer a.publishRoute()
	if a.page == "settings" {
		a.commitSettingsOnLeave()
	}
	if a.page == "models" {
		a.cancelOAuthWhenLeaving()
	}
	reuse := -1
	for i, t := range a.tabs {
		if t.ID == next.ID {
			a.activateSessionTab(i)
			return
		}
		if !sameWorkspace(t.Workspace, next.Workspace) {
			continue
		}
		if next.Model == "" {
			next.Model = t.Model
			next.ModelRef = modelIdentityCopy(t.ModelRef)
		}
		if i == a.active && blankTab(t) {
			reuse = i
		}
	}
	if a.core != nil {
		next.uiState().setPlan(a.core.GetPlan(next.ID), next.Busy)
	}
	// A saved session takes over the blank tab of its own workspace: a
	// conversation with nothing sent yet has nothing to keep, and leaving it
	// beside the session it opened made one project read as two workspaces.
	if reuse >= 0 {
		a.discardBlankTab(a.tabs[reuse])
		a.replaceWorkspaceTabSession(reuse, next)
		a.refreshNativeTray()
		a.activateSessionTab(reuse)
		return
	}
	a.appendWorkspaceTab(next)
	if backend.NormalizeToolMode(next.ToolMode) != backend.ChatMode {
		a.core.RetryFailedMcpServers()
	}
	a.refreshNativeTray()
	a.activateSessionTab(len(a.tabs) - 1)
}

func (t *conversation) hasPendingInput() bool {
	return t.Draft != "" || t.AttachmentLoading || len(t.PendingAttachments) != 0 || len(t.PendingAttachmentImages) != 0
}

// blankTab reports a conversation that holds nothing yet: no message, no draft,
// no attachment waiting to be sent and no work in flight. Its tab can carry the
// session the user opens in its place.
func blankTab(t *conversation) bool {
	return !t.Busy && !t.uiState().CompactBusy && len(t.Messages) == 0 && !t.hasPendingInput()
}

// discardBlankTab releases what the replaced conversation still holds; the tab
// itself stays and shows the session loaded into it.
func (a *desktop) discardBlankTab(t *conversation) {
	a.persistClearedDraft(t)
	a.releaseSessionHTMLPreviews(t.ID)
	if t.sessionWritesUnsaved() {
		// Reuse the visible tab without losing a pending draft clear or grant
		// edit. The retained conversation can retry on the quit barrier.
		a.rememberSession(t)
		return
	}
	if a.openSessions[t.ID] == t {
		delete(a.openSessions, t.ID)
	}
	releaseCommandDetails(t)
	a.releaseAttachmentImages(t)
	a.forgetAttachmentImageCache(t.ID)
}

// onEvent is wired to the backend event sink; the dispatcher lives in
// events.go so the chat, task and update streams stay together.
func (a *desktop) onEvent(name string, payload any) { a.dispatchEvent(name, payload) }
func (a *desktop) refreshFiles(manual ...bool) {
	if !a.explorer || a.core == nil || a.win == nil {
		return
	}
	t := a.current()
	if t == nil {
		return
	}
	if a.filesF.Search.Query != "" && workspaceKey(t.Workspace) == a.fileRoot {
		a.searchFiles(a.filesF.Search.Query)
		return
	}
	a.fileEpoch++
	root := t.Workspace
	a.prepareFileTree(root)
	epoch := a.fileEpoch
	a.closeFileInfo()
	if root == "" {
		return
	}
	go func() {
		r, e := a.core.ListFiles(backend.ListFilesRequest{Workspace: root, Path: ".", MaxDepth: 1, Limit: 1000, IncludeHidden: true, IncludeIgnored: true})
		a.win.Update(func() {
			if epoch != a.fileEpoch {
				return
			}
			if e != nil {
				a.notifyError(e.Error())

				return
			}
			a.applyFileTreeEntries("", r.Entries)
			if len(manual) > 0 && manual[0] {
				a.notifySuccess(locales.Text("资源树已刷新"))
			}
			if r.Truncated {
				a.notify(locales.Text("文件过多，目录列表仅显示前 1000 项"))
			}
		})
	}()
}

type workspaceFileLoadOptions struct {
	discardConfirmed  bool
	preferHTMLPreview bool
	post              func(func())
}

func (a *desktop) openFile(path string, options workspaceFileLoadOptions) {
	t := a.current()
	if t == nil {
		return
	}
	if workspaceFileKindForPath(path) == workspaceFileProperties {
		a.openFileInfo(path)
		return
	}
	// Normalize the playlist policy here, where the file is chosen, so rendering
	// the toolbar never writes UI state.
	if workspaceFileKindForPath(path).hasMediaPlayer() {
		a.media.ensureMode()
	}
	scope := editorScopeForTab(t)
	group := a.editorGroupIndex(scope)
	if file := a.editorDocument(scope, path); file != nil {
		if existingGroup := a.editorGroupContaining(scope, file.Path); existingGroup >= 0 {
			group = existingGroup
		}
		a.selectEditorDocument(scope, file.Path, group, true)
		return
	}
	a.loadWorkspaceFile(scope, path, nil, group, options)
}

func workspaceKey(root string) string { return workspaceKeyForOS(root, runtime.GOOS) }

func workspaceKeyForOS(root, goos string) string {
	root = filepath.Clean(root)
	// Match the desktop editor's case policy without conflating distinct Linux paths.
	if goos == "windows" || goos == "darwin" {
		return strings.ToLower(root)
	}
	return root
}

func (a *desktop) activeFile() *workspaceFile {
	t := a.current()
	if t == nil {
		return nil
	}
	scope := editorScopeForTab(t)
	key := scope.key()
	if state := a.editorStates[key]; state != nil {
		group := a.editorGroupIndex(scope)
		pane := state.Groups[group]
		if pane == nil || pane.Active == "" {
			return nil
		}
		if docs := a.editorDocumentsByTab[key]; docs != nil {
			return docs[editorDocumentKey(pane.Active)]
		}
		return nil
	}
	return a.workspaceFiles[key]
}

func (a *desktop) loadWorkspaceFile(scope editorScope, path string, expected *workspaceFile, group int, options workspaceFileLoadOptions) {
	post := options.post
	if a.win != nil {
		post = a.win.Update
	}
	if a.core == nil {
		return
	}
	kind := workspaceFileKindForPath(path)
	pendingLoad, ctx := a.beginEditorFileLoad(scope, path)
	// Keep the pending load cancellable even for a detached editor. Without
	// a window or view dispatcher there is nowhere to deliver the read.
	if post == nil {
		return
	}
	var openIntent *editorOpenIntent
	if expected == nil {
		openIntent = a.beginEditorOpen(scope, group)
		if openIntent != nil {
			openIntent.preferHTMLPreview = options.preferHTMLPreview
			pendingLoad.pane = openIntent.pane
		}
	}
	infoGeneration := a.filesF.InfoGeneration
	expectedVersion := uint64(0)
	if expected != nil && expected.Editor != nil && expected.Editor.Buffer != nil {
		expectedVersion = expected.Editor.Buffer.Version()
	}
	go func() {
		req := backend.WorkspacePathRequest{Workspace: scope.root, Path: path}
		var newFile *workspaceFile
		var previewErr error
		var buffer *editor.Buffer
		var loadedText string
		if kind.isOfficeDocument() {
			var document string
			document, previewErr = a.core.ReadWorkspaceOfficeHTML(ctx, req)
			if previewErr == nil {
				newFile = &workspaceFile{Path: path, PreviewHTML: document}
			}
		} else if kind == workspaceFileSVG {
			source, err := a.core.ReadWorkspaceSVGAt(ctx, req)
			previewErr = err
			if err == nil {
				document, renderErr := svgPreviewHTML(path, source)
				previewErr = renderErr
				if renderErr == nil {
					newFile = &workspaceFile{Path: path, PreviewHTML: document}
				}
			}
		} else if kind.isDirectWebViewFile() {
			localPath, err := a.core.GetWorkspaceMediaPath(req)
			previewErr = err
			if err == nil {
				newFile = &workspaceFile{Path: path, PreviewPath: localPath}
			}
		} else {
			r, err := a.core.ReadWorkspaceFileAt(req)
			previewErr = err
			if err == nil {
				if ctx.Err() != nil {
					return
				}
				loadedText = r.Content
				buffer = editor.NewBuffer(loadedText)
				buffer.SetLanguage(editor.LanguageFor(path))
				newFile = &workspaceFile{Path: path, Version: r.Version}
			}
		}
		if ctx.Err() != nil {
			if newFile != nil {
				releaseWorkspaceFileValue(newFile)
			}
			return
		}
		post(func() {
			if ctx.Err() != nil {
				if newFile != nil {
					releaseWorkspaceFileValue(newFile)
				}
				return
			}
			if !a.finishEditorFileLoad(pendingLoad) {
				if newFile != nil {
					releaseWorkspaceFileValue(newFile)
				}
				return
			}
			if a.closing {
				if newFile != nil {
					releaseWorkspaceFileValue(newFile)
				}
				return
			}
			if !a.editorOpenPaneExists(scope, openIntent) || !a.workspaceFileLoadStillCurrent(scope, path, expected, expectedVersion, options.discardConfirmed) {
				if newFile != nil {
					releaseWorkspaceFileValue(newFile)
				}
				return
			}
			if kind.isOfficeDocument() && expected != nil && (newFile != nil || previewErr != nil) {
				a.publishDocumentPreview(scope, expected, newFile, previewErr)
				return
			}
			if previewErr != nil {
				// A failed refresh must not replace an existing document with
				// an empty error placeholder, especially after a discard prompt.
				if expected != nil {
					a.notifyError(locales.Text("打开文件失败：") + previewErr.Error())
					return
				}
				a.handleFileLoadError(scope, path, kind, previewErr, group, infoGeneration, openIntent)
				return
			}
			if newFile == nil {
				a.notifyError(locales.Text("打开文件失败：未返回文件内容"))
				return
			}
			if kind.isPreviewOnly() {
				newFile.Editor = emptyFileEditor()
			} else {
				newFile.Editor = &editor.State{
					Buffer: buffer, Font: editor.Font{Family: appFontFamily, Size: fsEditor},
					Label: locales.Text("文件编辑器"), NoScrollPastEnd: true,
					// MyGo beta14 enables sticky scope headers by default. Keep Ally's existing viewport.
					NoStickyScroll: true,
				}
				a.configureEditorAssist(scope, newFile)
			}
			a.installWorkspaceFile(scope, newFile, expected, group, openIntent)

			if !kind.isPreviewOnly() {
				// Display the file before preparing completions and symbols. The
				// worker owns its text snapshot; only the UI thread publishes it.
				version := buffer.Version()
				go func(file *workspaceFile, source string) {
					index := buildEditorAssistIndex(path, source, version)
					post(func() { a.installEditorAssist(scope, file, buffer, index) })
				}(newFile, loadedText)
			}
			if expected != nil && expected.Path == path {
				a.notifySuccess(locales.Text("文件已刷新"))
			}
		})
	}()
}

func (a *desktop) workspaceFileLoadStillCurrent(scope editorScope, path string, expected *workspaceFile, version uint64, discardConfirmed bool) bool {
	current := a.editorDocument(scope, path)
	if current != expected {
		return false
	}
	if expected == nil {
		return true
	}
	if expected.Saving.Peek() || expected.Editor == nil || expected.Editor.Buffer == nil {
		a.notify(locales.Text("文件状态已变化，已取消加载"))
		return false
	}
	if expected.Editor.Buffer.Version() != version {
		a.notify(locales.Text("文件加载期间内容已变化，已取消替换"))
		return false
	}
	modified := expected.Editor.Buffer.Modified()
	if modified && !discardConfirmed {
		a.notify(locales.Text("文件有未保存修改，已取消替换"))
		return false
	}
	// Discard was confirmed for a dirty buffer. A completed save clears
	// Modified without advancing Version; its older read must not win.
	return !discardConfirmed || modified
}

func (a *desktop) confirmDiscardFile(scope editorScope, file *workspaceFile, action func()) {
	if !a.workspaceFileCurrent(scope, file) || file.discardPending {
		return
	}
	file.discardPending = true
	a.confirmation.Ask(a.win, locales.Text("未保存的文件"), locales.Text("放弃对 ")+file.Path+locales.Text(" 的修改？"), "", locales.Text("取消"), locales.Text("放弃修改"), func(ok bool, err error) {
		file.discardPending = false
		if !a.workspaceFileCurrent(scope, file) {
			return
		}
		if err != nil {
			a.notifyError(err.Error())
			return
		}
		if ok {
			action()
		}
	})
}

// refreshWorkspaceFile ignores presses still queued for a replaced or closed
// editor. A repeated press during the same load need not cancel and restart it.
func (a *desktop) refreshWorkspaceFile(scope editorScope, file *workspaceFile, group int) {
	if !a.workspaceFileCurrent(scope, file) || file.Saving.Peek() || file.Editor == nil || file.Editor.Buffer == nil {
		return
	}
	if a.editorFileLoads[editorFileLoadKey(scope, file.Path)] != nil {
		return
	}
	if file.Editor.Buffer.Modified() {
		a.confirmDiscardFile(scope, file, func() {
			a.loadWorkspaceFile(scope, file.Path, file, group, workspaceFileLoadOptions{discardConfirmed: true})
		})
		return
	}
	a.loadWorkspaceFile(scope, file.Path, file, group, workspaceFileLoadOptions{})
}

func (a *desktop) saveFile() {
	t := a.current()
	file := a.activeFile()
	if t == nil || file == nil {
		return
	}
	a.saveWorkspaceFile(editorScopeForTab(t), file)
}

// modified also subscribes mounted labels and actions to buffer changes.
func (f *workspaceFile) modified() bool {
	if f.Editor == nil || f.Editor.Buffer == nil {
		return false
	}
	f.Saving.Get() // MarkSavedAt updates the baseline, not the editor version.
	f.Editor.Version()
	return f.Editor.Buffer.Modified()
}

func (a *desktop) setWorkspaceFileSaving(file *workspaceFile, saving bool) {
	file.Saving.Set(saving)
	if file.Editor != nil {
		file.Editor.ReadOnly = a.closing || saving
		file.Editor.Refresh()
	}
}

func (a *desktop) saveWorkspaceFile(scope editorScope, file *workspaceFile) {
	if a.win != nil {
		a.saveWorkspaceFileAsync(scope, file, a.win.Update)
	}
}

func (a *desktop) saveWorkspaceFileAsync(scope editorScope, file *workspaceFile, post func(func())) {
	if file == nil || file.Editor == nil || file.Editor.Buffer == nil || workspaceFileKindForPath(file.Path).isPreviewOnly() || file.Saving.Peek() || !file.Editor.Buffer.Modified() {
		return
	}
	if cut := a.filesF.Moving; cut != nil && sameWorkspace(scope.root, cut.root) && workspacePathContains(cut.path, file.Path) {
		a.notify(locales.Text("文件正在移动，请稍后保存"))
		return
	}
	buffer := file.Editor.Buffer
	buffer.EndGroup() // Later edits must form their own undo step.
	snapshot := buffer.Snapshot()
	a.setWorkspaceFileSaving(file, true)
	req := backend.SaveWorkspaceFileRequest{Workspace: scope.root, Path: file.Path, Version: file.Version}
	go func() {
		// Snapshots are immutable. Materialize the normalized text off the UI
		// thread; the backend still preserves the file's encoding and line endings.
		req.Content = snapshot.String()
		result, err := a.core.SaveWorkspaceFile(req)
		post(func() {
			defer a.setWorkspaceFileSaving(file, false)
			if file.Editor == nil || file.Editor.Buffer != buffer {
				return
			}
			if err != nil {
				a.notifyError(locales.Text("保存失败：") + err.Error())
				return
			}
			file.Version = result.Version
			buffer.MarkSavedAt(snapshot)
			a.notify(locales.Text("文件已保存"))
		})
	}()
}

// Load a bounded history outside the view; never perform disk IO in key handlers.
// Only read older prompts when Up reaches the beginning of this tab.
func (a *desktop) recallWorkspaceInput(t *conversation, draft string) bool {
	st := t.uiState()
	if st.WorkspaceHistory != nil || a.core == nil || a.win == nil || st.HistoryIndex > 0 ||
		st.HistoryIndex < 0 && (strings.TrimSpace(draft) != "" || len(inputHistory(t)) > 0) {
		return false
	}
	if st.historyLoading {
		return true
	}
	workspace := t.Workspace
	entries, _ := a.workspaceSessions(workspace)
	if len(entries) == 0 {
		return false
	}
	ids := make([]string, 0, 30)
	for _, entry := range entries[:min(30, len(entries))] {
		if entry.ID != t.ID {
			ids = append(ids, entry.ID)
		}
	}
	if len(ids) == 0 {
		return false
	}
	st.historyLoading = true
	st.historyRecall = true
	index, count := st.HistoryIndex, len(t.Messages)
	go func() {
		var groups [][]string
		total := 0
		for _, id := range ids {
			prompts, err := a.core.LoadSessionPrompts(id, 200-total)
			if err != nil {
				continue
			}
			groups = append(groups, prompts)
			total += len(prompts)
			if total >= 200 {
				break
			}
		}
		var history []string
		for n := len(groups) - 1; n >= 0; n-- {
			history = append(history, groups[n]...)
		}
		if len(history) > 200 {
			history = history[len(history)-200:]
		}
		a.win.Update(func() {
			st.historyLoading = false
			if a.closing || t.UI != st || !sameWorkspace(t.Workspace, workspace) || !slices.Contains(a.tabs, t) {
				return
			}
			recall := st.historyRecall && a.page == "chat" && a.current() == t && t.Draft == draft && st.HistoryIndex == index && len(t.Messages) == count
			applyWorkspaceHistory(t, history, recall)
		})
	}()
	return true
}
