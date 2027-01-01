// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

const heartbeatHours = 72
const heartbeatLimit = heartbeatHours * 60 / 5

// HeartbeatIntervals returns the supported probe intervals in minutes.
func HeartbeatIntervals() []int {
	return []int{5, 10, 15, 30, 60, 90, 120, 180, 240, 360, 480, 720, 1440}
}

// Include the endpoint even if editing the preset kept its ID. Never persist
// credentials, URLs, upstream errors or generated content in the monitor.
func (m ModelConfig) HeartbeatKey() string {
	id := m.Identity()
	sum := sha256.Sum256([]byte(m.ModelID + "\x00" + id.ProviderName + "\x00" + id.Model + "\x00" + id.BaseURL + "\x00" + id.OAuthAccountID))
	return hex.EncodeToString(sum[:16])
}

type heartbeatSeries struct {
	Key string
	// Unix seconds, negative on failure. Keep the sorted slice in place.
	Samples []int64
	Millis  int
}

type heartbeatFile struct {
	Minutes int
	Rows    []heartbeatSeries
}

type heartbeatMonitor struct {
	mu      sync.Mutex
	state   heartbeatFile
	loadErr error
	wake    chan struct{}
	cancel  context.CancelFunc
	force   bool
	running bool
}

func sampleTime(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func (s *heartbeatSeries) prune(now int64) bool {
	old := len(s.Samples)
	first := 0
	for first < old && sampleTime(s.Samples[first]) <= now-heartbeatHours*3600 {
		first++
	}
	if old-first > heartbeatLimit {
		first = old - heartbeatLimit
	}
	if first > 0 {
		s.Samples = s.Samples[:copy(s.Samples, s.Samples[first:])]
	}
	for len(s.Samples) > 0 && sampleTime(s.Samples[len(s.Samples)-1]) > now {
		s.Samples = s.Samples[:len(s.Samples)-1]
	}
	if len(s.Samples) == 0 {
		s.Millis = 0
	}
	return old != len(s.Samples)
}

func (s *heartbeatSeries) record(now int64, ok bool, ms int) {
	s.prune(now)
	if len(s.Samples) >= heartbeatLimit {
		s.Samples = s.Samples[:copy(s.Samples, s.Samples[1:])]
	}
	if !ok {
		now = -now
	}
	s.Samples = append(s.Samples, now)
	s.Millis = ms
}

// One byte per hour keeps the entire chart inline in the snapshot map.
type HeartbeatHour uint8

const (
	HeartbeatAvailable HeartbeatHour = 1 << iota
	HeartbeatFailed
	HeartbeatMixed = HeartbeatAvailable | HeartbeatFailed
)

type HeartbeatHealth struct {
	Hours               [heartbeatHours]HeartbeatHour
	Good, Total, Millis int
	Last, AsOf          int64
	OK                  bool
}

func (s *heartbeatSeries) health(now int64) HeartbeatHealth {
	h := HeartbeatHealth{AsOf: now}
	for _, v := range s.Samples {
		stamp := sampleTime(v)
		age := now - stamp
		if age < 0 || age >= heartbeatHours*3600 {
			continue
		}
		b := &h.Hours[heartbeatHours-1-age/3600]
		h.Total++
		if v > 0 {
			*b |= HeartbeatAvailable
			h.Good++
		} else {
			*b |= HeartbeatFailed
		}
		h.Last, h.OK = stamp, v > 0
	}
	if h.Total != 0 {
		h.Millis = s.Millis
	}
	return h
}

// The desktop only requests this projection while the dialog is open.
func (a *App) HeartbeatSnapshot() (int, map[string]HeartbeatHealth) {
	h := &a.heartbeat
	h.mu.Lock()
	defer h.mu.Unlock()
	result := make(map[string]HeartbeatHealth, len(h.state.Rows))
	now := time.Now().Unix()
	for i := range h.state.Rows {
		s := &h.state.Rows[i]
		result[s.Key] = s.health(now)
	}
	minutes := h.state.Minutes
	if minutes == 0 {
		minutes = 10
	}
	return minutes, result
}

func (a *App) writeHeartbeat(state heartbeatFile) error {
	if a.globalDB != nil {
		return globalTransaction(a.globalDB, func(tx *sqliteWriteTx) error { return replaceGlobalHeartbeat(tx, state) })
	}
	return writeFileAtomic(filepath.Join(a.dataDir, "heartbeat.json"), ".heartbeat-*.tmp", 0600, func(f *os.File) error {
		return json.NewEncoder(f).Encode(state)
	})
}

func (a *App) SaveHeartbeat(minutes int, keys []string) error {
	if !slices.Contains(HeartbeatIntervals(), minutes) {
		return errors.New("invalid heartbeat interval")
	}
	h := &a.heartbeat
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.loadErr != nil {
		return fmt.Errorf("heartbeat data was not loaded: %w", h.loadErr)
	}
	// Preserve model order and the first saved history for each selected key.
	selected := make(map[string]heartbeatSeries, len(keys))
	for _, key := range keys {
		selected[key] = heartbeatSeries{Key: key}
	}
	for _, old := range slices.Backward(h.state.Rows) {
		if _, ok := selected[old.Key]; ok {
			selected[old.Key] = old
		}
	}
	next := heartbeatFile{Minutes: minutes}
	a.mu.Lock()
	if a.configLoadErr != nil || (a.configFallback && len(h.state.Rows) > 0) {
		a.mu.Unlock()
		return errors.New("settings were not loaded; restore or save model settings before changing heartbeat")
	}
	for _, m := range a.config.Models {
		if row, ok := selected[m.HeartbeatKey()]; ok {
			next.Rows = append(next.Rows, row)
		}
	}
	a.mu.Unlock()
	if len(next.Rows) != len(keys) {
		return errors.New("model list changed")
	}
	if err := a.writeHeartbeat(next); err != nil {
		return err
	}
	h.state = next
	h.force = false
	if h.cancel != nil {
		h.cancel()
	}
	h.wakeLocked()
	return nil
}

// TriggerHeartbeat queues one immediate round on the existing worker.
// It never saves dialog drafts or starts a competing probe loop.
func (a *App) TriggerHeartbeat() error {
	h := &a.heartbeat
	h.mu.Lock()
	defer h.mu.Unlock()
	a.mu.Lock()
	unavailable := a.configFallback || a.configLoadErr != nil
	a.mu.Unlock()
	if unavailable {
		return errors.New("restore or save model settings before probing heartbeat")
	}
	if h.running || h.force {
		return errors.New("heartbeat probe already running")
	}
	if len(h.state.Rows) == 0 {
		return errors.New("no saved heartbeat models")
	}
	h.force = true
	h.wakeLocked()
	return nil
}

func (a *App) HeartbeatRunning() bool {
	h := &a.heartbeat
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.running || h.force
}

func (h *heartbeatMonitor) wakeLocked() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

func (a *App) loadHeartbeat() {
	h := &a.heartbeat
	h.mu.Lock()
	defer h.mu.Unlock()
	h.wake = make(chan struct{}, 1)
	h.loadErr = nil
	if a.globalDB != nil {
		state, err := readGlobalHeartbeat(a.globalDB)
		if err != nil {
			h.loadErr = err
			a.logAppError("heartbeat load failed", "error", err.Error())
			return
		}
		h.state = state
		return
	}
	var state heartbeatFile
	data, err := os.ReadFile(filepath.Join(a.dataDir, "heartbeat.json"))
	if err == nil && json.Unmarshal(data, &state) == nil && slices.Contains(HeartbeatIntervals(), state.Minutes) {
		h.state = state
	}
}

func (a *App) startHeartbeat(ctx context.Context) {
	a.loadHeartbeat()
	h := &a.heartbeat
	a.runtime.background.Add(1)
	go func() {
		defer a.runtime.background.Done()
		for ctx.Err() == nil {
			delay := a.heartbeatRound(ctx)
			var tick <-chan time.Time
			if delay > 0 {
				tick = time.After(delay)
			}
			select {
			case <-ctx.Done():
				return
			case <-h.wake:
			case <-tick:
			}
		}
	}()
}

func (a *App) heartbeatRound(parent context.Context) time.Duration {
	// Fallback settings are not evidence that monitored models were deleted.
	a.mu.Lock()
	fallback := a.configFallback
	a.mu.Unlock()
	if fallback {
		return 0
	}
	h := &a.heartbeat
	h.mu.Lock()
	if len(h.state.Rows) == 0 {
		h.mu.Unlock()
		return 0
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	h.cancel = cancel
	force := h.force
	h.force = false
	h.running = true
	interval := time.Duration(h.state.Minutes) * time.Minute
	now := time.Now().Unix()
	dirty := false
	for i := range h.state.Rows {
		dirty = h.state.Rows[i].prune(now) || dirty
	}
	h.mu.Unlock()

	a.emit("heartbeat:update", nil)
	// One configuration snapshot per round, one request at a time.
	base := a.effectiveConfig(ConfigState{})
	models := make(map[string]int, len(base.Models))
	for i, m := range base.Models {
		models[m.HeartbeatKey()] = i
	}
	h.mu.Lock()
	defer func() {
		h.running = false
		h.cancel = nil
		h.mu.Unlock()
		a.emit("heartbeat:update", nil)
	}()
	if ctx.Err() != nil {
		return 0
	}
	rows := h.state.Rows
	h.state.Rows = slices.DeleteFunc(rows, func(s heartbeatSeries) bool { _, ok := models[s.Key]; return !ok })
	dirty = dirty || len(rows) != len(h.state.Rows)
	next := time.Now().Add(interval)
	for i := range h.state.Rows {
		s := &h.state.Rows[i]
		if n := len(s.Samples); !force && n > 0 {
			if due := time.Unix(sampleTime(s.Samples[n-1]), 0).Add(interval); time.Now().Before(due) {
				if due.Before(next) {
					next = due
				}
				continue
			}
		}
		index := models[s.Key]
		h.mu.Unlock()
		// Earlier requests can take seconds. Skip a removed or retargeted entry
		// and pick up rotated credentials before sending the next request.
		a.mu.Lock()
		var m ModelConfig
		if index < len(a.config.Models) {
			m = a.config.Models[index]
		}
		a.mu.Unlock()
		current := m.HeartbeatKey() == s.Key
		start := time.Now()
		ok := current && ctx.Err() == nil && a.probeHeartbeat(ctx, modelEntryConfig(base, m))
		h.mu.Lock()
		// SaveHeartbeat can replace the entire slice while the lock is released.
		// Check cancellation before using either the old row or the next index.
		if ctx.Err() != nil {
			return 0
		}
		if !current {
			continue
		}
		s.record(start.Unix(), ok, int(time.Since(start).Milliseconds()))
		dirty = true
	}
	if dirty {
		if err := a.writeHeartbeat(h.state); err != nil {
			a.logAppError("heartbeat save failed", "error", err.Error())
		}
	}
	if len(h.state.Rows) == 0 {
		return 0
	}
	return max(time.Second, time.Until(next))
}

func (a *App) probeHeartbeat(parent context.Context, cfg ConfigState) bool {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	cfg.LLMRetries = 0
	cfg.noAdapterRetry = true
	cfg.MaxTokens = 16
	received := false
	result, err := a.streamModelResponse(ctx, cfg, cfg.Model, []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "Reply OK"}}, nil, func(e modelStreamEvent) {
		if strings.TrimSpace(e.ContentDelta) != "" || strings.TrimSpace(e.ReasoningDelta) != "" {
			received = true
			cancel()
		}
	})
	return received || (err == nil && result != nil && (strings.TrimSpace(result.Content) != "" || strings.TrimSpace(result.Reasoning) != ""))
}
