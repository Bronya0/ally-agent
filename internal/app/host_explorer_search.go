// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"ally-dev/internal/tools/grep"
)

const explorerSearchMaxResults = 1000

// workspaceSearchHit is one live workspace match, shared by the explorer search
// and @-file completion.
type workspaceSearchHit struct {
	Path string
	Name string
	Dir  bool
}

type workspaceSearchOptions struct {
	includeDirs bool
	showHidden  bool
	limit       int
}

type workspaceSearchOutcome struct {
	hits      []workspaceSearchHit
	matched   int
	truncated bool
	source    string
}

// SearchExplorerFiles includes hidden project files, prunes the shared
// dependency, build and cache directories, and follows gitignore rules.
func (a *App) SearchExplorerFiles(ctx context.Context, workspace, query string) (ListFilesResult, error) {
	cfg, err := a.configForWorkspace(workspace)
	if err != nil {
		return ListFilesResult{}, err
	}
	root, err := workspaceRoot(cfg)
	if err != nil {
		return ListFilesResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	outcome, err := searchWorkspacePathHits(ctx, root, query, workspaceSearchOptions{
		includeDirs: false,
		showHidden:  true,
		limit:       explorerSearchMaxResults,
	})
	result := ListFilesResult{Truncated: outcome.truncated}
	for _, hit := range outcome.hits {
		result.Entries = append(result.Entries, FileEntry{Path: hit.Path, Name: hit.Name, Dir: hit.Dir})
	}
	return result, err
}

// searchWorkspacePathHits searches the workspace live with Kimi's suggest
// rules: fd pre-filters with a regex subsequence pattern and candidates are
// validated and ranked in Go.
func searchWorkspacePathHits(ctx context.Context, root, query string, opts workspaceSearchOptions) (workspaceSearchOutcome, error) {
	if opts.limit <= 0 {
		opts.limit = explorerSearchMaxResults
	}
	normalized := strings.TrimSpace(strings.ReplaceAll(query, "\\", "/"))
	if normalized == "" {
		if !opts.includeDirs {
			return workspaceSearchOutcome{}, nil
		}
		fd := bundledFD()
		if fd == "" {
			return workspaceSearchOutcome{}, errors.New("fd is unavailable")
		}
		return searchWorkspaceTopLevel(ctx, root, fd, opts)
	}
	q, ok := newWorkspaceSuggestQuery(normalized, opts.showHidden)
	if !ok {
		return workspaceSearchOutcome{}, nil
	}
	fd := bundledFD()
	if fd == "" {
		return workspaceSearchOutcome{}, errors.New("fd is unavailable")
	}
	return searchWorkspacePathFD(ctx, root, fd, q, opts)
}

// workspaceFDArgs builds the shared fd flags: types, ignore-file handling,
// VCS metadata and dependency-directory exclusions.
func workspaceFDArgs(showHidden, includeDirs bool) []string {
	args := []string{"--type", "f", "--type", "l"}
	if includeDirs {
		args = append(args, "--type", "d")
	}
	args = append(args, "--no-require-git", "--ignore-case",
		"--print0", "--strip-cwd-prefix=always", "--color", "never", "--threads", "2")
	if showHidden {
		args = append(args, "--hidden")
	}
	for _, dir := range workspaceVCSMetadataDirs {
		args = append(args, "--exclude", dir, "--exclude", dir+"/*", "--exclude", dir+"/**")
	}
	for _, dir := range grep.ExcludedDirs() {
		args = append(args, "--exclude", workspaceFDCaseFoldDir(dir)+"/")
	}
	return args
}

// workspaceTopLevelDir treats symlinks that stay inside the workspace as
// directories, matching the old readdir listing for the empty @ query.
func workspaceTopLevelDir(root, rel string) bool {
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if info, err := os.Lstat(abs); err == nil && info.IsDir() {
		return true
	}
	target, err := os.Readlink(abs)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(abs), target)
	}
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	targetReal, err := filepath.EvalSymlinks(target)
	if err != nil {
		return false
	}
	inside, err := filepath.Rel(rootReal, targetReal)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return false
	}
	info, err := os.Stat(targetReal)
	return err == nil && info.IsDir()
}

// searchWorkspaceTopLevel lists the workspace root through fd so the empty @
// query follows the same gitignore, hidden and exclusion rules as a typed one.
func searchWorkspaceTopLevel(ctx context.Context, root, fd string, opts workspaceSearchOptions) (workspaceSearchOutcome, error) {
	args := append(workspaceFDArgs(opts.showHidden, opts.includeDirs), "--max-depth", "1")
	var hits []workspaceSearchHit
	streamTruncated, err := streamWorkspacePaths(ctx, root, fd, args, func(raw string) bool {
		normalized := normalizeExplorerSearchPath(raw)
		dir := strings.HasSuffix(normalized, "/")
		if dir {
			normalized = strings.TrimSuffix(normalized, "/")
		}
		if normalized == "" || normalized == "." {
			return true
		}
		if !dir {
			dir = workspaceTopLevelDir(root, normalized)
		}
		if !opts.includeDirs && dir {
			return true
		}
		hits = append(hits, workspaceSearchHit{Path: normalized, Name: normalized, Dir: dir})
		return true
	})
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Dir != hits[j].Dir {
			return hits[i].Dir
		}
		li, lj := strings.ToLower(hits[i].Name), strings.ToLower(hits[j].Name)
		if li != lj {
			return li < lj
		}
		return hits[i].Name < hits[j].Name
	})
	matched := len(hits)
	truncated := streamTruncated || matched > opts.limit
	if len(hits) > opts.limit {
		hits = hits[:opts.limit]
	}
	return workspaceSearchOutcome{hits: hits, matched: matched, truncated: truncated, source: "fd"}, err
}

type workspaceSuggestCollector struct {
	query     workspaceSuggestQuery
	limit     int
	heap      *workspaceSuggestTopHeap
	seenFiles map[string]struct{}
	seenDirs  map[string]struct{}
	matched   int
	budget    int
	truncated bool
}

func newWorkspaceSuggestCollector(query workspaceSuggestQuery, limit int) *workspaceSuggestCollector {
	return &workspaceSuggestCollector{
		query:     query,
		limit:     limit,
		heap:      newWorkspaceSuggestTopHeap(limit),
		seenFiles: map[string]struct{}{},
		seenDirs:  map[string]struct{}{},
		budget:    query.matchBudget(),
	}
}

// push evaluates and keeps one candidate; it returns false once the short
// query match budget is exhausted so the stream stops early.
func (c *workspaceSuggestCollector) push(rel string, dir bool) bool {
	if rel == "" {
		return true
	}
	seen := c.seenFiles
	if dir {
		seen = c.seenDirs
	}
	if _, ok := seen[rel]; ok {
		return true
	}
	seen[rel] = struct{}{}
	candidate, ok := evaluateWorkspaceSuggestCandidate(rel, dir, c.query)
	if !ok {
		return true
	}
	c.matched++
	c.heap.push(candidate)
	if c.budget > 0 && c.matched >= c.budget {
		c.truncated = true
		return false
	}
	return true
}

func (c *workspaceSuggestCollector) outcome(source string, streamTruncated bool) workspaceSearchOutcome {
	outcome := workspaceSearchOutcome{
		matched:   c.matched,
		truncated: c.truncated || streamTruncated || c.matched > c.limit,
		source:    source,
	}
	for _, candidate := range c.heap.drain() {
		outcome.hits = append(outcome.hits, candidate.Hit)
	}
	return outcome
}

func searchWorkspacePathFD(ctx context.Context, root, fd string, query workspaceSuggestQuery, opts workspaceSearchOptions) (workspaceSearchOutcome, error) {
	pattern, fullPath := workspaceFDPattern(query)
	args := workspaceFDArgs(query.showHidden, opts.includeDirs)
	if fullPath {
		args = append(args, "--full-path")
	}
	args = append(args, "--", pattern)

	collector := newWorkspaceSuggestCollector(query, opts.limit)
	streamTruncated, err := streamWorkspacePaths(ctx, root, fd, args, func(raw string) bool {
		normalized := normalizeExplorerSearchPath(raw)
		dir := strings.HasSuffix(normalized, "/")
		if dir {
			normalized = strings.TrimSuffix(normalized, "/")
		}
		if normalized == "" || normalized == "." {
			return true
		}
		if dir && !opts.includeDirs {
			return true
		}
		return collector.push(normalized, dir)
	})
	return collector.outcome("fd", streamTruncated), err
}

func workspaceFDCaseFoldDir(dir string) string {
	var pattern strings.Builder
	for _, r := range strings.ToLower(dir) {
		if r >= 'a' && r <= 'z' {
			pattern.WriteRune('[')
			pattern.WriteRune(r)
			pattern.WriteRune(r - 'a' + 'A')
			pattern.WriteRune(']')
		} else {
			pattern.WriteRune(r)
		}
	}
	return pattern.String()
}

func normalizeExplorerSearchPath(path string) string {
	return strings.TrimPrefix(strings.ReplaceAll(path, "\\", "/"), "./")
}

var workspaceVCSMetadataDirs = []string{".git", ".jj", ".svn", ".hg", ".bzr"}

func isWorkspaceVCSMetadataDir(name string) bool {
	for _, dir := range workspaceVCSMetadataDirs {
		if name == dir {
			return true
		}
	}
	return false
}

const (
	workspaceSuggestShortQueryMaxChars    = 2
	workspaceSuggestShortQueryMatchBudget = 1000
)

type workspaceSuggestQuery struct {
	nameQuery    string
	pathSegments []string
	rawQuery     string
	showHidden   bool
}

func newWorkspaceSuggestQuery(raw string, showHidden bool) (workspaceSuggestQuery, bool) {
	lower := strings.ToLower(raw)
	q := workspaceSuggestQuery{rawQuery: raw, showHidden: showHidden || strings.HasPrefix(lower, ".")}
	if strings.Contains(lower, "/") {
		for _, seg := range strings.Split(lower, "/") {
			if seg != "" {
				q.pathSegments = append(q.pathSegments, seg)
			}
		}
		q.nameQuery = lower
		if len(q.pathSegments) == 0 {
			return q, false
		}
		return q, true
	}
	q.nameQuery = lower
	return q, true
}

func (q workspaceSuggestQuery) pathMode() bool { return len(q.pathSegments) > 0 }

func (q workspaceSuggestQuery) queryCharCount() int {
	if q.pathMode() {
		n := 0
		for _, seg := range q.pathSegments {
			n += utf8.RuneCountInString(seg)
		}
		return n
	}
	return utf8.RuneCountInString(q.nameQuery)
}

func (q workspaceSuggestQuery) matchBudget() int {
	if q.queryCharCount() <= workspaceSuggestShortQueryMaxChars {
		return workspaceSuggestShortQueryMatchBudget
	}
	return 0
}

// workspaceSuggestMatch mirrors Kimi's suggest candidate match: tier 3 is an
// exact match, 2 a prefix on the final segment/name, 1 a plain subsequence.
type workspaceSuggestMatch struct {
	tier      int
	span      int
	positions []int
}

// substringPositions matches the query as one contiguous span in text.
func substringPositions(text, query []rune) ([]int, bool) {
	if len(query) == 0 {
		return nil, true
	}
	if len(query) > len(text) {
		return nil, false
	}
	for start := 0; start+len(query) <= len(text); start++ {
		matched := true
		for i, ch := range query {
			if text[start+i] != ch {
				matched = false
				break
			}
		}
		if matched {
			positions := make([]int, len(query))
			for i := range positions {
				positions[i] = start + i
			}
			return positions, true
		}
	}
	return nil, false
}

// matchSuggestPositions keeps fuzzy subsequence matching for normal keywords,
// but dot-prefixed segments (extensions or hidden names) must stay contiguous:
// otherwise ".go" would match ".gitignore" via one dot, one g and a later o.
func matchSuggestPositions(text, query []rune, literal bool) ([]int, bool) {
	if literal {
		return substringPositions(text, query)
	}
	return subsequencePositions(text, query)
}

func subsequencePositions(text, query []rune) ([]int, bool) {
	positions := make([]int, 0, len(query))
	idx := 0
	for _, ch := range query {
		found := -1
		for i := idx; i < len(text); i++ {
			if text[i] == ch {
				found = i
				break
			}
		}
		if found < 0 {
			return nil, false
		}
		positions = append(positions, found)
		idx = found + 1
	}
	return positions, true
}

func runesHavePrefix(text, prefix []rune) bool {
	if len(prefix) > len(text) {
		return false
	}
	for i, ch := range prefix {
		if text[i] != ch {
			return false
		}
	}
	return true
}

func matchWorkspaceSuggestName(name, queryLower string) *workspaceSuggestMatch {
	if queryLower == "" {
		return nil
	}
	nameLower := strings.ToLower(name)
	queryRunes := []rune(queryLower)
	positions, ok := matchSuggestPositions([]rune(nameLower), queryRunes, strings.HasPrefix(queryLower, "."))
	if !ok {
		return nil
	}
	tier := 1
	if nameLower == queryLower {
		tier = 3
	} else if runesHavePrefix([]rune(nameLower), queryRunes) {
		tier = 2
	}
	return &workspaceSuggestMatch{
		tier:      tier,
		span:      positions[len(positions)-1] - positions[0] + 1,
		positions: positions,
	}
}

func matchWorkspaceSuggestPath(relPath string, querySegments []string) *workspaceSuggestMatch {
	pathLower := strings.ToLower(relPath)
	pathSegments := strings.Split(pathLower, "/")
	offsets := make([]int, len(pathSegments))
	offset := 0
	for i, seg := range pathSegments {
		offsets[i] = offset
		offset += utf8.RuneCountInString(seg) + 1
	}
	var positions []int
	nextSeg := 0
	lastSeg := -1
	lastSegPrefix := false
	for _, querySeg := range querySegments {
		queryRunes := []rune(querySeg)
		literal := strings.HasPrefix(querySeg, ".")
		matchedSeg := -1
		var segPositions []int
		for s := nextSeg; s < len(pathSegments); s++ {
			pos, ok := matchSuggestPositions([]rune(pathSegments[s]), queryRunes, literal)
			if ok {
				matchedSeg = s
				segPositions = pos
				break
			}
		}
		if matchedSeg < 0 {
			return nil
		}
		for _, pos := range segPositions {
			positions = append(positions, offsets[matchedSeg]+pos)
		}
		lastSegPrefix = strings.HasPrefix(pathSegments[matchedSeg], querySeg)
		lastSeg = matchedSeg
		nextSeg = matchedSeg + 1
	}
	if len(positions) == 0 {
		return nil
	}
	tier := 1
	if pathLower == strings.Join(querySegments, "/") {
		tier = 3
	} else if lastSeg == len(pathSegments)-1 && lastSegPrefix {
		tier = 2
	}
	return &workspaceSuggestMatch{
		tier:      tier,
		span:      positions[len(positions)-1] - positions[0] + 1,
		positions: positions,
	}
}

type workspaceSuggestCandidate struct {
	Hit       workspaceSearchHit
	tier      int
	exactCase bool
	depth     int
	nameLen   int
	span      int
}

func evaluateWorkspaceSuggestCandidate(relPath string, dir bool, query workspaceSuggestQuery) (workspaceSuggestCandidate, bool) {
	segments := strings.Split(relPath, "/")
	for _, seg := range segments {
		if isWorkspaceVCSMetadataDir(seg) {
			return workspaceSuggestCandidate{}, false
		}
	}
	if !query.showHidden {
		for _, seg := range segments {
			if strings.HasPrefix(seg, ".") {
				return workspaceSuggestCandidate{}, false
			}
		}
	}
	name := segments[len(segments)-1]
	var match *workspaceSuggestMatch
	if query.pathMode() {
		match = matchWorkspaceSuggestPath(relPath, query.pathSegments)
	} else {
		match = matchWorkspaceSuggestName(name, query.nameQuery)
	}
	if match == nil {
		return workspaceSuggestCandidate{}, false
	}
	nameLen := utf8.RuneCountInString(name)

	rawChars := make([]rune, 0, len(query.rawQuery))
	for _, ch := range query.rawQuery {
		if ch != '/' {
			rawChars = append(rawChars, ch)
		}
	}
	var matchedRunes []rune
	if query.pathMode() {
		matchedRunes = []rune(relPath)
	} else {
		matchedRunes = []rune(name)
	}
	exactCase := len(rawChars) == len(match.positions)
	if exactCase {
		for i, ch := range rawChars {
			pos := match.positions[i]
			if pos < 0 || pos >= len(matchedRunes) || matchedRunes[pos] != ch {
				exactCase = false
				break
			}
		}
	}

	return workspaceSuggestCandidate{
		Hit:       workspaceSearchHit{Path: relPath, Name: name, Dir: dir},
		tier:      match.tier,
		exactCase: exactCase,
		depth:     len(segments),
		nameLen:   nameLen,
		span:      match.span,
	}, true
}

// compareWorkspaceSuggestCandidates orders better candidates first, matching
// Kimi's compareSuggestCandidates.
func compareWorkspaceSuggestCandidates(a, b workspaceSuggestCandidate) int {
	if a.tier != b.tier {
		return b.tier - a.tier
	}
	if a.exactCase != b.exactCase {
		if a.exactCase {
			return -1
		}
		return 1
	}
	if a.depth != b.depth {
		if a.depth < b.depth {
			return -1
		}
		return 1
	}
	if a.nameLen != b.nameLen {
		if a.nameLen < b.nameLen {
			return -1
		}
		return 1
	}
	if a.span != b.span {
		if a.span < b.span {
			return -1
		}
		return 1
	}
	return strings.Compare(a.Hit.Path, b.Hit.Path)
}

// workspaceSuggestTopHeap keeps the best cap candidates with the worst one at
// index 0, so a better candidate replaces it in O(log cap).
type workspaceSuggestTopHeap struct {
	heap []workspaceSuggestCandidate
	cap  int
}

func newWorkspaceSuggestTopHeap(cap int) *workspaceSuggestTopHeap {
	return &workspaceSuggestTopHeap{cap: cap}
}

func (h *workspaceSuggestTopHeap) push(candidate workspaceSuggestCandidate) {
	if h.cap <= 0 {
		return
	}
	if len(h.heap) < h.cap {
		h.heap = append(h.heap, candidate)
		h.siftUp(len(h.heap) - 1)
		return
	}
	if compareWorkspaceSuggestCandidates(h.heap[0], candidate) <= 0 {
		return
	}
	h.heap[0] = candidate
	h.siftDown(0)
}

func (h *workspaceSuggestTopHeap) siftUp(index int) {
	i := index
	for i > 0 {
		parent := (i - 1) >> 1
		if compareWorkspaceSuggestCandidates(h.heap[parent], h.heap[i]) >= 0 {
			break
		}
		h.heap[parent], h.heap[i] = h.heap[i], h.heap[parent]
		i = parent
	}
}

func (h *workspaceSuggestTopHeap) siftDown(index int) {
	i := index
	for {
		left := i*2 + 1
		right := left + 1
		worst := i
		if left < len(h.heap) && compareWorkspaceSuggestCandidates(h.heap[left], h.heap[worst]) > 0 {
			worst = left
		}
		if right < len(h.heap) && compareWorkspaceSuggestCandidates(h.heap[right], h.heap[worst]) > 0 {
			worst = right
		}
		if worst == i {
			break
		}
		h.heap[worst], h.heap[i] = h.heap[i], h.heap[worst]
		i = worst
	}
}

func (h *workspaceSuggestTopHeap) drain() []workspaceSuggestCandidate {
	out := append([]workspaceSuggestCandidate(nil), h.heap...)
	sort.Slice(out, func(i, j int) bool {
		return compareWorkspaceSuggestCandidates(out[i], out[j]) < 0
	})
	return out
}

const workspaceFDRegexMeta = `.*+?^${}()|[]\`

func fdSubsequenceSegment(segment, gap string) string {
	chars := []rune(segment)
	parts := make([]string, 0, len(chars))
	for i := 0; i < len(chars); i++ {
		ch := chars[i]
		if ch == 'i' && i+1 < len(chars) && chars[i+1] == '\u0307' {
			parts = append(parts, "(?:İ|i\u0307)")
			i++
		} else if ch == 'i' {
			parts = append(parts, "[iİ]")
		} else if strings.ContainsRune(workspaceFDRegexMeta, ch) {
			parts = append(parts, "\\"+string(ch))
		} else {
			parts = append(parts, string(ch))
		}
	}
	return strings.Join(parts, gap)
}

// workspaceFDPattern builds the fd regex prefilter from Kimi's
// fdSubsequenceFilter. The Go evaluator still validates every candidate, so
// false positives from matching the absolute path are discarded afterward.
func workspaceFDPattern(q workspaceSuggestQuery) (pattern string, fullPath bool) {
	if q.pathMode() {
		gap := `[^/\\]*`
		nextSegment := `[^/\\]*[/\\](?:[^/\\]*[/\\])*[^/\\]*`
		parts := make([]string, 0, len(q.pathSegments))
		for _, seg := range q.pathSegments {
			parts = append(parts, fdSubsequenceSegment(seg, gap))
		}
		return "(?i)" + strings.Join(parts, nextSegment), true
	}
	if q.nameQuery == "" {
		return "", false
	}
	return "(?i)" + fdSubsequenceSegment(q.nameQuery, ".*"), false
}
