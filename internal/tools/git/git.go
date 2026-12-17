// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
// Package git holds pure parsing/analysis helpers for git porcelain and
// unified-diff output. Nothing here may depend on App state, ConfigState, or
// any *App receiver — callers feed in raw git output and receive structured
// results. App-owned orchestration (running git, throttling, cancellation,
// workspace resolution) stays in internal/app.
package git

import (
	"bytes"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// StatusEntry describes one row from `git status --porcelain=v1 -z`.
type StatusEntry struct {
	Path      string
	Status    string
	XY        [2]byte // Index and worktree codes before collapsing to a display status.
	Untracked bool
}

// TrackedStatus classifies the index/worktree XY pair common to porcelain
// versions. Unknown or unchanged pairs need a caller-specific fallback.
func TrackedStatus(x, y byte) string {
	switch {
	case x == 'A' || y == 'A':
		return "added"
	case x == 'D' || y == 'D':
		return "deleted"
	case x == 'R' || y == 'R':
		return "renamed"
	case x == 'C' || y == 'C':
		return "copied"
	case x == 'M' || y == 'M' || x == 'T' || y == 'T' || x == 'U' || y == 'U':
		return "modified"
	}
	return ""
}

// ParseStatusZ parses `git status --porcelain=v1 -z` output into entries.
func ParseStatusZ(out string) []StatusEntry {
	parts := strings.Split(out, "\x00")
	entries := make([]StatusEntry, 0, len(parts))
	// Each path ends in NUL. Ignore a partial record left by LimitedBuffer.
	for i := 0; i+1 < len(parts); i++ {
		part := parts[i]
		if len(part) < 4 {
			continue
		}
		x, y := part[0], part[1]
		rel := part[3:] // NUL-delimited paths are literal, including leading spaces.
		if rel == "" {
			continue
		}
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			i++ // porcelain -z includes the original path as the next field.
		}
		status := TrackedStatus(x, y)
		untracked := x == '?' && y == '?'
		if untracked {
			status = "untracked"
		} else if status == "" {
			status = "modified"
		}
		entries = append(entries, StatusEntry{Path: rel, Status: status, XY: [2]byte{x, y}, Untracked: untracked})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})
	return entries
}

// IsDiffSectionHeader includes the formats Git uses for unresolved merges.
func IsDiffSectionHeader(line string) bool {
	return strings.HasPrefix(line, "diff --git ") || strings.HasPrefix(line, "diff --cc ") ||
		strings.HasPrefix(line, "diff --combined ")
}

// SplitUnifiedDiffByPath splits a multi-file diff into per-path sections
// keyed by the destination path (or the single path in a combined diff).
func SplitUnifiedDiffByPath(diff string) map[string]string {
	result := map[string]string{}
	if strings.TrimSpace(diff) == "" {
		return result
	}
	starts := []int{}
	for offset := 0; offset < len(diff); {
		idx := strings.Index(diff[offset:], "diff --")
		if idx < 0 {
			break
		}
		idx += offset
		if (idx == 0 || diff[idx-1] == '\n') && IsDiffSectionHeader(diff[idx:]) {
			starts = append(starts, idx)
		}
		offset = idx + len("diff --")
	}
	for i, start := range starts {
		end := len(diff)
		if i+1 < len(starts) {
			end = starts[i+1]
		}
		section := strings.TrimRight(diff[start:end], "\n")
		path := unifiedDiffSectionPath(section)
		if path == "" {
			continue
		}
		if existing := result[path]; existing != "" {
			result[path] = existing + "\n" + section
		} else {
			result[path] = section
		}
	}
	return result
}

func unifiedDiffSectionPath(section string) string {
	header, _, _ := strings.Cut(section, "\n")
	for _, prefix := range []string{"diff --cc ", "diff --combined "} {
		if path, ok := strings.CutPrefix(header, prefix); ok {
			return unquotePatchPath(path)
		}
	}
	var oldPath string
	for line := range strings.SplitSeq(section, "\n") {
		if strings.HasPrefix(line, "@@") {
			break
		}
		if strings.HasPrefix(line, "rename to ") || strings.HasPrefix(line, "copy to ") {
			_, rest, _ := strings.Cut(line, " to ")
			return unquotePatchPath(rest)
		}
		if strings.HasPrefix(line, "--- ") {
			oldPath = DecodePatchPath(strings.TrimPrefix(line, "--- "))
		}
		if strings.HasPrefix(line, "+++ ") {
			if path := DecodePatchPath(strings.TrimPrefix(line, "+++ ")); path != "" {
				return path
			}
		}
	}
	if oldPath != "" {
		return oldPath
	}
	// Binary, mode-only and empty-file changes can have no ---/+++ lines.
	// A rename/copy has its own destination above; for a same-path change
	// both names have equal encoded length, even with spaces or C quoting.
	pair, ok := strings.CutPrefix(header, "diff --git ")
	mid := len(pair) / 2
	if !ok || len(pair)%2 == 0 || pair[mid] != ' ' {
		return ""
	}
	left, right := pair[:mid], pair[mid+1:]
	if left == right { // git diff --no-prefix
		return unquotePatchPath(left)
	}
	src, dst := unquotePatchPath(left), unquotePatchPath(right)
	if strings.HasPrefix(src, "a/") && strings.HasPrefix(dst, "b/") && src[2:] == dst[2:] {
		return dst[2:]
	}
	return ""
}

// DecodePatchPath decodes a `--- ` / `+++ ` path header, stripping the a/ b/
// prefix and unquoting C-escaped paths.
func DecodePatchPath(value string) string {
	// Git terminates unquoted paths containing spaces with a tab. Spaces
	// before that delimiter are part of the name, not padding.
	value, _, _ = strings.Cut(value, "\t")
	if value == "" || value == "/dev/null" {
		return ""
	}
	value = unquotePatchPath(value)
	if strings.HasPrefix(value, "a/") || strings.HasPrefix(value, "b/") {
		value = value[2:]
	}
	return value
}

func unquotePatchPath(value string) string {
	if strings.HasPrefix(value, `"`) {
		if decoded, err := strconv.Unquote(value); err == nil {
			value = decoded
		}
	}
	return filepath.ToSlash(value)
}

// LooksLikeBinaryDiff reports whether a diff section looks like a binary diff.
func LooksLikeBinaryDiff(diff string) bool {
	for line := range strings.SplitSeq(diff, "\n") {
		if line == "GIT binary patch" || (strings.HasPrefix(line, "Binary files ") && strings.HasSuffix(line, " differ")) {
			return true
		}
	}
	return false
}

// CombinedHunkStart returns the number of parent marker columns and the
// one-based result line for a combined hunk such as @@@ -3 -4 +7 @@@.
func CombinedHunkStart(line string) (parents, resultLine int) {
	if !strings.HasPrefix(line, "@@@") {
		return 0, 0
	}
	fields := strings.Fields(line)
	parents = len(fields[0]) - 1
	if parents < 2 || len(fields) < parents+3 || fields[parents+2] != fields[0] {
		return 0, 0
	}
	for _, field := range fields[1 : parents+1] {
		if !strings.HasPrefix(field, "-") {
			return 0, 0
		}
	}
	result, ok := strings.CutPrefix(fields[parents+1], "+")
	if !ok {
		return 0, 0
	}
	start, _, _ := strings.Cut(result, ",")
	n, err := strconv.Atoi(start)
	if err != nil || n < 0 {
		return 0, 0
	}
	return parents, n
}

// CombinedLineChanges interprets the parent markers, not the source text.
func CombinedLineChanges(line string, parents int) (added, removed, ok bool) {
	if parents < 2 || len(line) < parents {
		return false, false, false
	}
	for i := range parents {
		switch line[i] {
		case '+':
			added = true
		case '-':
			removed = true
		case ' ':
		default:
			return false, false, false
		}
	}
	return added, removed, true
}

// CountUnifiedDiffStats counts added/removed result rows, skipping metadata.
// For a combined row, count each change once, not once per parent.
func CountUnifiedDiffStats(diff string) (int, int) {
	added, deleted := 0, 0
	inHunk, parents := false, 0
	for line := range strings.SplitSeq(diff, "\n") {
		switch {
		case IsDiffSectionHeader(line):
			inHunk, parents = false, 0
		case strings.HasPrefix(line, "@@"):
			parents, _ = CombinedHunkStart(line)
			inHunk = true
		case !inHunk:
		case parents > 0:
			plus, minus, _ := CombinedLineChanges(line, parents)
			if plus {
				added++
			}
			if minus {
				deleted++
			}
		case strings.HasPrefix(line, "+"):
			added++
		case strings.HasPrefix(line, "-"):
			deleted++
		}
	}
	return added, deleted
}

// LimitedBuffer is a bytes.Buffer that stops accepting data after `Limit`
// bytes, setting Truncated to true. It is the bounded stdout/stderr sink used
// when capturing git output so a runaway diff cannot exhaust memory.
type LimitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

// NewLimitedBuffer returns a LimitedBuffer capped at `limit` bytes.
func NewLimitedBuffer(limit int) *LimitedBuffer {
	if limit < 1 {
		limit = 1
	}
	return &LimitedBuffer{limit: limit}
}

// Write implements io.Writer. Bytes beyond the limit are silently dropped and
// Truncated is set to true.
func (b *LimitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len() < b.limit {
		remaining := b.limit - b.buf.Len()
		if len(p) <= remaining {
			b.buf.Write(p)
		} else {
			b.buf.Write(p[:remaining])
			b.truncated = true
		}
	} else {
		b.truncated = true
	}
	return len(p), nil
}

// Truncated reports whether any input was dropped.
func (b *LimitedBuffer) Truncated() bool { return b.truncated }

// String returns the captured text, appending a `[diff truncated]` marker when
// truncation occurred.
func (b *LimitedBuffer) String() string {
	out := b.buf.String()
	if b.truncated && !strings.HasSuffix(out, "\n[diff truncated]\n") {
		out = strings.TrimRight(out, "\n") + "\n[diff truncated]\n"
	}
	return out
}

// SynthesizeUntrackedDiff builds a synthetic `new file` diff for an untracked
// file from its already-read text content. `limit` bounds the emitted diff
// size. Pass an empty `fileText` and a non-nil `readErr` (with `binary` true
// for binary files) to emit a placeholder diff instead.
//
// It returns (diff, truncated, binary, errMsg).
func SynthesizeUntrackedDiff(rel, fileText string, readErr error, binary bool, limit int) (string, bool, bool, string) {
	return synthesizeUntrackedDiff(rel, fileText, "100644", readErr, binary, limit)
}

// SynthesizeUntrackedLinkDiff uses the symlink's target string, not the target file's contents.
func SynthesizeUntrackedLinkDiff(rel, target string, readErr error, limit int) (string, bool, bool, string) {
	return synthesizeUntrackedDiff(rel, target, "120000", readErr, false, limit)
}

func synthesizeUntrackedDiff(rel, fileText, mode string, readErr error, binary bool, limit int) (string, bool, bool, string) {
	// Keep tabs and newlines inside one Git path token, not a delimiter
	// or a second patch line. Leave ordinary names (including spaces) alone.
	src, dst := "a/"+rel, "b/"+rel
	if strings.ContainsAny(rel, "\t\r\n\"\\") {
		src, dst = strconv.Quote(src), strconv.Quote(dst)
	}
	header := fmt.Sprintf("diff --git %s %s\nnew file mode %s\n--- /dev/null\n+++ %s\n", src, dst, mode, dst)
	// The last file may have less than a header left in the shared budget.
	// Keep complete lines only, including the truncation notice itself.
	finish := func(diff string, clipped bool, msg string) (string, bool, bool, string) {
		isBinary := readErr != nil && binary
		if clipped || len(diff) > limit {
			const marker = "[diff truncated]\n"
			if limit < len(marker) {
				return "", true, isBinary, msg
			}
			end := strings.LastIndexByte(diff[:min(len(diff), limit-len(marker))], '\n') + 1
			return diff[:end] + marker, true, isBinary, msg
		}
		return diff, false, isBinary, msg
	}
	if readErr != nil {
		if binary {
			return finish(header+"Binary file not shown.\n", false, "")
		}
		return finish(header+fmt.Sprintf("[diff omitted: %s]\n", readErr.Error()), false, readErr.Error())
	}
	// Count without allocating one string header per line. The preview is
	// bounded even for a file containing millions of short lines.
	lines := strings.Count(fileText, "\n")
	if fileText != "" && !strings.HasSuffix(fileText, "\n") {
		lines++
	}
	var b strings.Builder
	b.WriteString(header)
	fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", lines)
	for fileText != "" {
		line, rest, terminated := strings.Cut(fileText, "\n")
		if b.Len()+len(line)+2 > limit {
			return finish(b.String(), true, "")
		}
		b.WriteString("+")
		b.WriteString(line)
		b.WriteString("\n")
		if !terminated {
			const marker = "\\ No newline at end of file\n"
			if b.Len()+len(marker) > limit {
				return finish(b.String(), true, "")
			}
			b.WriteString(marker)
		}
		fileText = rest
	}
	return finish(b.String(), false, "")
}
