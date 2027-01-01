// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"time"
)

var errRunStorage = errors.New("cannot persist agent run")
var errIdempotencyConflict = errors.New("idempotency key already used for a different request")

// One atomic record per session. Replace the accepted input with its outcome
// after checkpointing. Never replay side effects after a process restart.
type apiRunRecord struct {
	Outcome     sessionRunOutcome `json:"outcome"`
	Input       string            `json:"input,omitempty"`
	Attachments []AttachmentInput `json:"attachments,omitempty"`
	Receipts    []apiRunReceipt   `json:"receipts,omitempty"`
}
type apiRunReceipt struct{ Key, Digest, RunID string }

func (a *App) apiRunPath(id string) string {
	return filepath.Join(a.sessionsDir, "runs", url.PathEscape(id)+".json")
}

func (a *App) saveAPIRun(id string, record apiRunRecord) error {
	if a.sessionDB != nil {
		defer a.sessionRecordsMu.lock(id)()
		return a.sessionDB.saveRun(id, a.databaseWorkspace(id), record)
	}
	if a.sessionsDir == "" {
		return errors.New("session storage is not initialized")
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return writeAtomicBytesWithSync(a.apiRunPath(id), data, 0600, true)
}

func (a *App) readAPIRun(id string) (apiRunRecord, error) {
	if a.sessionDB != nil {
		return a.sessionDB.readRun(id)
	}
	var record apiRunRecord
	if a.sessionsDir == "" {
		return record, nil
	}
	data, err := os.ReadFile(a.apiRunPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return record, nil
	}
	if err != nil {
		return record, err
	}
	if err = json.Unmarshal(data, &record); err != nil {
		return record, err
	}
	if record.Outcome.RunID == "" && (record.Outcome != (sessionRunOutcome{}) || len(record.Receipts) == 0) {
		return record, errors.New("invalid run checkpoint")
	}
	return record, nil
}

// Native turns and history truncation can supersede an HTTP result. Keep
// receipts for retries, without creating checkpoints for desktop-only chats.
// Caller owns the live run or the session mutation reservation.
func (a *App) syncExistingAPIRun(id string, outcome sessionRunOutcome) {
	if id == "" {
		return
	}
	record, err := a.readAPIRun(id)
	if err == nil {
		if record.Outcome.RunID == "" && len(record.Receipts) == 0 {
			return
		}
		if outcome.RunID == "" && len(record.Receipts) == 0 {
			if a.sessionDB != nil {
				err = a.saveAPIRun(id, apiRunRecord{})
			} else {
				err = os.Remove(a.apiRunPath(id))
			}
		} else {
			err = a.saveAPIRun(id, apiRunRecord{Outcome: outcome, Receipts: record.Receipts})
		}
	}
	if err != nil {
		a.logAppError("sync shared session result", "sessionId", id, "error", err.Error())
	}
}

// Called under the per-session admission reservation. Only new jobs have
// receipts. Guarded follow-ups use the live run ID instead.
func (record *apiRunRecord) reserveKey(key string, body any) (string, error) {
	if key == "" {
		return "", nil
	}
	fields, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	receipt := apiRunReceipt{Key: fmt.Sprintf("%x", sha256.Sum256([]byte(key))), Digest: fmt.Sprintf("%x", sha256.Sum256(fields))}
	for _, prior := range record.Receipts {
		if prior.Key == receipt.Key {
			if prior.Digest != receipt.Digest {
				return "", errIdempotencyConflict
			}
			return prior.RunID, nil
		}
	}
	record.Receipts = append(record.Receipts, receipt)
	if n := len(record.Receipts); n > 64 {
		record.Receipts = record.Receipts[n-64:]
	}
	return "", nil
}

// A running marker without a live owner belongs to an interrupted process.
func (a *App) apiReadOutcome(w http.ResponseWriter, id string, state apiSessionRead) (apiRunRecord, bool) {
	if state.changing && state.runID == "" {
		apiWriteError(w, 409, "session changed while reading; retry the request")
		return apiRunRecord{}, false
	}
	if state.outcome.RunID != "" || state.runID != "" {
		return apiRunRecord{Outcome: state.outcome}, true
	}
	record, err := a.readAPIRun(id)
	if err != nil {
		apiWriteError(w, 500, "cannot read run checkpoint")
		return apiRunRecord{}, false
	}
	if current := a.apiSessionReadState(id); current.changing || current.outcome != state.outcome || current.runID != state.runID {
		apiWriteError(w, 409, "session changed while reading; retry the request")
		return apiRunRecord{}, false
	}
	if record.Outcome.Status == "running" {
		record.Outcome.Status = "interrupted"
		record.Outcome.Error = "service stopped before the final checkpoint; verify side effects before retrying"
	}
	return record, true
}

func (a *App) sessionLastAccessLocked(id string) time.Time {
	last := time.UnixMilli(a.sessionRunOutcomes[id].UpdatedAt)
	if state := a.historyCacheStates[id]; state != nil && state.lastAccess.After(last) {
		last = state.lastAccess
	}
	return last
}

func (a *App) pruneIdleSessions(now time.Time) {
	const keep = 128
	type candidate struct {
		id   string
		last time.Time
	}
	a.mu.Lock()
	ids := make(map[string]bool, len(a.historyCacheStates))
	for id := range a.historyCacheStates {
		ids[id] = true
	}
	for id := range a.sessionRunOutcomes {
		ids[id] = true
	}
	for _, id := range a.runSessions {
		delete(ids, id)
	}
	idle := make([]candidate, 0, len(ids))
	for id := range ids {
		idle = append(idle, candidate{id, a.sessionLastAccessLocked(id)})
	}
	a.mu.Unlock()
	sort.Slice(idle, func(i, j int) bool { return idle[i].last.After(idle[j].last) })
	for i, item := range idle {
		if i >= keep || now.Sub(item.last) >= 30*time.Minute {
			_ = a.releaseSessionIfIdle(item.id, false, item.last)
		}
	}
}
