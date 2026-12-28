// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"strings"
	"testing"

	openai "github.com/sashabaranov/go-openai"
)

func TestInteractiveSubagentSkillUsesFrozenParentList(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg := ConfigState{Workspace: a.config.Workspace}
	const id = "parent-skill-scope"
	enabled := SkillDefinition{Name: "old-skill", Source: "project", Description: "Original skill", embeddedContent: "original authorized skill body"}
	newer := SkillDefinition{Name: "new-skill", Source: "project", Description: "New skill", embeddedContent: "later skill body"}
	a.sessionContextForRequest(id, cfg, []SkillDefinition{enabled})
	setup := func(cfg ConfigState) context.Context {
		ctx := context.WithValue(t.Context(), delegateGroupKey{}, newDelegateGroup())
		ctx = withBuiltinToolAvailability(ctx, subagentTools(cfg, true))
		return a.withDelegateSkillScope(ctx, cfg, id)
	}
	ctx := setup(cfg)
	a.mu.Lock()
	delete(a.sessionRequestPrefixes, id)
	a.mu.Unlock()
	a.sessionContextForRequest(id, cfg, []SkillDefinition{newer})
	contains := func(messages []openai.ChatCompletionMessage, needle string) bool {
		for _, m := range messages {
			if strings.Contains(m.Content, needle) {
				return true
			}
		}
		return false
	}
	child := a.subagentPrefix(ctx, cfg, id, "child rules")
	if !contains(child, "old-skill") || contains(child, "new-skill") {
		t.Fatal("child silently changed skill catalog")
	}
	got := a.executeTool(ctx, cfg, id, "skill", []byte("{\"skill\":\"old-skill\"}"))
	if !got.OK || !strings.Contains(got.Data.(map[string]any)["content"].(string), "original authorized skill body") {
		t.Fatalf("frozen skill could not be loaded: %+v", got)
	}
	if got := a.executeTool(ctx, cfg, id, "skill", []byte("{\"skill\":\"new-skill\"}")); got.OK {
		t.Fatal("child loaded a skill outside its catalog")
	}
	for _, blocked := range []ConfigState{
		{Workspace: cfg.Workspace, DisabledTools: []string{"skill"}},
		{Workspace: cfg.Workspace, SubagentDisabledTools: []string{"skill"}},
	} {
		blockedCtx := setup(blocked)
		if !builtinToolDisabled(blockedCtx, blocked, "skill") || contains(a.subagentPrefix(blockedCtx, blocked, id, "child rules"), "new-skill") {
			t.Fatal("disabled child still had skill schema or preload")
		}
	}
}

func TestInteractiveSubagentAskAndSkillStayUnavailableToStandaloneWorkers(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg := ConfigState{Workspace: a.config.Workspace}
	tools := subagentTools(cfg, false)
	for _, name := range []string{"ask", "skill"} {
		if !builtinToolDisabled(withBuiltinToolAvailability(t.Context(), tools), cfg, name) {
			t.Fatalf("standalone worker unexpectedly receives %s", name)
		}
	}
	chatTools := subagentTools(cfg, true)
	for _, name := range []string{"ask", "skill"} {
		if !toolsContainBuiltin(chatTools, name) {
			t.Fatalf("interactive child missing %s", name)
		}
	}
}

func TestScheduledSkillListingMatchesLoader(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg := ConfigState{Workspace: t.TempDir()}
	const name = "scheduled-skill-fixture"
	writeSkillTestFile(t, cfg.Workspace, ".agents/skills/"+name+"/SKILL.md", "---\nname: "+name+"\ndescription: Scheduled fixture\n---\nfixture instructions")
	for _, enabled := range []bool{true, false} {
		if !enabled {
			cfg.DisabledContext = []string{"skills"}
		}
		tools := a.scheduledTaskTools(cfg)
		ctx := withBuiltinToolAvailability(t.Context(), tools)
		ctx = a.withDelegateSkillScope(ctx, cfg, "scheduled:test")
		prefix := a.subagentPrefix(ctx, cfg, "scheduled:test", subagentSystemPrompt(tools))
		listed := strings.Contains(prefix[1].Content, name)
		got := a.executeTool(ctx, cfg, "scheduled:test", "skill", []byte(`{"skill":"scheduled-skill-fixture"}`))
		if listed != enabled || got.OK != enabled {
			t.Fatalf("enabled=%t listed=%t loaded=%t err=%s", enabled, listed, got.OK, got.Error)
		}
		if enabled && !strings.Contains(got.Data.(map[string]any)["content"].(string), "fixture instructions") {
			t.Fatal("wrong skill body")
		}
	}
}
