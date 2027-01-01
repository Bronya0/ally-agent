// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestGitBashLocaleEnvironment(t *testing.T) {
	for _, tc := range []struct {
		env  []string
		want string
	}{
		{[]string{"PATH=x"}, "C.UTF-8"},
		{[]string{"LANG="}, "C.UTF-8"},
		{[]string{"LANG=zh_CN.GBK"}, "C.UTF-8"},
		{[]string{"LC_ALL=C", "LANG="}, "C.UTF-8"},
	} {
		got := gitBashLocaleEnvironment(tc.env)
		value, _ := environmentValue(got, "LC_ALL")
		if value != tc.want {
			t.Fatalf("env %v: LC_ALL=%q, want %q", tc.env, value, tc.want)
		}
	}
}

func TestProbeLoginShellPathUsesLoginShellAndAbsoluteEnv(t *testing.T) {
	var gotFile string
	var gotArgs []string
	var gotTimeout time.Duration
	got := probeLoginShellPath(loginShellPathProbeDeps{
		platform: "darwin",
		env:      []string{"SHELL=/bin/zsh"},
		execFileText: func(file string, args []string, timeout time.Duration) (string, error) {
			gotFile = file
			gotArgs = append([]string(nil), args...)
			gotTimeout = timeout
			return "HOME=/Users/test\nPATH=/opt/homebrew/bin:/usr/bin:/bin\nTERM=dumb\n", nil
		},
	})
	if got != "/opt/homebrew/bin:/usr/bin:/bin" {
		t.Fatalf("unexpected login-shell PATH %q", got)
	}
	if gotFile != "/bin/zsh" || !reflect.DeepEqual(gotArgs, []string{"-l", "-c", "/usr/bin/env"}) {
		t.Fatalf("unexpected probe invocation: file=%q args=%q", gotFile, gotArgs)
	}
	if gotTimeout != loginShellEnvTimeout {
		t.Fatalf("expected timeout %s, got %s", loginShellEnvTimeout, gotTimeout)
	}
}

func TestProbeLoginShellPathKeepsLastPathLineAndIgnoresFailures(t *testing.T) {
	deps := loginShellPathProbeDeps{
		platform: "darwin",
		env:      []string{"SHELL=/bin/zsh"},
		execFileText: func(string, []string, time.Duration) (string, error) {
			return "PATH=/from-profile-noise\nprofile banner\nPATH=/real/bin:/usr/bin\r\n", nil
		},
	}
	if got := probeLoginShellPath(deps); got != "/real/bin:/usr/bin" {
		t.Fatalf("expected last PATH line, got %q", got)
	}

	deps.execFileText = func(string, []string, time.Duration) (string, error) {
		return "", errors.New("shell failed")
	}
	if got := probeLoginShellPath(deps); got != "" {
		t.Fatalf("expected failed probe to return empty PATH, got %q", got)
	}

	deps.execFileText = func(string, []string, time.Duration) (string, error) {
		return "HOME=/Users/test\nTERM=dumb\n", nil
	}
	if got := probeLoginShellPath(deps); got != "" {
		t.Fatalf("expected missing PATH to return empty PATH, got %q", got)
	}
}

func TestProbeLoginShellPathFallsBackToAccountShellAndSkipsWindows(t *testing.T) {
	called := false
	deps := loginShellPathProbeDeps{
		platform: "darwin",
		env:      []string{"SHELL=   "},
		userShell: func() string {
			return "/bin/zsh"
		},
		execFileText: func(file string, args []string, timeout time.Duration) (string, error) {
			called = true
			if file != "/bin/zsh" || !reflect.DeepEqual(args, []string{"-l", "-c", "/usr/bin/env"}) || timeout != loginShellEnvTimeout {
				t.Fatalf("unexpected fallback invocation: %q %q %s", file, args, timeout)
			}
			return "PATH=/opt/homebrew/bin:/usr/bin\n", nil
		},
	}
	if got := probeLoginShellPath(deps); got != "/opt/homebrew/bin:/usr/bin" || !called {
		t.Fatalf("expected account-shell fallback, got path=%q called=%v", got, called)
	}

	called = false
	deps.platform = "windows"
	if got := probeLoginShellPath(deps); got != "" || called {
		t.Fatalf("Windows must skip login-shell probing: path=%q called=%v", got, called)
	}
}

func TestMergeLoginShellPathPreservesCurrentPriorityAndRelativeEntries(t *testing.T) {
	current := "/usr/bin:/bin"
	if got := mergeLoginShellPath(&current, "/opt/homebrew/bin:/usr/bin:/extra/bin"); got != "/usr/bin:/bin:/opt/homebrew/bin:/extra/bin" {
		t.Fatalf("unexpected merged PATH %q", got)
	}

	current = "/a::/b:/a:"
	if got := mergeLoginShellPath(&current, "/b:/a"); got != current {
		t.Fatalf("no-op merge changed PATH from %q to %q", current, got)
	}

	for _, test := range []struct {
		current string
		login   string
		want    string
	}{
		{current: ":/usr/bin", login: "/new", want: ":/usr/bin:/new"},
		{current: "/usr/bin:", login: "/new", want: "/usr/bin::/new"},
		{current: "", login: "/new", want: ":/new"},
		{current: "/a", login: ":/b::/a:../x:/c", want: "/a:/b:/c"},
	} {
		current := test.current
		if got := mergeLoginShellPath(&current, test.login); got != test.want {
			t.Errorf("merge(%q, %q) = %q, want %q", test.current, test.login, got, test.want)
		}
	}

	if got := mergeLoginShellPath(nil, "/a:/b:/a"); got != "/a:/b" {
		t.Fatalf("unexpected unset PATH merge %q", got)
	}
}

func TestEnrichLoginShellPathEnvironmentOnlyChangesPath(t *testing.T) {
	base := []string{
		"PATH=/usr/bin:/bin",
		"SHELL=/bin/zsh",
		"GOPATH=/login-only",
		"NVM_DIR=/login-only/.nvm",
	}
	got := enrichLoginShellPathEnvironment(
		base,
		"darwin",
		nil,
		func(string, []string, time.Duration) (string, error) {
			return "PATH=/opt/homebrew/bin:/usr/bin\nGOPATH=/other\n", nil
		},
	)
	if path, _ := environmentValue(got, "PATH"); path != "/usr/bin:/bin:/opt/homebrew/bin" {
		t.Fatalf("unexpected enriched PATH %q", path)
	}
	if value, _ := environmentValue(got, "GOPATH"); value != "/login-only" {
		t.Fatalf("login-shell GOPATH leaked into command env: %q", value)
	}
	if value, _ := environmentValue(got, "NVM_DIR"); value != "/login-only/.nvm" {
		t.Fatalf("existing NVM_DIR changed: %q", value)
	}
	if len(got) != len(base) {
		t.Fatalf("expected only PATH replacement, got %#v", got)
	}
}

func TestCommandToolPathPreservesEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name, platform, directory string
		first                     bool
		base, want                []string
	}{
		{"Windows Path", "windows", `C:\Ally\tools`, false,
			[]string{`Path=C:\Windows;C:\User\bin`, "OTHER=keep"},
			[]string{`Path=C:\Windows;C:\User\bin;C:\Ally\tools`, "OTHER=keep"}},
		{"POSIX PATH", "linux", "/opt/ally/tools", false,
			[]string{"PATH=/usr/bin:/bin", "OTHER=keep"},
			[]string{"PATH=/usr/bin:/bin:/opt/ally/tools", "OTHER=keep"}},
		{"Windows duplicate", "windows", `C:\Ally\tools`, false,
			[]string{`Path=C:\ALLY\TOOLS;C:\Windows`},
			[]string{`Path=C:\ALLY\TOOLS;C:\Windows`}},
		{"POSIX duplicate", "darwin", "/opt/ally/tools", false,
			[]string{"PATH=/opt/ally/tools:/usr/bin"},
			[]string{"PATH=/opt/ally/tools:/usr/bin"}},
		{"unset PATH", "linux", "/opt/ally/tools", false,
			[]string{"OTHER=keep"},
			[]string{"OTHER=keep", "PATH=/opt/ally/tools"}},
		{"empty PATH", "linux", "/opt/ally/tools", false,
			[]string{"PATH="}, []string{"PATH=:/opt/ally/tools"}},
		{"prefer bundled Windows", "windows", `C:\Program Files\Ally\tools`, true,
			[]string{`Path=C:\Windows;C:\PROGRAM FILES\ALLY\TOOLS;C:\User\bin`, "OTHER=keep"},
			[]string{`Path=C:\Program Files\Ally\tools;C:\Windows;C:\User\bin`, "OTHER=keep"}},
		{"prefer bundled POSIX", "darwin", "/opt/ally/tools", true,
			[]string{"PATH=:/usr/bin:/opt/ally/tools:/bin"},
			[]string{"PATH=/opt/ally/tools::/usr/bin:/bin"}},
		{"directory contains PATH separator", "darwin", "/opt/ally:tools", true,
			[]string{"PATH=/usr/bin:/bin"}, []string{"PATH=/usr/bin:/bin"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := cloneEnvironment(tc.base)
			got := addCommandToolPath(tc.base, tc.directory, tc.platform, tc.first)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("environment=%q, want %q", got, tc.want)
			}
			got[0] = "mutated"
			if !reflect.DeepEqual(tc.base, original) {
				t.Fatalf("original environment was mutated: %q", tc.base)
			}
		})
	}
}

func TestCommandRipgrepPrefersUsableBundle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell fixtures")
	}
	systemDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(systemDir, "rg"), []byte("#!/bin/sh\necho system\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, want string
		mode       os.FileMode
	}{
		{"bundled takes priority", "bundled", 0o755},
		{"missing bundle falls back", "system", 0},
		{"non-executable bundle falls back", "system", 0o644},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installDir := filepath.Join(t.TempDir(), "Ally App")
			if tc.mode != 0 {
				toolsDir := filepath.Join(installDir, "tools")
				if err := os.MkdirAll(toolsDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(toolsDir, "rg"), []byte("#!/bin/sh\necho bundled\n"), tc.mode); err != nil {
					t.Fatal(err)
				}
			}
			env := preferBundledSearchTools([]string{"PATH=" + systemDir}, filepath.Join(installDir, "Ally"))
			want := []string{systemDir}
			if tc.want == "bundled" {
				want = []string{filepath.Join(installDir, "tools"), systemDir}
			}
			if got := filepath.SplitList(strings.TrimPrefix(env[0], "PATH=")); !reflect.DeepEqual(got, want) {
				t.Fatalf("PATH = %v, want %v", got, want)
			}
		})
	}
}

func TestCommandFDOnlyBundleTakesPriority(t *testing.T) {
	root := t.TempDir()
	tools := filepath.Join(root, "tools")
	if err := os.Mkdir(tools, 0700); err != nil {
		t.Fatal(err)
	}
	name := "fd"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(tools, name), []byte("fixture"), 0755); err != nil {
		t.Fatal(err)
	}
	system := t.TempDir()
	env := preferBundledSearchTools([]string{"PATH=" + system}, filepath.Join(root, "Ally"))
	if !reflect.DeepEqual(filepath.SplitList(strings.TrimPrefix(env[0], "PATH=")), []string{tools, system}) {
		t.Fatalf("unexpected PATH %v", env)
	}
}
