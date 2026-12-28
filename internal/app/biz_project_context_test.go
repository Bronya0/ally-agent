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
	"strings"
	"testing"
	"unicode/utf8"

	openai "github.com/sashabaranov/go-openai"
)

func TestReadAgentsMdBudget(t *testing.T) {
	oversizedLine := strings.Repeat("x", maxAgentsMdPromptBytes*2)
	for _, tc := range []struct {
		name, input, prefix string
		truncated           bool
	}{
		{"empty", "", "", false},
		{"exact limit", strings.Repeat("a", maxAgentsMdPromptBytes), strings.Repeat("a", maxAgentsMdPromptBytes), false},
		// 3000 whole lines end well past minAgentsMdPromptKeep, so the cut lands on the
		// last complete line instead of the byte cap.
		{"complete lines", strings.Repeat("line\n", 3000) + oversizedLine, strings.Repeat("line\n", 3000), true},
		{"oversized unicode line", strings.Repeat("中", maxAgentsMdPromptBytes/3+1), strings.Repeat("中", maxAgentsMdPromptBytes/3), true},
		// A newline at the very start must not collapse the head to one byte: below
		// minAgentsMdPromptKeep the whole window is kept.
		{"leading newline then one huge line", "\n" + oversizedLine, "\n" + strings.Repeat("x", maxAgentsMdPromptBytes-1), true},
		{"heading then one huge line", "# Notes\n\n" + oversizedLine, "# Notes\n\n" + strings.Repeat("x", maxAgentsMdPromptBytes-len("# Notes\n\n")), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "AGENTS.md")
			if err := os.WriteFile(path, []byte(tc.input), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := readAgentsMd(path)
			if err != nil {
				t.Fatal(err)
			}
			want := tc.prefix
			if tc.truncated {
				want = strings.TrimRight(want, "\r\n") + "\n\n" + agentsMdTruncatedNotice(path)
			}
			if got != want || !utf8.ValidString(got) {
				t.Fatalf("unexpected content: got %d bytes, want %d; valid UTF-8=%v", len(got), len(want), utf8.ValidString(got))
			}
		})
	}
}

// 每个作用域各自受单文件上限保护：用户级、根级与子目录都超限时各自截断，各带一条提示。
func TestLoadAgentsMdTruncatesEachScopeIndependently(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, file := range []struct{ root, path, label string }{
		{home, ".agents/AGENTS.md", "user rules"},
		{root, "CLAUDE.md", "root fallback rules"},
		{root, "frontend/AGENTS.md", "frontend rules"},
	} {
		writeTestFile(t, file.root, file.path, file.label+"\n"+strings.Repeat("x", maxAgentsMdPromptBytes)+"OMITTED_TAIL")
	}
	got := loadAgentsMd(root)
	for _, label := range []string{"user rules", "root fallback rules", "frontend rules"} {
		mustContain(t, got, label)
	}
	mustNotContain(t, got, "OMITTED_TAIL")
	if count := strings.Count(got, fmt.Sprintf("This file exceeds %d KiB", maxAgentsMdPromptBytes/1024)); count != 3 {
		t.Fatalf("expected one truncation notice per file, got %d", count)
	}
}

func TestBuildWorkspaceMapContextListsOnlyVisibleDirectories(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, dir := range []string{"frontend/src", "frontend/vacant", "frontend/generated", "frontend/scratch-dir", "root-ignored", "node_modules/pkg", ".hidden-dir"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, root, ".gitignore", "/root-ignored/\n")
	writeTestFile(t, root, "frontend/.gitignore", "/generated/\n")
	writeTestFile(t, root, "frontend/.ignore", "/scratch-dir/\n")
	before := buildWorkspaceMapContext(root)
	for _, dir := range []string{"frontend/", "src/", "vacant/"} {
		mustContain(t, before, dir)
	}
	for _, dir := range []string{"generated/", "scratch-dir/", "root-ignored/", "node_modules/", ".hidden-dir/"} {
		mustNotContain(t, before, dir)
	}

	writeTestFile(t, root, "go.mod", "module example\n")
	writeTestFile(t, root, "frontend/package.json", "{}\n")
	writeTestFile(t, root, "frontend/src/App.vue", "<template />\n")
	writeTestFile(t, root, ".env", "SECRET=1\n")
	if after := buildWorkspaceMapContext(root); after != before {
		t.Fatalf("adding files changed the directory map\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestWorkspaceDirectoryTreeRespectsGitInfoExclude(t *testing.T) {
	t.Run("repository root", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, ".git/info/exclude", "/local-notes/\n/visible-tree/\n")
		writeTestFile(t, root, ".gitignore", "!/visible-tree/\n")
		writeTestFile(t, root, "local-notes/note.txt", "excluded")
		writeTestFile(t, root, "visible-tree/main.go", "visible")
		tree := buildWorkspaceMapContext(root)
		mustNotContain(t, tree, "local-notes/")
		mustContain(t, tree, "visible-tree/")
	})
	t.Run("subdirectory of linked worktree", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, "checkout/.git", "gitdir: ../repo.git/worktrees/checkout\n")
		writeTestFile(t, root, "repo.git/worktrees/checkout/commondir", "../..\n")
		writeTestFile(t, root, "repo.git/info/exclude", "/project/local-notes/\n")
		writeTestFile(t, root, "checkout/project/local-notes/note.txt", "excluded")
		writeTestFile(t, root, "checkout/project/visible-tree/main.go", "visible")
		tree := buildWorkspaceMapContext(filepath.Join(root, "checkout", "project"))
		mustNotContain(t, tree, "local-notes/")
		mustContain(t, tree, "visible-tree/")
	})
}

func TestRootGitignoreMatcherSupportsRecursiveNegatedAndAnchoredRules(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, ".gitignore", "**/cache/\n*.log\n!important.log\n/only-root.txt\n")

	cases := []struct {
		path    string
		isDir   bool
		ignored bool
	}{
		{"cache", true, true},
		{"nested/cache", true, true},
		{"nested/cache/file.txt", false, true},
		{"build.log", false, true},
		{"nested/build.log", false, true},
		{"important.log", false, false},
		{"nested/important.log", false, false},
		{"only-root.txt", false, true},
		{"nested/only-root.txt", false, false},
	}
	for _, tc := range cases {
		ignore := newWorkspaceIgnoreStack(root)
		parts := strings.Split(tc.path, "/")
		got := false
		for i := range parts {
			rel := strings.Join(parts[:i+1], "/")
			dir := i < len(parts)-1 || tc.isDir
			if ignore.ignored(rel, dir) {
				got = true
				break
			}
			if dir {
				ignore.enter(rel)
			}
		}
		if got != tc.ignored {
			t.Fatalf("ignore(%q, isDir=%v) = %v, want %v", tc.path, tc.isDir, got, tc.ignored)
		}
	}
}

func TestWorkspaceMapCacheInvalidation(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeTestFile(t, root, "original-dir/main.go", "package main\n")

	app := newIsolatedToolTestApp(t)
	cfg := ConfigState{Workspace: root}
	first := app.workspaceMapContext(cfg)
	mustContain(t, first, "original-dir/")

	writeTestFile(t, root, "new-dir/file.txt", "hello\n")
	cached := app.workspaceMapContext(cfg)
	if cached != first {
		t.Fatal("warm directory map changed before invalidation")
	}

	app.invalidateWorkspaceMapCache(cfg)
	refreshed := app.workspaceMapContext(cfg)
	mustContain(t, refreshed, "new-dir/")
}

func TestSessionWorkspaceMapFreezesEmptyTree(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeTestFile(t, root, "go.mod", "module example\n")

	app := newIsolatedToolTestApp(t)
	cfg := ConfigState{Workspace: root}
	first := app.sessionWorkspaceMap("s-freeze", cfg)
	if first != "" {
		t.Fatalf("a workspace containing only files has no directory tree, got %q", first)
	}

	writeTestFile(t, root, "new-dir/file.txt", "hello\n")
	app.invalidateWorkspaceMapCache(cfg)
	if second := app.sessionWorkspaceMap("s-freeze", cfg); second != first {
		t.Fatalf("a directory was injected into a previously empty snapshot: %q", second)
	}

	mustContain(t, app.sessionWorkspaceMap("s-other", cfg), "new-dir/")

	app.releaseSession("s-freeze", false)
	mustContain(t, app.sessionWorkspaceMap("s-freeze", cfg), "new-dir/")
}

func TestBuildMessagesKeepsWorkspaceMapAtUserPriorityAndOutOfHistory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := t.TempDir()
	writeTestFile(t, root, "source-dir/not-loaded.go", "package source\n")

	app := newIsolatedTestApp(t)
	cfg := ConfigState{Workspace: root}
	messages := app.buildMessages(ChatRequest{SessionID: "s1", Message: "hello"}, cfg, nil)

	found := false
	for _, msg := range messages {
		mustNotContain(t, msg.Content, "not-loaded.go")
		if strings.Contains(msg.Content, "source-dir/") {
			if !isRequestContextMessage(msg) {
				t.Fatal("workspace map is not tagged as automatic user-role context")
			}
			found = true
		}
	}
	if !found {
		t.Fatal("request is missing the workspace map")
	}

	app.saveHistory("s1", messages)
	for _, msg := range app.histories["s1"] {
		if strings.Contains(msg.Content, "source-dir/") {
			t.Fatalf("workspace map leaked into saved history: %#v", msg)
		}
	}
}

func TestSaveHistoryPreservesCompactToolActivityForLaterTurns(t *testing.T) {
	t.Parallel()
	app := newIsolatedTestApp(t)
	messages := []openai.ChatCompletionMessage{
		{Role: openai.ChatMessageRoleSystem, Content: "system prompt"},
		{Role: openai.ChatMessageRoleUser, Content: "项目里ally出现了几次"},
		{
			Role:    openai.ChatMessageRoleAssistant,
			Content: "Let me search the codebase.",
			ToolCalls: []openai.ToolCall{{
				ID:   "call_1",
				Type: openai.ToolTypeFunction,
				Function: openai.FunctionCall{
					Name:      "grep",
					Arguments: `{"pattern":"ally","includeIgnored":true}`,
				},
			}},
		},
		{
			Role:       openai.ChatMessageRoleTool,
			ToolCallID: "call_1",
			Content:    `{"ok":false,"error":"json: unknown field \"includeIgnored\""}`,
		},
		{
			Role:    openai.ChatMessageRoleAssistant,
			Content: "Let me retry with supported arguments.",
			ToolCalls: []openai.ToolCall{{
				ID:   "call_2",
				Type: openai.ToolTypeFunction,
				Function: openai.FunctionCall{
					Name:      "grep",
					Arguments: `{"pattern":"ally"}`,
				},
			}},
		},
		{
			Role:       openai.ChatMessageRoleTool,
			ToolCallID: "call_2",
			Content:    `{"ok":true,"data":{"matches":[],"count":46,"files":13,"truncated":false}}`,
		},
		{Role: openai.ChatMessageRoleAssistant, Content: "找到 46 处匹配。"},
	}

	app.saveHistory("s1", messages)

	foundToolCall := false
	foundToolResult := false
	for _, msg := range app.histories["s1"] {
		if len(msg.ToolCalls) > 0 && msg.ToolCalls[0].Function.Name == "grep" {
			foundToolCall = true
		}
		if msg.Role == openai.ChatMessageRoleTool && strings.Contains(msg.Content, `"count":46`) {
			foundToolResult = true
		}
	}
	if !foundToolCall {
		t.Fatalf("saved history should preserve raw assistant tool calls: %#v", app.histories["s1"])
	}
	if !foundToolResult {
		t.Fatalf("saved history should preserve raw tool results: %#v", app.histories["s1"])
	}

	next := app.buildMessages(ChatRequest{SessionID: "s1", Message: "为啥你grep了好几次"}, ConfigState{}, nil)
	combined := joinMessageContents(next)
	mustContain(t, combined, "grep")
	mustContain(t, combined, "unknown field")
	mustContain(t, combined, `"count":46`)
}

func joinMessageContents(messages []openai.ChatCompletionMessage) string {
	parts := make([]string, 0, len(messages))
	for _, msg := range messages {
		parts = append(parts, msg.Content)
		for _, call := range msg.ToolCalls {
			parts = append(parts, call.Function.Name)
			parts = append(parts, call.Function.Arguments)
		}
	}
	return strings.Join(parts, "\n")
}

func writeTestFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mustContain(t *testing.T, text, needle string) {
	t.Helper()
	if !strings.Contains(text, needle) {
		t.Fatalf("expected text to contain %q\n%s", needle, text)
	}
}

func mustNotContain(t *testing.T, text, needle string) {
	t.Helper()
	if strings.Contains(text, needle) {
		t.Fatalf("expected text not to contain %q\n%s", needle, text)
	}
}

// TestLoadCodeGraphStaysWithinBudget pins the code-graph prompt budget: the whole
// file used to be injected (the cap was effectively 96 KiB), which let a big
// graph crowd out the task itself. The trim keeps the head — the feature→file
// table the graph is read for — and must land on a line boundary.
func TestLoadCodeGraphStaysWithinBudget(t *testing.T) {
	root := t.TempDir()
	lines := []string{"# Code Graph: probe"}
	for i := 0; i < 400; i++ {
		lines = append(lines, fmt.Sprintf("| feature %03d | `internal/app/file_%03d.go` | %s |", i, i, strings.Repeat("填充", 40)))
	}
	writeTestFile(t, root, "CODEGRAPH.md", strings.Join(lines, "\n")+"\n")

	got := loadCodeGraph(root)
	if !strings.Contains(got, "feature 000") {
		t.Fatal("the head of the graph must survive the trim")
	}
	if !strings.Contains(got, "was truncated for prompt size") {
		t.Fatal("a trimmed graph must say so")
	}
	body := got[:strings.Index(got, "\n\n<!-- ")]
	if len(body) > maxCodeGraphPromptBytes {
		t.Fatalf("injected graph = %d bytes, want <= %d", len(body), maxCodeGraphPromptBytes)
	}
	if !strings.HasSuffix(strings.TrimSpace(body), "|") {
		t.Fatalf("the trim must land on a line boundary, got tail %.40q", body[len(body)-40:])
	}
	if !utf8.ValidString(got) {
		t.Fatal("the trimmed graph must stay valid UTF-8")
	}
}
