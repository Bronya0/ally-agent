// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
)

func TestSessionCapabilityOverrides(t *testing.T) {
	redirectAppStateDir(t)
	a := newIsolatedToolTestApp(t)
	for _, name := range []string{"initial", "later"} {
		writeSkillTestFile(t, a.config.Workspace, ".agents/skills/"+name+"/SKILL.md", "---\nname: "+name+"\ndescription: fixture\n---\nbody")
	}
	a.config.DisabledSkills = []string{"later"}
	m := NewMcpManager("", nil)
	a.mcpManager = m
	calls := 0
	c := client.NewClient(mcpRegistryTransport{send: func(_ context.Context, req transport.JSONRPCRequest) (string, error) {
		calls++
		return `{"content":[{"type":"text","text":"ok"}]}`, nil
	}}, client.WithSession())
	h := &McpClientHandle{ServerName: "demo", Status: "connected", Client: c, Config: McpServerConfig{DisabledTools: []string{"hidden"}}}
	for _, name := range []string{"shown", "hidden"} {
		h.ToolDefs = append(h.ToolDefs, McpDiscoveredTool{ServerName: "demo", Name: name, Schema: map[string]any{"type": "object"}})
	}
	m.clients["demo"] = h
	check := func(id, allowed, denied, skill, blocked string) {
		t.Helper()
		cfg := a.contextSettingsForSession(id, a.config, true)
		a.buildSessionPrefixMessages(id, cfg, a.listCachedSkillsForConfig(cfg))
		if _, err := a.handleSkillToolCall(cfg, id, skill, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := a.handleSkillToolCall(cfg, id, blocked, ""); err == nil {
			t.Fatalf("%s loaded %s", id, blocked)
		}
		_, ctx := a.toolsForRunMode(t.Context(), id, cfg, StandardMode)
		catalog := a.sessionMcpCatalog(ctx, id, cfg, true).content
		if !strings.Contains(catalog, allowed) || strings.Contains(catalog, denied) {
			t.Fatalf("%s catalog %q", id, catalog)
		}
		res := a.executeTool(ctx, cfg, id, "ToolSearch", []byte(`{"query":["demo","demo.`+denied+`"]}`))
		data, ok := res.Data.(mcpSearchResult)
		if !ok || len(data.Tools) != 2 || data.Tools[0].Name != "demo."+allowed || data.Tools[1].ErrorCode != "E_MCP_DISABLED" {
			t.Fatalf("search %+v", res)
		}
		before := calls
		exec := func(name string) toolResult {
			return a.executeTool(ctx, cfg, id, "ToolExec", []byte(`{"name":"demo.`+name+`","arguments":{}}`))
		}
		if got := exec(denied); got.ErrorCode != "E_MCP_DISABLED" || calls != before {
			t.Fatalf("denied %+v", got)
		}
		if got := exec(allowed); !got.OK || calls != before+1 {
			t.Fatalf("allowed %+v", got)
		}
	}
	check("one", "shown", "hidden", "initial", "later")
	if err := a.SetSessionToolOverrides("one", map[string]bool{
		SkillOverrideKey("LATER"): true, SkillOverrideKey("initial"): false,
		McpOverrideKey("demo", "hidden"): true, McpOverrideKey("demo", "shown"): false,
	}); err != nil {
		t.Fatal(err)
	}
	check("one", "hidden", "shown", "later", "initial")
	check("two", "shown", "hidden", "initial", "later")
	h.Status = "disabled"
	cfg := a.contextSettingsForSession("one", a.config, false)
	if _, err := m.callTool(t.Context(), "demo", "hidden", nil, cfg.sessionOverrides); toolErrorCode(err) != "E_MCP_DISABLED" {
		t.Fatalf("session override bypassed server state: %v", err)
	}
	h.Status = "connected"
	if err := a.SetSessionToolOverrides("one", nil); err != nil {
		t.Fatal(err)
	}
	check("one", "shown", "hidden", "initial", "later")
}
