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
	"io"
	"os"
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
		a.subagentTools(a.config),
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

func TestWorkspaceMentionIndexSearchAndReuse(t *testing.T) {
	useBundledFDFixture(t)
	a := newApiTestApp(t)
	root := t.TempDir()
	for _, name := range []string{"src/Needle.go", "vendor/needle.go", "node_modules/needle.go"} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	result, err := a.SearchWorkspacePaths(WorkspacePathSearchRequest{Workspace: root, Query: "@needle"})
	if err != nil || len(result.Entries) != 1 || result.Entries[0].Path != "src/Needle.go" {
		t.Fatalf("matches = %+v, %v", result, err)
	}
	if result.Source != "fd" {
		t.Fatalf("bundled scan returned %q", result.Source)
	}
	again, err := a.SearchWorkspacePaths(WorkspacePathSearchRequest{Workspace: root, Query: "@src"})
	if err != nil || again.IndexVersion != result.IndexVersion || len(again.Entries) == 0 || !again.Entries[0].Dir || again.Entries[0].Path != "src" {
		t.Fatalf("directory matches = %+v, %v", again, err)
	}
}
