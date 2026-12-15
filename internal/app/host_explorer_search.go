package app

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"ally-dev/internal/tools/grep"
)

// SearchExplorerFiles includes hidden/ignored project files, but prunes the
// shared dependency, build and cache directories during traversal.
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
	query = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(query, "\\", "/")))
	if query == "" {
		return ListFilesResult{}, nil
	}
	fd := bundledFD()
	byName := !strings.Contains(query, "/")
	useFD := fd != "" && byName
	result := ListFilesResult{}
	add := func(path string) bool {
		path = normalizeExplorerSearchPath(path)
		name := filepath.Base(filepath.FromSlash(path))
		if !useFD {
			candidate := path
			if byName {
				candidate = name
			}
			if !strings.Contains(strings.ToLower(candidate), query) {
				return true
			}
		}
		if len(result.Entries) >= 1000 {
			return false
		}
		result.Entries = append(result.Entries, FileEntry{Path: path, Name: name})
		return true
	}
	if useFD {
		_, result.Truncated, err = streamWorkspacePaths(ctx, root, "fd", fd, explorerFDArgs(query), add)
	} else {
		// Keep relative path matching independent of the absolute workspace name.
		args := []string{"--files", "--hidden", "--no-ignore"}
		for _, dir := range grep.ExcludedDirs() {
			args = append(args, "--iglob", "!"+dir+"/**", "--iglob", "!**/"+dir+"/**")
		}
		_, result.Truncated, err = streamWorkspacePathsWithRipgrep(ctx, root, args, add)
	}
	return result, err
}

func normalizeExplorerSearchPath(path string) string {
	return strings.TrimPrefix(strings.ReplaceAll(path, "\\", "/"), "./")
}

func explorerFDArgs(query string) []string {
	args := append(workspaceFDArgs(), "--no-ignore", "--ignore-case", "--fixed-strings")
	for _, dir := range grep.ExcludedDirs() {
		// fd's --ignore-case does not apply to exclusion globs. Match only directories.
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
		args = append(args, "--exclude", pattern.String()+"/")
	}
	return append(args, "--", query)
}
