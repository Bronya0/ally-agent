// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"ally-dev/internal/tools/grep"
	toolshared "ally-dev/internal/tools/shared"
	openai "github.com/sashabaranov/go-openai"
)

func TestGrepToolIsRemoved(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	for _, tools := range [][]openai.Tool{
		toolshared.Builtins(),
		a.buildToolsForSession("search", a.config),
		subagentTools(a.config, false),
	} {
		for _, tool := range tools {
			if tool.Function != nil && tool.Function.Name == "grep" {
				t.Fatal("removed grep tool is still registered")
			}
		}
	}
	if _, exists := toolshared.BuiltinSchema("grep"); exists || toolshared.IsBuiltinTool("grep") {
		t.Fatal("removed grep still has a builtin schema")
	}
	result := a.executeTool(context.Background(), a.config, "", "grep", []byte("{}"))
	if result.OK || result.Error != "unknown tool: grep" || result.Data != nil {
		t.Fatalf("removed tool executed: %+v", result)
	}
}

func TestLocalGrepCommandsAreBlockedBeforeExecution(t *testing.T) {
	a := newApiTestApp(t)
	cfg := a.config
	command := "printf ran > marker.txt; grep needle file.txt"
	args, err := json.Marshal(CommandRequest{Command: command})
	if err != nil {
		t.Fatal(err)
	}
	result := a.executeTool(context.Background(), cfg, "", "command", args)
	if result.OK || result.ErrorCode != "E_COMMAND_BLOCKED" || result.Data != nil {
		t.Fatalf("grep command was not rejected: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(cfg.Workspace, "marker.txt")); !os.IsNotExist(err) {
		t.Fatalf("command prefix ran before rejection: %v", err)
	}
	if _, err := a.startServiceWithConfig(context.Background(), cfg, StartServiceRequest{
		Command: command, Description: "search",
	}); toolErrorCode(err) != "E_COMMAND_BLOCKED" {
		t.Fatalf("service bypassed grep restriction: %v", err)
	}
}

func TestRemoteSearchUsesServerTools(t *testing.T) {
	for _, cmd := range []string{
		"grep -nE 'needle|other' /srv/app/main.go",
		"sh -c 'grep needle /srv/app/main.go'",
		"egrep needle /srv/app/main.go",
		"fgrep needle /srv/app/main.go",
		"rg -n needle /srv/app/main.go",
		"git log --grep=needle",
	} {
		if err := validateRemoteCommandSafety(cmd); err != nil {
			t.Fatalf("remote search %q was rejected: %v", cmd, err)
		}
	}
	if err := validateRemoteCommandSafety("grep needle /srv/app/main.go; mkfs.ext4 /dev/sda"); toolErrorCode(err) != "E_COMMAND_BLOCKED" {
		t.Fatalf("allowing remote grep bypassed the risk fence: %v", err)
	}
}

func TestRipgrepContentSearchThroughCommand(t *testing.T) {
	if _, err := grep.Find(); err != nil {
		t.Skip("ripgrep is not installed")
	}
	a := newApiTestApp(t)
	dir := filepath.Join(a.config.Workspace, "src")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"alpha.go":     "Alpha\nbeta\n",
		"beta_test.go": "BETA\n",
		"ignored.txt":  "Alpha\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		pattern string
		exit    int
	}{
		{"alpha|beta", 0},
		{"no_such_symbol", 1},
	} {
		args, err := json.Marshal(CommandRequest{
			Command: "rg -p --color never -i -g '*.go' -e '" + tc.pattern + "' -- src",
		})
		if err != nil {
			t.Fatal(err)
		}
		result := a.executeTool(context.Background(), a.config, "", "command", args)
		output, ok := result.Data.(CommandResult)
		if !result.OK || !ok || output.ExitCode != tc.exit {
			t.Fatalf("pattern=%q result=%+v", tc.pattern, result)
		}
		if tc.exit == 0 {
			for _, want := range []string{"alpha.go\n", "1:Alpha", "2:beta", "beta_test.go\n", "1:BETA"} {
				if !strings.Contains(output.Output, want) {
					t.Fatalf("missing %q from search output: %q", want, output.Output)
				}
			}
			if strings.Contains(output.Output, "ignored.txt") || strings.Contains(output.Output, "\x1b[") {
				t.Fatalf("file filter or plain output failed: %q", output.Output)
			}
		} else if output.Output != "" {
			t.Fatalf("no-match search returned output: %q", output.Output)
		}
	}
}

func useBundledFDFixture(t *testing.T) {
	t.Helper()
	suffixes := map[string]string{
		"windows/amd64": "x86_64-pc-windows-msvc.zip",
		"windows/arm64": "aarch64-pc-windows-msvc.zip",
		"linux/amd64":   "x86_64-unknown-linux-musl.tar.gz",
		"linux/arm64":   "aarch64-unknown-linux-musl.tar.gz",
		"darwin/amd64":  "x86_64-apple-darwin.tar.gz",
		"darwin/arm64":  "aarch64-apple-darwin.tar.gz",
	}
	suffix, ok := suffixes[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		t.Skipf("no bundled fd for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate test source")
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(source)))
	matches, err := filepath.Glob(filepath.Join(root, "tools", "fd", "fd-v*-"+suffix))
	if err != nil || len(matches) != 1 {
		t.Fatalf("bundled fd archive = %v, %v", matches, err)
	}
	name := "fd"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	target := filepath.Join(t.TempDir(), name)
	var data []byte
	switch {
	case strings.HasSuffix(matches[0], ".zip"):
		z, err := zip.OpenReader(matches[0])
		if err != nil {
			t.Fatal(err)
		}
		defer z.Close()
		for _, f := range z.File {
			if strings.HasSuffix(f.Name, "/"+name) {
				r, err := f.Open()
				if err != nil {
					t.Fatal(err)
				}
				data, err = io.ReadAll(r)
				r.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
		}
	case strings.HasSuffix(matches[0], ".tar.gz"):
		file, err := os.Open(matches[0])
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		gz, err := gzip.NewReader(file)
		if err != nil {
			t.Fatal(err)
		}
		defer gz.Close()
		tr := tar.NewReader(gz)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasSuffix(h.Name, "/"+name) {
				data, err = io.ReadAll(tr)
				if err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if len(data) == 0 {
		t.Fatalf("fd binary not found in %s", matches[0])
	}
	if err := os.WriteFile(target, data, 0755); err != nil {
		t.Fatal(err)
	}
	previous := bundledFD
	bundledFD = func() string { return target }
	t.Cleanup(func() { bundledFD = previous })
}

func TestExplorerSearchLiteralFileNames(t *testing.T) {
	useBundledFDFixture(t)
	a := newApiTestApp(t)
	root := t.TempDir()
	for _, name := range []string{".hidden/-A[1].ZIP", "DIST/-a[1].zip", "src/-a1.zip", "src/-a[1].zip/other"} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	result, err := a.SearchExplorerFiles(t.Context(), root, "-a[1].zip")
	if err != nil || len(result.Entries) != 1 || result.Entries[0].Path != ".hidden/-A[1].ZIP" {
		t.Fatalf("matches = %+v, %v", result, err)
	}
}

func TestExplorerFDSearchPreservesSymlinkMetadata(t *testing.T) {
	useBundledFDFixture(t)
	a := newApiTestApp(t)
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "src", "needle.txt"), []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("needle.txt", filepath.Join(root, "src", "needle-link.txt")); err != nil {
		t.Skipf("file symlink unavailable: %v", err)
	}
	got, err := a.SearchExplorerFiles(t.Context(), root, "needle")
	if err != nil || len(got.Entries) != 2 || got.Count != 2 {
		t.Fatalf("search entries = %+v, %v", got, err)
	}
	for _, e := range got.Entries {
		if e.Dir || e.Symlink != (e.Name == "needle-link.txt") {
			t.Fatalf("incorrect link metadata: %+v", e)
		}
	}
}

func TestWorkspaceMentionSearchMatchesExplorer(t *testing.T) {
	useBundledFDFixture(t)
	a := newApiTestApp(t)
	root := t.TempDir()
	write := func(name string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"src/Needle.go", "vendor/needle.go", "node_modules/needle.go", "virtualenv/needle.py", ".venv/lib/needle.py", ".env/lib/needle.py", "docs/guide.md"} {
		write(name)
	}
	result, err := a.SearchWorkspacePaths(WorkspacePathSearchRequest{Workspace: root, Query: "@needle"})
	if err != nil || len(result.Entries) != 1 || result.Entries[0].Path != "src/Needle.go" {
		t.Fatalf("matches = %+v, %v", result, err)
	}
	if result.Source != "fd" {
		t.Fatalf("bundled scan returned %q", result.Source)
	}
	all, err := a.SearchWorkspacePaths(WorkspacePathSearchRequest{Workspace: root, Query: "@"})
	if err != nil || len(all.Entries) != 2 || all.Entries[0].Path != "docs" || all.Entries[1].Path != "src" || !all.Entries[0].Dir || !all.Entries[1].Dir || all.Source != "fd" {
		t.Fatalf("empty query matches = %+v, %v", all, err)
	}
	dir, err := a.SearchWorkspacePaths(WorkspacePathSearchRequest{Workspace: root, Query: "@sr"})
	if err != nil || len(dir.Entries) != 1 || !dir.Entries[0].Dir || dir.Entries[0].Path != "src" {
		t.Fatalf("directory matches = %+v, %v", dir, err)
	}
	// Extension and mid-name keywords use the same substring rule as the
	// explorer search instead of only prefixing names.
	write("src/app.py")
	py, err := a.SearchWorkspacePaths(WorkspacePathSearchRequest{Workspace: root, Query: "@.py"})
	if err != nil || len(py.Entries) != 1 || py.Entries[0].Path != "src/app.py" {
		t.Fatalf("keyword matches = %+v, %v", py, err)
	}
	explorer, err := a.SearchExplorerFiles(t.Context(), root, ".py")
	if err != nil || len(explorer.Entries) != 1 || explorer.Entries[0].Path != "src/app.py" {
		t.Fatalf("explorer matches = %+v, %v", explorer, err)
	}
	// Path queries use fd --full-path with literal matching, and never match
	// only the workspace's absolute path.
	pathHit, err := a.SearchWorkspacePaths(WorkspacePathSearchRequest{Workspace: root, Query: "@src/needle"})
	if err != nil || len(pathHit.Entries) != 1 || pathHit.Entries[0].Path != "src/Needle.go" || pathHit.Source != "fd" {
		t.Fatalf("path matches = %+v, %v", pathHit, err)
	}
	write("src/-a[1].zip")
	literal, err := a.SearchWorkspacePaths(WorkspacePathSearchRequest{Workspace: root, Query: "@src/-a[1]"})
	if err != nil || len(literal.Entries) != 1 || literal.Entries[0].Path != "src/-a[1].zip" || literal.Source != "fd" {
		t.Fatalf("literal path matches = %+v, %v", literal, err)
	}
	ancestor := strings.ToLower(filepath.Base(filepath.Dir(root)))
	if ancestor != "" && ancestor != "." && ancestor != string(filepath.Separator) {
		leaked, err := a.SearchWorkspacePaths(WorkspacePathSearchRequest{Workspace: root, Query: "@" + ancestor + "/"})
		if err != nil || len(leaked.Entries) != 0 {
			t.Fatalf("ancestor path leaked = %+v, %v", leaked, err)
		}
	}
	// A file added after a search is visible on the next request.
	write("src/fresh.py")
	fresh, err := a.SearchWorkspacePaths(WorkspacePathSearchRequest{Workspace: root, Query: "@fresh"})
	if err != nil || len(fresh.Entries) != 1 || fresh.Entries[0].Path != "src/fresh.py" {
		t.Fatalf("fresh matches = %+v, %v", fresh, err)
	}
}

func TestWorkspaceMentionFuzzySearchRules(t *testing.T) {
	useBundledFDFixture(t)
	a := newApiTestApp(t)
	root := t.TempDir()
	write := func(name string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{
		"apps/desktop/package.json",
		"examples/apps/demo.ts",
		"src/api/index.ts",
		"User.ts",
		"addUser.ts",
		"someuser2.ts",
		"src/main.go",
		"weird(1)[x]+.txt",
		".dotenv",
		".hidden/note.ts",
		".git/config",
		".gitignore",
		"gitignored_top/a.ts",
		"gitignored_top_file.txt",
		"node_modules/ignored.ts",
	} {
		write(name)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("gitignored_top/\ngitignored_top_file.txt\n"), 0600); err != nil {
		t.Fatal(err)
	}
	lastSource := ""
	paths := func(query string) []string {
		t.Helper()
		result, err := a.SearchWorkspacePaths(WorkspacePathSearchRequest{Workspace: root, Query: query})
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		lastSource = result.Source
		out := make([]string, 0, len(result.Entries))
		for _, entry := range result.Entries {
			out = append(out, entry.Path)
		}
		return out
	}
	has := func(list []string, want string) bool {
		for _, item := range list {
			if item == want {
				return true
			}
		}
		return false
	}

	// Query path segments may skip workspace segments and match inside segments.
	skipped := paths("@ap/de")
	if len(skipped) != 4 || skipped[0] != "apps/desktop" || !has(skipped, "src/api/index.ts") || !has(skipped, "examples/apps/demo.ts") {
		t.Fatalf("path segment matches = %v", skipped)
	}
	if lastSource != "fd" {
		t.Fatalf("path query used %q", lastSource)
	}
	if trailing := paths("@apps/"); len(trailing) == 0 || trailing[0] != "apps" {
		t.Fatalf("trailing slash matches = %v", trailing)
	}
	if lastSource != "fd" {
		t.Fatalf("trailing slash query used %q", lastSource)
	}

	// Hidden entries only appear when the query itself starts with a dot.
	plainDot := paths("@dot")
	if has(plainDot, ".dotenv") || lastSource != "fd" {
		t.Fatalf("hidden file leaked or backend = %v, %q", plainDot, lastSource)
	}
	dotQuery := paths("@.dot")
	if !has(dotQuery, ".dotenv") || lastSource != "fd" {
		t.Fatalf("dot query = %v, backend %q", dotQuery, lastSource)
	}
	if goFiles := paths("@.go"); len(goFiles) != 1 || goFiles[0] != "src/main.go" {
		t.Fatalf(".go query matched unrelated files = %v", goFiles)
	}

	// Exact-case matches rank first within the same tier.
	if got := paths("@User"); len(got) != 3 || got[0] != "User.ts" || got[1] != "addUser.ts" || got[2] != "someuser2.ts" {
		t.Fatalf("upper case ranking = %v", got)
	}
	if got := paths("@user"); len(got) != 3 || got[0] != "User.ts" || got[1] != "someuser2.ts" || got[2] != "addUser.ts" {
		t.Fatalf("lower case ranking = %v", got)
	}

	// Regex metacharacters are matched literally by fd itself.
	metachar := paths("@weird(1)[x]+")
	if len(metachar) != 1 || metachar[0] != "weird(1)[x]+.txt" {
		t.Fatalf("metachar matches = %v", metachar)
	}
	if lastSource != "fd" {
		t.Fatalf("metachar query fell back to %q", lastSource)
	}

	// VCS metadata is never suggested.
	if has(paths("@config"), ".git/config") {
		t.Fatal("VCS metadata leaked into suggestions")
	}
	for _, p := range paths("@.git/") {
		if p == ".git" || strings.HasPrefix(p, ".git/") {
			t.Fatalf("VCS metadata query returned %q", p)
		}
	}

	// The empty query uses the same fd ignore and exclusion rules.
	top := paths("@")
	if lastSource != "fd" {
		t.Fatalf("empty query used %q", lastSource)
	}
	for _, want := range []string{"apps", "examples", "src"} {
		if !has(top, want) {
			t.Fatalf("empty query missing %q: %v", want, top)
		}
	}
	for _, banned := range []string{"gitignored_top", "gitignored_top_file.txt", "node_modules", ".git", ".hidden", ".gitignore"} {
		if has(top, banned) {
			t.Fatalf("empty query leaked %q: %v", banned, top)
		}
	}
	if got := paths("@gitignored_top"); len(got) != 0 {
		t.Fatalf("gitignored query matched %v", got)
	}
}

func TestWorkspaceMentionTopLevelDirectoryLink(t *testing.T) {
	useBundledFDFixture(t)
	a := newApiTestApp(t)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "real"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "real", "note.ts"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	linkDir := func(target, link string) {
		t.Helper()
		if runtime.GOOS == "windows" {
			if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
				t.Skipf("directory junction unavailable: %v %s", err, out)
			}
			return
		}
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("directory symlink unavailable: %v", err)
		}
	}
	linkDir(filepath.Join(root, "real"), filepath.Join(root, "linked"))
	linkDir(t.TempDir(), filepath.Join(root, "outside"))
	result, err := a.SearchWorkspacePaths(WorkspacePathSearchRequest{Workspace: root, Query: "@"})
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]bool, len(result.Entries))
	for _, entry := range result.Entries {
		got[entry.Path] = entry.Dir
	}
	if dir, ok := got["linked"]; !ok || !dir {
		t.Fatalf("top-level dir link = %+v", result.Entries)
	}
	if !got["real"] {
		t.Fatalf("top-level real dir missing: %+v", result.Entries)
	}
	if dir := got["outside"]; dir {
		t.Fatalf("outside dir link treated as directory: %+v", result.Entries)
	}
}

func TestWorkspacePathSearchErrorPolicy(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	partial := workspaceSearchOutcome{hits: []workspaceSearchHit{{Path: "a.ts"}}}
	if err := workspacePathSearchError(ctx, partial, context.Canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled partial search = %v", err)
	}
	deadline, stop := context.WithTimeout(context.Background(), -1)
	defer stop()
	if err := workspacePathSearchError(deadline, partial, context.DeadlineExceeded); err != nil {
		t.Fatalf("deadline partial search = %v", err)
	}
	if err := workspacePathSearchError(context.Background(), workspaceSearchOutcome{}, context.DeadlineExceeded); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline empty search = %v", err)
	}
}

func TestSearchWorkspacePathsCanceledContext(t *testing.T) {
	useBundledFDFixture(t)
	a := newApiTestApp(t)
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.ts"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result, err := a.SearchWorkspacePathsContext(ctx, WorkspacePathSearchRequest{Workspace: root, Query: "@a"})
	if !errors.Is(err, context.Canceled) || len(result.Entries) != 0 {
		t.Fatalf("canceled search = %+v, %v", result, err)
	}
}

func TestWorkspaceMentionBoundedRankingMatchesFullResults(t *testing.T) {
	useBundledFDFixture(t)
	root := t.TempDir()
	for _, name := range []string{"Report.md", "report.go", "reports.go", "xreport.go", "report-extra-long.md", "src/report.go", "src/REPORT.md", "lib/utils/report.go", "docs/report-old.md", "docs/myreport.md", "a/r-e-p-o-r-t.md"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	app := newApiTestApp(t)
	req := WorkspacePathSearchRequest{Workspace: root, Query: "@report", Limit: 40}
	full, err := app.SearchWorkspacePaths(req)
	if err != nil || full.Source != "fd" || full.Truncated || len(full.Entries) != 11 {
		t.Fatalf("full FD ranking: %+v, %v", full, err)
	}
	req.Limit = 4
	small, err := app.SearchWorkspacePaths(req)
	if err != nil || !small.Truncated || small.Total != full.Total || len(small.Entries) != req.Limit {
		t.Fatalf("bounded FD ranking: %+v, %v", small, err)
	}
	for i, got := range small.Entries {
		if got != full.Entries[i] {
			t.Fatalf("rank %d: got %+v, want %+v", i, got, full.Entries[i])
		}
	}
}

func TestExplorerFDSearchPreservesNativeBackslashes(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("backslash is a separator on Windows")
	}
	useBundledFDFixture(t)
	a := newApiTestApp(t)
	root := t.TempDir()
	for _, path := range []string{"docs\\work/notes.md", "docs/work/notes.md"} {
		p := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(path), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, query := range []string{"notes.md", "docswork/notes.md", "docs\\work/notes.md"} {
		got, err := a.SearchExplorerFiles(t.Context(), root, query)
		if err != nil {
			t.Fatal(err)
		}
		want := 1
		if query == "notes.md" {
			want = 2
		}
		if len(got.Entries) != want {
			t.Errorf("%q: got %+v, want %d distinct matches", query, got.Entries, want)
		}
		for _, entry := range got.Entries {
			body, err := os.ReadFile(filepath.Join(root, entry.Path))
			if err != nil || string(body) != entry.Path || entry.Dir {
				t.Errorf("%q: incorrect path %+v: %q, %v", query, entry, body, err)
			}
		}
		if query != "notes.md" && len(got.Entries) == 1 && got.Entries[0].Path != "docs\\work/notes.md" {
			t.Errorf("%q: incorrect native path %q", query, got.Entries[0].Path)
		}
	}
}

func TestWorkspaceShortQueryRanksLateExactMatch(t *testing.T) {
	q, _ := newWorkspaceSuggestQuery("ab", true)
	c := newWorkspaceSuggestCollector(q, explorerSearchMaxResults)
	for i := range 2000 {
		if !c.push(fmt.Sprintf("sub/xxa%04db.go", i), false) {
			t.Fatalf("search stopped after %d candidates, before best matches", i+1)
		}
	}
	c.push("ab", false)
	got := c.outcome("fd", false)
	if len(got.hits) != explorerSearchMaxResults || got.matched != 2001 || !got.truncated || got.hits[0].Path != "ab" {
		t.Fatalf("late exact match lost: matched=%d, top=%+v, truncated=%t", got.matched, got.hits[0], got.truncated)
	}
}

func TestExplorerFDShortQueryRanksAcrossResultLimit(t *testing.T) {
	useBundledFDFixture(t)
	a := newApiTestApp(t)
	root := t.TempDir()
	for i := range 1200 {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("xxa%04db.go", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "ab"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	result, err := a.SearchExplorerFiles(t.Context(), root, "ab")
	if err != nil || !result.Truncated || len(result.Entries) != explorerSearchMaxResults || result.Entries[0].Path != "ab" {
		t.Fatalf("real fd short query: count=%d truncated=%t err=%v", len(result.Entries), result.Truncated, err)
	}
	suggest, err := a.SearchWorkspacePaths(WorkspacePathSearchRequest{Workspace: root, Query: "@ab", Limit: 30})
	if err != nil || !suggest.Truncated || suggest.Total != 1201 || len(suggest.Entries) != 30 || suggest.Entries[0].Path != "ab" {
		t.Fatalf("real fd mention: %+v, %v", suggest, err)
	}
}

func BenchmarkWorkspaceShortQueryCollector100k(b *testing.B) {
	paths := make([]string, 100000)
	for i := range paths {
		paths[i] = fmt.Sprintf("src/xxa%06db.go", i)
	}
	q, _ := newWorkspaceSuggestQuery("ab", true)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		c := newWorkspaceSuggestCollector(q, explorerSearchMaxResults)
		for _, path := range paths {
			c.push(path, false)
		}
		c.push("ab", false)
		outcome := c.outcome("fd", false)
		if len(outcome.hits) != explorerSearchMaxResults || outcome.matched != len(paths)+1 || outcome.hits[0].Path != "ab" {
			b.Fatal("incomplete ranking")
		}
	}
}

func TestExplorerFDPrunesSharedExcludedDirectories(t *testing.T) {
	useBundledFDFixture(t)
	a := newApiTestApp(t)
	root := t.TempDir()
	write := func(path, body string) {
		t.Helper()
		abs := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const filename = "probe_needle.txt"
	allowed := map[string]bool{
		"src/" + filename:                    true,
		".hidden/" + filename:                true,
		"src/node_modules_notes/" + filename: true,
	}
	for path := range allowed {
		write(path, "")
	}
	write(".gitignore", "gitignored/\n*.generated\n!node_modules/\n")
	write("gitignored/"+filename, "")
	write("src/probe_needle.generated", "")
	write("src/.gitignore", "nestedignored/\n")
	write("src/nestedignored/"+filename, "")
	for _, dir := range append(grep.ExcludedDirs(), workspaceVCSMetadataDirs...) {
		write(dir+"/"+filename, "")
		write("src/"+dir+"/"+filename, "")
		write("other/"+strings.ToUpper(dir)+"/"+filename, "")
	}
	result, err := a.SearchExplorerFiles(t.Context(), root, "probe_needle")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range result.Entries {
		if !allowed[entry.Path] {
			t.Errorf("fd returned excluded or ignored path %q", entry.Path)
		}
		delete(allowed, entry.Path)
	}
	if len(allowed) != 0 {
		t.Fatalf("ordinary project files were incorrectly excluded: %v", allowed)
	}
}
