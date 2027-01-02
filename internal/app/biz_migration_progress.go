// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"sync"
	"time"
)

// MigrationProgress is phase-local. Total is zero while the work cannot be
// counted; a completed count means the corresponding units were verified.
type MigrationProgress struct {
	Phase       string
	Done, Total int
}

const (
	MigrationPreparing  = "preparing"
	MigrationWorkspaces = "workspaces"
	MigrationSessions   = "sessions"
	MigrationVerifying  = "verifying"
	MigrationCleaning   = "cleaning"
)

type migrationProgressKey struct{}

type migrationReporter struct {
	mu       sync.Mutex
	report   func(MigrationProgress)
	progress MigrationProgress
	last     time.Time
}

func migrationProgress(ctx context.Context) *migrationReporter {
	reporter, _ := ctx.Value(migrationProgressKey{}).(*migrationReporter)
	return reporter
}

func (r *migrationReporter) begin(phase string, total int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.progress = MigrationProgress{Phase: phase, Total: total}
	r.last = time.Now()
	r.report(r.progress)
}

func (r *migrationReporter) advance(n int) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.progress.Done += n
	// Coalesce fast completions without ever dropping the final count. The
	// callback is serialized so concurrent workers cannot regress the UI.
	if r.progress.Done == r.progress.Total || time.Since(r.last) >= 100*time.Millisecond {
		r.last = time.Now()
		r.report(r.progress)
	}
}
