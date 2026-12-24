// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"
	"testing"

	"ally-dev/locales"
	"github.com/egoist/mygo/ui"
)

func ptcGroupCell(id, purpose, code, status string) map[string]any {
	return map[string]any{
		"role": "tool_call", "name": "run_code", "toolCallId": id, "status": status,
		"args":   `{"description":"` + purpose + `","code":"` + code + `"}`,
		"result": map[string]any{"output": "selected-output-" + id, "calls": []any{map[string]any{"name": "read", "outcome": "succeeded", "durationMs": float64(8), "args": `{"path":"fixture-review.go"}`}}},
	}
}

func TestPTCFoldedGroupUsesExistingDisclosureAndLiveRefresh(t *testing.T) {
	first := ptcGroupCell("first", "inspect changes", "print(11)", "success")
	second := ptcGroupCell("second", "check scope", "print(22)", "running")
	second["argsStreaming"] = true
	conv := &conversation{ID: "ptc-fold", Messages: []map[string]any{
		first, {"role": "assistant", "content": " "}, second,
	}}
	a := &desktop{tabs: []*conversation{conv}}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Current().DisableAnimations()
		a.chatMessages(conv, 800)
	}, 800, 700)
	defer tt.Close()
	const heading = "PTC"
	label := locales.Text("工具分组 ") + "ptc-fold-ptcgroup-0"
	if !tt.HasExactText("折叠图标 code") || !tt.HasExactText(heading) || tt.HasExactText("PTC · 2") || !tt.HasExactText("1.") || !tt.HasText("inspect changes") || tt.HasText("print(11)") || tt.HasText("selected-output-first") || tt.HasText("fixture-review.go") {
		t.Fatalf("PTC group was not initially collapsed: %v", tt.Texts())
	}
	if got := conv.blockStarts(); !slices.Equal(got, []int{0, 3}) {
		t.Fatalf("PTC split into several transcript rows: %v", got)
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("print(11)") || tt.HasText("selected-output-first") {
		t.Fatal("group expansion leaked script before opening its purpose")
	}
	if err := tt.Click(locales.Text("工具目的 ") + "first"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("print(11)") || !tt.HasText("selected-output-first") || !tt.HasExactText("折叠图标 book") || !tt.HasText("read · succeeded · 8 ms") || !tt.HasText("fixture-review.go") {
		t.Fatalf("expanded PTC cell lost existing script/output/receipt detail: %v", tt.Texts())
	}
	a.applyToolEvent(conv, "tool:update", map[string]any{
		"toolCallId": "second", "name": "run_code", "args": `{"description":"check scope","code":"print(22)"}`, "argsStreaming": false,
	})
	tt.Frame()
	if !tt.HasText("check scope") || !tt.HasText("print(11)") || !tt.HasExactText("2.") {
		t.Fatalf("stream update lost group purpose or disclosure: %v", tt.Texts())
	}
	settleRunningToolMessages(conv, "cancelled", "stopped")
	tt.Frame()
	if state := summarizeToolGroup(conv, conv.cachedTranscriptRows().groupMembers(0)).status; state != "cancelled" {
		t.Fatalf("interrupted PTC call status not reflected in group: %q", state)
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("print(11)") || conv.uiState().ToolOpen["first"] {
		t.Fatal("group collapse did not release child expansion")
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("print(11)") {
		t.Fatal("reopening group leaked previous expanded script")
	}
}

func TestPTCFoldedGroupBoundariesAndCompactedReplay(t *testing.T) {
	conv := &conversation{Messages: []map[string]any{
		mixedReadTool("read", "main.go"),
		ptcGroupCell("ptc", "inspect", "print(1)", "success"),
		{"role": "assistant", "content": ""},
		{"role": "tool_call", "name": "run_code", "toolCallId": "trimmed", "status": "success", "fastCompacted": true, "title": "retained purpose"},
		{"role": "assistant", "content": "answer"},
		{"role": "user", "content": "next"},
		ptcGroupCell("later", "later purpose", "print(2)", "success"),
	}}
	rows := conv.cachedTranscriptRows()
	if got := rows.groupMembers(0); !slices.Equal(got, []int{0, 1, 3}) || rows.toolOwner(3) != 0 {
		t.Fatalf("mixed group or compacted cell ownership wrong: %v", got)
	}
	if got := rows.groupMembers(6); !slices.Equal(got, []int{6}) || rows.kindAt(6) != rowCommandGroup {
		t.Fatalf("PTC group crossed user/assistant boundary: %v", got)
	}
	summary := summarizeToolGroup(conv, rows.groupMembers(0))
	if summary.count != 3 || summary.ptcCount != 2 || !summary.mixed || toolPurpose(conv.Messages[3], nil) != "retained purpose" {
		t.Fatalf("compacted replay lost group metadata: %+v", summary)
	}
}
