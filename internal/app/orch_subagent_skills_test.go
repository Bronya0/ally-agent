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
		ctx = withBuiltinToolAvailability(ctx, chatDelegateTools(cfg))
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
	tools := a.subagentTools(cfg)
	for _, name := range []string{"ask", "skill"} {
		if !builtinToolDisabled(withBuiltinToolAvailability(t.Context(), tools), cfg, name) {
			t.Fatalf("standalone worker unexpectedly receives %s", name)
		}
	}
	chatTools := chatDelegateTools(cfg)
	for _, tool := range chatTools {
		if tool.Function != nil && tool.Function.Name == "ask" {
			if !strings.Contains(tool.Function.Description, "Ask the parent agent") {
				t.Fatal("child got parent popup semantics")
			}
			return
		}
	}
	t.Fatal("interactive child missing ask")
}
