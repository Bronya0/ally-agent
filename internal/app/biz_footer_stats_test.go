// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	openai "github.com/sashabaranov/go-openai"
)

// footerStatsTestApp: HOME/TMP and the git config already point at the throwaway
// root set up by TestMain, so the app only needs its own private data directory.
func footerStatsTestApp(t *testing.T) *App {
	t.Helper()
	return newIsolatedChatTestApp(t)
}

func TestFooterPrefixPreviewFreezeAndRefresh(t *testing.T) {
	app := footerStatsTestApp(t)
	const sid = "footer-prefix-cache"
	root := app.config.Workspace
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("old project rule"), 0600); err != nil {
		t.Fatal(err)
	}
	app.getContextBreakdown(sid, root)
	if app.sessionRequestPrefixes[sid] != nil {
		t.Fatal("footer preview froze the request prefix")
	}
	app.buildSessionPrefixMessages(sid, app.config, nil)
	app.sessionWorkspaceMap(sid, app.config)
	app.buildToolsForSession(sid, app.config)
	frozen := app.getContextBreakdown(sid, root)
	if frozen.ToolSchemas <= 0 || frozen.MCPCatalog != 0 {
		t.Fatalf("unexpected tool or catalog estimate for an empty session: %+v", frozen)
	}
	if prefix := app.sessionRequestPrefixes[sid]; prefix == nil || prefix.stats == nil {
		t.Fatal("frozen prefix estimate was not cached")
	}
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("a changed project rule with considerably more text than before"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := app.getContextBreakdown(sid, root); got.SystemPrompt != frozen.SystemPrompt {
		t.Fatal("frozen prompt changed after a disk edit")
	}
	if got := app.getContextBreakdown(sid, root); got.ToolSchemas != frozen.ToolSchemas {
		t.Fatal("frozen tool schema estimate changed without refreshing the session")
	}
	frozen.ToolSchemaParts[0].Tokens = -1
	if got := app.getContextBreakdown(sid, root); got.ToolSchemaParts[0].Tokens < 0 {
		t.Fatal("caller mutated the frozen schema parts cache")
	}
	_, parts, _ := app.sessionPrefixBreakdown(sid, app.config, nil)
	parts[0].Tokens = -1
	if _, again, _ := app.sessionPrefixBreakdown(sid, app.config, nil); again[0].Tokens < 0 {
		t.Fatal("caller mutated the prefix cache")
	}
	app.refreshSessionPromptPrefix(sid)
	if app.sessionRequestPrefixes[sid] != nil {
		t.Fatal("compaction retained old token estimates")
	}
	if got := app.getContextBreakdown(sid, root); got.SystemPrompt == frozen.SystemPrompt {
		t.Fatal("refreshed preview did not include the new project rule")
	}
	if err := app.ReleaseSession(sid); err != nil {
		t.Fatal(err)
	}
	if _, ok := app.historyCacheStates[sid]; ok {
		t.Fatal("release retained history cache state")
	}
}

func TestFooterReusesMatchingLiveRequestProjection(t *testing.T) {
	app := footerStatsTestApp(t)
	const sid = "live-footer-projection"
	app.buildSessionPrefixMessages(sid, app.config, nil)
	app.sessionWorkspaceMap(sid, app.config)
	app.buildToolsForSession(sid, app.config)
	prefix := app.sessionRequestPrefixes[sid]
	app.mu.Lock()
	app.liveBreakdown[sid] = ContextBreakdown{
		SystemPrompt: 9000, ToolSchemas: 2000, UserMessages: 1000,
		SystemPromptParts: []ContextBreakdownPart{{Label: "measured", Tokens: 9000}},
		hasRequestContext: true, toolMode: StandardMode,
	}
	app.mu.Unlock()
	got := app.getContextBreakdown(sid, app.config.Workspace, StandardMode)
	if got.SystemPrompt != 9000 || got.ToolSchemas != 2000 || got.UserMessages != 1000 || prefix.stats != nil {
		t.Fatalf("matching measured context was re-estimated: %+v", got)
	}
	got.SystemPromptParts[0].Tokens = -1
	if next := app.getContextBreakdown(sid, app.config.Workspace, StandardMode); next.SystemPromptParts[0].Tokens != 9000 {
		t.Fatal("footer caller mutated the live request projection")
	}
	if next := app.getContextBreakdown(sid, app.config.Workspace, ChatMode); next.ToolSchemas != 0 || prefix.chatStats == nil {
		t.Fatal("changed mode reused the old tool schema estimate")
	}
}

func TestFooterSavedHistoryCacheTracksRewriteAndAnchor(t *testing.T) {
	app := footerStatsTestApp(t)
	const sid = "footer-history-cache"
	old := []openai.ChatCompletionMessage{{Role: "user", Content: "old history"}}
	if err := writeCompressedHistoryPayload(app.historyDiskPaths(sid)[0], old); err != nil {
		t.Fatal(err)
	}
	first := app.getContextBreakdown(sid, app.config.Workspace)
	state := app.historyCacheStates[sid]
	if state == nil || state.breakdown == nil {
		t.Fatal("cold history estimate was not cached")
	}
	cached := state.breakdown
	app.getContextBreakdown(sid, app.config.Workspace)
	if state.breakdown != cached {
		t.Fatal("unchanged history was counted again")
	}
	app.recordContextAnchor(sid, old, &modelUsage{PromptTokens: 100, CompletionTokens: 20})
	if got := app.getContextBreakdown(sid, app.config.Workspace); got.Total != 120 {
		t.Fatalf("anchor was not reflected: %#v", got)
	}
	app.clearContextAnchor(sid)
	if got := app.getContextBreakdown(sid, app.config.Workspace); got.Total != first.Total {
		t.Fatal("cleared anchor remained cached")
	}
	next := []openai.ChatCompletionMessage{{Role: "user", Content: "a much longer rewritten conversation with a different token count"}}
	app.saveHistory(sid, next)
	app.mu.Lock()
	delete(app.liveBreakdown, sid)
	app.mu.Unlock()
	if got := app.getContextBreakdown(sid, app.config.Workspace); got.UserMessages == first.UserMessages {
		t.Fatal("rewritten history reused old estimates")
	}
	if err := app.ReleaseSession(sid); err != nil {
		t.Fatal(err)
	}
	if got := app.loadSessionHistoryCopy(sid); len(got) != 1 || got[0].Content != next[0].Content {
		t.Fatalf("release/reload lost saved history: %#v", got)
	}
}

func TestFooterGitInvalidationAndRepoDiscovery(t *testing.T) {
	t.Parallel()
	app := footerStatsTestApp(t)
	root := app.config.Workspace
	repo := filepath.Join(root, "child")
	if err := os.Mkdir(repo, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "init", "--initial-branch=main", repo)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	first := app.GetGitStatus(root)
	if !first.IsMultiRepo || len(first.Repos) != 1 {
		t.Fatalf("subrepository not found: %#v", first)
	}
	if err := os.WriteFile(filepath.Join(repo, "new.txt"), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := app.GetGitStatus(root); got.Added != 0 {
		t.Fatal("expected warm cache before invalidation")
	}
	app.invalidateGitStatus(repo)
	if got := app.GetGitStatus(root); got.Added != 1 {
		t.Fatalf("parent view was not invalidated: %#v", got)
	}
	if len(app.gitRepoDiscovery) != 1 {
		t.Fatal("repository discovery was not cached separately")
	}
}

func TestFooterGitCancelledBatchSkipsRemainingRepos(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	repos := make([]gitRepoCandidate, maxSubRepos)
	for i := range repos {
		repos[i] = gitRepoCandidate{name: "repo", path: root}
	}
	started := time.Now()
	if got := computeMultiRepoGitStatusWithContext(ctx, repos); got.IsRepo {
		t.Fatal("cancelled scan returned repository results")
	}
	if time.Since(started) > time.Second {
		t.Fatal("cancelled batch did not stop promptly")
	}
}

func TestFooterGitWaitHasDeadline(t *testing.T) {
	prev := gitStatusWaitBudget
	gitStatusWaitBudget = 200 * time.Millisecond
	t.Cleanup(func() { gitStatusWaitBudget = prev })
	app := footerStatsTestApp(t)
	root := workspaceMapCacheKey(app.config.Workspace)
	// An existing computation never completes; a later caller still has its own deadline.
	app.gitStatusInFlight[root] = make(chan struct{})
	started := time.Now()
	if got := app.GetGitStatus(root); got.IsRepo {
		t.Fatal("timed-out waiter returned a repository")
	}
	if elapsed := time.Since(started); elapsed < 150*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("waiter did not respect its budget: %s", elapsed)
	}
}

func TestFooterMCPCatalogCountsSentCopy(t *testing.T) {
	app := footerStatsTestApp(t)
	cfg := app.config
	const sid = "footer-mcp-catalog"
	m := NewMcpManager("", nil)
	app.mcpManager = m
	m.clients["demo"] = &McpClientHandle{ServerName: "demo", Status: "connected", ToolDefs: []McpDiscoveredTool{
		{ServerName: "demo", Name: "lookup", Description: "Find an item"},
	}}
	preview := app.getContextBreakdown(sid, cfg.Workspace)
	if preview.MCPCatalog == 0 || app.sessionRequestPrefixes[sid] != nil {
		t.Fatal("footer must estimate without freezing the MCP catalog")
	}
	tools := app.buildToolsForSession(sid, cfg)
	app.sessionMcpCatalog(withBuiltinToolAvailability(t.Context(), tools), sid, cfg, true)
	user := openai.ChatCompletionMessage{Role: "user", Content: "Find the item"}
	search := openai.ChatCompletionMessage{Role: "assistant", ToolCalls: []openai.ToolCall{{
		ID: "call_catalog", Type: openai.ToolTypeFunction,
		Function: openai.FunctionCall{Name: "ToolSearch", Arguments: `{"query":["demo.lookup"]}`},
	}}}
	result := openai.ChatCompletionMessage{Role: "tool", ToolCallID: "call_catalog", Content: `{"tools":[{"name":"demo.lookup","definition":{"inputSchema":{"type":"object"}}}]}`}
	if err := app.saveHistory(sid, []openai.ChatCompletionMessage{user, search, result}); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.clients["demo"].Config.DisabledTools = []string{"lookup"}
	m.catalogReady = false
	m.mu.Unlock()
	if got := app.getContextBreakdown(sid, cfg.Workspace); got.MCPCatalog != preview.MCPCatalog || got.ToolResults != messageTokens(result) || got.UserMessages != messageTokens(user) {
		t.Fatalf("catalog, queried schemas and real user messages must have separate costs: %+v", got)
	}
	if err := app.ReleaseSession(sid); err != nil {
		t.Fatal(err)
	}
	if got := app.getContextBreakdown(sid, cfg.Workspace); got.MCPCatalog != 0 || got.UserMessages != messageTokens(user) {
		t.Fatalf("released session kept a stale catalog or changed user's messages: %+v", got)
	}
}
