package desktop

import (
	"fmt"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"testing"
)

func groupCommand(id, name, status string) map[string]any {
	return map[string]any{"role": "tool_call", "name": name, "toolCallId": id, "status": status, "args": fmt.Sprintf("{\"purpose\":\"purpose %s\",\"command\":\"echo %s\"}", id, id), "result": map[string]any{"stdout": "OUTPUT-" + id, "exitCode": 0}}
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
		if !tt.HasText("Explore") || tt.HasText("OUTPUT-") {
			t.Fatalf("group not open by default: %v", tt.Texts())
		}
		for i := 0; i < count; i++ {
			if tt.HasText("OUTPUT-"+fmt.Sprint(i)) || !tt.HasText("purpose "+fmt.Sprint(i)) || tt.HasText("echo "+fmt.Sprint(i)) {
				t.Fatalf("expanded group must show only descriptions: %v", tt.Texts())
			}
		}
		if err := tt.Click("工具分组 commands-explore-0"); err != nil {
			t.Fatal(err)
		}
		if tt.HasText("purpose 0") || tt.HasText("OUTPUT-") {
			t.Fatal("group did not collapse")
		}
	}
}

func TestCommandGroupsIncludeRemoteAndStopAtProse(t *testing.T) {
	for _, mid := range []map[string]any{
		groupCommand("remote", "remote_run_command", "success"),
		{"role": "assistant", "content": "分隔正文"},
	} {
		a := &desktop{}
		conv := &conversation{ID: "boundaries", Messages: []map[string]any{groupCommand("first", "Command", "success"), mid, groupCommand("last", "command", "error")}}
		tt := ui.NewTester(func() {
			c := ui.Current()
			c.SetTheme(a.theme())
			c.DisableAnimations()
			ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(20)).Children(func() {
				a.chatMessages(conv, 0)
			})
		}, 700, 600)
		for _, id := range []string{"first", "last"} {
			if _, ok := tt.Find("命令结果 " + id); !ok {
				t.Fatalf("merged across nonfoldable message: %v", tt.Texts())
			}
		}
		if str(mid, "name") == "remote_run_command" {
			if group := conv.cachedTranscriptRows().commandGroups[0]; group.count != 3 {
				t.Fatalf("SSH split the Explore tree: %+v", group)
			}
			if err := tt.Click("命令结果 remote"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if !tt.HasText("OUTPUT-remote") {
				t.Fatal("SSH command did not open its output")
			}
		} else if group := conv.cachedTranscriptRows().commandGroups[0]; group.count != 1 {
			t.Fatalf("prose failed to split the Explore tree: %+v", group)
		}
	}
}

func TestCommandGroupStaysOpenThroughoutExecution(t *testing.T) {
	a := &desktop{}
	msg := groupCommand("live", "command", "pending")
	msg["argsStreaming"] = true
	msg["args"] = `{"command":"echo liv`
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
		if (title != "" && !tt.HasText(title)) || tt.HasText("echo live") || tt.HasText("OUTPUT-") {
			t.Fatalf("command escaped its collapsed group: %v", tt.Texts())
		}
	}
	for _, state := range []string{"pending", "running", "success", "error", "cancelled"} {
		msg["status"] = state
		conv.refreshTranscriptTool(0, -1)
		tt.Frame()
		_, direct := tt.Find("命令结果 live")
		if !direct || tt.HasText("OUTPUT-") || tt.HasText("echo liv") {
			t.Fatalf("single command changed disclosure during %s: %v", state, tt.Texts())
		}
	}
	conv.Messages = append(conv.Messages, groupCommand("next", "Command", "running"))
	conv.markHistoryAt(1)
	conv.refreshTranscriptTool(0, -1)
	tt.Frame()
	check("Explore")
	if !tt.HasText("purpose next") {
		t.Fatal("expanded group does not show live command")
	}
	conv.Messages[1]["status"] = "success"
	conv.refreshTranscriptTool(1, -1)
	tt.Frame()
	if !tt.HasText("purpose next") || tt.HasText("OUTPUT-next") {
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
		groupCommand("second", "command", "success"),
	}}
	rows := newTranscriptRows(conv)
	group := rows.commandGroups[0]
	if group.count != 2 || group.end != 3 || rows.kindAt(2) != rowSkipped {
		t.Fatalf("whitespace split the command tree: %+v", group)
	}
}

func TestToolGroupSummaryFollowsToolResults(t *testing.T) {
	last := ptcGroupCell("last", "", "print(1)", "pending")
	last["argsStreaming"] = true
	conv := &conversation{ID: "counts", Messages: []map[string]any{
		ptcGroupCell("first", "inspect", "print(1)", "running"),
		mixedReadTool("read", "main.go"),
		last,
		{"role": "assistant", "content": "separator"},
		ptcGroupCell("other", "other", "print(1)", "running"),
	}}
	a := &desktop{tabs: []*conversation{conv}}
	check := func(status string) {
		t.Helper()
		rows := newTranscriptRows(conv)
		if group := rows.commandGroups[0]; group.count != 3 {
			t.Fatalf("missing members: %+v", group)
		}
		if got, _ := rows.commandGroups[0].status(rows, 0); got != status {
			t.Fatalf("group state %s, want %s", got, status)
		}
	}
	check("running")
	a.applyToolEvent(conv, "tool:result", map[string]any{"toolCallId": "first", "name": "run_code", "result": map[string]any{"ok": true}})
	check("pending")
	a.applyToolEvent(conv, "tool:update", map[string]any{"toolCallId": "last", "name": "run_code", "argsStreaming": true})
	settleRunningToolMessages(conv, "error", "stopped")
	check("error")

}

func TestReadsAndCommandsShareExploreTree(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "mixed", Messages: []map[string]any{
		mixedReadTool("mixed-read", "main.go"),
		groupCommand("mixed-cmd", "command", "success"),
	}}
	rows := conv.cachedTranscriptRows()
	if rows.toolOwner(0) != 0 || rows.toolOwner(1) != 0 || rows.kindAt(0) != rowRunGroup || rows.kindAt(1) != rowSkipped {
		t.Fatal("read and command must share tree owner")
	}
	conv.uiState().ToolOpen["mixed-cmd"] = true
	conv.uiState().CommandDetails = map[string]*commandDetail{"mixed-cmd": {Result: map[string]any{"stdout": "OUTPUT-mixed"}}}
	tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.chatMessages(conv, 700) }, 700, 600)
	defer tt.Close()
	if !tt.HasText("OUTPUT-mixed") || !tt.HasText("Explore") || !tt.HasText("main.go") {
		t.Fatalf("mixed tree lost detail: %v", tt.Texts())
	}
	if _, ok := tt.Find("工具输出 tool-out-1"); !ok {
		t.Fatal("command lost bounded output window")
	}
	if err := tt.Click("工具分组 mixed-explore-0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if conv.uiState().ToolOpen["mixed-cmd"] || len(conv.uiState().CommandDetails) != 0 {
		t.Fatal("closed command retained its output")
	}
}

func TestSSHNonCommandToolsRemainIndependent(t *testing.T) {
	for _, name := range []string{"remote_read", "remote_edit", "remote_create_file", "remote_delete_path", "remote_transfer", "ssh_cluster"} {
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
	key := "flicker-explore-0"
	label := "工具分组 " + key

	tt.Frame()
	if !tt.HasText("purpose 0") || !tt.HasText("purpose 2") {
		t.Fatalf("group did not expand: %v", tt.Texts())
	}
	// Several tool events land on the group's members, as start/update/result
	// do during a normal exploration run.
	for i := 0; i < 6; i++ {
		conv.refreshTranscriptTool(i%3, -1)
		tt.Frame()
		if !tt.HasText("purpose 0") || !tt.HasText("purpose 2") {
			t.Fatalf("refresh %d lost the expanded rows: %v", i, tt.Texts())
		}
	}
	if err := tt.Click(label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("purpose 0") {
		t.Fatalf("group did not collapse: %v", tt.Texts())
	}
}

// A successful later call must not mask a failure in the collapsed group.
func TestToolGroupRetainsEarlierFailure(t *testing.T) {
	conv := &conversation{Messages: []map[string]any{
		groupCommand("failed", "command", "error"),
		groupCommand("success", "command", "success"),
	}}
	rows := newTranscriptRows(conv)
	if state, failed := rows.commandGroups[0].status(rows, 0); state != "error" || !failed {
		t.Fatal("successful final step hid earlier failure")
	}
	conv.Messages = append(conv.Messages, groupCommand("running", "command", "running"))
	rows = newTranscriptRows(conv)
	if state, failed := rows.commandGroups[0].status(rows, 0); state != "running" || !failed {
		t.Fatal("live step hid earlier failure")
	}
}

func TestCommandGroupUpdatesOnlyChangedMembers(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "updates"}
	for i := range 24 {
		conv.Messages = append(conv.Messages, groupCommand(fmt.Sprint(i), "command", "running"))
	}
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(a.theme())
		ui.Current().DisableAnimations()
		a.chatMessages(conv, 0)
	}, 800, 600)
	defer tt.Close()
	tt.Frame()
	if err := tt.Focus("命令结果 20"); err != nil {
		t.Fatal(err)
	}
	before := len(tt.Remakes())
	for i := range 24 {
		conv.Messages[23]["purpose"] = fmt.Sprintf("updated %d", i)
		conv.refreshTranscriptTool(23, 0)
		tt.Frame()
	}
	updates := tt.Remakes()[before:]
	conv.Messages[21]["purpose"] = "first change"
	conv.Messages[22]["purpose"] = "second change"
	conv.refreshTranscriptTool(21, 0)
	conv.refreshTranscriptTool(22, 0)
	conv.Messages = append(conv.Messages, groupCommand("next", "command", "running"))
	conv.refreshTranscriptTool(24, -1)
	tt.Frame()
	scroll := conv.uiState().panelScroll("updates-explore-0")
	if scroll.MaxY() <= 0 || scroll.Y() < scroll.MaxY()-0.5 {
		t.Fatalf("append lost scroll follow: %v of %v", scroll.Y(), scroll.MaxY())
	}
	if !tt.HasText("first change") || !tt.HasText("second change") || !tt.HasText("updated 23") || !tt.HasText("purpose next") || !tt.Focused("命令结果 20") {
		t.Fatalf("group lost changes or sibling focus: %v", tt.Texts())
	}
	for _, r := range updates {
		if r.Retired >= len(conv.Messages) {
			t.Fatalf("one member update discarded the group: %+v", r)
		}
	}
}
