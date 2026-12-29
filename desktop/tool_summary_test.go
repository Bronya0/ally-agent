package desktop

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func compactToolView(a *desktop, msg map[string]any) *ui.Tester {
	return ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(style.Width(style.Fill), style.Padding(24)).Children(func() { a.toolCard(&conversation{ID: "summary"}, 0, msg) })
	}, 900, 500)
}
func TestMCPShowsToolIdentityStatusAndDuration(t *testing.T) {
	for _, state := range []string{"success", "error"} {
		msg := map[string]any{"name": "mcp__example", "toolCallId": "mcp", "status": state, "mcpServer": "example", "mcpTool": "lookup", "durationMs": 12, "error": "HIDDEN_ERROR", "result": map[string]any{"text": "HIDDEN_OUTPUT", "warnings": []any{"HIDDEN_WARNING"}}}
		tt := compactToolView(&desktop{}, msg)
		for _, s := range []string{"HIDDEN_OUTPUT", "HIDDEN_ERROR", "HIDDEN_WARNING"} {
			if tt.HasText(s) {
				t.Fatalf("MCP leaked result: %v", tt.Texts())
			}
		}
		if !tt.HasExactText("折叠图标 plugins") {
			t.Fatal("MCP lost its operation glyph")
		}
		if !tt.HasExactText("1s") {
			t.Fatal("MCP lost timing")
		}
		if !tt.HasText("example/lookup") {
			t.Fatal("MCP lost tool identity")
		}
		want := toolStatusLabel(state)
		header, ok := tt.AccessNamed("工具详情 mcp")
		if !ok || !strings.Contains(header.Description, want) {
			t.Fatalf("missing accessible state %q: %+v", want, header)
		}
		if _, visible := tt.Find(want); visible {
			t.Fatalf("unexpected status decoration for %q", state)
		}
	}
}

// 运行中的 ToolExec 卡片直接指向远端工具：等结果事件带来的元数据才知道调的是谁，
// 卡片就会先写 ToolExec 再变成 server/tool，同一个调用看着像换了两次。
func TestToolExecCardNamesItsTargetBeforeTheResult(t *testing.T) {
	const done = `{"name":"github.create_issue","arguments":{"title":"Bug","repo":"a/b"}}`
	for _, tc := range []struct {
		name   string
		args   string
		status string
		extra  map[string]any
		want   string
	}{
		{"arguments still arriving keep the neutral label", `{"name":"github.crea`, "running", nil, "MCP"},
		{"a complete envelope names the target", done, "running", nil, "github/create_issue"},
		{"the result keeps the same identity", done, "success", map[string]any{"mcpServer": "github", "mcpTool": "create_issue"}, "github/create_issue"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := map[string]any{"name": "ToolExec", "toolCallId": "exec", "status": tc.status, "args": tc.args, "streaming": tc.status == "running", "argsStreaming": tc.status == "running"}
			for key, value := range tc.extra {
				msg[key] = value
			}
			if tc.status == "success" {
				msg["result"] = map[string]any{"text": "HIDDEN_OUTPUT"}
			}
			text := strings.Join(compactToolView(&desktop{}, msg).Texts(), " ")
			if strings.Contains(text, "ToolExec") {
				t.Fatalf("card shows the envelope name: %s", text)
			}
			if !strings.Contains(text, tc.want) {
				t.Fatalf("card = %s, want %q", text, tc.want)
			}
			if strings.Contains(text, "HIDDEN_OUTPUT") {
				t.Fatalf("card leaked the remote output: %s", text)
			}
			if tc.status == "running" && tc.want != "MCP" {
				// The label already names the target, so the summary is what the
				// remote tool receives, not a second copy of the envelope.
				if !strings.Contains(text, `"title":"Bug"`) || strings.Contains(text, `"arguments"`) {
					t.Fatalf("summary is not the target arguments: %s", text)
				}
			}
		})
	}
}

func TestToolSearchShowsBatchQueriesWithoutSchemas(t *testing.T) {
	const args = `{"query":["tavily.tavily_search","zhihu.zhihu_search"]}`
	msg := map[string]any{
		"name": "ToolSearch", "status": "success", "toolCallId": "search", "args": args,
		"result": map[string]any{"text": "fixture MCP input schema"},
	}
	tt := compactToolView(&desktop{}, msg)
	text := strings.Join(tt.Texts(), " ")
	if !strings.Contains(text, "tavily.tavily_search") || !strings.Contains(text, "zhihu.zhihu_search") ||
		strings.Contains(text, "fixture MCP input schema") {
		t.Fatalf("unexpected search card content: %s", text)
	}
	if !retainMCPDisplaySummary(msg) || len(toolResult(msg)) != 0 || str(msg, "args") != args {
		t.Fatalf("display projection must keep query parameters and drop the schema: %#v", msg)
	}
}

func TestToolMetadataStaysOnHeader(t *testing.T) {
	for _, name := range []string{"screenshot", "image_generate", "image_edit"} {
		msg := map[string]any{"name": name, "toolCallId": "image", "status": "success", "result": map[string]any{"width": 800, "height": 600, "bytes": 2048}}
		tt := compactToolView(&desktop{}, msg)
		header, _ := tt.Find("工具详情 image")
		size, ok := tt.Find("800 × 600")
		if !ok || size.Y < header.Y || size.Y+size.H > header.Y+header.H {
			t.Fatalf("%s size outside header: %v header %v", name, size, header)
		}
		if !tt.HasText(fmtBytes(2048)) || tt.HasText("宽度:") || !tt.HasExactText("折叠图标 "+toolIconName(name)) {
			t.Fatalf("image metadata is not compact: %v", tt.Texts())
		}
	}
	for _, name := range []string{"fetch", "http_request", "web_fetch"} {
		msg := map[string]any{"name": name, "toolCallId": "web", "status": "success", "args": `{"url":"https://example.com"}`, "result": map[string]any{"durationMs": 37, "status": 200}}
		tt := compactToolView(&desktop{}, msg)
		timing, ok := tt.Find("1s")
		header, _ := tt.Find("工具详情 web")
		if !ok || timing.X > 400 || timing.Y < header.Y || timing.Y+timing.H > header.Y+header.H {
			t.Fatalf("%s timing hidden or pushed away: %v", name, timing)
		}
	}
}
func TestScreenshotEnumerationHasNoBodyAndNoMisleadingTruncation(t *testing.T) {
	msg := map[string]any{"name": "screenshot", "toolCallId": "list", "status": "success", "args": `{"action":"list"}`, "result": map[string]any{"windows": []any{map[string]any{"title": "HIDDEN_WINDOW"}}, "total": 3, "truncated": true}}
	tt := compactToolView(&desktop{}, msg)
	if tt.HasText("HIDDEN_WINDOW") || tt.HasText("已截断") || !tt.HasText("1 / 3 个窗口") {
		t.Fatalf("misleading screenshot list: %v", tt.Texts())
	}
}
func TestDeletedTaskNameAppearsInSummary(t *testing.T) {
	msg := map[string]any{"name": "scheduled_task", "toolCallId": "task", "status": "success", "args": `{"action":"delete","id":"task-id"}`, "result": map[string]any{"deleted": "task-id", "deletedName": "每日巡检"}}
	tt := compactToolView(&desktop{}, msg)
	if !tt.HasText("(每日巡检)") {
		t.Fatalf("missing task identity: %v", tt.Texts())
	}
}
func TestTransferSummary(t *testing.T) {
	args := map[string]any{"action": "download", "files": []any{map[string]any{"localPath": "dist/a", "remotePath": "/srv/a"}}}
	if got := toolArgSummary("remote_transfer", args); got != "1 file" {
		t.Fatalf("count: %q", got)
	}
	args["files"] = []any{map[string]any{"localPath": "a", "remotePath": "/a"}, map[string]any{"localPath": "b", "remotePath": "/b"}}
	if got := toolArgSummary("remote_transfer", args); got != "2 files" {
		t.Fatalf("count: %q", got)
	}
}

func TestStreamingCardWaitsForHeaderFields(t *testing.T) {
	for _, tc := range []struct{ name, args, premature, want string }{
		{"service", `{"action":"start","name":"api-par`, "api-", "Service"},
		{"remote_edit", `{"alias":"node-par`, "node-", "Editing"},
		{"fetch", `{"url":"https://example.org","method":"PO`, "https://", "Fetch"},
		{"fetch", `{"url":"https://example.org",`, "GET", "Fetch"},
		{"fetch", `{"method":"POST","url":"https://example.org",`, "GET", "POST https://example.org"},
		{"subagent", `{"action":"sen`, "Spawn", "Subagent"},
	} {
		msg := map[string]any{"name": tc.name, "toolCallId": "stream", "status": "pending", "args": tc.args, "argsStreaming": true}
		tt := compactToolView(&desktop{}, msg)
		if tt.HasText(tc.premature) || !tt.HasText(tc.want) {
			t.Errorf("%s showed premature header: %v", tc.name, tt.Texts())
		}
		tt.Close()
	}
	args := parseToolArgs(`{"path":"main.go","content":"package main\nfunc`)
	if str(args, "path") != "main.go" || str(args, "content") != "package main\nfunc" {
		t.Fatal("file preview lost its streaming content")
	}
	if got := toolExecTarget(parseToolArgs(`{"name":"github.create_issue","arguments":{`)); got != "github/create_issue" {
		t.Errorf("complete MCP identity delayed until arguments finish: %q", got)
	}
}
