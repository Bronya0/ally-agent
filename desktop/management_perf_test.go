package desktop

import (
	"fmt"
	"strings"
	"testing"

	backend "ally-dev/internal/app"
	"github.com/egoist/mygo/ui"
)

func BenchmarkSettingsToolSearchWithLargeMCPInventory(b *testing.B) {
	a := &desktop{}
	for i := 0; i < 40; i++ {
		a.toolInventory = append(a.toolInventory, backend.ToolDefinitionSummary{Name: fmt.Sprintf("builtin-%d", i), Description: "builtin description", Source: "built-in"})
	}
	for i := 0; i < 2000; i++ {
		a.toolInventory = append(a.toolInventory, backend.ToolDefinitionSummary{Name: fmt.Sprintf("remote-%d", i), Description: strings.Repeat("MCP schema text. ", 32), Source: "mcp", Server: "fixture"})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		inventory := a.settingsToolInventory(true)
		tools := builtinToolListsFor(inventory, "builtin")
		if len(tools) != 40 {
			b.Fatal(len(tools))
		}
	}
}

func benchmarkMCPFixture() (mcpListData, map[string]map[string]any) {
	data := mcpListData{doc: &mcpConfigDoc{Servers: map[string]mcpServerEntry{}}}
	statuses := make(map[string]map[string]any)
	for i := 0; i < 10; i++ {
		name := fmt.Sprintf("server-%d", i)
		data.names = append(data.names, name)
		data.doc.Servers[name] = mcpServerEntry{Command: "exec"}
		tools := make([]any, 500)
		for j := range tools {
			tools[j] = map[string]any{"name": fmt.Sprintf("tool_%d_%d", i, j)}
		}
		statuses[name] = map[string]any{"tools": tools}
	}
	return data, statuses
}

func BenchmarkMCPSearchCatalogKeystroke(b *testing.B) {
	data, statuses := benchmarkMCPFixture()
	// Populate the index once, as with the first search character.
	for _, name := range data.names {
		data.matches(name, statuses[name], "t")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		matches := 0
		for _, name := range data.names {
			if data.matches(name, statuses[name], "tool_5_499") {
				matches++
			}
		}
		if matches != 1 {
			b.Fatal(matches)
		}
	}
}

func TestSettingsToolInventoryExcludesMCPBeforeAddingChildTool(t *testing.T) {
	a := &desktop{toolInventory: []backend.ToolDefinitionSummary{
		{Name: "read", Source: "built-in", AvailabilityReason: "blocked"},
		{Name: "read_file", Source: "mcp", Server: "server"},
		{Name: "list_files", Source: "mcp", Server: "server"},
	}}
	child := a.settingsToolInventory(true)
	if len(child) != 2 || child[0].Name != "read" || child[0].AvailabilityReason != "blocked" || child[1].Name != "list_files" || child[1].Source != "built-in" {
		t.Fatalf("unexpected child inventory %v", child)
	}
	root := a.settingsToolInventory(false)
	if len(root) != 1 || root[0].Name != "read" || len(a.toolInventory) != 3 {
		t.Fatalf("unexpected main inventory or source mutated: %v / %v", root, a.toolInventory)
	}
	a.toolInventory = append(a.toolInventory, backend.ToolDefinitionSummary{Name: "list_files", Source: "built-in", AvailabilityReason: "native"})
	child = a.settingsToolInventory(true)
	if len(child) != 2 || child[1].AvailabilityReason != "native" {
		t.Fatal("native list_files replaced by synthetic tool")
	}
}

func TestMCPSearchCacheInvalidatesOnSameSizeStatusUpdate(t *testing.T) {
	a := &desktop{ready: true, prefs: defaultPrefs(), page: "mcp", mcpText: `{"mcpServers":{"atlas":{"command":"atlas"},"compass":{"command":"compass"}}}`}
	a.setMCPServers([]map[string]any{
		{"name": "atlas", "tools": []any{map[string]any{"name": "find_records"}}},
		{"name": "compass", "tools": []any{map[string]any{"name": "other_tool"}}},
	})
	tt := ui.NewTester(a.view, 960, 620)
	t.Cleanup(tt.Close)
	if err := tt.Click("搜索 MCP"); err != nil {
		t.Fatal(err)
	}
	tt.Type("find_rec")
	if !tt.HasExactText("atlas") || tt.HasExactText("compass") {
		t.Fatalf("tool name search failed: %v", tt.Texts())
	}
	a.applyMCPStatus(map[string]any{"servers": []map[string]any{
		{"name": "atlas", "tools": []any{map[string]any{"name": "other_tool"}}},
		{"name": "compass", "tools": []any{map[string]any{"name": "find_records"}}},
	}})
	tt.Frame()
	if tt.HasExactText("atlas") || !tt.HasExactText("compass") || !tt.Focused("搜索 MCP") {
		t.Fatalf("cache stale or input lost focus after same-size status change: %v", tt.Texts())
	}
	tt.Type("ords")
	if a.mcpF.Search.Peek() != "find_records" || !tt.HasExactText("compass") {
		t.Fatalf("continued typing failed: %q", a.mcpF.Search.Peek())
	}
}

// The search index belongs to the parsed config snapshot, not merely server
// names or status revisions. An edit that changes only a command must rebuild
// search text without remounting the search input.
func TestMCPSearchCacheRefreshesConfigEdit(t *testing.T) {
	a := &desktop{ready: true, prefs: defaultPrefs(), page: "mcp", mcpText: `{"mcpServers":{"atlas":{"command":"old-lookup"},"compass":{"command":"new-lookup"}}}`}
	tt := ui.NewTester(a.view, 960, 620)
	t.Cleanup(tt.Close)
	if err := tt.Click("搜索 MCP"); err != nil {
		t.Fatal(err)
	}
	tt.Type("old-look")
	if !tt.HasExactText("atlas") || tt.HasExactText("compass") {
		t.Fatalf("initial command search did not match atlas: %v", tt.Texts())
	}
	// Keep the server count, names, and status revision unchanged, exactly as
	// an editor-only configuration replacement can do before status updates.
	a.mcpText = `{"mcpServers":{"atlas":{"command":"new-lookup"},"compass":{"command":"old-lookup"}}}`
	a.touchUI("mcp-content")
	tt.Frame()
	if tt.HasExactText("atlas") || !tt.HasExactText("compass") || !tt.Focused("搜索 MCP") {
		t.Fatalf("command search used old config or lost focus: %v", tt.Texts())
	}
	tt.Type("up")
	if a.mcpF.Search.Peek() != "old-lookup" || !tt.HasExactText("compass") {
		t.Fatalf("continued typing failed after config edit: %q", a.mcpF.Search.Peek())
	}
}
