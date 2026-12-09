// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestPurposeGroupDisclosesCallsBeforeFilesAndOutput(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "purposes", Messages: []map[string]any{
		{"role": "tool_call", "name": "read", "toolCallId": "read", "status": "success", "args": `{"purpose":"查看主流程与配置入口","files":[{"path":"main.go"},{"path":"config.go"}]}`, "result": map[string]any{"files": []any{map[string]any{"path": "main.go", "startLine": 1, "endLine": 40}, map[string]any{"path": "config.go", "startLine": 1, "endLine": 30}}}},
		{"role": "tool_call", "name": "command", "toolCallId": "cmd", "status": "success", "args": `{"purpose":"运行工具调用回归测试","command":"go test ./internal/app"}`, "result": map[string]any{"exitCode": 0, "durationMs": 32}},
	}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24)).Children(func() { a.chatMessages(conv, 0) })
	}, 800, 600)
	if !tt.HasText("查看主流程与配置入口") || !tt.HasText("运行工具调用回归测试") {
		t.Fatal("collapsed group lost latest descriptions")
	}
	if err := tt.Click("工具分组 purposes-readgroup-0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, purpose := range []string{"查看主流程与配置入口", "运行工具调用回归测试"} {
		count := 0
		for _, text := range tt.Texts() {
			if text == purpose {
				count++
			}
		}
		if count != 2 {
			t.Fatalf("each call must have its header description and one expanded row: %v", tt.Texts())
		}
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
	if err := tt.Click("工具目的 cmd-purpose"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("go test ./internal/app") || tt.HasText("RESULT_OUTPUT") {
		t.Fatal("command disclosure lost command/output boundary")
	}
	if err := tt.Click("命令结果 cmd 已完成 go test ./internal/app"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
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
	if err := tt.Click("工具分组 purposes-readgroup-0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if conv.uiState().ToolOpen["read"] || conv.uiState().ToolOpen["cmd-purpose"] || conv.uiState().ToolOpen["cmd"] || len(conv.uiState().CommandDetails) != 0 {
		t.Fatal("group collapse retained child details")
	}
	if err := tt.Click("工具分组 purposes-readgroup-0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("main.go") || tt.HasText("go test ./internal/app") || tt.HasText("RESULT_OUTPUT") {
		t.Fatal("reopening group automatically expanded details")
	}
}

func TestGroupHeaderNamesTheCallsThatFit(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "widths"}
	long := strings.Repeat("宽", 100)
	short := []string{"Read A", "Read B", "Read C", "读配置", "查历史"}
	for _, purpose := range append([]string{long}, short...) {
		m := mixedReadTool(purpose, "main.go")
		m["purpose"] = purpose
		conv.Messages = append(conv.Messages, m)
	}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		a.chatMessages(conv, 0)
	}, 800, 400)
	t.Cleanup(tt.Close)
	checkWide := func() {
		t.Helper()
		texts := tt.Texts()
		at := -1
		for i := len(short) - 1; i >= 0; i-- {
			next := slices.Index(texts, short[i])
			if next <= at {
				t.Fatalf("folded header did not show all short purposes in newest-first order: %v", texts)
			}
			at = next
		}
		if tt.HasText(long) {
			t.Fatal("folded header included a purpose that cannot fit")
		}
	}
	checkWide()
	tt.Resize(220, 400)
	if !tt.HasText(short[len(short)-1]) || tt.HasText(short[0]) {
		t.Fatalf("folded header did not drop whole entries when narrowed: %v", tt.Texts())
	}
	tt.Resize(800, 400)
	checkWide()
}

func TestPurposeStreamingUsesChangedArguments(t *testing.T) {
	a := &desktop{}
	msg := groupCommand("live", "command", "running")
	msg["args"] = `{"purpose":"读取`
	conv := &conversation{ID: "stream", Messages: []map[string]any{msg}}
	conv.uiState().ToolOpen["stream-commandgroup-0"] = true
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

func TestGroupHeaderKeepsDescriptionWhileNextCallStreams(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "stable"}
	emit := func(event, id, name, args string, streaming ...bool) {
		value := event != "tool:result"
		if len(streaming) > 0 {
			value = streaming[0]
		}
		a.applyToolEvent(conv, event, map[string]any{"toolCallId": id, "name": name, "args": args, "argsStreaming": value})
	}
	emit("tool:start", "first", "read", `{"purpose":"`)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24)).Children(func() { a.chatMessages(conv, 0) })
	}, 800, 400)
	if tt.HasText(groupPurposeFallbacks[0]) {
		t.Fatal("first streamed call flashed a temporary fallback")
	}
	emit("tool:update", "first", "read", `{"purpose":"检查配置入口","files":`)
	tt.Frame()
	if tt.HasText("检查配置入口") {
		t.Fatal("streaming purpose leaked into the folded header")
	}
	emit("tool:update", "first", "read", `{"purpose":"检查配置入口","files":[]}`, false)
	tt.Frame()
	if !tt.HasText("检查配置入口") {
		t.Fatal("finalized purpose missing before execution completes")
	}
	emit("tool:result", "first", "read", `{"purpose":"检查配置入口","files":[]}`)
	tt.Frame()
	emit("tool:update", "second", "read", `{"purpose":"检查后续配置","files":`)
	tt.Frame()
	if !tt.HasText("检查配置入口") || tt.HasText("检查后续配置") {
		t.Fatal("partial arguments replaced the previous description")
	}
	emit("tool:start", "command", "command", `{"purpose":"`)
	tt.Frame()
	if tt.HasText(groupPurposeFallbacks[3]) || !tt.HasText("检查配置入口") {
		t.Fatal("streaming command flashed a fallback")
	}
	emit("tool:result", "command", "command", `{}`)
	tt.Frame()
	if !tt.HasText(groupPurposeFallbacks[3]) {
		t.Fatal("completed legacy call lost its fallback")
	}
	emit("tool:update", "second", "read", `{"purpose":"检查后续配置","files":[]}`, false)
	tt.Frame()
	texts := tt.Texts()
	command := slices.Index(texts, groupPurposeFallbacks[3])
	second := slices.Index(texts, "检查后续配置")
	first := slices.Index(texts, "检查配置入口")
	// 折叠行按最新调用在前（见 TestGroupHeaderNamesTheCallsThatFit）：命令是最后
	// 加入的，排在首位；second 的补全更新没有改动它的原始位置，仍在 first 前面。
	if first < 0 || second < 0 || command < 0 || !(command < second && second < first) {
		t.Fatalf("descriptions did not follow newest-call-first order: %v", texts)
	}
	emit("tool:start", "last", "read", `{"purpose":"读取最终配置`)
	tt.Frame()
	if !tt.HasText("检查配置入口") || tt.HasText("读取最终配置") {
		t.Fatal("streaming call evicted a ready description")
	}
	emit("tool:update", "last", "read", `{"purpose":"读取最终配置","files":[]}`, false)
	tt.Frame()
	if !tt.HasText("检查配置入口") || !tt.HasText("读取最终配置") {
		t.Fatalf("fourth call should still fit the folded row: %v", tt.Texts())
	}
	emit("tool:update", "fifth", "read", `{"purpose":"检查尾部配置","files":[]}`, false)
	tt.Frame()
	if !tt.HasText("检查配置入口") || !tt.HasText("检查尾部配置") {
		t.Fatalf("fifth call should still fit the folded row: %v", tt.Texts())
	}
}
