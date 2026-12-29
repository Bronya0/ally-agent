// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSingleToolJoinsGroupKeepsDetail(t *testing.T) {
	for _, tc := range []struct {
		name, args, label, detail, group string
	}{
		{"command", `{"purpose":"first purpose","command":"echo first"}`, "命令结果 first", "echo first", "命令分组 single-commandgroup-0"},
		{"remote_run_command", `{"alias":"dev","purpose":"first purpose","command":"echo first"}`, "命令结果 first", "echo first", "SSH Running · dev"},
		{"read", `{"purpose":"first purpose","files":[{"path":"first.go"}]}`, "工具目的 first", "first.go", "读取分组 single-readgroup-0"},
		{"run_code", `{"description":"first purpose","code":"print(1)"}`, "工具目的 first", "print(1)", "工具分组 single-ptcgroup-0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &desktop{}
			first := groupCommand("first", tc.name, "running")
			first["args"] = tc.args
			first["result"] = map[string]any{}
			if tc.name == "read" {
				first["result"] = map[string]any{"files": []any{map[string]any{"path": "first.go"}}}
			}
			conv := &conversation{ID: "single", Messages: []map[string]any{first}}
			tt := ui.NewTester(func() {
				ui.Current().DisableAnimations()
				a.chatMessages(conv, 800)
			}, 800, 600)
			defer tt.Close()
			if _, exists := tt.Find(tc.group); exists != (tc.name == "remote_run_command") {
				t.Fatal("only SSH should start with its tree header")
			}
			if err := tt.Click(tc.label); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if !tt.HasText(tc.detail) {
				t.Fatalf("single call did not expand directly: %v", tt.Texts())
			}
			a.applyToolEvent(conv, "tool:start", map[string]any{"toolCallId": "second", "name": tc.name, "args": tc.args, "argsStreaming": false})
			tt.Frame()
			if _, exists := tt.Find(tc.group); !exists || !tt.HasText(tc.detail) {
				t.Fatalf("second call lost the group or the opened detail: %v", tt.Texts())
			}
		})
	}
}
