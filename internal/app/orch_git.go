// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

// Section 3: Git tools (was git_tools.go)
// App-owned git orchestration that binds internal/tools/git porcelain/diff
// algorithms to workspace resolution, the gitDiffMu serialization guard, and
// App-level timeout/cancel state.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"ally-dev/internal/tools/git"
)

// gitStatusCacheTTL is how long a cached GetGitStatus result is served
// without re-spawning git. Short enough that file edits made via the agent
// are reflected promptly, long enough to collapse the init → watch → run:done
// burst that would otherwise spawn 3×2 git processes in <1s.
const gitStatusCacheTTL = 2 * time.Second

// GetGitStatus returns the Git status of a workspace. An empty workspace keeps
// the previous behavior (the active config workspace); callers pass an explicit
// one when the directory they display is not the persisted chat workspace —
// temp tabs never write config.workspace, so the composer footer must ask for
// the Tab's own directory instead.
func (a *App) GetGitStatus(workspace string) GitStatus {
	if strings.TrimSpace(workspace) == "" {
		a.mu.Lock()
		workspace = a.config.Workspace
		a.mu.Unlock()
	}
	return a.getGitStatus(workspace)
}

// gitStatusWaitBudget bounds one status request's waits, retries and worker
// batches. It is a variable only so the deadline test need not sleep for 5s.
var gitStatusWaitBudget = 5 * time.Second

func (a *App) getGitStatus(workspacePath string) GitStatus {
	workspace, err := workspaceRoot(ConfigState{Workspace: workspacePath})
	if err != nil {
		return GitStatus{IsRepo: false}
	}

	workspace = workspaceMapCacheKey(workspace)
	ctx, cancel := context.WithTimeout(context.Background(), gitStatusWaitBudget)
	defer cancel()
	for {
		if ctx.Err() != nil {
			return GitStatus{IsRepo: false}
		}
		a.gitStatusCacheMu.Lock()
		if a.gitStatusInFlight == nil {
			a.gitStatusInFlight = map[string]chan struct{}{}
		}
		if a.gitStatusEpoch == nil {
			a.gitStatusEpoch = map[string]uint64{}
		}
		if entry, ok := a.gitStatusCache[workspace]; ok && time.Since(entry.generatedAt) < gitStatusCacheTTL {
			a.gitStatusCacheMu.Unlock()
			return entry.status
		}
		// Collapse concurrent cold-cache misses onto a single git spawn. The
		// init → workspace watch → run:done burst can otherwise fire several
		// GetGitStatus calls within milliseconds.
		if ch, ok := a.gitStatusInFlight[workspace]; ok {
			a.gitStatusCacheMu.Unlock()
			select {
			case <-ch:
			case <-ctx.Done():
				return GitStatus{IsRepo: false}
			}
			continue
		}
		ch := make(chan struct{})
		epoch := a.gitStatusEpoch[workspace]
		a.gitStatusInFlight[workspace] = ch
		a.gitStatusCacheMu.Unlock()

		status := computeGitStatusWithContext(ctx, workspace, a.discoverGitRepos)

		a.gitStatusCacheMu.Lock()
		current := a.gitStatusEpoch[workspace] == epoch
		if current && ctx.Err() == nil {
			a.cacheGitStatusLocked(workspace, status)
		}
		delete(a.gitStatusInFlight, workspace)
		delete(a.gitStatusEpoch, workspace)
		close(ch)
		a.gitStatusCacheMu.Unlock()
		if current {
			return status
		}
	}
}

func computeGitStatusWithContext(ctx context.Context, workspace string, discover func(context.Context, string) []gitRepoCandidate) GitStatus {
	// The caller's deadline covers waits, invalidation retries and worker batches.
	out, _, err := runGitLimited(ctx, workspace, 256*1024, "status", "--porcelain=v2", "--branch", "-z")
	if err == nil {
		// A repository can itself contain linked worktrees or nested repos.
		// A successful parent status must not hide their independent changes.
		candidates := discover(ctx, workspace)
		if len(candidates) == 0 {
			return parseGitStatusV2(out)
		}
		candidates = append([]gitRepoCandidate{{name: ".", path: workspace}}, candidates...)
		return computeMultiRepoGitStatusWithContext(ctx, candidates)
	}
	// Permission errors, timeouts and broken repositories are not evidence that
	// the workspace is a container of repositories.
	if ctx.Err() != nil || !strings.Contains(strings.ToLower(out), "not a git repository") {
		return GitStatus{IsRepo: false}
	}
	return computeMultiRepoGitStatusWithContext(ctx, discover(ctx, workspace))
}

type gitRepoCandidate struct{ name, path string }
type gitRepoDiscoveryEntry struct {
	candidates  []gitRepoCandidate
	generatedAt time.Time
	modTime     time.Time
}

func (a *App) discoverGitRepos(ctx context.Context, workspace string) []gitRepoCandidate {
	info, err := os.Stat(workspace)
	if err != nil {
		return nil
	}
	a.gitStatusCacheMu.Lock()
	cached, ok := a.gitRepoDiscovery[workspace]
	a.gitStatusCacheMu.Unlock()
	if ok && time.Since(cached.generatedAt) < 30*time.Second && cached.modTime.Equal(info.ModTime()) {
		return cached.candidates
	}
	candidates := discoverSubRepos(ctx, workspace)
	if ctx.Err() != nil {
		return candidates
	}
	a.gitStatusCacheMu.Lock()
	if a.gitRepoDiscovery == nil {
		a.gitRepoDiscovery = map[string]gitRepoDiscoveryEntry{}
	}
	if len(a.gitRepoDiscovery) >= 32 {
		clear(a.gitRepoDiscovery)
	}
	a.gitRepoDiscovery[workspace] = gitRepoDiscoveryEntry{candidates: candidates, generatedAt: time.Now(), modTime: info.ModTime()}
	a.gitStatusCacheMu.Unlock()
	return candidates
}

const (
	maxSubRepos    = 16
	subRepoWorkers = 2
	subRepoTimeout = 3 * time.Second
)

// discoverSubRepos lists the immediate subdirectories of workspace that hold a
// .git entry (a real directory or a worktree/gitfile pointer), capped at
// maxSubRepos. It never spawns a git process.
func discoverSubRepos(ctx context.Context, workspace string) []gitRepoCandidate {
	// Guard against root directory inspection
	cleanWS := filepath.Clean(workspace)
	if cleanWS == "" || cleanWS == filepath.VolumeName(cleanWS)+string(filepath.Separator) || cleanWS == "/" {
		return nil
	}

	entries, err := os.ReadDir(cleanWS)
	if err != nil {
		return nil
	}

	var candidates []gitRepoCandidate

	for _, entry := range entries {
		if ctx.Err() != nil {
			break
		}
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		// Skip hidden directories like .git, .vscode, .idea, etc.
		if strings.HasPrefix(name, ".") {
			continue
		}
		subPath := filepath.Join(cleanWS, name)
		gitPath := filepath.Join(subPath, ".git")
		// Fast zero-subprocess check: .git is either a real directory or a
		// worktree/gitfile pointer (regular file). Both stat outcomes here are
		// "exists", so the candidate is accepted.
		if _, statErr := os.Stat(gitPath); statErr == nil {
			candidates = append(candidates, gitRepoCandidate{name: name, path: subPath})
			if len(candidates) >= maxSubRepos {
				break
			}
		}
	}

	return candidates
}

func computeMultiRepoGitStatusWithContext(ctx context.Context, candidates []gitRepoCandidate) GitStatus {
	if len(candidates) == 0 {
		return GitStatus{IsRepo: false}
	}
	type repoResult struct {
		index  int
		status GitStatus
		err    error
	}

	results := make([]GitStatus, len(candidates))
	taskCh := make(chan int, len(candidates))
	resCh := make(chan repoResult, len(candidates))

	workerCount := subRepoWorkers
	if len(candidates) < workerCount {
		workerCount = len(candidates)
	}

	for w := 0; w < workerCount; w++ {
		go func() {
			for idx := range taskCh {
				c := candidates[idx]
				if ctx.Err() != nil {
					resCh <- repoResult{index: idx, err: ctx.Err()}
					continue
				}
				subCtx, subCancel := context.WithTimeout(ctx, subRepoTimeout)
				out, _, runErr := runGitLimited(subCtx, c.path, 256*1024, "status", "--porcelain=v2", "--branch", "-z")
				subCancel()
				if runErr != nil {
					resCh <- repoResult{index: idx, err: runErr}
				} else {
					resCh <- repoResult{index: idx, status: parseGitStatusV2(out)}
				}
			}
		}()
	}

	for i := range candidates {
		taskCh <- i
	}
	close(taskCh)

	for i := 0; i < len(candidates); i++ {
		res := <-resCh
		if res.err == nil && res.status.IsRepo {
			results[res.index] = res.status
		}
	}

	aggregated := GitStatus{
		IsRepo:      true,
		IsMultiRepo: true,
		Repos:       make([]GitRepoItem, 0, len(candidates)),
	}

	for idx, c := range candidates {
		st := results[idx]
		if !st.IsRepo {
			continue
		}
		branch := st.Branch
		if branch == "" {
			branch = "-"
		}
		aggregated.Repos = append(aggregated.Repos, GitRepoItem{
			Name:     c.name,
			Path:     c.name,
			Branch:   branch,
			Ahead:    st.Ahead,
			Behind:   st.Behind,
			Added:    st.Added,
			Modified: st.Modified,
			Deleted:  st.Deleted,
		})
		aggregated.Ahead += st.Ahead
		aggregated.Behind += st.Behind
		aggregated.Added += st.Added
		aggregated.Modified += st.Modified
		aggregated.Deleted += st.Deleted
	}

	if len(aggregated.Repos) == 0 {
		return GitStatus{IsRepo: false}
	}

	aggregated.Branch = fmt.Sprintf("%d repos", len(aggregated.Repos))
	return aggregated
}

// parseGitStatusV2 parses `git status --porcelain=v2 --branch -z` output into a
// GitStatus. It is pure string processing with no App state, so it can be unit
// tested directly. With -z every record (including the `# branch.*` headers) is
// NUL-terminated; renamed/copied entries store the original path as an extra
// NUL-delimited field that must be skipped.
func parseGitStatusV2(out string) GitStatus {
	st := GitStatus{IsRepo: true}
	tokens := strings.Split(out, "\x00")
	for i := 0; i < len(tokens); i++ {
		token := tokens[i]
		if len(token) == 0 {
			continue
		}
		switch {
		case strings.HasPrefix(token, "# branch.head "):
			if branch := strings.TrimSpace(strings.TrimPrefix(token, "# branch.head ")); branch != "" {
				st.Branch = branch
			}
		case strings.HasPrefix(token, "# branch.ab "):
			for _, field := range strings.Fields(strings.TrimPrefix(token, "# branch.ab ")) {
				if len(field) < 2 {
					continue
				}
				n, err := strconv.Atoi(field[1:])
				if err != nil {
					continue
				}
				switch field[0] {
				case '+':
					st.Ahead = n
				case '-':
					st.Behind = n
				}
			}
		case strings.HasPrefix(token, "# "):
			// branch.oid / branch.upstream headers: not needed for the footer.
		case strings.HasPrefix(token, "? "):
			st.Added++
		case strings.HasPrefix(token, "! "):
			// Ignored files are not surfaced in the footer counts.
		case strings.HasPrefix(token, "1 "), strings.HasPrefix(token, "u "):
			applyGitStatusV2XY(&st, token)
		case strings.HasPrefix(token, "2 "):
			applyGitStatusV2XY(&st, token)
			// Skip the original path so it isn't mistaken for a new entry.
			if i+1 < len(tokens) {
				i++
			}
		}
	}
	return st
}

// applyGitStatusV2XY maps a porcelain v2 XY status pair (bytes 2 and 3 of a
// "1 "/"2 "/"u " entry line) to footer counters, mirroring the priority of the
// old v1 parser: added > deleted > renamed/copied > modified.
func applyGitStatusV2XY(st *GitStatus, token string) {
	if len(token) < 4 {
		return
	}
	x, y := token[2], token[3]
	switch {
	case x == 'A' || y == 'A':
		st.Added++
	case x == 'D' || y == 'D':
		st.Deleted++
	case x == 'R' || y == 'R' || x == 'C' || y == 'C':
		st.Modified++
	case x == 'M' || y == 'M' || x == 'T' || y == 'T' || x == 'U' || y == 'U':
		st.Modified++
	}
}

// Caller holds gitStatusCacheMu. Keep idle workspace caches bounded.
func (a *App) cacheGitStatusLocked(workspace string, status GitStatus) {
	if a.gitStatusCache == nil {
		a.gitStatusCache = map[string]gitStatusCacheEntry{}
	}
	if _, exists := a.gitStatusCache[workspace]; !exists && len(a.gitStatusCache) >= 32 {
		var oldest string
		for key, entry := range a.gitStatusCache {
			if oldest == "" || entry.generatedAt.Before(a.gitStatusCache[oldest].generatedAt) {
				oldest = key
			}
		}
		delete(a.gitStatusCache, oldest)
	}

	a.gitStatusCache[workspace] = gitStatusCacheEntry{status: status, generatedAt: time.Now()}
}

// Invalidate related parent/child workspace views, including computations
// already in flight. Their old result must not repopulate the cache.
func (a *App) invalidateGitStatus(workspace string) {
	if strings.TrimSpace(workspace) == "" {
		return
	}
	root, err := filepath.Abs(workspace)
	if err != nil {
		return
	}
	root = workspaceMapCacheKey(root)
	related := func(key string) bool {
		sep := string(filepath.Separator)
		return key == root || strings.HasPrefix(key, root+sep) || strings.HasPrefix(root, key+sep)
	}
	a.gitStatusCacheMu.Lock()
	for key := range a.gitStatusCache {
		if related(key) {
			delete(a.gitStatusCache, key)
		}
	}
	if a.gitStatusEpoch == nil {
		a.gitStatusEpoch = map[string]uint64{}
	}
	for key := range a.gitStatusInFlight {
		if related(key) {
			a.gitStatusEpoch[key]++
		}
	}
	a.gitStatusCacheMu.Unlock()
	a.emit("git:changed", map[string]any{"workspace": root})
}

// GetGitDiff renders the diff of the repository containing the given workspace
// (empty = active config workspace) and, optionally, of a repository
// subdirectory inside it. The explicit workspace keeps the diff modal aligned
// with the Tab that opened it: a temp dir is not the persisted chat workspace.
func (a *App) GetGitDiff(workspace string, repoPath string) GitDiffResult {
	a.mu.Lock()
	cfg := cloneConfig(a.config)
	a.mu.Unlock()
	if strings.TrimSpace(workspace) != "" {
		cfg.Workspace = workspace
	}
	workspaceDir, err := workspaceRoot(cfg)
	if err != nil {
		return GitDiffResult{IsRepo: false, Error: err.Error()}
	}

	targetDir := workspaceDir
	if repoPath != "" {
		// The repository menu passes a literal directory name. Resolve it
		// before safeJoin treats whitespace-only input as the workspace.
		if !filepath.IsAbs(repoPath) {
			repoPath = filepath.Join(workspaceDir, repoPath)
		}
		sub, safeErr := safeJoin([]string{workspaceDir}, repoPath)
		if safeErr == nil {
			targetDir = sub
		}
	}

	ctx, cancel, runID := a.beginGitDiffRequest()
	defer a.endGitDiffRequest(runID, cancel)

	root, err := gitRepoRoot(ctx, targetDir)
	if err != nil {
		return GitDiffResult{IsRepo: false, Error: err.Error()}
	}

	branchOut, _, err := runGitLimited(ctx, root, 16*1024, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil && ctx.Err() == nil {
		// A newly initialized repository has a named HEAD but no commit
		// for rev-parse to resolve. Its staged and local diffs are valid.
		branchOut, _, err = runGitLimited(ctx, root, 16*1024, "symbolic-ref", "--quiet", "--short", "HEAD")
	}
	if err != nil {
		return GitDiffResult{IsRepo: true, Error: err.Error()}
	}
	result := GitDiffResult{IsRepo: true, Branch: strings.TrimSpace(branchOut)}

	statusOut, statusTruncated, err := runGitLimited(ctx, root, 256*1024, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		result.Error = err.Error()
		return result
	}
	result.Truncated = statusTruncated

	entries := git.ParseStatusZ(statusOut)
	const maxFiles = 80
	const maxTotalDiffBytes = 512 * 1024
	const maxDiffBytesPerFile = 96 * 1024
	const maxAggregateDiffBytes = maxFiles * maxDiffBytesPerFile
	// Fetch tracked changes in two repository-wide calls. The previous
	// implementation spawned two git processes per file, which is especially
	// expensive on Windows and could approach the request's 10-second timeout.
	// The parser expects plain unified headers and the a/ and b/ prefixes,
	// regardless of the user's terminal color and prefix preferences.
	diffArgs := []string{"diff", "--no-color", "--src-prefix=a/", "--dst-prefix=b/", "--no-ext-diff"}
	stagedMode, unstagedMode := gitDiffRenameModes(entries)
	unstagedOut, unstagedTruncated, unstagedErr := runGitLimited(ctx, root, maxAggregateDiffBytes, append(diffArgs, unstagedMode)...)
	stagedOut, stagedTruncated, stagedErr := runGitLimited(ctx, root, maxAggregateDiffBytes, append(diffArgs, "--cached", stagedMode)...)
	unstagedByPath := git.SplitUnifiedDiffByPath(unstagedOut)
	stagedByPath := git.SplitUnifiedDiffByPath(stagedOut)
	if unstagedTruncated || stagedTruncated {
		result.Truncated = true
	}
	if unstagedErr != nil || stagedErr != nil {
		var errs []string
		if unstagedErr != nil {
			errs = append(errs, unstagedErr.Error())
		}
		if stagedErr != nil {
			errs = append(errs, stagedErr.Error())
		}
		result.Error = strings.Join(errs, "; ")
		return result
	}
	totalBytes := 0
	for _, entry := range entries {
		if len(result.Files) >= maxFiles {
			result.Truncated = true
			break
		}
		if totalBytes >= maxTotalDiffBytes {
			result.Truncated = true
			break
		}
		remaining := maxTotalDiffBytes - totalBytes
		fileLimit := maxDiffBytesPerFile
		if remaining < fileLimit {
			fileLimit = remaining
		}

		file := GitDiffFile{Path: entry.Path, Status: entry.Status}
		if entry.Untracked {
			file.Diff, file.Truncated, file.Binary, file.Error = synthesizeUntrackedDiffApp(root, entry.Path, fileLimit)
		} else {
			sections := make([]string, 0, 2)
			if staged := stagedByPath[entry.Path]; staged != "" {
				sections = append(sections, staged)
			}
			if unstaged := unstagedByPath[entry.Path]; unstaged != "" {
				sections = append(sections, unstaged)
			}
			combined := strings.TrimRight(strings.Join(sections, "\n"), "\n")
			if len(combined) > fileLimit {
				combined = utf8Prefix(combined, fileLimit)
				file.Truncated = true
			}
			file.Diff = combined
			file.Binary = git.LooksLikeBinaryDiff(file.Diff)
		}
		file.Added, file.Deleted = git.CountUnifiedDiffStats(file.Diff)
		if file.Truncated {
			result.Truncated = true
		}
		totalBytes += len(file.Diff)
		result.Files = append(result.Files, file)
	}

	return result
}

// Follow the pairings reported by status on each side of the index. Forcing
// rename detection for separate D/A rows leaves the deleted path without a diff.
func gitDiffRenameModes(entries []git.StatusEntry) (staged, unstaged string) {
	modes := [2]string{"--no-renames", "--no-renames"}
	for _, entry := range entries {
		for side, code := range entry.XY {
			switch code {
			case 'C':
				modes[side] = "--find-copies" // Includes rename detection.
			case 'R':
				if modes[side] != "--find-copies" {
					modes[side] = "--find-renames"
				}
			}
		}
	}
	return modes[0], modes[1]
}

func gitRepoRoot(ctx context.Context, workspace string) (string, error) {
	out, _, err := runGitLimited(ctx, workspace, 64*1024, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	// rev-parse writes the literal path followed by a line terminator.
	root := strings.TrimSuffix(out, "\n")
	if runtime.GOOS == "windows" {
		root = strings.TrimSuffix(root, "\r")
	}
	if root == "" {
		return "", fmt.Errorf("git repository root is empty")
	}
	abs, err := filepath.Abs(filepath.FromSlash(root))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("git repository root is not a directory: %s", abs)
	}
	return filepath.Clean(abs), nil
}

func (a *App) CancelGitDiff() {
	a.gitDiffMu.Lock()
	defer a.gitDiffMu.Unlock()
	if a.gitDiffCancel != nil {
		a.gitDiffCancel()
		a.gitDiffCancel = nil
	}
	a.gitDiffRunID++
}

func (a *App) beginGitDiffRequest() (context.Context, context.CancelFunc, int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	a.gitDiffMu.Lock()
	if a.gitDiffCancel != nil {
		a.gitDiffCancel()
	}
	a.gitDiffRunID++
	runID := a.gitDiffRunID
	a.gitDiffCancel = cancel
	a.gitDiffMu.Unlock()
	return ctx, cancel, runID
}

func (a *App) endGitDiffRequest(runID int64, cancel context.CancelFunc) {
	cancel()
	a.gitDiffMu.Lock()
	if a.gitDiffRunID == runID {
		a.gitDiffCancel = nil
	}
	a.gitDiffMu.Unlock()
}

// synthesizeUntrackedDiffApp reads the untracked file from disk and delegates
// diff synthesis to git. File IO and workspace path resolution stay here;
// pure diff construction lives in internal/tools/git.
func synthesizeUntrackedDiffApp(root, rel string, limit int) (string, bool, bool, string) {
	// Porcelain reports literal repo-relative filenames. Keep a whitespace-only
	// name distinct from safeJoin's empty workspace selector.
	fullPath, err := safeJoin([]string{root}, filepath.Join(root, rel))
	if err != nil {
		return "", false, false, err.Error()
	}
	// A symlink's Git blob is the literal link text, even for a dangling link.
	if info, statErr := os.Lstat(fullPath); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
		target, linkErr := os.Readlink(fullPath)
		return git.SynthesizeUntrackedLinkDiff(rel, target, linkErr, limit)
	}
	data, _, err := readTextFile(fullPath)
	if err != nil {
		binary := strings.Contains(strings.ToLower(err.Error()), "binary")
		return git.SynthesizeUntrackedDiff(rel, "", err, binary, limit)
	}
	text, _, _ := normalizeText(data)
	return git.SynthesizeUntrackedDiff(rel, text, nil, false, limit)
}

func runGitLimited(ctx context.Context, root string, limit int, args ...string) (string, bool, error) {
	if limit < 1 {
		limit = 1
	}
	cmd := exec.CommandContext(ctx, "git", args...)
	// Status error classification must be stable across desktop locales.
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.Dir = root
	hideCommandWindow(cmd)
	// Warnings and traces can accompany successful commands. Never parse
	// them as paths, porcelain records or patch lines. On failure the caller
	// still needs stderr to distinguish a non-repository from other errors.
	stdout := git.NewLimitedBuffer(limit)
	stderr := git.NewLimitedBuffer(min(limit, 16*1024))
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		return stderr.String(), stderr.Truncated(), err
	}
	return stdout.String(), stdout.Truncated(), nil
}
