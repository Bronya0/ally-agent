// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.

package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ally-dev/internal/tools/shared"

	"github.com/gofrs/flock"
)

// 临时工作空间（temp workspace）：一个随 Tab 创建/销毁的沙箱目录，
// 用于偶发的脚本试验。目录由 Go 标准库的临时目录机制（os.MkdirTemp）
// 创建，生命周期契约：
//
//   - 前端在用户点击「临时工作空间」时调用 CreateTempWorkspace 建目录并
//     打开一个 kind:'temp' 的 Tab；
//   - Tab 关闭（且后台 run 已结束）时调用 DeleteTempWorkspace 删除目录；
//     会话记录留在磁盘上，重开时由桌面端为已消失的目录重建一个。
//   - Ally 退出时删除当前运行实例创建的临时目录；
//   - 崩溃/强杀残留的目录由下次启动的陈旧清理回收（默认 24 小时阈值，
//     dev 与打包版可能并行运行，绝不误删活跃实例的目录）。
//
// 删除 API 带双重护栏：目标必须是「系统临时根的直接子目录」且名字以
// ally-temp- 前缀开头，路径经过 filepath.Clean/EqualFold 归一比较，
// 任何越界路径一律 E_TEMP_WORKSPACE_INVALID 拒绝。删除不经由 delete 工具
// 或命令安全层，护栏即唯一边界。

const (
	// tempWorkspacePrefix 是 Ally 创建的临时工作空间目录名前缀。
	tempWorkspacePrefix = "ally-temp-"
	// Only scan aged directories; the owner lock, not the directory mtime,
	// distinguishes an abandoned workspace from another live instance's.
	staleTempWorkspaceAge = 24 * time.Hour

	tempWorkspaceScheduledTaskNotice = "注意：这个定时任务绑定在临时工作区，只在本次运行期间有效，不会保存，临时工作区关闭或退出后会自动移除。请告知用户。"
	tempWorkspaceServiceNotice       = "注意：这个后台服务绑定在临时工作区，只在本次运行期间有效，临时工作区关闭或退出后会自动停止并移除。请告知用户。"
)

// tempWorkspaceErrorCode 是临时工作空间删除护栏拒绝时使用的稳定错误码。
const tempWorkspaceErrorCode = "E_TEMP_WORKSPACE_INVALID"

type tempWorkspaceRegistry struct {
	mu      sync.Mutex
	leases  map[string]*flock.Flock
	closing bool
}

// Keep the advisory lock beside the workspace. An open lock must not prevent
// deleting the workspace itself on Windows, and it isn't a project file.
func tempWorkspaceLeasePath(dir string) string {
	return filepath.Join(filepath.Dir(dir), "."+filepath.Base(dir)+".lock")
}

// isValidTempWorkspacePath 校验 path 是否是「临时根下的 ally-temp-* 直接
// 子目录」。目录分隔符归一后按平台大小写语义比较（Windows 不区分大小写），
// 防 .. 穿越与链接拼接。
func isValidTempWorkspacePath(path string) bool {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return false
	}
	cleaned := filepath.Clean(trimmed)
	base := filepath.Base(cleaned)
	if !strings.HasPrefix(base, tempWorkspacePrefix) {
		return false
	}
	tempRoot := filepath.Clean(os.TempDir())
	dirName := filepath.Dir(cleaned)
	// 目录部分必须精确等于临时根。Windows 盘符大小写不敏感，用 EqualFold
	// 近似；其余平台要求字面相等。归一比较发生在 filepath.Clean 之后，
	// .. 穿越与多余分隔符都会被先归一再拒绻。
	if os.PathSeparator == '\\' {
		return strings.EqualFold(dirName, tempRoot)
	}
	return dirName == tempRoot
}

// CreateTempWorkspace creates a new directory and holds its lease until
// this runtime removes it or the process exits.
func (a *App) CreateTempWorkspace() (string, error) {
	registry := &a.tempWorkspaces
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if registry.closing {
		return "", errors.New("temporary workspace registry is shutting down")
	}
	dir, err := os.MkdirTemp("", tempWorkspacePrefix+"*")
	if err != nil {
		return "", err
	}
	if abs, absErr := filepath.Abs(dir); absErr == nil {
		dir = abs
	}
	lease := flock.New(tempWorkspaceLeasePath(dir), flock.SetFlag(os.O_CREATE|os.O_EXCL|os.O_RDWR))
	owned, err := lease.TryLock()
	if err != nil || !owned {
		if err == nil {
			err = errors.New("workspace is already leased")
		}
		return "", errors.Join(fmt.Errorf("lease temporary workspace: %w", err), removeTempTree(dir))
	}
	if registry.leases == nil {
		registry.leases = make(map[string]*flock.Flock)
	}
	registry.leases[dir] = lease
	return dir, nil
}

// DeleteTempWorkspace 删除一个临时工作空间目录。护栏：目标必须是系统
// 临时根的直接 ally-temp-* 子目录，否则返回 E_TEMP_WORKSPACE_INVALID。
func (a *App) DeleteTempWorkspace(path string) error {
	if !isValidTempWorkspacePath(path) {
		return shared.Newf(tempWorkspaceErrorCode, "refusing to delete %q: not an ally temp workspace under the system temp root", path)
	}
	cleaned := filepath.Clean(strings.TrimSpace(path))
	// 先取消并等待定时任务收尾：任务仍可能发布后台服务或持有目录。
	// 再停止服务，避免漏掉任务退出前刚创建的服务。
	manager, err := a.scheduledTaskManager()
	if errors.Is(err, errScheduledTaskManagerClosing) {
		// Shutdown still owns the workspace until scheduled workers stop.
		// Normal shutdown deletes it afterwards; a timeout must leave it intact.
		return err
	}
	if manager != nil {
		if err := manager.removeWorkspace(cleaned); err != nil {
			return err
		}
	}
	if err := a.stopAndRemoveWorkspaceServices(cleaned); err != nil {
		return err
	}
	return a.removeTempWorkspaceDir(cleaned)
}

func (a *App) removeTempWorkspaceDir(dir string) error {
	registry := &a.tempWorkspaces
	registry.mu.Lock()
	lease := registry.leases[dir]
	if lease != nil {
		if err := removeTempTree(dir); err != nil {
			registry.mu.Unlock()
			return err
		}
		delete(registry.leases, dir)
		err := discardTempWorkspaceLease(lease)
		registry.mu.Unlock()
		return err
	}
	registry.mu.Unlock()
	removed, err := removeAbandonedTempWorkspace(dir, time.Time{})
	if err == nil && !removed {
		return errors.New("temporary workspace is in use by another runtime")
	}
	return err
}

func discardTempWorkspaceLease(lease *flock.Flock) error {
	if err := lease.Close(); err != nil {
		return err
	}
	err := os.Remove(lease.Path())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// removeAbandonedTempWorkspace keeps any live owner's directory untouched.
// Legacy workspaces without a lease keep the old stale-cleanup behavior.
func removeAbandonedTempWorkspace(dir string, cutoff time.Time) (bool, error) {
	original, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	removeUnchanged := func() (bool, error) {
		current, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		// Another cleaner may have removed the scanned directory while
		// we were acquiring its old lease. Never delete a replacement.
		if !os.SameFile(original, current) || (!cutoff.IsZero() && current.ModTime().After(cutoff)) {
			return false, nil
		}
		err = removeTempTree(dir)
		return err == nil, err
	}

	lockPath := tempWorkspaceLeasePath(dir)
	info, err := os.Lstat(lockPath)
	if errors.Is(err, os.ErrNotExist) {
		return removeUnchanged()
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errors.New("temporary workspace lease is not a regular file")
	}
	lease := flock.New(lockPath, flock.SetFlag(os.O_RDWR))
	owned, err := lease.TryLock()
	if errors.Is(err, os.ErrNotExist) {
		// The owner removed its lease and directory while we were checking it.
		return true, nil
	}
	if err != nil || !owned {
		return false, err
	}
	// An opener of a stale lease on POSIX could acquire the unlinked
	// inode after a competing cleanup. It no longer protects this path.
	locked, err := os.Lstat(lockPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, lease.Close()
	}
	if err != nil || !os.SameFile(info, locked) {
		return false, errors.Join(err, lease.Close())
	}
	removed, err := removeUnchanged()
	if !removed || err != nil {
		return false, errors.Join(err, lease.Close())
	}
	return true, discardTempWorkspaceLease(lease)
}

// cleanupTempWorkspacesOnExit removes only this runtime's directories. Do not
// close other profiles' leases or let a late create escape this shutdown pass.
func (a *App) cleanupTempWorkspacesOnExit() {
	registry := &a.tempWorkspaces
	registry.mu.Lock()
	registry.closing = true
	paths := make([]string, 0, len(registry.leases))
	for dir := range registry.leases {
		paths = append(paths, dir)
	}
	registry.mu.Unlock()
	for _, dir := range paths {
		if err := a.removeTempWorkspaceDir(dir); err != nil {
			// Shutdown has already stopped the runtime's tasks and services.
			// If the OS still prevents deletion, leave the marker in place
			// but release its lease so a later startup can reclaim the tree.
			registry.mu.Lock()
			lease := registry.leases[dir]
			delete(registry.leases, dir)
			registry.mu.Unlock()
			if lease != nil {
				err = errors.Join(err, lease.Close())
			}
			a.logAppError("temp workspace cleanup on exit failed", "error", err, "path", dir)
		}
	}
}

// cleanupStaleTempWorkspaces 扫描系统临时根并删除陈旧的 ally-temp-* 残留
// 目录（上次进程崩溃/强杀未清理的）。只删除修改时间早于阈值的目录。
// 在 ServiceStartup 中异步调用，绝不阻塞启动。
func (a *App) cleanupStaleTempWorkspaces() {
	entries, err := os.ReadDir(os.TempDir())
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-staleTempWorkspaceAge)
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !strings.HasPrefix(name, tempWorkspacePrefix) {
			continue
		}
		full := filepath.Join(os.TempDir(), name)
		info, statErr := entry.Info()
		if statErr != nil {
			continue
		}
		if info.ModTime().After(cutoff) {
			continue
		}
		if _, err := removeAbandonedTempWorkspace(full, cutoff); err != nil {
			a.logAppError("stale temp workspace cleanup failed", "error", err, "path", full)
		}
	}
}
