// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	"ally-dev/desktop/uikit"

	"github.com/egoist/mygo/ui"
)

func TestSingleToolGlidesIntoGroup(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "glide"}
	emit := func(id, args string) {
		a.applyToolEvent(conv, "tool:update", map[string]any{"toolCallId": id, "name": "command", "args": args, "argsStreaming": true})
	}
	emit("one", `{"purpose":"first","command":"echo"}`)
	tt := ui.NewTester(func() { a.chatMessages(conv, 800) }, 800, 500)
	defer tt.Close()
	firstY := func() float32 {
		t.Helper()
		r, ok := tt.Find("命令结果 one")
		if !ok || r.H <= 0 {
			t.Fatal("first command disappeared")
		}
		return r.Y
	}
	before := firstY()
	emit("two", `{"purpose":"second",`)
	tt.Frame()
	tt.Advance(uikit.OverlayDuration / 3)
	mid := firstY()
	emit("two", `{"purpose":"second","command":"ec`)
	tt.Frame()
	afterUpdate := firstY()
	tt.SetReduceMotion(true)
	tt.Frame()
	still := firstY()
	tt.Advance(uikit.OverlayDuration)
	end := firstY()
	if still != end {
		t.Fatal("first command kept moving with reduced motion enabled")
	}
	if !(before < mid && mid <= afterUpdate && afterUpdate < end) {
		t.Fatalf("expected continuous movement into the group across streaming updates: %v → %v → %v → %v", before, mid, afterUpdate, end)
	}
	if second, ok := tt.Find("命令结果 two"); !ok || second.Y <= end {
		t.Fatal("second command not visible below first")
	}
}

func TestSingleToolJoinsGroupKeepsDetail(t *testing.T) {
	for _, tc := range []struct {
		name, args, label, detail, group string
	}{
		{"command", `{"purpose":"first purpose","command":"echo first"}`, "命令结果 first", "echo first", "工具分组 single-explore-0"},
		{"remote_run_command", `{"alias":"dev","purpose":"first purpose","command":"echo first"}`, "命令结果 first", "echo first", "工具分组 single-explore-0"},
		{"read", `{"purpose":"first purpose","files":[{"path":"first.go"}]}`, "工具目的 first", "first.go", "工具分组 single-explore-0"},
		{"run_code", `{"description":"first purpose","code":"print(1)"}`, "工具目的 first", "print(1)", "工具分组 single-explore-0"},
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
			if _, exists := tt.Find(tc.group); exists {
				t.Fatal("a single call should use its direct disclosure, not a group header")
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
