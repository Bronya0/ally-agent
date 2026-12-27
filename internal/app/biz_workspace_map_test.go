// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"fmt"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceMapCacheRetiresExpiredRoots(t *testing.T) {
	a := &App{workspaceCaches: newWorkspaceCacheHolder()}
	cold, warm, next := t.TempDir(), t.TempDir(), t.TempDir()
	cache := a.workspaceCaches.mapCache
	now := time.Now()
	cache[workspaceMapCacheKey(cold)] = workspaceMapCacheEntry{content: "expired", generatedAt: now.Add(-workspaceMapTTL)}
	cache[workspaceMapCacheKey(warm)] = workspaceMapCacheEntry{content: "warm", generatedAt: now}

	a.workspaceMapContext(ConfigState{Workspace: next})
	if _, ok := cache[workspaceMapCacheKey(cold)]; ok {
		t.Fatal("expired map retained when caching another workspace")
	}
	if _, ok := cache[workspaceMapCacheKey(next)]; !ok {
		t.Fatal("new workspace was not cached")
	}
	if got := a.workspaceMapContext(ConfigState{Workspace: warm}); got != "warm" {
		t.Fatalf("warm map changed: %q", got)
	}
}

// TestListFilesSkipsIgnoredByDefault 验证模型侧默认行为（includeIgnored=false）：
// node_modules（硬编码兜底）与 .gitignore 命中路径被整棵跳过，正常源码保留；
// includeIgnored=true（文件浏览器语义）时全部可见。
func TestListFilesSkipsIgnoredByDefault(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("dist/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"src", "node_modules/pkg", "dist"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"src/main.js", "node_modules/pkg/index.js", "dist/bundle.js"} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(f)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	app := newIsolatedTestApp(t)
	cfg := ConfigState{Workspace: root}

	defaults, err := app.listFilesWithConfig(cfg, ListFilesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, e := range defaults.Entries {
		paths = append(paths, e.Path)
	}
	joined := strings.Join(paths, "\n")
	if strings.Contains(joined, "node_modules") {
		t.Fatalf("node_modules must be skipped by default, got:\n%s", joined)
	}
	if strings.Contains(joined, "dist") {
		t.Fatalf("gitignored dist must be skipped by default, got:\n%s", joined)
	}
	if !strings.Contains(joined, "src") || !strings.Contains(joined, "main.js") {
		t.Fatalf("src must be visible by default, got:\n%s", joined)
	}

	all, err := app.listFilesWithConfig(cfg, ListFilesRequest{IncludeIgnored: true})
	if err != nil {
		t.Fatal(err)
	}
	joined = ""
	for _, e := range all.Entries {
		joined += e.Path + "\n"
	}
	if !strings.Contains(joined, "node_modules") || !strings.Contains(joined, "index.js") {
		t.Fatalf("includeIgnored=true must keep node_modules (explorer semantics), got:\n%s", joined)
	}
	if !strings.Contains(joined, "dist") || !strings.Contains(joined, "bundle.js") {
		t.Fatalf("includeIgnored=true must keep gitignored dist (explorer semantics), got:\n%s", joined)
	}
}

func TestListFilesMetadataUsesHiddenDirectoryRules(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, dir := range []string{".git/hooks", ".git/objects", "src"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{".git/config", "src/main.js"} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(f)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	app := newIsolatedTestApp(t)
	cfg := ConfigState{Workspace: root}

	modelView, err := app.listFilesWithConfig(cfg, ListFilesRequest{Path: ".git", IncludeHidden: true, IncludeIgnored: true, ModelFacing: true})
	if err != nil {
		t.Fatal(err)
	}
	var joined string
	for _, e := range modelView.Entries {
		joined += e.Path + "\n"
	}
	if !strings.Contains(joined, ".git/config") {
		t.Fatalf("metadata must be visible with includeHidden/includeIgnored, got:\n%s", joined)
	}

	explorerView, err := app.listFilesWithConfig(cfg, ListFilesRequest{IncludeHidden: true, IncludeIgnored: true})
	if err != nil {
		t.Fatal(err)
	}
	joined = ""
	for _, e := range explorerView.Entries {
		joined += e.Path + "\n"
	}
	if !strings.Contains(joined, ".git") {
		t.Fatalf("explorer semantics must keep .git visible, got:\n%s", joined)
	}
}

// TestWorkspaceMapDeepDirsPruned 验证超过 maxDepth 的目录节点不插入
// （深层目录链不会吃光全局配额），但 maxDepth 内的目录节点保留。
func TestWorkspaceMapDeepDirsPruned(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	deep := filepath.Join(root, "a", "b", "c", "d", "e") // depth 5 > maxDepth 3
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := buildWorkspaceMapContext(root)
	for _, want := range []string{"- a/", "- b/", "- c/"} {
		if !strings.Contains(ctx, want) {
			t.Fatalf("expected dir node %s, got:\n%s", want, ctx)
		}
	}
	if strings.Contains(ctx, "- d/") || strings.Contains(ctx, "- e/") {
		t.Fatalf("directories below the depth limit appeared:\n%s", ctx)
	}
}

func TestWorkspaceMapGlobalLimitStillHolds(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for d := 0; d <= workspaceMapLimit; d++ {
		dir := filepath.Join(root, fmt.Sprintf("dir-%03d", d))
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx := buildWorkspaceMapContext(root)
	if got := strings.Count(ctx, "\n- "); got != workspaceMapLimit {
		t.Fatalf("workspace map listed %d directories, want %d", got, workspaceMapLimit)
	}
}

// TestListFilesLimitClampsToMax 验证 limit 超上限时按封顶（1000）处理，
// 而不是重置回默认值 200：请求 5000 条时应拿到目录里的全部 300 个条目。
func TestListFilesLimitClampsToMax(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for i := 0; i < 300; i++ {
		name := filepath.Join(root, "f"+strings.Repeat("x", i/100)+"_"+strings.Repeat("y", i%100)+".txt")
		if err := os.WriteFile(name, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	app := newIsolatedTestApp(t)
	cfg := ConfigState{Workspace: root}
	result, err := app.listFilesWithConfig(cfg, ListFilesRequest{Limit: 5000})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 300 {
		t.Fatalf("limit=5000 must clamp to 1000 and return all 300 entries, got %d", len(result.Entries))
	}
	if result.Truncated {
		t.Fatalf("300 entries under the 1000 cap must not be marked truncated")
	}
}

// TestListFilesMarksSymlinks 验证符号链接条目带 Symlink 标记且不展开为
// 目录（WalkDir 不跟随链接）。Windows 上创建符号链接需要特权，跳过。
func TestListFilesMarksSymlinks(t *testing.T) {
	t.Parallel()
	if goruntime.GOOS == "windows" {
		t.Skip("creating symlinks on Windows requires elevated privileges")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "real", "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "link-dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "real", "a.txt"), filepath.Join(root, "link-file")); err != nil {
		t.Fatal(err)
	}
	app := newIsolatedTestApp(t)
	cfg := ConfigState{Workspace: root}
	result, err := app.listFilesWithConfig(cfg, ListFilesRequest{MaxDepth: 1})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]FileEntry{}
	for _, e := range result.Entries {
		seen[e.Name] = e
	}
	linkDir, ok := seen["link-dir"]
	if !ok {
		t.Fatalf("link-dir must be listed, got %+v", result.Entries)
	}
	if !linkDir.Symlink || linkDir.Dir {
		t.Fatalf("link-dir must be Symlink=true Dir=false, got %+v", linkDir)
	}
	linkFile, ok := seen["link-file"]
	if !ok {
		t.Fatalf("link-file must be listed, got %+v", result.Entries)
	}
	if !linkFile.Symlink {
		t.Fatalf("link-file must be Symlink=true, got %+v", linkFile)
	}
}

// TestListFilesListsInsideIgnoredDirectory 验证工具契约：把 path 指到被
// .gitignore 忽略的目录里面（提示词让模型把中间产物放 .tmp/，正是这种情形）
// 时列举出里面的内容，而不是一张空表；工作区根列举仍然整棵跳过该目录。
func TestListFilesListsInsideIgnoredDirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".tmp/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".tmp", "scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".tmp", "scratch", "note.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := newIsolatedTestApp(t)
	cfg := ConfigState{Workspace: root}

	atRoot, err := app.listFilesWithConfig(cfg, ListFilesRequest{ModelFacing: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range atRoot.Entries {
		if strings.HasPrefix(e.Path, ".tmp") {
			t.Fatalf("workspace root listing must still prune the ignored subtree, got %q", e.Path)
		}
	}

	inside, err := app.listFilesWithConfig(cfg, ListFilesRequest{ModelFacing: true, Path: ".tmp/scratch"})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, e := range inside.Entries {
		paths = append(paths, e.Path)
	}
	if !strings.Contains(strings.Join(paths, "\n"), "note.md") {
		t.Fatalf("listing an ignored directory must show its contents, got %v", paths)
	}
}

// TestListFilesFollowsSymlinkedDirectoryRoot 验证把 path 指到符号链接目录时
// 列出链接目标的内容：WalkDir 对根只做 Lstat，不修的话一个有内容的目录会静默
// 返回空表。Windows 上创建符号链接需要特权，跳过。
func TestListFilesFollowsSymlinkedDirectoryRoot(t *testing.T) {
	t.Parallel()
	if goruntime.GOOS == "windows" {
		t.Skip("creating symlinks on Windows requires elevated privileges")
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "real", "inner.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "real", "private.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("link/private.txt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	app := newIsolatedTestApp(t)
	cfg := ConfigState{Workspace: root}

	got, err := app.listFilesWithConfig(cfg, ListFilesRequest{Path: "link", ModelFacing: true})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, e := range got.Entries {
		paths = append(paths, e.Path)
	}
	if !strings.Contains(strings.Join(paths, "\n"), "link/inner.txt") {
		t.Fatalf("a symlinked directory root must list its target's contents under the named path, got %v", paths)
	}
	if len(paths) != 1 {
		t.Fatalf("listing must apply ignore rules to the named path, got %v", paths)
	}
}

func TestListFilesChecksSymlinkTargetScope(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("creating symlinks on Windows requires elevated privileges")
	}
	root, home, temp := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	// Keep the fake home outside os.TempDir's traversal exception.
	t.Setenv("TMPDIR", temp)
	if err := os.WriteFile(filepath.Join(home, "personal.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(home, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(home), filepath.Join(root, "parent")); err != nil {
		t.Fatal(err)
	}
	app := newIsolatedTestApp(t)
	cfg := ConfigState{Workspace: root}
	for _, path := range []string{home, "alias", filepath.Join("parent", filepath.Base(home))} {
		_, err := app.listFilesWithConfig(cfg, ListFilesRequest{Path: path, ModelFacing: true})
		if toolErrorCode(err) != "E_SEARCH_ROOT_BLOCKED" {
			t.Fatalf("listing %q must block the home traversal, got %v", path, err)
		}
	}
	// A workspace selected through a symlink retains its own traversal scope.
	got, err := app.listFilesWithConfig(ConfigState{Workspace: filepath.Join(root, "alias")}, ListFilesRequest{ModelFacing: true})
	if err != nil || len(got.Entries) != 1 || got.Entries[0].Name != "personal.txt" {
		t.Fatalf("symlinked workspace must remain listable: %+v, %v", got, err)
	}
}

func TestWorkspaceMapAndListFilesShareNestedIgnoreRules(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, ".git/info/exclude", "/private/\n")
	writeTestFile(t, root, "private/file.txt", "x")
	writeTestFile(t, root, "src/.gitignore", "/build/\n")
	writeTestFile(t, root, "src/.rgignore", "generated/\n")
	writeTestFile(t, root, "src/build/ignored.go", "x")
	writeTestFile(t, root, "src/generated/ignored.go", "x")
	writeTestFile(t, root, "src/visible/keep.go", "x")
	tree := buildWorkspaceMapContext(root)
	app := newIsolatedTestApp(t)
	cfg := ConfigState{Workspace: root}
	listing, err := app.listFilesWithConfig(cfg, ListFilesRequest{MaxDepth: 4, ModelFacing: true})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, e := range listing.Entries {
		paths = append(paths, e.Path)
	}
	listed := strings.Join(paths, "\n")
	for _, excluded := range []string{"private", "build", "generated"} {
		if strings.Contains(tree, excluded) || strings.Contains(listed, excluded) {
			t.Fatalf("ignored directory %q: tree=%q list=%q", excluded, tree, listed)
		}
	}
	if !strings.Contains(tree, "visible/") || !strings.Contains(listed, "src/visible/keep.go") {
		t.Fatalf("visible directory lost: %q %q", tree, listed)
	}
	explicit, err := app.listFilesWithConfig(cfg, ListFilesRequest{Path: "src/build", ModelFacing: true})
	if err != nil || len(explicit.Entries) != 1 || explicit.Entries[0].Name != "ignored.go" {
		t.Fatalf("explicit ignored subtree: %+v %v", explicit, err)
	}
}
