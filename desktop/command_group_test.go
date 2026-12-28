package desktop

import (
	"fmt"
	"slices"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"testing"
)

func groupCommand(id, name, status string) map[string]any {
	return map[string]any{"role": "tool_call", "name": name, "toolCallId": id, "status": status, "args": fmt.Sprintf("{\"command\":\"echo %s\"}", id), "result": map[string]any{"stdout": "OUTPUT-" + id, "exitCode": 0}}
}

func TestLocalCommandGroupPreservesCardsOnExpansion(t *testing.T) {
	for _, count := range []int{2, 3} {
		a := &desktop{}
		conv := &conversation{ID: "commands"}
		for i := 0; i < count; i++ {
			conv.Messages = append(conv.Messages, groupCommand(fmt.Sprint(i), "command", "success"))
		}
		tt := ui.NewTester(func() {
			c := ui.Current()
			c.SetTheme(a.theme())
			c.DisableAnimations()
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(20)).Children(func() {
				a.chatMessages(conv, 0)
			})
		}, 700, 700)
		title := "执行命令"
		if !tt.HasText(title) || tt.HasText("OUTPUT-") {
			t.Fatalf("group not collapsed: %v", tt.Texts())
		}
		if err := tt.Click("命令分组 commands-commandgroup-0"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		for i := 0; i < count; i++ {
			if tt.HasText("OUTPUT-"+fmt.Sprint(i)) || !tt.HasText("echo "+fmt.Sprint(i)) {
				t.Fatalf("expanded group must show commands without results: %v", tt.Texts())
			}
		}
		if err := tt.Click("命令分组 commands-commandgroup-0"); err != nil {
			t.Fatal(err)
		}
		if tt.HasText("OUTPUT-") {
			t.Fatal("group did not collapse again")
		}
	}
}

func TestCommandGroupsStopAtRemoteAndProse(t *testing.T) {
	for _, mid := range []map[string]any{
		groupCommand("remote", "remote_run_command", "success"),
		{"role": "assistant", "content": "分隔正文"},
	} {
		a := &desktop{}
		conv := &conversation{ID: "boundaries", Messages: []map[string]any{groupCommand("first", "Bash", "success"), mid, groupCommand("last", "command", "error")}}
		tt := ui.NewTester(func() {
			c := ui.Current()
			c.SetTheme(a.theme())
			c.DisableAnimations()
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(20)).Children(func() {
				a.chatMessages(conv, 0)
			})
		}, 700, 600)
		n := 0
		for _, s := range tt.Texts() {
			if s == "Command" {
				n++
			}
		}
		if n != 2 {
			t.Fatalf("merged across nonfoldable message: %v", tt.Texts())
		}
		if str(mid, "name") == "remote_run_command" {
			if err := tt.Click("命令结果 remote"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if !tt.HasText("OUTPUT-remote") {
				t.Fatal("SSH command did not open its output")
			}
		}
	}
}

func TestCommandGroupStaysCollapsedThroughoutExecution(t *testing.T) {
	a := &desktop{}
	msg := groupCommand("live", "command", "pending")
	msg["argsStreaming"] = true
	conv := &conversation{ID: "lifecycle", Messages: []map[string]any{msg}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(20)).Children(func() {
			a.chatMessages(conv, 0)
		})
	}, 700, 700)
	check := func(title string) {
		t.Helper()
		if (title != "" && !tt.HasText(title)) || (title == "" && tt.HasText(groupPurposeFallbacks[3])) || tt.HasText("echo live") || tt.HasText("OUTPUT-") {
			t.Fatalf("command escaped its collapsed group: %v", tt.Texts())
		}
	}
	for _, state := range []string{"pending", "running", "success", "error", "cancelled"} {
		msg["status"] = state
		conv.refreshTranscriptTool(0, -1)
		tt.Frame()
		_, direct := tt.Find("命令结果 live")
		if !direct || tt.HasText("OUTPUT-") || tt.HasText("echo live") != (state != "running" && state != "pending") {
			t.Fatalf("single command changed disclosure during %s: %v", state, tt.Texts())
		}
	}
	conv.Messages = append(conv.Messages, groupCommand("next", "Bash", "running"))
	conv.markHistoryAt(1)
	conv.refreshTranscriptTool(0, -1)
	tt.Frame()
	check("执行命令")
	// A live group can be expanded through its visible fallback description.
	if err := tt.Click("命令分组 lifecycle-commandgroup-0"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("echo next") {
		t.Fatal("expanded group does not show live command")
	}
	conv.Messages[1]["status"] = "success"
	conv.refreshTranscriptTool(1, -1)
	tt.Frame()
	if !tt.HasText("echo next") || tt.HasText("OUTPUT-next") {
		t.Fatal("completion changed expanded group")
	}
}

func mixedReadTool(id, path string) map[string]any {
	return map[string]any{
		"role": "tool_call", "name": "read", "toolCallId": id, "status": "success",
		"args":   `{"path":"` + path + `"}`,
		"result": map[string]any{"files": []any{map[string]any{"path": path, "startLine": 1, "endLine": 40, "totalLines": 40}}},
	}
}

func TestWhitespaceAssistantKeepsToolGroupMembersTogether(t *testing.T) {
	conv := &conversation{Messages: []map[string]any{
		groupCommand("first", "command", "success"),
		{"role": "assistant", "content": " "},
		mixedReadTool("read", "main.go"),
	}}
	members := newTranscriptRows(conv).groupMembers(0)
	if !slices.Equal(members, []int{0, 2}) {
		t.Fatalf("whitespace assistant split group members: %v", members)
	}
	summary := summarizeToolGroup(conv, members)
	if summary.count != 2 || !summary.mixed {
		t.Fatalf("whitespace assistant split group summary: %+v", summary)
	}
	entries := (&desktop{}).toolGroupEntries(conv, members)
	if len(entries) != 2 || entries[0].index != 0 || entries[1].index != 2 {
		t.Fatalf("group entries lost a tool around whitespace: %+v", entries)
	}
}

func TestToolGroupSummaryFollowsToolResults(t *testing.T) {
	last := groupCommand("last", "command", "pending")
	last["argsStreaming"] = true
	conv := &conversation{ID: "counts", Messages: []map[string]any{
		groupCommand("first", "command", "running"),
		mixedReadTool("read", "main.go"),
		last,
		{"role": "assistant", "content": "separator"},
		groupCommand("other", "command", "running"),
	}}
	a := &desktop{tabs: []*conversation{conv}}
	check := func(ready int, status string, trimmed bool) {
		t.Helper()
		want := toolGroupSummary{count: 3, latestReady: ready, status: status, mixed: true, allTrimmed: trimmed, hasError: status == "error"}
		if got := summarizeToolGroup(conv, newTranscriptRows(conv).groupMembers(0)); got != want {
			t.Fatalf("group summary = %+v, want %+v", got, want)
		}
	}
	check(1, "running", false)
	a.applyToolEvent(conv, "tool:result", map[string]any{"toolCallId": "first", "name": "command", "result": map[string]any{"ok": true}})
	check(1, "pending", false)
	a.applyToolEvent(conv, "tool:update", map[string]any{"toolCallId": "last", "name": "command", "argsStreaming": true})
	settleRunningToolMessages(conv, "error", "stopped")
	check(2, "error", false)
	for _, m := range conv.Messages[:3] {
		m["fastCompacted"] = true
	}
	check(2, "error", true)
}

// Reads and commands used to fold into separate cards. One batch of work now
// stays one group, whichever tool it starts with, and collapsing it must still
// release the commands it expanded.
func TestReadsAndCommandsShareOneGroup(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "mixed", Messages: []map[string]any{
		mixedReadTool("mixed-read", "main.go"),
		groupCommand("mixed-cmd", "command", "success"),
	}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(20)).Children(func() {
			a.chatMessages(conv, 0)
		})
	}, 700, 600)
	if !tt.HasText("读取文件") || !tt.HasText("执行命令") {
		t.Fatalf("mixed group header: %v", tt.Texts())
	}
	if tt.HasText("main.go") || tt.HasText("echo mixed-cmd") {
		t.Fatalf("collapsed group leaked entries: %v", tt.Texts())
	}
	if err := tt.Click("工具分组 mixed-readgroup-0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("main.go") || !tt.HasText("echo mixed-cmd") || !tt.HasText("(40 lines)") {
		t.Fatalf("expanded entries: %v", tt.Texts())
	}
	conv.uiState().ToolOpen["mixed-cmd"] = true
	conv.uiState().CommandDetails = map[string]*commandDetail{"mixed-cmd": {Result: map[string]any{"stdout": "OUTPUT-mixed"}}}
	conv.refreshTranscriptTool(1, -1)
	tt.Frame()
	if !tt.HasText("OUTPUT-mixed") {
		t.Fatalf("expanded command output: %v", tt.Texts())
	}
	// A grouped command keeps its own fixed-height scroll window: expanding it must
	// not spill the whole output into the group at once.
	if _, ok := tt.Find("工具输出 tool-out-1"); !ok {
		t.Fatal("grouped command lost its fixed-height output window")
	}
	if err := tt.Click("工具分组 mixed-readgroup-0"); err != nil {
		t.Fatal(err)
	}
	if conv.uiState().ToolOpen["mixed-cmd"] {
		t.Fatal("collapsing the group left its command open")
	}
}

func TestSSHToolsRemainIndependent(t *testing.T) {
	for _, name := range []string{"remote_read", "remote_edit", "remote_create_file", "remote_delete_path", "remote_run_command", "remote_transfer", "ssh_cluster"} {
		msg := map[string]any{"role": "tool_call", "name": name, "toolCallId": name, "status": "running"}
		if isFoldableToolGroupItem(msg) {
			t.Fatalf("%s joined a collapsed tool group", name)
		}
	}
	if !isFoldableToolGroupItem(map[string]any{"role": "tool_call", "name": "read", "toolCallId": "local"}) {
		t.Fatal("local reads stopped joining tool groups")
	}
}

// Every tool event refreshes the transcript fragment that owns the group: while
// the group is open the expanded rows must stay, and the next real click must
// still collapse them.
func TestToolGroupRefreshKeepsExpandedRowsStill(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "flicker"}
	for i := 0; i < 3; i++ {
		conv.Messages = append(conv.Messages, groupCommand(fmt.Sprint(i), "command", "success"))
	}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			a.chatMessages(conv, 0)
		})
	}, 800, 600)
	defer tt.Close()
	key := "flicker-commandgroup-0"
	label := "命令分组 " + key

	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("echo 0") || !tt.HasText("echo 2") {
		t.Fatalf("group did not expand: %v", tt.Texts())
	}
	// Several tool events land on the group's members, as start/update/result
	// do during a normal exploration run.
	for i := 0; i < 6; i++ {
		conv.refreshTranscriptTool(i%3, -1)
		tt.Frame()
		if !tt.HasText("echo 0") || !tt.HasText("echo 2") {
			t.Fatalf("refresh %d lost the expanded rows: %v", i, tt.Texts())
		}
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("echo 0") {
		t.Fatalf("group did not collapse: %v", tt.Texts())
	}
}

// A successful later call must not mask a failure in the collapsed group.
func TestToolGroupRetainsEarlierFailure(t *testing.T) {
	conv := &conversation{Messages: []map[string]any{
		groupCommand("failed", "command", "error"),
		mixedReadTool("read", "main.go"),
	}}
	if got := summarizeToolGroup(conv, newTranscriptRows(conv).groupMembers(0)); got.status != "error" || !got.hasError {
		t.Fatalf("successful final step hid earlier failure: %+v", got)
	}
	conv.Messages = append(conv.Messages, groupCommand("running", "command", "running"))
	if got := summarizeToolGroup(conv, newTranscriptRows(conv).groupMembers(0)); got.status != "running" || !got.hasError {
		t.Fatalf("live step hid earlier failure: %+v", got)
	}
	layout := &toolGroupHeaderLayout{n: 1}
	layout.failed[1] = true
	if layout.visibleFailure() {
		t.Fatal("failure outside visible previews counted as visible")
	}
	layout.n = 2
	if !layout.visibleFailure() {
		t.Fatal("visible failed preview not recognized")
	}
}
