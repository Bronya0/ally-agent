package desktop

import (
	"ally-dev/locales"
	"encoding/json"
	"fmt"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"reflect"
	"testing"
)

func TestMCPEditorRoundTripsRealExtensionWithoutInventingExtra(t *testing.T) {
	for _, raw := range []string{`{"command":"node"}`, `{"command":"node","extra":"custom","vendor":{"limit":5}}`} {
		var entry mcpServerEntry
		if err := json.Unmarshal([]byte(raw), &entry); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(entry)
		if err != nil || string(encoded) != raw {
			t.Fatalf("MCP editor changed extensions: %s, %v", encoded, err)
		}
	}
}

func TestMCPListAndEditorAcceptBOMWithoutChangingValues(t *testing.T) {
	raw := "\ufeff" + `{"mcpServers":{"demo":{"command":"node","env":{"X":"\ufeffkeep"},"vendor":null}}}`
	list := prepareMCPList(raw)
	if list.err != nil || len(list.names) != 1 || list.names[0] != "demo" {
		t.Fatalf("MCP list: %v, %v", list.names, list.err)
	}
	if string(list.doc.Servers["demo"].Extra["vendor"]) != "null" {
		t.Fatal("lost extension field")
	}
	a := &desktop{mcpText: raw}
	a.openMCPEditor("demo")
	env, err := parsePairs(a.mcpF.Env, "=")
	if !a.mcpF.EditorOpen.Peek() || a.mcpF.Command != "node" || err != nil || env["X"] != "\ufeffkeep" {
		t.Fatalf("MCP editor changed the server: %q, %v", env, err)
	}
}

func TestMCPEditorRejectsNullPairValuesOnly(t *testing.T) {
	for _, sep := range []string{"=", ":"} {
		if _, err := parsePairs(`{"X":null}`, sep); err == nil {
			t.Fatal("JSON null silently replaced a string")
		}
		for _, raw := range []string{`{"X":"","Y":"null"}`, "X" + sep + "\nY" + sep + "null"} {
			got, err := parsePairs(raw, sep)
			if err != nil || !reflect.DeepEqual(got, map[string]string{"X": "", "Y": "null"}) {
				t.Fatalf("changed %q: %q, %v", raw, got, err)
			}
		}
	}
}

func TestMCPURLValidRejectsAddressesTheTransportsCannotDial(t *testing.T) {
	for _, test := range []struct {
		url  string
		want bool
	}{
		{"https://mcp.example.com/sse", true},
		{"http://127.0.0.1:9121/mcp", true},
		{"  http://127.0.0.1:9121/mcp  ", true},
		{"", false},
		{"localhost:9121/mcp", false},
		{"ftp://mcp.example.com/sse", false},
		{"https://", false},
	} {
		if got := mcpURLValid(test.url); got != test.want {
			t.Errorf("mcpURLValid(%q) = %v, want %v", test.url, got, test.want)
		}
	}
}

func TestMCPTransportSelectionUpdatesDraft(t *testing.T) {
	a := &desktop{}
	a.openMCPEditor("")
	tt := ui.NewTester(func() { c := ui.Current(); c.SetTheme(a.theme()); a.mcpEditorDialog() }, 900, 900)
	control, ok := tt.AccessByRole(ui.RolePopUpButton, "传输方式")
	if !ok {
		t.Fatal("missing transport selector")
	}
	tt.ClickAt(ui.Point{X: control.Bounds.X + control.Bounds.W/2, Y: control.Bounds.Y + control.Bounds.H/2})
	if err := tt.Click("SSE"); err != nil {
		t.Fatal(err)
	}
	if a.mcpTransport() != mcpTransportSSE {
		t.Fatalf("transport = %q", a.mcpTransport())
	}
	if !tt.HasExactText("URL") || tt.HasExactText("命令") {
		t.Fatalf("changing transport did not replace the stdio fields: %v", tt.Texts())
	}

}

func TestMCPEditorPreservesArguments(t *testing.T) {
	for _, args := range [][]string{
		{"C:/Program Files/mcp/server.js"},
		{"--config", "a,b", "", " hello ", `C:\目录\a.js`, `quoted "argument"`},
	} {
		raw, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"srv": mcpServerEntry{Command: "node", Args: args}}})
		if err != nil {
			t.Fatal(err)
		}
		a := &desktop{mcpText: string(raw)}
		a.openMCPEditor("srv")
		got, err := parseMCPArgs(a.mcpF.Args)
		if err != nil || !reflect.DeepEqual(got, args) {
			t.Fatalf("arguments changed: %q -> %q, err=%v", args, got, err)
		}
	}
	for _, raw := range []string{`["unfinished"`, `[1]`, `[null]`, `null`, `"-y"`, "-y, @playwright/mcp", "-y @playwright/mcp"} {
		if _, err := parseMCPArgs(raw); err == nil {
			t.Fatalf("invalid JSON args accepted: %s", raw)
		}
	}
	for _, raw := range []string{"", "  ", "[]"} {
		got, err := parseMCPArgs(raw)
		if err != nil || len(got) != 0 {
			t.Fatalf("empty args = %q, %v", got, err)
		}
	}
}

func TestMCPEditorUsesTheConnectionTransport(t *testing.T) {
	for _, tc := range []struct {
		entry mcpServerEntry
		want  string
	}{
		{mcpServerEntry{Command: "node"}, "stdio"},
		{mcpServerEntry{URL: "https://example.invalid/mcp"}, "streamable-http"},
		{mcpServerEntry{Transport: "sse", URL: "https://example.invalid/sse"}, "sse"},
		{mcpServerEntry{Transport: "http", URL: "https://example.invalid/mcp"}, "streamable-http"},
		{mcpServerEntry{Transport: "rest", URL: "https://example.invalid/mcp"}, "streamable-http"},
	} {
		raw, _ := json.Marshal(map[string]any{"mcpServers": map[string]mcpServerEntry{"srv": tc.entry}})
		a := &desktop{mcpText: string(raw)}
		a.openMCPEditor("srv")
		if a.mcpF.Transport != tc.want || a.mcpF.URL != tc.entry.URL {
			t.Fatalf("wrong editor transport/url: %+v", a.mcpF)
		}
	}
}

func TestMCPNativeAndJSONToolsOpenChecklist(t *testing.T) {
	native := []map[string]any{{"name": "read_file", "description": "Read a file"}, {"name": "write_file", "description": "Write a file"}}
	for _, tools := range []any{native, []any{native[0], native[1]}} {
		a := &desktop{mcpText: `{"mcpServers":{"server":{"command":"test"}}}`, mcpServers: []map[string]any{{"name": "server", "status": "connected", "toolCount": 2, "tools": tools}}}
		a.mcpF.ToolOpen = map[string]bool{}
		tt := ui.NewTester(func() {
			c := ui.Current()
			c.SetTheme(a.theme())
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.mcpServerList() })
		}, 800, 350)
		if err := tt.Click("工具 2/2"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		for _, name := range []string{"read_file", "write_file"} {
			if _, ok := tt.Find(name); !ok {
				t.Fatalf("missing tool checkbox: %s", name)
			}
		}
	}
}

func TestMCPCheckboxWritesNewValueAndSurvivesRebuild(t *testing.T) {
	a := &desktop{}
	doc := &mcpConfigDoc{Servers: map[string]mcpServerEntry{"server": {DisabledTools: []string{"read_file", "unknown"}}}}
	status := map[string]any{"tools": []map[string]any{{"name": "read_file"}, {"name": "write_file"}}}
	tt := ui.NewTester(func() {
		a.mcpToolChecklist("server", doc.Servers["server"], func() *mcpConfigDoc { return doc }, status)
	}, 700, 300)
	for _, step := range []struct {
		name string
		want []string
	}{
		{"read_file", []string{"unknown"}},
		{"read_file", []string{"read_file", "unknown"}},
		{"write_file", []string{"read_file", "unknown", "write_file"}},
	} {
		if err := tt.Click(step.name); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Frame()
		got := doc.Servers["server"].DisabledTools
		if len(got) != len(step.want) {
			t.Fatalf("disabled tools %v want %v", got, step.want)
		}
		for i := range got {
			if got[i] != step.want[i] {
				t.Fatalf("disabled tools %v want %v", got, step.want)
			}
		}
	}
}

func TestMCPOverviewTracksServerStatusUpdates(t *testing.T) {
	a := &desktop{}
	a.applyMCPStatus(map[string]any{"servers": []map[string]any{
		{"status": "connected", "enabledToolCount": 2, "toolCount": 5},
		{"status": "failed", "enabledToolCount": 1, "toolCount": 1},
		{"status": "disabled"},
	}})
	if want := fmt.Sprintf(locales.Text("%d 个工具"), 3); a.mcpPoolLabel() != want {
		t.Fatalf("pool label = %q, want %q", a.mcpPoolLabel(), want)
	}
	a.applyMCPStatus(map[string]any{"servers": []map[string]any{
		{"status": "connected", "enabledToolCount": 1, "toolCount": 1},
	}})
	if want := fmt.Sprintf(locales.Text("%d 个工具"), 1); a.mcpPoolLabel() != want {
		t.Fatalf("pool label = %q, want %q", a.mcpPoolLabel(), want)
	}
}

func TestMCPSearchFiltersMountedList(t *testing.T) {
	a := &desktop{ready: true, prefs: defaultPrefs(), page: "mcp", mcpText: `{"mcpServers":{"atlas":{"command":"atlas"},"compass":{"url":"https://example.invalid/mcp"}}}`}
	tt := ui.NewTester(a.view, 960, 620)
	t.Cleanup(tt.Close)
	if err := tt.Click("搜索 MCP"); err != nil {
		t.Fatal(err)
	}
	tt.Type("com")
	tt.Type("pass")
	if a.mcpF.Search.Peek() != "compass" || !tt.HasExactText("compass") || tt.HasExactText("atlas") {
		t.Fatalf("search lost focus or did not apply its filter: %v", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(0, ui.KeyBackspace)
	if !tt.HasExactText("atlas") || !tt.HasExactText("compass") {
		t.Fatal("clearing search did not restore the server list")
	}
	a.mcpF.Search.Set("Streamable HTTP")
	tt.Frame()
	if !tt.HasExactText("compass") || tt.HasExactText("atlas") {
		t.Fatal("search did not match the inferred HTTP transport")
	}
	a.mcpF.Search.Set("atlas")
	tt.Frame()
	if !tt.HasExactText("atlas") || tt.HasExactText("compass") || !tt.Focused("搜索 MCP") {
		t.Fatal("external search update did not filter the mounted list or stole focus")
	}
}

func TestMCPStatusUpdateDoesNotReplaceOpenEditor(t *testing.T) {
	a := &desktop{ready: true, page: "mcp", prefs: defaultPrefs(), mcpText: `{"mcpServers":{"fixture":{"command":"example"}}}`}
	tt := ui.NewTester(a.view, 1000, 750)
	t.Cleanup(tt.Close)
	clickModelControl(t, tt, "添加")
	clickModelRole(t, tt, ui.RoleTextField, "服务名称")
	tt.Type("unfinished")
	a.applyMCPStatus(map[string]any{"servers": []map[string]any{{"name": "fixture", "status": "connected"}}})
	tt.Frame()
	field, ok := tt.AccessByRole(ui.RoleTextField, locales.Text("服务名称"))
	if !ok || !field.Focused || field.Value != "unfinished" || a.mcpF.Name != "unfinished" {
		t.Fatal("a server status update interrupted the open editor")
	}
}
