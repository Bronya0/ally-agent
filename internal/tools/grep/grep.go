// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
// Package grep provides ripgrep discovery and shared traversal policies.
package grep

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Find locates the ripgrep binary. It checks the ALLY_RG_PATH env variable,
// the directory next to the running executable, common macOS homebrew paths,
// and finally PATH.
func Find() (string, error) {
	return FindForOS(runtime.GOOS)
}

// FindForOS is Find with an explicit GOOS for testability.
func FindForOS(goos string) (string, error) {
	for _, candidate := range CandidatesForOS(goos) {
		absolute, err := filepath.Abs(candidate)
		if err != nil {
			continue
		}
		if path, err := exec.LookPath(absolute); err == nil {
			return path, nil
		}
	}
	return exec.LookPath("rg")
}

// FindBundled resolves only the executable shipped in Ally's tools directory.
func FindBundled(executable, name string) (string, error) {
	if !filepath.IsAbs(executable) {
		return "", os.ErrNotExist
	}
	return exec.LookPath(bundledToolPath(executable, runtime.GOOS, name))
}

func bundledToolPath(executable, goos, name string) string {
	if goos == "windows" {
		name += ".exe"
	}
	return filepath.Join(filepath.Dir(executable), "tools", name)
}

// CandidatesForOS returns the candidate ripgrep paths for the given OS.
func CandidatesForOS(goos string) []string {
	candidates := []string{}
	if p := strings.TrimSpace(os.Getenv("ALLY_RG_PATH")); p != "" {
		candidates = append(candidates, p)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		bundled := bundledToolPath(exe, goos, "rg")
		candidates = append(candidates, bundled, filepath.Join(dir, filepath.Base(bundled)))
		if goos == "windows" {
			candidates = append(candidates, filepath.Join(dir, "tools", "rg"), filepath.Join(dir, "rg"))
		}
	}
	if goos == "darwin" {
		candidates = append(candidates,
			"/opt/homebrew/bin/rg",
			"/usr/local/bin/rg",
		)
	}
	return candidates
}

// InstallInstructions returns the per-OS install instructions shown when
// ripgrep is missing.
func InstallInstructions() []string {
	return []string{
		"Windows: winget install BurntSushi.ripgrep  (or: scoop install ripgrep / choco install ripgrep)",
		"macOS: brew install ripgrep",
		"Debian/Ubuntu: sudo apt install ripgrep",
		"Fedora: sudo dnf install ripgrep",
		"Arch: sudo pacman -S ripgrep",
		"openSUSE: sudo zypper install ripgrep",
		"Alpine: sudo apk add ripgrep",
		"Rust/Cargo: cargo install ripgrep",
	}
}

func DisplayPathForRoot(root, p string) string {
	if p == "" {
		return ""
	}
	clean := filepath.Clean(p)
	if !filepath.IsAbs(clean) {
		clean = filepath.Join(root, clean)
	}
	rel, err := filepath.Rel(root, clean)
	if err != nil || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || rel == ".." || filepath.IsAbs(rel) {
		return filepath.ToSlash(clean)
	}
	return filepath.ToSlash(rel)
}

func ExcludedDirs() []string {
	return []string{
		"node_modules",
		".pnpm-store",
		"jars",
		"vendor",
		"dist",
		"target",
		"bower_components",
		"site-packages",
		"Pods",
		"Carthage",
		"_build",
		"lib64",
		".gradle",
		".next",
		".nuxt",
		".svelte-kit",
		"__pycache__",
		".venv",
		"venv",
		".env",
		".virtualenv",
		"virtualenv",
		".tox",
		".nox",
		".eggs",
		"__pypackages__",
		"jspm_packages",
		".cache",
		"coverage",
		".pytest_cache",
		".mypy_cache",
		".ruff_cache",
		".turbo",
		".parcel-cache",
		".vite",
	}
}

// excludedDirNameSet 是 ExcludedDirs 的小写集合，供逐组件比对用。清单本身仍然只有
// ExcludedDirs 一处，这里只是它的派生索引。
var excludedDirNameSet = func() map[string]struct{} {
	set := make(map[string]struct{})
	for _, dir := range ExcludedDirs() {
		set[strings.ToLower(dir)] = struct{}{}
	}
	return set
}()

// PointIntoExcludedDir 判断调用方是不是把搜索根指进了依赖/产物目录里面：搜索根
// 自己就是清单里的目录，或者位于其中某个之下。只有这种明确指向才让宽泛排除让位；
// 指到父目录（"." 或 "frontend"）不算，那下面的 node_modules 照旧跳过。
//
// 工作区内按「相对工作区根的路径组件」比对，这样工作区自己叫 dist/build/vendor
// 时也不会把排除全部关掉。工作区外没有可比的根，只认最后一级目录名。
func PointIntoExcludedDir(workspaceRoot, searchRoot string) bool {
	rel, err := filepath.Rel(workspaceRoot, searchRoot)
	if err != nil {
		return IsExcludedDir(filepath.Base(searchRoot))
	}
	// rel is a filesystem path, not user input: " dist" is not "dist".
	if rel == "" || rel == "." {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return IsExcludedDir(filepath.Base(searchRoot))
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if IsExcludedDir(part) {
			return true
		}
	}
	return false
}

// IsExcludedDir is the shared default dependency/build-directory policy.
func IsExcludedDir(name string) bool {
	_, ok := excludedDirNameSet[strings.ToLower(name)]
	return ok
}
