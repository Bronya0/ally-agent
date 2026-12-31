// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestPurposeGroupDisclosesCallsBeforeFilesAndOutput(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "purposes", Messages: []map[string]any{
		{"role": "tool_call", "name": "read", "toolCallId": "read", "status": "success", "args": `{"purpose":"查看主流程与配置入口","files":[{"path":"main.go"},{"path":"config.go"}]}`, "result": map[string]any{"durationMs": 2000, "files": []any{map[string]any{"path": "main.go", "startLine": 1, "endLine": 40}, map[string]any{"path": "config.go", "startLine": 1, "endLine": 30}}}},
		{"role": "tool_call", "name": "command", "toolCallId": "cmd", "status": "success", "args": `{"purpose":"运行工具调用回归测试","command":"go test ./internal/app"}`, "result": map[string]any{"exitCode": 0, "durationMs": 32}},
	}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24)).Children(func() { a.chatMessages(conv, 0) })
	}, 800, 600)
	if !tt.HasText("查看主流程与配置入口") || !tt.HasText("运行工具调用回归测试") {
		t.Fatalf("collapsed group lost descriptions that fit: %v", tt.Texts())
	}
	if !tt.HasExactText("1s") || !tt.HasExactText("2s") {
		t.Fatalf("expanded calls lost elapsed times: %v", tt.Texts())
	}
	if tt.HasText("main.go") || tt.HasText("config.go") || tt.HasText("go test ./internal/app") {
		t.Fatalf("call details leaked: %v", tt.Texts())
	}
	if err := tt.Click("工具目的 read"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("main.go (40 lines)") || !tt.HasText("config.go (30 lines)") {
		t.Fatalf("batch details missing: %v", tt.Texts())
	}
	if err := tt.Click("命令结果 cmd"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("go test ./internal/app") || tt.HasText("RESULT_OUTPUT") {
		t.Fatal("command disclosure lost command/output boundary")
	}
	detail := conv.uiState().CommandDetails["cmd"]
	if detail == nil {
		t.Fatal("command click did not use existing result loader")
	}
	// The test has no live host; simulate its successful asynchronous reply.
	detail.Error = ""
	if !publishCommandDetail(conv, conv.ID, "cmd", detail, "RESULT_OUTPUT", nil) {
		t.Fatal("could not publish demand-loaded output")
	}
	tt.Frame()
	if !tt.HasText("RESULT_OUTPUT") {
		t.Fatalf("command output did not expand: %v", tt.Texts())
	}
	if err := tt.Click("工具分组 purposes-explore-0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if conv.uiState().ToolOpen["read"] || conv.uiState().ToolOpen["cmd"] || len(conv.uiState().CommandDetails) != 0 {
		t.Fatal("closure retained child details")
	}
	if tt.HasText("main.go") || tt.HasText("go test ./internal/app") || tt.HasText("RESULT_OUTPUT") {
		t.Fatal("reopening group automatically expanded details")
	}
}

func TestPurposeStreamingUsesChangedArguments(t *testing.T) {
	a := &desktop{}
	msg := groupCommand("live", "command", "running")
	msg["args"] = `{"purpose":"读取`
	conv := &conversation{ID: "stream", Messages: []map[string]any{msg}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24)).Children(func() { a.chatMessages(conv, 0) })
	}, 600, 300)
	a.applyToolEvent(conv, "tool:update", map[string]any{"toolCallId": "live", "name": "command", "args": `{"purpose":"读取项目配置","command":"cat config.go"}`})
	tt.Frame()
	if !tt.HasText("读取项目配置") || tt.HasText("cat config.go") {
		t.Fatalf("stream purpose stale or detail auto-expanded: %s", strings.Join(tt.Texts(), ","))
	}
}

func TestCommandHeaderWhileBothCallsStream(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "parallel"}
	emit := func(event, id, args string) {
		a.applyToolEvent(conv, event, map[string]any{"toolCallId": id, "name": "command", "args": args, "streaming": true, "argsStreaming": true})
	}
	emit("tool:start", "first", `{"purpose":"检查\"`)
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		a.chatMessages(conv, 800)
	}, 800, 400)
	t.Cleanup(tt.Close)
	if _, ok := tt.Find("命令结果 first"); !ok || tt.HasText("检查") {
		t.Fatalf("pending single command missing or leaked partial text: %v", tt.Texts())
	}
	emit("tool:start", "second", `{"purpose":"验证`)
	tt.Frame()
	const group = "工具分组 parallel-explore-0"
	if _, ok := tt.Find(group); !ok || tt.HasText("检查") || tt.HasText("验证") {
		t.Fatalf("pending group missing or leaked partial text: %v", tt.Texts())
	}
	if _, ok := tt.Find("命令结果 first"); !ok {
		t.Fatal("first pending row missing")
	}
	if _, ok := tt.Find("命令结果 second"); !ok {
		t.Fatal("second pending row missing")
	}
	emit("tool:update", "first", `{"purpose":"检查\"配置\"","command":"ec`)
	tt.Frame()
	if !tt.HasText(`检查"配置"`) || tt.HasText("验证") {
		t.Fatalf("first complete purpose missing while command streams: %v", tt.Texts())
	}
	before, ok := tt.Find(`检查"配置"`)
	if !ok || before.W <= 0 || before.H <= 0 {
		t.Fatalf("first preview missing: %v", before)
	}
	emit("tool:update", "second", `{"purpose":"验证结果"`)
	tt.Frame()
	if !tt.HasText(`检查"配置"`) || !tt.HasText("验证结果") {
		t.Fatalf("complete purposes should not wait for the batch: %v", tt.Texts())
	}
	after, ok := tt.Find(`检查"配置"`)
	latest, latestOK := tt.Find("验证结果")
	texts := strings.Join(tt.Texts(), "\n")
	if !ok || after.W <= 0 || after.H <= 0 || !latestOK || strings.Index(texts, "验证结果") <= strings.Index(texts, `检查"配置"`) {
		t.Fatalf("latest branch should follow the earlier call: %v, %v", latest, after)
	}
}

func TestExploreKeepsEachPurposeAndShineWhileOtherCallsStream(t *testing.T) {
	a, conv := &desktop{}, &conversation{ID: "stable"}
	emit := func(id, name, args string) {
		a.applyToolEvent(conv, "tool:update", map[string]any{"toolCallId": id, "name": name, "args": args, "argsStreaming": true})
	}
	emit("read", "read", `{"purpose":"检查配置入口","files":`)
	tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.chatMessages(conv, 800) }, 800, 400)
	defer tt.Close()
	emit("cmd", "command", `{"command":"SECRET","purpose":"检查后续`)
	tt.Frame()
	if !tt.HasText("Explore") || !tt.HasText("检查配置入口") || tt.HasText("SECRET") || tt.HasText("检查后续") {
		t.Fatalf("streaming changed the first row: %v", tt.Texts())
	}
	emit("cmd", "command", `{"command":"SECRET","purpose":"检查后续配置"}`)
	emit("search", "command", `{"purpose":"搜索入口","command":"rg PRIVATE_PATTERN"`)
	tt.Frame()
	if !tt.HasText("检查后续配置") || !tt.HasText("搜索入口") || tt.HasText("SECRET") {
		t.Fatalf("complete purposes missing: %v", tt.Texts())
	}
	for i := 0; i < 3; i++ {
		if conv.uiState().toolShines[i].Start.IsZero() {
			t.Fatalf("row %d has no independent shine", i)
		}
	}
	a.applyToolEvent(conv, "tool:result", map[string]any{"toolCallId": "cmd", "name": "command", "result": map[string]any{"exitCode": 0}})
	tt.Frame()
	for _, i := range []int{0, 2} {
		if shine := conv.uiState().toolShines[i]; shine.Start.IsZero() || !shine.Until.IsZero() {
			t.Fatalf("peer completion stopped row %d", i)
		}
	}
}

func TestSinglePurposeHeaderKeepsMetadataVisible(t *testing.T) {
	a := &desktop{}
	message := groupCommand("single", "command", "success")
	message["args"] = fmt.Sprintf(`{"purpose":%q,"command":"echo ok"}`, strings.Repeat("Check source ", 60))
	message["result"] = map[string]any{"exitCode": 7, "durationMs": 2000}
	conv := &conversation{ID: "long-purpose", Messages: []map[string]any{message}}
	tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.chatMessages(conv, 600) }, 600, 350)
	defer tt.Close()
	header, ok := tt.Find("命令结果 single")
	if !ok || header.W <= 0 || header.H <= 0 {
		t.Fatal("missing command header")
	}
	for _, text := range []string{"exit 7", "2s"} {
		box, ok := tt.Find(text)
		if !ok || box.W <= 0 || box.H <= 0 || box.X+box.W > header.X+header.W {
			t.Errorf("%q outside header: box=%+v header=%+v", text, box, header)
		}
	}
}

func TestToolStreamingHeaderFields(t *testing.T) {
	a, conv := &desktop{}, &conversation{ID: "fields"}
	emit := func(name, args string) {
		a.applyToolEvent(conv, "tool:update", map[string]any{"toolCallId": name, "name": name, "args": args, "argsStreaming": true})
	}
	emit("edit", `{"path":"desktop/too`)
	emit("screenshot", `{"action":"lis`)
	tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.chatMessages(conv, 800) }, 800, 400)
	t.Cleanup(tt.Close)
	if tt.HasText("desktop/too") || !tt.HasExactText("Screenshot") {
		t.Fatalf("premature field: %v", tt.Texts())
	}
	emit("edit", `{"path":"desktop/tool_cards.go","purpose":"修`)
	emit("screenshot", `{"action":"list",`)
	tt.Frame()
	if !tt.HasText("desktop/tool_cards.go") || !tt.HasExactText("Screenshot List") {
		t.Fatalf("missing complete field: %v", tt.Texts())
	}
}
