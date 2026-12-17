// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ExplorerCut is a single workspace entry, never a path supplied by the clipboard.
type ExplorerCut struct {
	workspace, path string
	original        os.FileInfo
}

func explorerMoveSource(root, rel string) (string, os.FileInfo, error) {
	if !filepath.IsLocal(rel) || filepath.Clean(rel) == "." || strings.TrimSpace(rel) != rel {
		return "", nil, errors.New("invalid workspace move source")
	}
	src, info, err := resolveDeleteTarget([]string{root}, rel)
	if err != nil {
		return "", nil, err
	}
	if info == nil {
		return "", nil, os.ErrNotExist
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return "", nil, errors.New("cannot move links or special files")
	}
	if blocked, reason := isDangerousDeletePath(src); blocked {
		return "", nil, errors.New(reason)
	}
	if err := checkExplorerDirectory(root, filepath.Dir(src)); err != nil {
		return "", nil, err
	}
	return src, info, nil
}

// Allow the workspace itself to be an alias, but never traverse a link below it.
func checkExplorerDirectory(root, dir string) error {
	if !insideRoot(root, dir) {
		return errors.New("directory outside workspace")
	}
	for !samePath(root, dir) {
		info, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("not a plain workspace directory: %s", dir)
		}
		dir = filepath.Dir(dir)
	}
	return nil
}

func (a *App) PrepareExplorerCut(workspace, rel string) (*ExplorerCut, error) {
	if !filepath.IsAbs(workspace) {
		return nil, errors.New("workspace is required")
	}
	cfg, err := a.configForWorkspace(workspace)
	if err != nil {
		return nil, err
	}
	_, info, err := explorerMoveSource(cfg.Workspace, rel)
	if err != nil {
		return nil, err
	}
	// Windows lazily resolves the file ID. Capture it before the path can be reused.
	if !os.SameFile(info, info) {
		return nil, errors.New("cannot identify move source")
	}
	return &ExplorerCut{cfg.Workspace, rel, info}, nil
}

// MoveExplorerEntry never falls back to copy/delete, even across volumes.
func (a *App) MoveExplorerEntry(cut *ExplorerCut, target string, openPaths []string) (string, error) {
	if cut == nil || cut.original == nil || (target != "" && !filepath.IsLocal(target)) || strings.TrimSpace(target) != target {
		return "", errors.New("invalid workspace move")
	}
	cfg, err := a.configForWorkspace(cut.workspace)
	if err != nil {
		return "", err
	}
	a.fileOpsMu.Lock()
	defer a.fileOpsMu.Unlock()
	root := cfg.Workspace
	src, info, err := explorerMoveSource(root, cut.path)
	if err != nil {
		return "", err
	}
	if !os.SameFile(cut.original, info) {
		return "", errors.New("source changed since cut")
	}
	dir := filepath.Join(root, target)
	if err := checkExplorerDirectory(root, dir); err != nil {
		return "", err
	}
	if samePath(filepath.Dir(src), dir) {
		return cut.path, nil
	}
	if info.IsDir() && insideRoot(src, dir) {
		return "", errors.New("cannot move a directory into itself")
	}
	dst := nonConflictingDestPath(dir, filepath.Base(src))
	rel, err := filepath.Rel(root, dst)
	if err != nil {
		return "", err
	}
	for _, p := range openPaths {
		p = strings.ToLower(filepath.Clean(p))
		if insideRoot(strings.ToLower(rel), p) {
			return "", errors.New("destination is already open in the editor")
		}
	}
	resolved, err := resolveWritableFilePath([]string{root}, rel)
	if err != nil {
		return "", err
	}
	if !samePath(dst, resolved) {
		return "", errors.New("move destination changed")
	}
	if err := renameExplorerExclusive(src, dst); err != nil {
		return "", err
	}
	a.invalidateWorkspaceMapCache(cfg)
	a.invalidateGitStatus(root)
	return filepath.ToSlash(rel), nil
}
