package desktop

import (
	"ally-dev/locales"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	windowWriteTimeout     = 15 * time.Second
	sessionEndWriteTimeout = 3 * time.Second
)

// Workers report errors before closing their ordered queue tail. A successful
// retry replaces the failure for that resource; consumed errors cannot poison
// every later attempt to quit/update.
type windowWriteFailures struct {
	mu    sync.Mutex
	items map[string]error
}

func (w *windowWriteFailures) record(resource string, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err == nil {
		delete(w.items, resource)
		return
	}
	if w.items == nil {
		w.items = map[string]error{}
	}
	w.items[resource] = fmt.Errorf("%s: %w", resource, err)
}

func (w *windowWriteFailures) take() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	keys := make([]string, 0, len(w.items))
	for key := range w.items {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var errs []error
	for _, key := range keys {
		errs = append(errs, w.items[key])
	}
	w.items = nil
	return errors.Join(errs...)
}

func waitWindowWrites(ctx context.Context, tails []<-chan struct{}, failures *windowWriteFailures) error {
	for _, tail := range tails {
		if tail == nil {
			continue
		}
		select {
		case <-tail:
		case <-ctx.Done():
			return fmt.Errorf(locales.Text("等待保存超时，尚未退出：%w"), ctx.Err())
		}
	}
	return failures.take()
}

// Capture snapshots/tails on the UI thread, wait only in a worker, and publish
// the outcome back to the UI. Both quit and update use this barrier.
func (a *desktop) flushWindowWrites(done func(error)) {
	tails := a.captureWindowWrites()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), windowWriteTimeout)
		defer cancel()
		err := waitWindowWrites(ctx, tails, &a.writeFailures)
		a.win.Update(func() { done(err) })
	}()
}

// flushWindowWritesNow runs the same barrier on the calling thread. The OS
// ending the session gives the process no time for a worker afterwards, so the
// quit listener must see the writes finish before it returns.
func (a *desktop) flushWindowWritesNow(timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return waitWindowWrites(ctx, a.captureWindowWrites(), &a.writeFailures)
}

// Keep only the small editable fields, never a second transcript. In-place
// event edits invalidate this baseline even when the row count is unchanged.
type sessionSaveState struct {
	title, draft, workspace, mode string
	created                       int64
	rows, tokens                  int
	historyRev                    uint64
	roots                         []string
	overrides                     map[string]bool
}

func (t *conversation) rememberSaveState() {
	t.savedState = &sessionSaveState{
		title: t.Title, draft: t.Draft, workspace: t.Workspace, mode: t.ToolMode, created: t.Created,
		rows: len(t.Messages), tokens: t.ContextTokens, historyRev: t.historyRev,
		roots: slices.Clone(t.ExtraRoots), overrides: maps.Clone(t.ToolOverrides),
	}
}

func (t *conversation) needsWindowSave() bool {
	if len(t.Messages) == 0 && t.Draft == "" && !t.SnapshotQueued {
		return false
	}
	s := t.savedState
	// A matching write in flight already has a tail in this barrier.
	// Only retry it after it actually failed.
	failed := t.snapshotWrite.unsaved() && t.snapshotWrite.pending.Load() == nil
	return s == nil || failed || t.rootsWrite.unsaved() || t.Busy ||
		s.rows != len(t.Messages) || s.historyRev != t.historyRev || s.tokens != t.ContextTokens ||
		s.title != t.Title || s.draft != t.Draft || s.workspace != t.Workspace || s.mode != t.ToolMode ||
		s.created != t.Created || !slices.Equal(s.roots, t.ExtraRoots) || !maps.Equal(s.overrides, t.ToolOverrides)
}

// captureWindowWrites queues what an exit must keep and returns the tails to
// wait for. Call it on the UI thread: it reads the tabs' drafts and the
// settings form.
func (a *desktop) captureWindowWrites() []<-chan struct{} {
	previousPrefs := a.prefsSaveTail
	if a.settingsBase != nil && a.settingsPendingEdits() {
		a.commitSettingsOnLeave()
	}
	if previousPrefs == a.prefsSaveTail {
		a.committingSettings = true
		a.savePrefs()
		a.committingSettings = false
	}
	seen := map[string]bool{}
	store := func(t *conversation) {
		if t == nil || seen[t.ID] {
			return
		}
		seen[t.ID] = true
		if t.needsWindowSave() {
			a.persist(t)
		}
	}
	for _, t := range a.tabs {
		store(t)
	}
	for _, t := range a.openSessions {
		store(t)
	}
	tails := []<-chan struct{}{a.configSaveTail, a.prefsSaveTail, a.sshAuthTail}
	for _, tail := range a.persistTails {
		tails = append(tails, tail)
	}
	return tails
}

// Keep receiving the transcript of work already in flight. The model's
// checkpoint and the richer desktop snapshot are saved separately in one record;
// the final window save must follow the UI's terminal results.
type quitTranscriptDrain struct {
	sessions map[string]*conversation
	deadline time.Time
}

func (a *desktop) collectQuitTranscripts() *quitTranscriptDrain {
	drain := &quitTranscriptDrain{sessions: map[string]*conversation{}, deadline: time.Now().Add(windowWriteTimeout)}
	for _, t := range a.tabs {
		if quitTranscriptBusy(t) {
			drain.sessions[t.ID] = t
		}
	}
	return drain
}

func quitTranscriptBusy(t *conversation) bool {
	return t != nil && (t.Busy || t.UI != nil && (t.UI.CompactBusy || t.UI.compactResultWait))
}

func (d *quitTranscriptDrain) accepts(name string, p map[string]any) bool {
	if d == nil {
		return false
	}
	t := d.sessions[str(p, "sessionId")]
	if !quitTranscriptBusy(t) {
		return false
	}
	if runID := str(p, "runId"); runID != "" && t.RunID != "" && runID != t.RunID {
		return false
	}
	for _, prefix := range []string{"run:", "tool:", "compact:", "ask:", "sub:"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return name == "plan:update"
}

func (d *quitTranscriptDrain) pending() bool {
	for _, t := range d.sessions {
		if quitTranscriptBusy(t) {
			return true
		}
	}
	return false
}

func (a *desktop) drainQuitTranscripts(done func()) {
	drain := a.collectQuitTranscripts()
	if len(drain.sessions) == 0 {
		done()
		return
	}
	a.quitDrain = drain
	for _, t := range drain.sessions {
		if !t.Busy {
			continue
		}
		if id := t.RunID; id == "" {
			// Both admission and run:start already honor this pending cancel.
			t.CancelRequested, t.hardCancelRequested = true, true
		} else {
			go func() { _ = a.core.CancelRun(id) }()
		}
	}
	a.checkQuitTranscripts(drain, done)
}

func (a *desktop) checkQuitTranscripts(drain *quitTranscriptDrain, done func()) {
	if a.quitDrain != drain {
		return
	}
	if !drain.pending() {
		a.quitDrain = nil
		done()
		return
	}
	if !time.Now().Before(drain.deadline) {
		a.abortNormalQuit(fmt.Errorf(locales.Text("等待保存超时，尚未退出：%w"), context.DeadlineExceeded).Error())
		return
	}
	for sid, t := range drain.sessions {
		if !t.Busy && quitTranscriptBusy(t) {
			// A close click may come before the backend registers compaction.
			// Keep asking while a local or API compaction is outstanding.
			go func() { _ = a.core.CancelCompaction(sid) }()
		}
	}
	time.AfterFunc(50*time.Millisecond, func() { a.win.Update(func() { a.checkQuitTranscripts(drain, done) }) })
}

func (a *desktop) abortNormalQuit(message string) {
	a.quitDrain, a.closing = nil, false
	if a.core != nil && a.win != nil {
		go a.publishSavedSessionIndex()
	}
	if a.win != nil && (!a.win.IsVisible() || a.win.IsMinimized()) {
		a.showMainWindow()
	}
	if voiceInputSupported() && a.prefs.VoiceInputEnabled {
		a.configureVoiceInput()
	}
	a.notifyError(message)
}
