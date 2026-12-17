// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"testing"

	toolshared "ally-dev/internal/tools/shared"
)

// 内置工具的执行体、模型正文与界面摘要现在收在同一张表（tool_specs.go）。
// 三条分发都按工具名查表，所以「能执行、却没投影」或「声明了、却没实现」这种半边
// 实现只能靠契约守住：新增工具时漏登记，这里就红，而不是等运行时拿到
// unknown tool，或让模型收到一坨裸 JSON。
func TestEveryBuiltinToolHasOneTableEntry(t *testing.T) {
	builtins := map[string]bool{}
	for _, name := range toolshared.DeclaredNames() {
		builtins[name] = true
		spec, ok := toolSpecs[name]
		if !ok {
			t.Fatalf("内置工具 %q 没有登记：请在 tool_specs.go 的表里给它一条", name)
		}
		if spec.execute == nil {
			t.Fatalf("内置工具 %q 没有执行体：模型调用它会拿到 unknown tool", name)
		}
		// MCP 信封在查表之前就由 renderMcpResultForModel 单独渲染（服务端文本
		// 必须限幅），模型正文不需要也不应该再登记一条投影。
		if isMcpToolFunctionName(name) || name == mcpExecName {
			continue
		}
		if spec.model == nil && !spec.rawJSON {
			t.Fatalf("内置工具 %q 既没有 model 投影也没标 rawJSON：模型会收到裸 JSON，这必须是有意决定", name)
		}
	}
	// 反向：表里的键必须还对应某个真实名字，否则改错名字的投影会静默失效。
	for name := range toolSpecs {
		if builtins[name] {
			continue
		}
		switch name {
		case "replace_exact", "replace_lines", "http_request", "grep", "microcompact":
			// 历史调用与历史记录里仍会出现这些名字：replace_exact/replace_lines 是
			// 合并成 edit 之前的两种模式，http_request 是 fetch 的旧名，grep 已被
			// 检索子工具取代、不再有 schema，但旧消息还要能渲染；microcompact 是
			// micro_compact 改名前的拼写，模型照着旧历史发出它仍要能执行。
		default:
			t.Fatalf("toolSpecs 里的 %q 既不是内置工具也不是历史别名，多半是改名字时漏了新键", name)
		}
	}
}

func TestToolSummariesPreserveTypedAndHistoryResults(t *testing.T) {
	for _, tc := range []struct {
		name string
		data any
		want string
	}{
		{"read", &BatchReadResult{Files: []BatchReadResultItem{{Path: "a"}, {Path: "b", Error: "failed"}}}, "2 files, 1 failed"},
		{"replace_exact", EditResult{AddedLines: 2, RemovedLines: 1}, "+2 -1"},
		{"grep", GrepResult{Hits: 3, MatchedLines: 2}, "3 hits in 2 matching lines"},
		{"remote_run_command", &CommandResult{Cancelled: true}, "cancelled"},
		{"list_files", ListFilesResult{Count: 4}, "4 entries"},
		{"command", map[string]any{"exitCode": 2}, "exit 2"},
	} {
		if got := toolResultSummary(tc.name, &toolResult{OK: true, Data: tc.data}); got != tc.want {
			t.Errorf("%s summary = %q; want %q", tc.name, got, tc.want)
		}
	}
}
