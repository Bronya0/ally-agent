package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/gofrs/flock"
)

type runtimeLifecycle struct {
	runTimeout           time.Duration
	maxRuns              int           // Zero preserves unrestricted desktop and server admission.
	askTimeout           time.Duration // headless default per question batch
	workspace            string
	requestShutdown      context.CancelFunc
	mcpCwdOnce           sync.Once
	mcpCwd               string
	mcpCwdErr            error
	stopMu               sync.Mutex
	skipSessionRetention bool // an HTTP writer did not drain cleanly
	background           sync.WaitGroup
	lock                 *flock.Flock
	cancel               context.CancelFunc
}

const runtimeLockFileName = "runtime.lock"

// acquireRuntimeLock excludes all hosts from concurrently writing one data directory.
func (a *App) acquireRuntimeLock() error {
	if a.runtime.lock != nil {
		return nil
	}
	dir := a.AppDataDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock := flock.New(filepath.Join(dir, runtimeLockFileName))
	locked, err := lock.TryLock()
	if err != nil {
		return err
	}
	if !locked {
		return fmt.Errorf("data directory already in use: %s", dir)
	}

	a.runtime.lock = lock
	return nil
}

// startRuntime is shared by desktop and server hosts. Install event sinks first.
func (a *App) startRuntime(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	prelocked := a.runtime.lock != nil
	if err := a.acquireRuntimeLock(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	a.runtime.cancel = cancel
	a.ctx = ctx
	if err := a.initializeGlobalDatabase(); err != nil {
		cancel()
		if !prelocked {
			_ = a.runtime.lock.Unlock()
			a.runtime.lock = nil
		}
		return err
	}
	if err := a.ensureInitialized(); err != nil {
		cancel()
		if !prelocked {
			_ = a.closeGlobalDatabase()
			_ = a.runtime.lock.Unlock()
			a.runtime.lock = nil
		}
		return err
	}
	if err := a.initializeSessionDatabase(ctx); err != nil {
		cancel()
		if !prelocked {
			_ = a.closeGlobalDatabase()
			_ = a.runtime.lock.Unlock()
			a.runtime.lock = nil
		}
		return err
	}
	// Track storage accesses before admission, but keep deferred retention off
	// the startup path. The first idle pass will protect every touched session.
	a.sessionRecordsMu.beginRetention()
	a.runtime.background.Add(1)
	go func() {
		defer a.runtime.background.Done()
		defer a.sessionRecordsMu.endRetention()
		retentionPending := true
		ticker := time.NewTimer(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if retentionPending && a.sessionRetentionIdle() && a.runDeferredSessionRetention(ctx) {
					a.sessionRecordsMu.endRetention()
					retentionPending = false
				}
				maintenanceCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				if a.globalDB != nil && a.globalDB.Stats().InUse == 0 {
					if err := sqliteMaintain(maintenanceCtx, a.globalDB, true); err != nil && maintenanceCtx.Err() == nil {
						a.logAppError("global SQLite maintenance", "error", err.Error())
					}
				}
				if a.sessionDB != nil {
					if err := a.sessionDB.maintain(maintenanceCtx); err != nil && maintenanceCtx.Err() == nil {
						a.logAppError("workspace SQLite maintenance", "error", err.Error())
					}
				}
				cancel()
				ticker.Reset(5 * time.Minute)
			}
		}
	}()
	a.startHeartbeat(ctx)
	// Warm the one-time POSIX login-shell PATH probe without delaying the UI.
	// command/service wait on the same sync.Once if needed.
	go warmCommandEnvironment()
	if err := a.startScheduledTaskManager(); err != nil {
		a.logAppError("scheduled tasks load failed", "error", err.Error())
	}
	// Keep filesystem maintenance off the startup path and outside a.mu.
	// One tracked worker prevents cleanup/index repair from flooding disk at boot.
	a.mu.Lock()
	workspace := a.config.Workspace
	a.mu.Unlock()
	a.runtime.background.Add(1)
	go func() {
		defer a.runtime.background.Done()
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		a.runStartupMaintenance(ctx, workspace)
	}()

	// Start the async recorder. Historical usage loads on first use.
	// Neither startup disk IO nor persistence can block normal chat handling.
	if a.stats != nil {
		a.stats.globalDB = a.globalDB
		a.stats.start(ctx)
	}
	go func() {
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			a.emitRipgrepMissingIfNeeded()
			a.emitGitBashMissingIfNeeded()
		}
	}()
	// Initialize MCP manager.
	cfg, err := a.getConfig()
	if err == nil {
		root, _ := a.mcpWorkspaceRoot(cfg)
		if root != "" {
			manager := a.newConfiguredMcpManager(root)
			// 指针发布持 a.mu，读点统一走 activeMcpManager：启动期前端绑定
			// 与聊天可能已经开始并发读这个字段。
			a.mu.Lock()
			a.mcpManager = manager
			a.mu.Unlock()
			a.runtime.background.Add(1)
			go func() {
				defer a.runtime.background.Done()
				if err := manager.StartAll(ctx); err != nil {
					// MCP start errors are non-fatal.
				}
				a.emitMcpStatus()
			}()

		}
	}
	return nil
}

func (a *App) runStartupMaintenance(ctx context.Context, workspace string) {
	if ctx.Err() != nil {
		return
	}
	cleanupCommandSpillFiles(workspace)
	if ctx.Err() != nil {
		return
	}
	_ = a.loadServiceHistory()
	if ctx.Err() != nil {
		return
	}
	a.cleanupStaleTempWorkspaces()
	if ctx.Err() != nil {
		return
	}
	// SQLite already reconciled routes at open. Repair would just clone and sort the entire index.
	if a.sessionDB != nil {
		return
	}
	if _, err := a.repairSessionIndex(ctx); err != nil && ctx.Err() == nil {
		a.logAppError("session index repair failed", "error", err.Error())
	}
}

// cancelActiveRuns snapshots cancellable tasks under the admission lock, then
// cancels outside it. Exiting closes admission; an update has its own guard.
func (a *App) cancelActiveRuns(stopAdmission bool) {
	a.mu.Lock()
	if stopAdmission {
		a.stopping = true
	}
	cancels := make([]context.CancelFunc, 0, len(a.runs)+len(a.compactingCancels))
	for _, cancel := range a.runs {
		cancels = append(cancels, cancel)
	}
	for _, cancel := range a.compactingCancels {
		cancels = append(cancels, cancel)
	}
	a.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

// waitActiveRuns returns the remaining task count when the deadline expires.
func (a *App) waitActiveRuns(ctx context.Context) int {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		a.mu.Lock()
		remaining := len(a.runs) + len(a.compactingCancels)
		a.mu.Unlock()
		if remaining == 0 || ctx.Err() != nil {
			return remaining
		}
		select {
		case <-ctx.Done():
		case <-tick.C:
		}
	}
}

// stopRuntime closes admission before cancelling runs, and waits for runChat's
// deferred checkpoints before tearing down resources or releasing the data lock.
func (a *App) stopRuntime(timeout time.Duration, keepSessions ...string) error {
	a.runtime.stopMu.Lock()
	defer a.runtime.stopMu.Unlock()
	// MCP 先进入退出态，且必须在取消 runtime ctx 之前：取消会让在飞的拨号失败，
	// 那条失败路径会去 Close 客户端（远程服务端要发会话 DELETE 并自等 5s 超时，
	// stdio 还有优雅退出等待）。先置退出标记，后面所有关闭路径直接跳过。
	if manager := a.activeMcpManager(); manager != nil {
		manager.AbandonForExit()
	}
	if a.sshPool != nil {
		a.sshPool.Close()
	}
	protected := make(map[string]bool, len(keepSessions))
	for _, id := range keepSessions {
		protected[id] = true
	}
	a.mu.Lock()
	for _, id := range a.runSessions {
		protected[id] = true
	}
	for id := range a.compactingCancels {
		protected[id] = true
	}
	a.stopping = true
	a.mu.Unlock()
	if a.runtime.cancel != nil {
		a.runtime.cancel()
	}
	a.cancelActiveRuns(true)
	deadline, stopDeadline := context.WithTimeout(context.Background(), timeout)
	defer stopDeadline()
	end, _ := deadline.Deadline()
	// Kill managed services immediately, in parallel with run checkpointing.
	// Do not skip their cleanup when checkpointing consumes the shutdown budget.
	servicesDone := make(chan error, 1)
	go func() { servicesDone <- a.stopAllServicesWithError() }()
	shutdownErr := a.shutdownScheduledTasks(time.Until(end))
	if a.waitActiveRuns(deadline) != 0 {
		shutdownErr = errors.Join(shutdownErr, errors.New("shutdown timed out waiting for task checkpoints"))
	}
	var servicesErr error
	resourceErr := waitRuntimeShutdown(deadline, func() error {
		servicesErr = <-servicesDone
		return nil
	})
	if resourceErr != nil {
		return errors.Join(shutdownErr, resourceErr)
	}
	backgroundDone := make(chan struct{})
	go func() { a.runtime.background.Wait(); close(backgroundDone) }()
	select {
	case <-backgroundDone:
	case <-deadline.Done():
		shutdownErr = errors.Join(shutdownErr, errors.New("shutdown timed out waiting for background initialization"))
	}
	err := waitRuntimeShutdown(deadline, func() error {
		var cleanupErr error
		if shutdownErr == nil && servicesErr == nil {
			a.cleanupTempWorkspacesOnExit()
			if a.runtime.mcpCwd != "" {
				cleanupErr = os.RemoveAll(a.runtime.mcpCwd)
			}
		}
		a.mu.Lock()
		oauth := a.chatGPT
		a.mu.Unlock()
		if oauth != nil {
			oauth.Close()
		}
		if a.stats != nil {
			cleanupErr = errors.Join(cleanupErr, a.stats.stop(min(statsShutdownTimeout, max(0, time.Until(end)))))
		}
		return cleanupErr
	})
	// The stats writer can exhaust its shorter budget while the runtime
	// deadline is still open. Keep the directory locked until it finishes.
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errStatsFlushTimeout) {
		return errors.Join(shutdownErr, servicesErr, err)
	}
	err = errors.Join(shutdownErr, servicesErr, err)
	// A live service can still write workspace data: preserve its directories
	// and the data lock, but always close OAuth and flush statistics above.
	if shutdownErr == nil && servicesErr == nil && a.runtime.lock != nil {
		if err == nil && !a.runtime.skipSessionRetention && deadline.Err() == nil {
			if retentionErr := waitRuntimeShutdown(deadline, func() error {
				return a.deferSessionRetention(protected)
			}); retentionErr != nil {
				if errors.Is(retentionErr, context.DeadlineExceeded) {
					return retentionErr // retain the data lock while the write may still be finishing
				}
				err = errors.Join(err, retentionErr)
			}
		}
		if a.sessionDB != nil {
			// Closing SQLite connections performs SQLite's normal last-connection
			// WAL checkpoint. Optional optimize/vacuum stays in the idle worker.
			dbErr := waitRuntimeShutdown(deadline, a.sessionDB.close)
			if errors.Is(dbErr, context.DeadlineExceeded) {
				return errors.Join(err, dbErr)
			}
			err = errors.Join(err, dbErr)
		}
		err = errors.Join(err, a.closeGlobalDatabase(), a.runtime.lock.Unlock())
		a.runtime.lock = nil
	}
	return err
}

// Bound every shutdown phase by the same deadline. On timeout the data lock is
// retained: unfinished workers may still be writing until the process exits.
func waitRuntimeShutdown(ctx context.Context, work func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- work() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
