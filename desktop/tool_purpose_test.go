// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"ally-dev/locales"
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
	if tt.HasExactText("1s") || tt.HasExactText("2s") {
		t.Fatalf("collapsed header should not show elapsed times: %v", tt.Texts())
	}
	if err := tt.Click("工具分组 purposes-readgroup-0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("查看主流程与配置入口") || !tt.HasExactText("运行工具调用回归测试") {
		t.Fatalf("expanding should show both call descriptions: %v", tt.Texts())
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

func TestGroupHeaderShowsMorePurposesWhenThereIsRoom(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "group-width"}
	purposes := []string{"读取入口", "查找配置", "检查输出", "分析日志", "核对参数"}
	for _, purpose := range purposes {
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
		previous := -1
		for _, purpose := range purposes {
			at := slices.Index(texts, purpose)
			rect, ok := tt.Find(purpose)
			if !ok || rect.W <= 0 || rect.H <= 0 || at <= previous {
				t.Fatalf("wide header did not show all five previews in call order: %v", texts)
			}
			previous = at
		}
	}
	checkWide()
	tt.Resize(240, 400)
	first, _ := tt.Find(purposes[0])
	last, _ := tt.Find(purposes[len(purposes)-1])
	header, _ := tt.Find("读取分组 group-width-readgroup-0")
	if last.W <= 0 || last.X >= header.X+header.W || first.W > 0 && first.X < header.X+header.W {
		t.Fatalf("narrow header should keep the latest preview and hide only overflow: %v", tt.Texts())
	}
	tt.Resize(800, 400)
	checkWide()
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
	const group = "命令分组 parallel-commandgroup-0"
	if _, ok := tt.Find(group); !ok || tt.HasText("检查") || tt.HasText("验证") {
		t.Fatalf("pending group missing or leaked partial text: %v", tt.Texts())
	}
	if err := tt.Click(group); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("检查") || tt.HasText("验证") || !tt.HasExactText("1.") || !tt.HasExactText("2.") {
		t.Fatalf("pending group did not open cleanly: %v", tt.Texts())
	}
	if err := tt.Click(group); err != nil {
		t.Fatal(err)
	}
	emit("tool:update", "first", `{"purpose":"检查\"配置\"","command":"ec`)
	tt.Frame()
	if !tt.HasExactText(`检查"配置"`) || tt.HasText("验证") {
		t.Fatalf("first complete purpose missing while command streams: %v", tt.Texts())
	}
	before, ok := tt.Find(`检查"配置"`)
	if !ok || before.W <= 0 || before.H <= 0 {
		t.Fatalf("first preview missing: %v", before)
	}
	emit("tool:update", "second", `{"purpose":"验证结果"`)
	tt.Frame()
	if !tt.HasExactText(`检查"配置"`) || !tt.HasExactText("验证结果") {
		t.Fatalf("complete purposes should not wait for the batch: %v", tt.Texts())
	}
	after, ok := tt.Find(`检查"配置"`)
	if !ok || after.W <= 0 || after.H <= 0 || after.X != before.X {
		t.Fatalf("first preview jumped: %v -> %v", before, after)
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
	emit("tool:start", "first", "read", `{"purpose":"检查配`)
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24)).Children(func() { a.chatMessages(conv, 0) })
	}, 800, 400)
	t.Cleanup(tt.Close)
	if tt.HasText("检查配") || tt.HasText(groupPurposeFallbacks[0]) || tt.HasExactText(fmt.Sprintf(locales.Text("%d 个工具"), 1)) {
		t.Fatalf("a pending group should not show a count or temporary description: %v", tt.Texts())
	}
	emit("tool:update", "first", "read", `{"purpose":"检查配置入口","files":`)
	tt.Frame()
	anchor, ok := tt.Find("检查配置入口")
	if !ok || anchor.W <= 0 || anchor.H <= 0 {
		t.Fatal("complete purpose should appear before the file list arrives")
	}
	emit("tool:update", "first", "read", `{"purpose":"检查配置入口","files":[]}`, false)
	tt.Frame()
	if !tt.HasText("检查配置入口") {
		t.Fatal("finalized purpose missing before execution completes")
	}
	emit("tool:result", "first", "read", `{"purpose":"检查配置入口","files":[]}`)
	tt.Frame()
	emit("tool:update", "second", "read", `{"purpose":"检查后续`)
	tt.Frame()
	if r, ok := tt.Find("检查配置入口"); !ok || r != anchor || tt.HasText("检查后续") {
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
	emit("tool:update", "second", "read", `{"purpose":"检查后续配置","files":`)
	tt.Frame()
	texts := tt.Texts()
	latest := slices.Index(texts, groupPurposeFallbacks[3])
	middle := slices.Index(texts, "检查后续配置")
	earliest := slices.Index(texts, "检查配置入口")
	if r, ok := tt.Find("检查配置入口"); !ok || r != anchor || earliest < 0 || middle <= earliest || latest <= middle {
		t.Fatalf("previews did not stay in call order after an older call became ready: %v", texts)
	}
}

func TestGroupHeaderDoesNotGoBlankWhenLatestPurposeIsTooWide(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "overflow"}
	emit := func(id, purpose string, streaming bool) {
		a.applyToolEvent(conv, "tool:update", map[string]any{
			"toolCallId": id, "name": "read", "args": `{"purpose":"` + purpose + `","files":[]}`, "argsStreaming": streaming,
		})
	}
	const earlier = "Read the entry point"
	emit("first", earlier, false)
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		a.chatMessages(conv, 0)
	}, 800, 400)
	t.Cleanup(tt.Close)
	if !tt.HasText(earlier) {
		t.Fatal("missing initial folded preview")
	}
	long := strings.Repeat("wide description ", 30)
	initial, _ := tt.Find(earlier)
	emit("next", long, true)
	tt.Frame()
	next, _ := tt.Find(earlier)
	if initial.W <= 0 || next.W <= 0 || next.H <= 0 || next.X != initial.X {
		t.Fatalf("single preview jumped on first grouped frame: %v -> %v", initial, next)
	}
	if !tt.HasText(earlier) || !tt.HasExactText(strings.TrimSpace(long)) {
		t.Fatal("both complete descriptions should be visible while streaming")
	}
	emit("next", long, false)
	tt.Frame()
	tt.Resize(240, 400)
	tt.Frame()
	if !tt.HasExactText(strings.TrimSpace(long)) || !tt.HasExactText(earlier) || tt.HasExactText(fmt.Sprintf(locales.Text("%d 个工具"), 2)) {
		t.Fatalf("the wide description crowded out a preview or showed the group count: %v", tt.Texts())
	}
	const label = "读取分组 overflow-readgroup-0"
	// Texts includes clipped descendants. Check that both actual hitboxes
	// are tall/wide enough and lie inside the header at narrow and normal sizes.
	checkBounds := func() {
		t.Helper()
		header, ok := tt.Find(label)
		if !ok {
			t.Fatal("folded header disappeared after finalizing tool arguments")
		}
		for _, purpose := range []string{strings.TrimSpace(long), earlier} {
			preview, ok := tt.Find(purpose)
			// Compare edges rather than reconstructing W/H through Intersect:
			// fractional DPI coordinates can lose a float32 ULP on subtraction.
			const rounding = 0.001
			if !ok || preview.W <= 0 || preview.H <= 0 ||
				preview.X < header.X-rounding || preview.Y < header.Y-rounding ||
				preview.X+preview.W > header.X+header.W+rounding ||
				preview.Y+preview.H > header.Y+header.H+rounding {
				t.Fatalf("folded preview was clipped: preview=%+v header=%+v", preview, header)
			}
		}
	}
	checkBounds()
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText(earlier) {
		t.Fatalf("could not reveal the earlier tool from the narrow header: %v", tt.Texts())
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	checkBounds()
	tt.Resize(800, 400)
	tt.Frame()
	checkBounds()
}

func TestSinglePurposeHeaderKeepsMetadataVisible(t *testing.T) {
	a := &desktop{}
	message := groupCommand("single", "command", "success")
	message["args"] = fmt.Sprintf(`{"purpose":%q,"command":"echo ok"}`, strings.Repeat("Check source ", 60))
	message["result"] = map[string]any{"exitCode": 0, "durationMs": 2000}
	conv := &conversation{ID: "long-purpose", Messages: []map[string]any{message}}
	tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.chatMessages(conv, 600) }, 600, 350)
	defer tt.Close()
	header, ok := tt.Find("命令结果 single")
	if !ok || header.W <= 0 || header.H <= 0 {
		t.Fatal("missing command header")
	}
	for _, text := range []string{"(exit 0)", "2s"} {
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
