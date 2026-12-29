// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSSHCommandPreview(t *testing.T) {
	long := strings.Repeat("检查", 100)
	for _, tc := range []struct {
		name, command, want string
	}{
		{"empty", "", ""},
		{"long single line", long, long},
		{"long first line", long + "\nexit", long + "…"},
		{"CRLF", "echo one\r\necho two", "echo one…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sshCommandPreview(tc.command); got != tc.want {
				t.Fatalf("preview = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSSHCommandGroupHistory(t *testing.T) {
	a := &desktop{}
	first := groupCommand("first", "remote_run_command", "success")
	first["args"] = `{"alias":"one"}`
	conv := &conversation{ID: "ssh", Messages: []map[string]any{first, {"role": "assistant"}}}
	check := func(want ...int) {
		t.Helper()
		if got := conv.blockStarts(); !slices.Equal(got, want) {
			t.Fatalf("history starts: got %v, want %v", got, want)
		}
	}
	emit := func(event, id, args string, streaming bool) {
		a.applyToolEvent(conv, event, map[string]any{"toolCallId": id, "name": "remote_run_command", "args": args, "argsStreaming": streaming})
	}
	check(0, 2)
	emit("tool:start", "second", ``, true)
	check(0, 3)
	emit("tool:update", "second", `{"alias":"on`, true)
	check(0, 3)
	emit("tool:update", "second", `{"alias":"one"}`, true)
	check(0, 3)
	emit("tool:update", "second", `{"alias":"one"}`, false)
	check(0, 3)
	if group := conv.cachedTranscriptRows().sshCommands[0]; group.count != 2 || group.end != 3 {
		t.Fatalf("finalized command did not join the existing tree: %+v", group)
	}

	emit("tool:start", "other", `{"alias":"two`, true)
	check(0, 4)
	emit("tool:update", "other", `{"alias":"two"}`, false)
	check(0, 3, 4)
	emit("tool:start", "same-again", `{"alias":"one"}`, false)
	conv.Messages = append(conv.Messages, map[string]any{"role": "assistant", "content": "正文"})
	emit("tool:start", "after-prose", `{"alias":"one"}`, false)
	check(0, 3, 4, 5, 6, 7)
}

func TestSSHCommandGroupRevealsUnresolvedTerminalCall(t *testing.T) {
	a := &desktop{}
	for _, cancelled := range []bool{false, true} {
		conv := &conversation{ID: "incomplete-ssh"}
		a.applyToolEvent(conv, "tool:start", map[string]any{"toolCallId": "incomplete", "name": "remote_run_command", "args": `{"command":`, "argsStreaming": true})
		if got := conv.blockStarts(); !slices.Equal(got, []int{1}) {
			t.Fatalf("unfinished call opened a temporary tree: %v", got)
		}
		if cancelled {
			settleRunningToolMessages(conv, "cancelled", "cancelled")
		} else {
			a.applyToolEvent(conv, "tool:update", map[string]any{"toolCallId": "incomplete", "args": `{}`, "argsStreaming": false})
		}
		if got := conv.blockStarts(); !slices.Equal(got, []int{0, 1}) {
			t.Fatalf("unresolved call disappeared after finalization: %v", got)
		}
		if cancelled && toolState(conv.Messages[0]) != "cancelled" {
			t.Fatal("interrupted call lost its cancellation status")
		}
	}
}

func TestSSHCommandTreeDisclosure(t *testing.T) {
	a := &desktop{}
	command := "printf " + strings.Repeat("x", 130) + "\nprintf end"
	purpose := "检查节点服务状态\n" + strings.Repeat("然后检查日志。", 22)
	first := groupCommand("first", "remote_run_command", "success")
	args, err := json.Marshal(map[string]string{"alias": "one", "command": command, "purpose": purpose})
	if err != nil {
		t.Fatal(err)
	}
	first["args"], first["durationMs"] = string(args), 2000
	// The tool can return successfully even when the remote process exits nonzero.
	second := groupCommand("second", "remote_run_command", "success")
	second["args"] = `{"target":"one","command":"echo second"}`
	second["result"].(map[string]any)["exitCode"] = 7
	timeout := groupCommand("timeout", "remote_run_command", "error")
	timeout["args"] = `{"alias":"one","command":"echo timeout"}`
	timeout["result"] = map[string]any{"exitCode": 137, "timedOut": true}
	conv := &conversation{ID: "ssh-tree", Messages: []map[string]any{first, second, timeout}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			rows := conv.cachedTranscriptRows()
			for i := range conv.Messages {
				a.messageRow(conv, i, rows)
			}
		})
	}, 680, 480)
	for _, text := range []string{purpose, "echo second", "exit 7", "2s", locales.Text("超时")} {
		if !tt.HasText(text) {
			t.Fatalf("default-open tree is missing %q", text)
		}
	}
	statusLabels := 0
	for _, text := range tt.Texts() {
		if text == toolStatusLabel("error") {
			statusLabels++
		}
	}
	if statusLabels != 0 {
		t.Fatalf("failure must not create a separate label, got %d", statusLabels)
	}
	for _, text := range []string{"printf ", "OUTPUT-first", "exit 0", "exit 137", toolStatusLabel("success")} {
		if tt.HasText(text) {
			t.Fatalf("default-open tree shows redundant text %q", text)
		}
	}
	if err := tt.Click("命令结果 first"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("printf end") || !tt.HasText("OUTPUT-first") {
		t.Fatalf("expanded command details: %v", tt.Texts())
	}
	if err := tt.Click("SSH Ran · one"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText(purpose) || tt.HasText("echo second") || tt.HasText("OUTPUT-first") {
		t.Fatal("collapsed tree still draws its commands")
	}
	if _, ok := tt.Find(toolStatusLabel("error")); ok {
		t.Fatal("collapsed SSH tree header shows a redundant failure label")
	}
	if header, ok := tt.AccessNamed("SSH Ran · one"); !ok || header.Description != toolStatusLabel("error") {
		t.Fatal("collapsed SSH tree lost its accessible failure state")
	}
}

func TestSSHCommandStreamingBranches(t *testing.T) {
	a, conv := &desktop{}, &conversation{ID: "ssh-stream"}
	emit := func(id, args string) {
		a.applyToolEvent(conv, "tool:update", map[string]any{"toolCallId": id, "name": "remote_run_command", "args": args, "argsStreaming": true})
	}
	emit("one", `{"purpose":"first","alias":"de`)
	tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.chatMessages(conv, 800) }, 800, 400)
	t.Cleanup(tt.Close)
	if tt.HasText("first") {
		t.Fatal("partial node created a branch")
	}
	emit("one", `{"purpose":"first","alias":"dev","command":"ec`)
	tt.Frame()
	first, ok := tt.Find("first")
	if !ok || first.W <= 0 || first.H <= 0 {
		t.Fatalf("missing first branch: %v", tt.Texts())
	}
	emit("two", `{"alias":"dev","purpose":"second","command":`)
	tt.Frame()
	next, _ := tt.Find("first")
	second, _ := tt.Find("second")
	if next.W <= 0 || next.H <= 0 || second.W <= 0 || second.Y <= next.Y || conv.cachedTranscriptRows().sshCommands[0].count != 2 {
		t.Fatalf("single inline call did not become two tree branches: %v -> %v, %v", first, next, second)
	}
}
