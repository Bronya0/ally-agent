// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"ally-dev/internal/tools/grep"

	gitignore "github.com/go-git/go-git/v5/plumbing/format/gitignore"
)

// workspaceCacheHolder owns all workspace-map memoization state (map TTL caches).
// It lives in biz_workspace.go so that every cache's fields, TTL constants,
// read/write logic, and invalidation stay in one file instead of spreading
// across app.go's struct definition.
type workspaceCacheHolder struct {
	mapMu    sync.Mutex
	mapCache map[string]workspaceMapCacheEntry
}

func newWorkspaceCacheHolder() *workspaceCacheHolder {
	return &workspaceCacheHolder{
		mapCache: map[string]workspaceMapCacheEntry{},
	}
}

func displayPathForConfig(cfg ConfigState, p string) string {
	root, err := workspaceRoot(cfg)
	if err != nil {
		return filepath.ToSlash(filepath.Clean(p))
	}
	return grep.DisplayPathForRoot(root, p)
}

// listFilesDirBudget caps direct file children per directory in model-facing listings.
const listFilesDirBudget = 50

func (a *App) listFilesWithConfig(cfg ConfigState, req ListFilesRequest) (ListFilesResult, error) {
	// Model-facing listings never show hidden or gitignored entries: the model's
	// list_files schema no longer offers those switches, and nothing validates the
	// arguments against that schema, so honouring a stray includeHidden /
	// includeIgnored here would contradict what the tool description promises.
	// This function is the one place that knows what model-facing means, so the
	// normalization lives here rather than at each caller.
	if req.ModelFacing {
		req.IncludeHidden = false
		req.IncludeIgnored = false
	}
	root, err := workspaceRoot(cfg)
	if err != nil {
		return ListFilesResult{}, err
	}
	start := root
	if strings.TrimSpace(req.Path) != "" {
		start, err = resolveReadablePath(cfg, req.Path)
		if err != nil {
			return ListFilesResult{}, err
		}
	}
	info, err := os.Stat(start)
	if err != nil {
		// 裸 stat 错误只报 「no such file or directory」，模型拿不到路径拼错
		// 还是文件被移走，也不知道下一步该看哪里；这类错误和其余工具一样
		// 要给编码与处理方式。
		if errors.Is(err, os.ErrNotExist) {
			return ListFilesResult{}, codedToolError("E_PATH_NOT_FOUND", fmt.Errorf("path does not exist: %s; list the parent directory to check the name, or pass an empty path for the workspace root", req.Path))
		}
		return ListFilesResult{}, err
	}
	if !info.IsDir() {
		return ListFilesResult{}, codedToolError("E_BAD_PATH", fmt.Errorf("not a directory: %s", req.Path))
	}
	// WalkDir does not follow a symlinked root. Resolve both paths before
	// checking the traversal scope, including links in parent directories.
	walkStart, err := filepath.EvalSymlinks(start)
	if err != nil {
		return ListFilesResult{}, err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return ListFilesResult{}, err
	}
	inRoot := insideRoot(root, start)
	for _, scope := range []struct {
		root, start string
	}{{root, start}, {realRoot, walkStart}} {
		if insideRoot(scope.root, scope.start) {
			continue
		}
		if blocked, reason := isDangerousSearchRoot(scope.start); blocked {
			return ListFilesResult{}, codedToolError("E_SEARCH_ROOT_BLOCKED", fmt.Errorf("%s\n\nThis listing has been blocked for safety. Specify a narrower project subdirectory or explicit file path.", reason))
		}
	}
	// includeIgnored=false skips gitignored paths (workspace .gitignore rules)
	// plus the shared dependency/build directory exclusions. Gitignore rules
	// only apply inside the workspace; out-of-root listings use the hardcoded
	// list alone.
	var ignoreMatcher gitignore.Matcher
	if !req.IncludeIgnored && inRoot {
		ignoreMatcher = loadRootGitignoreRules(root)
		// Pointing the listing explicitly inside an ignored subtree (the .tmp/
		// the prompt sends artifacts to is the common case) means "show me what
		// is in there": keep walking it, as rg does for an explicitly
		// named hidden directory. Without this the walk descends, discards every
		// descendant as ignored, and reports a misleading empty listing.
		if ignoredListingRoot(ignoreMatcher, root, start) {
			ignoreMatcher = nil
		}
	}

	includeDependencies := req.IncludeIgnored || grep.PointIntoExcludedDir(root, start)

	maxDepth := req.MaxDepth
	if maxDepth <= 0 {
		maxDepth = 3
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 200
	}
	// 超上限按封顶处理而不是重置回默认值：请求 5000 条应得到 1000 条
	// （允许范围内的最大值），而不是比合法请求拿得更少。
	if limit > 1000 {
		limit = 1000
	}

	// Pre-allocate up to limit capacity. The previous zero-capacity slice
	// re-allocated ~log2(limit) times (1→2→4→...→limit), copying the entire
	// backing array each time.
	entries := make([]FileEntry, 0, limit)
	// lowerPaths[i] holds strings.ToLower(entries[i].Path) so the sort
	// comparator doesn't re-ToLower the same path on every comparison. The
	// previous code called strings.ToLower twice per compare (O(N log N)
	// total calls); now it's O(N) one-time work.
	lowerPaths := make([]string, 0, limit)
	// Model-facing listings cap each directory's direct file children:
	// one 10k-file directory must not consume the global entry
	// limit and hide every other directory. Over-budget files collapse into
	// a single "+N more files" placeholder per directory — no stat, no
	// entry growth — while the walk continues so the count stays accurate.
	// The UI explorer (ModelFacing=false) keeps full listings.
	var dirBudgets map[string]int
	var dirPlaceholders map[string]int // budget key → index into entries
	if req.ModelFacing {
		dirBudgets = map[string]int{}
		dirPlaceholders = map[string]int{}
	}
	truncated := false
	// Display and ignore matching stay anchored at the caller's named path.
	displayFor := func(relWalk string) string {
		return grep.DisplayPathForRoot(root, filepath.Join(start, relWalk))
	}
	err = filepath.WalkDir(walkStart, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if path == walkStart {
			return nil
		}
		name := d.Name()
		if !req.IncludeHidden && strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !includeDependencies && d.IsDir() && grep.IsExcludedDir(name) {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(walkStart, path)
		if ignoreMatcher != nil {
			relToRoot, _ := filepath.Rel(root, filepath.Join(start, rel))
			if matchGitignoreRules(ignoreMatcher, relToRoot, d.IsDir()) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}

		depth := pathDepth(rel)
		if depth > maxDepth {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if dirBudgets != nil && !d.IsDir() {
			budgetKey := filepath.Dir(rel)
			if dirBudgets[budgetKey] >= listFilesDirBudget {
				// Collapse into the directory's placeholder, creating it on
				// the first overflow. Collapsed files never consume the
				// global entry limit, so the walk keeps going and the "+N"
				// count reflects every remaining file in that directory.
				if idx, ok := dirPlaceholders[budgetKey]; ok {
					entries[idx].MoreFiles++
					return nil
				}
				displayPath := displayFor(rel)
				// parent = display dir; empty means the workspace root. (The
				// WalkDir callback parameter shadows the path package here.)
				parent := ""
				if i := strings.LastIndex(displayPath, "/"); i >= 0 {
					parent = displayPath[:i]
				}
				placeholder := "+more"
				sortKey := "\uffff"
				if parent != "" {
					placeholder = parent + "/+more"
					sortKey = strings.ToLower(parent) + "/\uffff"
				}
				dirPlaceholders[budgetKey] = len(entries)
				entries = append(entries, FileEntry{Path: placeholder, Name: "+more", MoreFiles: 1})
				lowerPaths = append(lowerPaths, sortKey)
				return nil
			}
			dirBudgets[budgetKey]++
		}
		if len(entries) >= limit {
			truncated = true
			// Stop walking entirely once we've collected enough entries.
			// The previous code returned SkipDir for directories and nil
			// for files, which meant WalkDir kept traversing the rest of
			// the tree (potentially thousands of entries) just to throw
			// every one away. fs.SkipAll aborts the walk immediately.
			return fs.SkipAll
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		displayPath := displayFor(rel)
		entries = append(entries, FileEntry{
			Path:    displayPath,
			Name:    name,
			Dir:     d.IsDir(),
			Size:    info.Size(),
			ModTime: info.ModTime().Format(time.RFC3339),
			Symlink: d.Type()&fs.ModeSymlink != 0,
		})
		lowerPaths = append(lowerPaths, strings.ToLower(displayPath))
		// Prune descent one level earlier than "depth > maxDepth": WalkDir
		// eagerly ReadDirs a subdirectory before visiting any child, so
		// waiting until a depth-exceeding grandchild made a maxDepth=1
		// listing (explorer expand) fully enumerate every first-level
		// subdirectory (node_modules included) just to discard it. The entry
		// itself is still reported; only its subtree is skipped.
		if d.IsDir() && depth >= maxDepth {
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return ListFilesResult{}, err
	}
	// Sort by precomputed lowerPaths. sort.Slice swaps entries in place but
	// does NOT touch lowerPaths, so we sort an index permutation and then
	// apply it to entries in a single pass — this keeps the entries↔lowerPaths
	// alignment intact and avoids per-compare ToLower.
	idx := make([]int, len(entries))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		ea, eb := entries[idx[a]], entries[idx[b]]
		if ea.Dir != eb.Dir {
			return ea.Dir
		}
		return lowerPaths[idx[a]] < lowerPaths[idx[b]]
	})
	sorted := make([]FileEntry, len(entries))
	for i, j := range idx {
		sorted[i] = entries[j]
	}
	return ListFilesResult{Entries: sorted, Count: len(sorted), Truncated: truncated}, nil
}

func (a *App) workspaceMapContext(cfg ConfigState) string {
	root, err := workspaceRoot(cfg)
	if err != nil {
		return ""
	}
	key := workspaceMapCacheKey(root)

	a.workspaceCaches.mapMu.Lock()
	cached, ok := a.workspaceCaches.mapCache[key]
	if ok && time.Since(cached.generatedAt) < workspaceMapTTL {
		content := cached.content
		a.workspaceCaches.mapMu.Unlock()
		return content
	}
	a.workspaceCaches.mapMu.Unlock()

	content := buildWorkspaceMapContext(root)

	a.workspaceCaches.mapMu.Lock()
	// One-off workspaces may never be looked up again. Retire their expired
	// maps on a miss; session-frozen prefixes have independent lifetimes.
	now := time.Now()
	for other, entry := range a.workspaceCaches.mapCache {
		if now.Sub(entry.generatedAt) >= workspaceMapTTL {
			delete(a.workspaceCaches.mapCache, other)
		}
	}
	a.workspaceCaches.mapCache[key] = workspaceMapCacheEntry{content: content, generatedAt: now}
	a.workspaceCaches.mapMu.Unlock()
	return content
}

// workspaceMapSnapshotNote prefixes every session-frozen workspace map so the
// model knows the structure is a point-in-time view, not live state.
const workspaceMapSnapshotNote = "The workspace directories are a session snapshot.\n\n"

// sessionWorkspaceMap returns the workspace map text for a chat session,
// frozen at the session's first request. Later runs in the same session reuse
// the exact same bytes so the request prefix (system prompt + map + history)
// stays byte-stable and provider prompt caches survive across runs —
// rebuilding the map after edits (the previous behavior) changed the prefix
// and killed the entire history cache on every follow-up run. The underlying
// per-workspace cache still refreshes normally for other consumers; only the
// prompt-side view is frozen. Requests without a session id fall back to the
// live map.
func (a *App) sessionWorkspaceMap(sessionID string, cfg ConfigState) string {
	cfg = a.contextSettingsForSession(sessionID, cfg, true)
	enabled := cfg.ContextEnabled("workspace_map")
	if strings.TrimSpace(sessionID) == "" {
		if enabled {
			return a.workspaceMapContext(cfg)
		}
		return ""
	}
	a.mu.Lock()
	prefix := a.requestPrefixLocked(sessionID)
	if prefix.workspaceMapReady {
		content := prefix.workspaceMap
		a.mu.Unlock()
		return content
	}
	a.mu.Unlock()

	var content string
	if enabled {
		content = a.workspaceMapContext(cfg)
		if content != "" {
			content = workspaceMapSnapshotNote + content
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sessionRequestPrefixes[sessionID] == prefix {
		if prefix.workspaceMapReady {
			return prefix.workspaceMap
		}
		prefix.workspaceMap = content
		prefix.workspaceMapReady = true
	}
	return content
}

func (a *App) invalidateWorkspaceMapCache(cfg ConfigState) {
	root, err := workspaceRoot(cfg)
	if err != nil {
		return
	}
	key := workspaceMapCacheKey(root)
	a.workspaceCaches.mapMu.Lock()
	delete(a.workspaceCaches.mapCache, key)
	a.workspaceCaches.mapMu.Unlock()
}

func workspaceMapCacheKey(root string) string {
	key := filepath.Clean(root)
	if goruntime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	return key
}

func (a *App) searchWorkspacePaths(baseCtx context.Context, cfg ConfigState, req WorkspacePathSearchRequest) (WorkspacePathSearchResult, error) {
	root, err := workspaceRoot(cfg)
	if err != nil {
		return WorkspacePathSearchResult{}, err
	}
	limit := req.Limit
	if limit <= 0 {
		limit = workspacePathSearchDefaultLimit
	}
	if limit > workspacePathSearchMaxLimit {
		limit = workspacePathSearchMaxLimit
	}
	started := time.Now()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithTimeout(baseCtx, 10*time.Second)
	defer cancel()
	query := strings.TrimSpace(strings.TrimPrefix(req.Query, "@"))
	query = strings.Trim(query, "\"'")
	outcome, err := searchWorkspacePathHits(ctx, root, query, workspaceSearchOptions{
		includeDirs: true,
		showHidden:  false,
		limit:       limit,
	})
	if searchErr := workspacePathSearchError(ctx, outcome, err); searchErr != nil {
		return WorkspacePathSearchResult{}, searchErr
	}
	entries := make([]WorkspacePathEntry, 0, len(outcome.hits))
	for _, hit := range outcome.hits {
		entries = append(entries, WorkspacePathEntry{Path: hit.Path, Name: hit.Name, Dir: hit.Dir})
	}
	return WorkspacePathSearchResult{
		Entries:       entries,
		Count:         outcome.matched,
		Total:         outcome.matched,
		Truncated:     outcome.truncated || err != nil,
		BuildDuration: time.Since(started).Milliseconds(),
		Source:        outcome.source,
	}, nil
}

// workspacePathSearchError keeps partial hits on timeout, while an explicit
// cancellation always clears the result.
func workspacePathSearchError(ctx context.Context, outcome workspaceSearchOutcome, err error) error {
	if ctx.Err() == context.Canceled {
		return ctx.Err()
	}
	if err != nil && len(outcome.hits) == 0 {
		return err
	}
	return nil
}

var bundledFD = func() string {
	exe, _ := os.Executable()
	fd, _ := grep.FindBundled(exe, "fd")
	return fd
}

func streamWorkspacePaths(ctx context.Context, root, binary string, args []string, add func(string) bool) (bool, error) {
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	cmd := exec.CommandContext(runCtx, binary, args...)
	cmd.Dir = root
	hideCommandWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	stderr := &limitedBuffer{limit: 8 * 1024}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return false, err
	}
	truncated := false
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if i := bytes.IndexByte(data, 0); i >= 0 {
			return i + 1, data[:i], nil
		}
		return 0, nil, nil
	})
	for scanner.Scan() {
		p := scanner.Text()
		if p == "" {
			continue
		}
		if !add(p) {
			truncated = true
			stop()
			break
		}
	}
	scanErr := scanner.Err()
	if scanErr != nil {
		stop()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	if scanErr != nil && !truncated {
		return false, scanErr
	}
	if waitErr != nil && !truncated {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return false, fmt.Errorf("fd failed: %s", msg)
		}
		return false, waitErr
	}
	return truncated, nil
}

func buildWorkspaceMapContext(root string) string {
	tree := buildWorkspaceDirectoryTree(root, workspaceMapDepth, workspaceMapLimit)
	if tree == "" {
		return ""
	}
	return "# Workspace Map\n\nRoot: " + filepath.ToSlash(root) + "\n\n" + tree
}

// WalkDir visits directories in lexical order. Files and symlink entries
// never contribute to the tree or use its directory budget.
func buildWorkspaceDirectoryTree(root string, maxDepth, limit int) string {
	workspace := os.DirFS(root)
	repoDomain, repoExcludes := workspaceGitExcludes(root)
	// The depth-first walk replaces each child's rule set with its parent's.
	patterns := make([][]gitignore.Pattern, maxDepth)
	patterns[0] = workspaceDirectoryIgnorePatterns(workspace, ".", repoDomain, repoExcludes)
	var tree strings.Builder
	count := 0
	_ = fs.WalkDir(workspace, ".", func(rel string, entry fs.DirEntry, err error) error {
		if err != nil || rel == "." || !entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || grep.IsExcludedDir(name) {
			return fs.SkipDir
		}
		domain := strings.Split(rel, "/")
		depth := len(domain)
		if len(repoDomain) > 0 {
			domain = append(slices.Clip(repoDomain), domain...)
		}
		inherited := patterns[depth-1]
		if len(inherited) > 0 && gitignore.NewMatcher(inherited).Match(domain, true) {
			return fs.SkipDir
		}
		if count == limit {
			tree.WriteString("\nAdditional directories omitted.\n")
			return fs.SkipAll
		}
		tree.WriteString(strings.Repeat("  ", depth-1))
		tree.WriteString("- ")
		tree.WriteString(name)
		tree.WriteString("/\n")
		count++
		if depth == maxDepth {
			return fs.SkipDir
		}
		patterns[depth] = workspaceDirectoryIgnorePatterns(workspace, rel, domain, inherited)
		return nil
	})
	return tree.String()
}

// info/exclude patterns are relative to the Git worktree root. Load them
// before the workspace ignore files so the latter can override them.
func workspaceGitExcludes(root string) ([]string, []gitignore.Pattern) {
	for dir := root; ; dir = filepath.Dir(dir) {
		gitDir := filepath.Join(dir, ".git")
		if info, err := os.Stat(gitDir); err == nil {
			if !info.IsDir() {
				data, err := os.ReadFile(gitDir)
				target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
				if err != nil || !ok || strings.TrimSpace(target) == "" {
					return nil, nil
				}
				gitDir = filepath.FromSlash(strings.TrimSpace(target))
				if !filepath.IsAbs(gitDir) {
					gitDir = filepath.Join(dir, gitDir)
				}
			}
			if data, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
				common := filepath.FromSlash(strings.TrimSpace(string(data)))
				if filepath.IsAbs(common) {
					gitDir = common
				} else {
					gitDir = filepath.Join(gitDir, common)
				}
			}
			rel, err := filepath.Rel(dir, root)
			if err != nil {
				return nil, nil
			}
			var domain []string
			if rel != "." {
				domain = strings.Split(filepath.ToSlash(rel), "/")
			}
			return domain, readIgnorePatterns(os.DirFS(gitDir), "info/exclude", nil)
		}
		if filepath.Dir(dir) == dir {
			return nil, nil
		}
	}
}

func workspaceDirectoryIgnorePatterns(workspace fs.FS, rel string, domain []string, inherited []gitignore.Pattern) []gitignore.Pattern {
	patterns := slices.Clip(inherited)
	for _, name := range []string{".gitignore", ".ignore", ".rgignore"} {
		patterns = append(patterns, readIgnorePatterns(workspace, path.Join(rel, name), domain)...)
	}
	return patterns
}

func pathDepth(rel string) int {
	rel = filepath.Clean(rel)
	if rel == "." || rel == "" {
		return 0
	}
	return strings.Count(rel, string(os.PathSeparator)) + 1
}

func loadRootGitignoreRules(root string) gitignore.Matcher {
	patterns := readIgnorePatterns(os.DirFS(root), ".gitignore", nil)
	if len(patterns) == 0 {
		return nil
	}
	return gitignore.NewMatcher(patterns)
}

func readIgnorePatterns(workspace fs.FS, name string, domain []string) []gitignore.Pattern {
	data, err := fs.ReadFile(workspace, name)
	if err != nil {
		return nil
	}
	lines := strings.Split(string(data), "\n")
	patterns := make([]gitignore.Pattern, 0, len(lines))
	for _, raw := range lines {
		line := strings.TrimSuffix(raw, "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Keep escaped comment markers literal while letting the library handle
		// negation, directory rules, globs, and **.
		line = strings.ReplaceAll(line, `\#`, "#")
		patterns = append(patterns, gitignore.ParsePattern(line, domain))
	}
	return patterns
}

// ignoredListingRoot reports whether start, or one of the directories between
// root and start, is excluded by the workspace ignore rules. A listing pointed
// inside such a subtree is an explicit request for its contents, so the caller
// drops the matcher instead of pruning everything it walks.
func ignoredListingRoot(matcher gitignore.Matcher, root, start string) bool {
	if matcher == nil {
		return false
	}
	rel, err := filepath.Rel(root, start)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i := range parts {
		if matchGitignoreRules(matcher, strings.Join(parts[:i+1], "/"), true) {
			return true
		}
	}
	return false
}

func matchGitignoreRules(matcher gitignore.Matcher, relPath string, isDir bool) bool {
	if matcher == nil {
		return false
	}
	relPath = strings.Trim(filepath.ToSlash(relPath), "/")
	if relPath == "" {
		return false
	}
	return matcher.Match(strings.Split(relPath, "/"), isDir)
}
