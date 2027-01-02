// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ally-dev/internal/tools/pathutil"
	"golang.org/x/sync/errgroup"
)

const globalMigrationCleanupKey = "_migration_v1_cleanup"

type migrationSource struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}
type migrationCleanup struct {
	Files []migrationSource `json:"files"`
}

// Recognize only files owned by the old persistence mechanisms. Never
// recursively remove a directory or an unrelated user/export file.
func migrationSourceKind(relative string) (kind, id string) {
	if !fs.ValidPath(relative) || relative == "." || strings.Contains(relative, `\`) {
		return "", ""
	}
	dir, name := filepath.ToSlash(filepath.Dir(relative)), filepath.Base(relative)
	if dir == "." {
		if _, ok := globalDocumentKeys[name]; ok || name == "scheduled_tasks.json" || name == "heartbeat.json" {
			return "global", ""
		}
	}
	if dir == statsSubDir {
		day := strings.TrimSuffix(strings.TrimSuffix(name, ".bak"), ".json")
		if name == day+".json" || name == day+".json.bak" {
			if _, err := time.Parse("2006-01-02", day); err == nil {
				return "global", ""
			}
		}
	}
	if dir == "sessions" && name == "index.json" {
		return "index", ""
	}
	if dir == "sessions/handoff" {
		stem := strings.TrimPrefix(strings.TrimSuffix(name, ".json"), "session-")
		if _, err := hex.DecodeString(stem); err == nil && len(stem) == 64 && strings.HasSuffix(name, ".json") {
			return "handoff", ""
		}
	}
	var suffix string
	switch dir {
	case "sessions", "sessions/records":
		suffix = ".json.gz"
	case "sessions/runs":
		suffix = ".json"
	case "histories":
		if strings.HasSuffix(name, ".json.gz") {
			suffix = ".json.gz"
		} else {
			suffix = ".json"
		}
	}
	if suffix != "" {
		if stem, ok := strings.CutSuffix(name, suffix); ok {
			if id, err := url.PathUnescape(stem); err == nil && strings.TrimSpace(id) != "" && url.PathEscape(id) == stem {
				return "session", id
			}
		}
	}
	return "", ""
}

// A cleanup manifest is generated under the data-dir lock, before importing.
// Hashes ensure a manually replaced or downgraded file is never erased on a
// subsequent startup. No secrets or session contents are stored in the manifest.
func captureMigrationSources(root string, global bool) (migrationCleanup, error) {
	var result migrationCleanup
	dirs := []string{"sessions", "sessions/records", "sessions/runs", "sessions/handoff", "histories"}
	if global {
		dirs = []string{".", statsSubDir}
	}
	for _, dir := range dirs {
		full := filepath.Join(root, filepath.FromSlash(dir))
		entries, err := os.ReadDir(full)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return result, err
		}
		for _, entry := range entries {
			relative := filepath.ToSlash(filepath.Join(dir, entry.Name()))
			kind, _ := migrationSourceKind(relative)
			if kind == "" || (kind == "global") != global || entry.IsDir() {
				continue
			}
			sum, err := migrationSourceDigest(root, relative)
			if err != nil {
				return result, err
			}
			result.Files = append(result.Files, migrationSource{Path: relative, SHA256: sum})
		}
	}
	return result, nil
}

func migrationSourceDigest(root, relative string) (string, error) {
	if kind, _ := migrationSourceKind(relative); kind == "" {
		return "", errors.New("unrecognized migration source")
	}
	name := filepath.Join(root, filepath.FromSlash(relative))
	info, err := os.Lstat(name)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("migration source is not a regular file: %s", relative)
	}
	rootResolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	parentResolved, err := filepath.EvalSymlinks(filepath.Dir(name))
	if err != nil {
		return "", err
	}
	expected := filepath.Join(rootResolved, filepath.Dir(filepath.FromSlash(relative)))
	if !pathutil.SamePath(parentResolved, expected) {
		return "", fmt.Errorf("migration source is in a linked directory: %s", relative)
	}
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err = io.Copy(hash, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// Validate the complete plan first, then delete only still-matching sources.
// A crash mid-cleanup is safe: the manifest survives and missing files are
// treated as already removed on retry.
func cleanMigrationSources(root string, plan migrationCleanup) error {
	for _, source := range plan.Files {
		sum, err := migrationSourceDigest(root, source.Path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if sum != source.SHA256 {
			return fmt.Errorf("migration source changed since verification: %s", source.Path)
		}
	}
	for _, source := range plan.Files {
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(source.Path))); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	// Remove empty old storage directories, without touching unknown files.
	for _, dir := range []string{"sessions/records", "sessions/runs", "sessions/handoff", "sessions", "histories", statsSubDir} {
		path := filepath.Join(root, filepath.FromSlash(dir))
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			continue
		}
		if entries, err := os.ReadDir(path); err == nil && len(entries) == 0 {
			_ = os.Remove(path)
		}
	}
	return nil
}

func verifySessionCleanupPlan(store *sessionDatabase, plan migrationCleanup) error {
	for _, source := range plan.Files {
		kind, id := migrationSourceKind(source.Path)
		if kind == "" || kind == "global" {
			return fmt.Errorf("invalid session cleanup source: %s", source.Path)
		}
		if kind == "session" {
			route, ok := store.route(id)
			if !ok || !route.verified {
				return fmt.Errorf("unverified session source: %s", source.Path)
			}
		}
	}
	return nil
}

// Both databases must be fully verified before the first destructive action.
// The global plan was committed in the original SQLite transaction; session
// plan lives in the durable cutover marker. No normal runtime is admitted
// until cleanup finishes.
func (a *App) finishMigrationCleanup(parent context.Context, store *sessionDatabase, plan migrationCleanup) error {
	var globalPlan migrationCleanup
	if a.globalDB != nil {
		raw, err := readGlobalSetting(a.globalDB, globalMigrationCleanupKey)
		if err == nil {
			if err = json.Unmarshal(raw, &globalPlan); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	for _, source := range globalPlan.Files {
		if kind, _ := migrationSourceKind(source.Path); kind != "global" {
			return fmt.Errorf("invalid global cleanup source: %s", source.Path)
		}
	}
	combined := migrationCleanup{Files: append(append([]migrationSource(nil), globalPlan.Files...), plan.Files...)}
	if len(combined.Files) > 0 {
		progress := migrationProgress(parent)
		total := len(store.workspaces)
		if a.globalDB != nil {
			total++
		}
		progress.begin(MigrationVerifying, total)
		// Sources are about to be permanently removed. Verify the actual
		// committed databases, not only their deserialized business records.
		ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
		defer cancel()
		if a.globalDB != nil {
			if err := sqliteIntegrity(ctx, a.globalDB, false); err != nil {
				return err
			}
			progress.advance(1)
		}
		group, verifyCtx := errgroup.WithContext(ctx)
		group.SetLimit(4)
		for _, w := range store.workspaces {
			group.Go(func() error {
				defer w.db.SetMaxIdleConns(0)
				if err := sqliteIntegrity(verifyCtx, w.db, true); err != nil {
					return err
				}
				progress.advance(1)
				return nil
			})
		}
		if err := group.Wait(); err != nil {
			return err
		}
		// The verification opened every database. Do not carry that idle
		// footprint into the live runtime.
		store.poolMu.Lock()
		store.warm = nil
		store.poolMu.Unlock()

		progress.begin(MigrationCleaning, 0)
		if err := cleanMigrationSources(a.AppDataDir(), combined); err != nil {
			return err
		}
	}
	if a.globalDB != nil && len(globalPlan.Files) > 0 {
		if _, err := a.globalDB.Exec("DELETE FROM settings WHERE key=?", globalMigrationCleanupKey); err != nil {
			return err
		}
	}
	return nil
}
