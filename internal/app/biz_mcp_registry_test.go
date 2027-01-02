// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"
	openai "github.com/sashabaranov/go-openai"
)

type mcpRegistryTransport struct {
	transport.Interface
	send func(context.Context, transport.JSONRPCRequest) (string, error)
}

func (tr mcpRegistryTransport) SendRequest(ctx context.Context, req transport.JSONRPCRequest) (*transport.JSONRPCResponse, error) {
	body, err := tr.send(ctx, req)
	if err != nil {
		return nil, err
	}
	return &transport.JSONRPCResponse{Result: json.RawMessage(body)}, nil
}

const mcpFixturePNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="

func TestMcpImageLimitsAndMime(t *testing.T) {
	result := &mcp.CallToolResult{Content: []mcp.Content{
		mcp.ImageContent{MIMEType: "image/jpeg", Data: mcpFixturePNG},
		mcp.ImageContent{MIMEType: "image/png", Data: "invalid!"},
	}}
	text, images := mcpToolOutput(result, "demo.lookup")
	if len(images) != 0 || strings.Contains(text, mcpFixturePNG) || strings.Contains(text, "invalid!") {
		t.Fatal("invalid or mismatched image forwarded")
	}
	for range maxToolImages + 1 {
		result.Content = append(result.Content, mcp.ImageContent{MIMEType: "image/png", Data: mcpFixturePNG})
	}
	text, images = mcpToolOutput(result, "demo.lookup")
	if len(images) != maxToolImages || strings.Contains(text, mcpFixturePNG) {
		t.Fatalf("forwarded %d images", len(images))
	}
}

func TestMcpRegistryPaginationSearchAndLiveSchema(t *testing.T) {
	m := NewMcpManager("", nil)
	app := &App{mcpManager: m}
	cfg := ConfigState{}
	var lists, calls int
	var arguments any
	c := client.NewClient(mcpRegistryTransport{send: func(_ context.Context, req transport.JSONRPCRequest) (string, error) {
		switch req.Method {
		case "tools/list":
			lists++
			if lists == 1 {
				return `{"nextCursor":"page-2","tools":[{"name":"compare","description":"  Compare\n values.  ","inputSchema":{"type":"object","allOf":[{"required":["value"]}],"properties":{"value":{"type":"integer"},"stage":{"type":"integer"}}}}]}`, nil
			}
			if lists == 2 {
				if params, ok := req.Params.(mcp.PaginatedParams); !ok || params.Cursor != "page-2" {
					return "", fmt.Errorf("missing page cursor: %v", req.Params)
				}
				return `{"tools":[{"name":"add","title":"Add a value","inputSchema":{"type":"object"}},{"name":"hidden","inputSchema":{"type":"object"}}]}`, nil
			}
			return `{"tools":[{"name":"compare","description":"Compare values.","inputSchema":{"type":"object","required":["value"],"properties":{"value":{"type":"string"}}}}]}`, nil
		case "tools/call":
			calls++
			raw, _ := json.Marshal(req.Params)
			arguments = string(raw)
			return `{"structuredContent":{"matched":true},"content":[{"type":"image","mimeType":"image/png","data":"` + mcpFixturePNG + `"},{"type":"image","mimeType":"image/png","data":"AAAA"}]}`, nil
		default:
			return "", fmt.Errorf("unexpected RPC %s", req.Method)
		}
	}}, client.WithSession())
	tools, err := listMcpTools(t.Context(), "demo", c)
	if err != nil || len(tools) != 3 {
		t.Fatalf("paginated discovery = %v, %v", tools, err)
	}
	token := &mcpConnToken{}
	m.clients["demo"] = &McpClientHandle{ServerName: "demo", Status: "connected", Client: c,
		token: token, ToolDefs: tools, Config: McpServerConfig{DisabledTools: []string{"hidden"}}}
	ctx := withBuiltinToolAvailability(t.Context(), app.buildToolsForConfig(cfg))
	execute := func(ctx context.Context, name, raw string) toolResult {
		return app.executeTool(ctx, cfg, "", name, []byte(raw))
	}
	lookup := execute(ctx, "ToolSearch", `{"query":["demo.compare","demo.add","demo.hidden","demo.Compare"]}`)
	raw := compactToolResultForModel("ToolSearch", lookup, "")
	if !lookup.OK || !strings.Contains(raw, `"allOf":[{"required":["value"]}]`) ||
		!strings.Contains(raw, `"title":"Add a value"`) || !strings.Contains(raw, "E_MCP_DISABLED") || !strings.Contains(raw, "E_MCP_NOT_FOUND") || lists != 2 || calls != 0 {
		t.Fatalf("batch lookup = %s (lists=%d calls=%d)", raw, lists, calls)
	}
	if result := execute(ctx, "ToolExec", `{"name":"demo.compare","arguments":{}}`); result.ErrorCode != "E_BAD_ARGS" || calls != 0 {
		t.Fatalf("root allOf not enforced: %+v", result)
	}
	result := execute(ctx, "ToolExec", `{"name":"demo.compare","arguments":{"value":9007199254740993,"stage":6}}`)
	if !result.OK ||
		!strings.Contains(compactToolResultForModel("ToolExec", result, ""), "matched") ||
		strings.Contains(compactToolResultForModel("ToolExec", result, ""), mcpFixturePNG) ||
		!strings.Contains(fmt.Sprint(arguments), `"arguments":{"stage":6,"value":9007199254740993}`) {
		t.Fatalf("direct execution = %+v, forwarded = %s", result, arguments)
	}
	msg := readImageInjectionMessage(collectReadImages("ToolExec", &result))
	encoded, err := json.Marshal(result.Data)
	if err != nil || strings.Contains(string(encoded), mcpFixturePNG) {
		t.Fatalf("unexpected tool JSON = %s, err = %v", encoded, err)
	}
	if msg == nil || len(msg.MultiContent) != 2 || msg.MultiContent[1].ImageURL == nil || msg.MultiContent[1].ImageURL.URL != "data:image/png;base64,"+mcpFixturePNG {
		t.Fatalf("MCP image injection = %+v", msg)
	}
	m.refreshServerTools("demo", token)
	if result := execute(ctx, "ToolExec", `{"name":"demo.compare","arguments":{"value":1}}`); result.ErrorCode != "E_BAD_ARGS" || calls != 1 {
		t.Fatalf("old schema accepted after refresh: %+v", result)
	}
	if result := execute(ctx, "ToolExec", `{"name":"demo.add","arguments":{}}`); result.ErrorCode != "E_MCP_NOT_FOUND" || calls != 1 {
		t.Fatalf("removed tool remained callable: %+v", result)
	}
	if result := execute(ctx, "ToolExec", `{"name":"demo.hidden","arguments":{}}`); result.ErrorCode != "E_MCP_DISABLED" {
		t.Fatalf("blacklisted tool error: %+v", result)
	}
	searchOnly := withBuiltinToolAvailability(ctx, []openai.Tool{rawFunctionTool("ToolSearch", "", nil)})
	if result := execute(searchOnly, "ToolSearch", `{"query":["demo.compare"]}`); result.ErrorCode != "E_MCP_PERMISSION" {
		t.Fatalf("restricted agent looked up a tool: %+v", result)
	}
	if result := execute(searchOnly, "ToolExec", `{"name":"demo.compare","arguments":{"value":"x"}}`); result.ErrorCode != "E_TOOL_DISABLED" {
		t.Fatalf("restricted agent executed a tool: %+v", result)
	}
}

func TestMcpRefreshMarksOnlyTerminatedTransportsFailed(t *testing.T) {
	for _, tc := range []struct {
		err        error
		replaced   bool
		wantStatus string
	}{
		{context.DeadlineExceeded, false, "connected"},
		{context.Canceled, false, "connected"},
		{fmt.Errorf("RPC: %s", transport.ErrTransportClosed), false, "connected"},
		{fmt.Errorf("list: %w", transport.ErrSessionTerminated), false, "failed"},
		{transport.ErrTransportClosed, false, "failed"},
		{transport.ErrSessionTerminated, true, "connected"},
	} {
		m := NewMcpManager("", nil)
		token := &mcpConnToken{}
		h := &McpClientHandle{ServerName: "demo", Status: "connected", token: token,
			ToolDefs: []McpDiscoveredTool{{ServerName: "demo", Name: "echo"}}}
		var calls int
		h.Client = client.NewClient(mcpRegistryTransport{send: func(_ context.Context, req transport.JSONRPCRequest) (string, error) {
			calls++
			if tc.replaced {
				// A reconnect completes while the old tools/list is in flight.
				m.clients["demo"] = &McpClientHandle{ServerName: "demo", Status: "connected", token: &mcpConnToken{}}
			}
			return "", tc.err
		}}, client.WithSession())
		m.clients["demo"] = h
		m.refreshServerTools("demo", token)
		current := m.clients["demo"]
		if calls != 1 || current.Status != tc.wantStatus || len(h.ToolDefs) != 1 || h.ToolDefs[0].Name != "echo" {
			t.Errorf("%v (replaced=%t): calls=%d status=%s tools=%v", tc.err, tc.replaced, calls, current.Status, h.ToolDefs)
		}
	}
}

func TestMcpExecParallelTargets(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	entered := make(chan string, 4)
	release := make(chan struct{})
	var calls atomic.Int32
	c := client.NewClient(mcpRegistryTransport{send: func(ctx context.Context, req transport.JSONRPCRequest) (string, error) {
		body, _ := json.Marshal(req.Params)
		calls.Add(1)
		entered <- string(body)
		select {
		case <-release:
			return `{"content":[{"type":"text","text":"ok"}]}`, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}}, client.WithSession())
	m := NewMcpManager("", nil)
	app := &App{mcpManager: m}
	// These raw pairs would collide if the server segment were concatenated unescaped.
	for server, tool := range map[string]string{"a.b": "c", "a": "b.c"} {
		m.clients[server] = &McpClientHandle{ServerName: server, Status: "connected", Client: c,
			ToolDefs: []McpDiscoveredTool{{ServerName: server, Name: tool, Schema: map[string]any{"type": "object"}}}}
	}
	cfg := ConfigState{ToolConcurrency: 4}
	ctx = withBuiltinToolAvailability(ctx, app.buildToolsForConfig(cfg))
	var batch []openai.ToolCall
	for _, args := range []string{
		`{"name":"a%2Eb.c","arguments":{"purpose":"business","stage":9},"purpose":"one"}`,
		`{"name":"a.b.c","arguments":{"purpose":"business","stage":9}}`,
		`{"name":"a%2Eb.c","arguments":{"stage":9,"purpose":"business"},"purpose":"two"}`,
		`{"name":"a%2Eb.c","arguments":{"stage":9,"purpose":"business"}}`,
	} {
		batch = append(batch, openai.ToolCall{Function: openai.FunctionCall{Name: "ToolExec", Arguments: args}})
	}
	var results [4]toolResult
	done := make(chan struct{})
	go func() {
		defer close(done)
		conflicts := detectToolBatchConflicts(cfg, batch)
		app.executeToolBatch(ctx, cfg, batch, conflicts, func(callCtx context.Context, _ int, call openai.ToolCall) toolResult {
			return app.executeTool(callCtx, cfg, "", call.Function.Name, []byte(call.Function.Arguments))
		}, func(i int, _ openai.ToolCall, result toolResult, _ int64) { results[i] = result })
	}()
	var started []string
	for range 4 {
		select {
		case name := <-entered:
			started = append(started, name)
		case <-ctx.Done():
			t.Fatal("both distinct targets did not start concurrently")
		}
	}
	close(release)
	<-done
	targets := strings.Join(started, "\n")
	if !strings.Contains(targets, `"name":"c"`) || !strings.Contains(targets, `"name":"b.c"`) ||
		calls.Load() != 4 || !results[0].OK || !results[1].OK || !results[2].OK || !results[3].OK {
		t.Fatalf("started = %v, results = %+v, calls = %d", started, results, calls.Load())
	}
}

func TestMcpCatalogPreservesRequestPrefix(t *testing.T) {
	a := newIsolatedChatTestApp(t)
	cfg, run := handoffTestRunner(t, a)
	m := NewMcpManager("", nil)
	m.initialLoading = false // The fixture already has its discovered tools.
	a.mcpManager = m
	m.clients["srv"] = &McpClientHandle{ServerName: "srv", Status: "connected", ToolDefs: []McpDiscoveredTool{
		{ServerName: "srv", Name: "lookup-fixture", Description: "Find an item </prompt-block>"},
	}}
	req := ChatRequest{SessionID: "catalog-prefix", Message: "first question"}
	const answer = "first answer"
	initial := run(a, cfg, req, handoffTestResult{answer, "stop"})
	if len(initial) != 2 || initial[0].Role != "system" || initial[1].Role != "user" || initial[1].Content != req.Message {
		t.Fatalf("expected system and one user turn; got %d messages", len(initial))
	}
	preload := initial[0].Content
	if !strings.Contains(preload, "srv.lookup-fixture") || !strings.Contains(m.toolCatalog(false), "srv.lookup-fixture") {
		t.Fatal("MCP catalog did not expose a complete registered tool ID in both modes")
	}
	if strings.Contains(preload, req.Message) || !strings.Contains(preload, "lookup-fixture") || !strings.Contains(preload, "&lt;/prompt-block&gt;") {
		t.Fatal("MCP catalog is not isolated in the automatic context or its external data was not escaped")
	}
	saved := a.loadSessionHistoryCopy(req.SessionID)
	if len(saved) != 3 || saved[0].Content != req.Message || saved[1].Content != answer || !isRunStatusNotice(saved[2]) {
		t.Fatal("saved history should contain only the exchange and its completion notice, not the automatic catalog")
	}
	m.mu.Lock()
	m.clients["srv"].Config.DisabledTools = []string{"lookup-fixture"}
	m.catalogReady = false
	m.mu.Unlock()
	req.Message = "second question"
	next := run(a, cfg, req, handoffTestResult{"second answer", "stop"})
	if len(next) != 4 || !reflect.DeepEqual(next[:2], initial) || next[2].Content != answer ||
		next[3].Content != req.Message+promptBlockGap+saved[2].Content {
		t.Fatal("a catalog change rewrote the existing prefix or inserted an unexpected message")
	}
	tools := a.buildToolsForSession(req.SessionID, cfg)
	ctx := withBuiltinToolAvailability(t.Context(), tools)
	if result := a.executeTool(ctx, cfg, "", "ToolExec", []byte(`{"name":"srv.lookup-fixture","arguments":{}}`)); result.ErrorCode != "E_MCP_DISABLED" {
		t.Fatalf("frozen catalog authorized disabled tool: %+v", result)
	}
	if !reflect.DeepEqual(tools, a.buildToolsForConfig(cfg)) {
		t.Fatal("registry changes altered the wire tools")
	}
	a.refreshSessionPromptPrefix(req.SessionID)
	req.Message = "question after compaction"
	compacted := run(a, cfg, req, handoffTestResult{"ok", "stop"})
	for _, message := range compacted {
		if strings.Contains(message.Content, "lookup-fixture") {
			t.Fatal("old MCP catalog survived the prefix refresh")
		}
	}
}

// ToolSearch resolves exact IDs and bare server_ids only; nothing matches on
// description or partial names, and a batch comes back in the caller's order.
func TestMcpToolSearchRequiresInjectedExecutor(t *testing.T) {
	a := &App{}
	cfg := ConfigState{DisabledTools: []string{"ToolExec"}}
	for _, tool := range a.buildToolsForConfig(cfg) {
		switch normalizeToolName(tool.Function.Name) {
		case mcpExecName, mcpSearchName:
			t.Fatalf("MCP tool %q was injected with ToolExec disabled", tool.Function.Name)
		}
	}
	result := a.executeTool(t.Context(), cfg, "session", "ToolSearch", []byte(`{"query":["example"]}`))
	if result.OK || result.ErrorCode != "E_MCP_PERMISSION" {
		t.Fatalf("stateless invocation bypassed the executor requirement: %+v", result)
	}
}

func TestMcpToolSearchResolvesExactIDsAndServers(t *testing.T) {
	m := NewMcpManager("", nil)
	app := &App{mcpManager: m}
	cfg := ConfigState{}
	defs := make([]McpDiscoveredTool, 0, 13)
	for i := 0; i < 12; i++ {
		name := fmt.Sprintf("issue%d", i)
		defs = append(defs, McpDiscoveredTool{ServerName: "demo", Name: name, FunctionName: "mcp__demo__" + name,
			Description: "Handle an issue record.", Schema: map[string]any{"type": "object"}})
	}
	defs = append(defs, McpDiscoveredTool{ServerName: "demo", Name: "compare", FunctionName: "mcp__demo__compare",
		Description: "Compare values.", Schema: map[string]any{"type": "object"}})
	m.clients["demo"] = &McpClientHandle{ServerName: "demo", Status: "connected", ToolDefs: defs}
	ctx := withBuiltinToolAvailability(t.Context(), app.buildToolsForConfig(cfg))

	search := func(raw string) []mcpSearchMatch {
		t.Helper()
		res := app.executeTool(ctx, cfg, "", "ToolSearch", []byte(raw))
		if !res.OK {
			t.Fatalf("search %s failed: %+v", raw, res)
		}
		payload, ok := res.Data.(mcpSearchResult)
		if !ok {
			t.Fatalf("search %s returned %T", raw, res.Data)
		}
		return payload.Tools
	}

	// Exact IDs come back in the caller's order, each carrying its definition.
	got := search(`{"query":["demo.issue3","demo.compare"]}`)
	if len(got) != 2 || got[0].Name != "demo.issue3" || got[1].Name != "demo.compare" {
		t.Fatalf("exact batch lost its order: %+v", got)
	}
	if got[1].Definition == nil {
		t.Fatalf("an exact hit must carry its definition: %+v", got[1])
	}

	// This small server fits entirely in the first bounded page.
	got = search(`{"query":["demo"]}`)
	if len(got) != len(defs) || got[0].Name != "demo.compare" {
		t.Fatalf("server_id returned %d of %d tools: %+v", len(got), len(defs), got)
	}

	// No fuzzy path: a description word is a miss, and a miss is a failed call —
	// the same verdict ToolExec gives an unusable id, not a successful result
	// carrying an error entry.
	if res := app.executeTool(ctx, cfg, "", "ToolSearch", []byte(`{"query":["issue"]}`)); res.OK || res.ErrorCode != "E_MCP_NOT_FOUND" || !strings.Contains(res.Error, "server_id") {
		t.Fatalf("a description word must not match: %+v", res)
	}

	// A disabled tool keeps its own code instead of degrading to a miss.
	m.clients["demo"].Config.DisabledTools = []string{"compare"}
	if res := app.executeTool(ctx, cfg, "", "ToolSearch", []byte(`{"query":["demo.compare"]}`)); res.OK || res.ErrorCode != "E_MCP_DISABLED" {
		t.Fatalf("a disabled tool must report E_MCP_DISABLED: %+v", res)
	}
}

// A union type such as ["string","null"] lives in the SDK's Types field, so an
// emptiness check that only accepts a string would delete the keyword and hand
// the model a typeless parameter.
func TestMcpToolJSONKeepsUnionTypes(t *testing.T) {
	var tool mcp.Tool
	if err := json.Unmarshal([]byte(`{"name":"lookup","inputSchema":{"type":["string","null"],"anyOf":[{"minLength":1}],"properties":{},"required":[]}}`), &tool); err != nil {
		t.Fatalf("decode tool: %v", err)
	}
	schema, definition := mcpToolJSON(tool)
	if !reflect.DeepEqual(schema["type"], []any{"string", "null"}) {
		t.Fatalf("union type lost from the schema: %#v", schema)
	}
	if _, ok := schema["properties"]; ok {
		t.Fatalf("an invented properties placeholder survived: %#v", schema)
	}
	if !reflect.DeepEqual(definition["inputSchema"], schema) {
		t.Fatalf("definition disagrees with the schema: %#v", definition)
	}
}
