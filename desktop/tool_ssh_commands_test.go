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

// The model may send command before purpose in either transport. The title
// must stay stable while it streams, and only explicit expansion reveals code.
func TestCommandTreeNeverPreviewsRawCommand(t *testing.T) {
	for _, kind := range []string{"command", "remote_run_command"} {
		t.Run(kind, func(t *testing.T) {
			a, conv := &desktop{}, &conversation{ID: "purpose-only"}
			emit := func(id, args string, streaming bool) {
				a.applyToolEvent(conv, "tool:update", map[string]any{"toolCallId": id, "name": kind, "args": args, "argsStreaming": streaming})
			}
			emit("first", `{"alias":"dev","command":"echo SECRET",`, true)
			tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.chatMessages(conv, 800) }, 800, 500)
			defer tt.Close()
			assertHidden := func() {
				t.Helper()
				if tt.HasText("echo SECRET") {
					t.Fatalf("raw command leaked: %v", tt.Texts())
				}
			}
			assertHidden()
			emit("first", `{"alias":"dev","command":"echo SECRET","purpose":"检查配`, true)
			tt.Frame()
			assertHidden()
			if tt.HasText("检查配") {
				t.Fatal("partial purpose leaked")
			}
			emit("first", `{"alias":"dev","command":"echo SECRET","purpose":"检查配置"}`, false)
			tt.Frame()
			assertHidden()
			if !tt.HasText("检查配置") {
				t.Fatal("complete purpose missing")
			}
			emit("second", `{"alias":"dev","command":"echo SECRET2","purpose":"验证配置"}`, false)
			tt.Frame()
			assertHidden()
			if !tt.HasText("验证配置") {
				t.Fatal("second purpose missing")
			}
			if err := tt.Click("命令结果 first"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if !tt.HasText("echo SECRET") {
				t.Fatal("expanded command is missing")
			}
			if err := tt.Click("命令结果 first"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			assertHidden()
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
	if group := conv.cachedTranscriptRows().commandGroups[0]; group.count != 2 || group.end != 3 {
		t.Fatalf("finalized command did not join the existing tree: %+v", group)
	}

	emit("tool:start", "other", `{"alias":"two`, true)
	check(0, 4)
	emit("tool:update", "other", `{"alias":"two"}`, false)
	check(0, 4)
	emit("tool:start", "same-again", `{"alias":"one"}`, false)
	conv.Messages = append(conv.Messages, map[string]any{"role": "assistant", "content": "正文"})
	emit("tool:start", "after-prose", `{"alias":"one"}`, false)
	check(0, 5, 6, 7)
}

func TestSSHCommandGroupKeepsUnresolvedTerminalCall(t *testing.T) {
	a := &desktop{}
	for _, cancelled := range []bool{false, true} {
		conv := &conversation{ID: "incomplete-ssh"}
		a.applyToolEvent(conv, "tool:start", map[string]any{"toolCallId": "incomplete", "name": "remote_run_command", "args": `{"command":`, "argsStreaming": true})
		if got := conv.blockStarts(); !slices.Equal(got, []int{0, 1}) {
			t.Fatalf("streaming SSH call lacks a stable row: %v", got)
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
	second["args"] = `{"target":"two","purpose":"检查第二项","command":"echo second"}`
	second["result"].(map[string]any)["exitCode"] = 7
	timeout := groupCommand("timeout", "remote_run_command", "error")
	timeout["args"] = `{"alias":"one","purpose":"检查超时","command":"echo timeout"}`
	timeout["result"] = map[string]any{"exitCode": 137, "timedOut": true}
	conv := &conversation{ID: "ssh-tree", Messages: []map[string]any{first, second, timeout}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			rows := conv.cachedTranscriptRows()
			for i := range conv.Messages {
				a.messageRow(conv, i, rows, nil)
			}
		})
	}, 680, 480)
	for _, text := range []string{purpose, "检查第二项", "· SSH one", "· SSH two", "exit 7", "2s", locales.Text("超时")} {
		if !tt.HasText(text) {
			t.Fatalf("default-open tree is missing %q", text)
		}
	}
	purposeBounds, foundPurpose := tt.Find("检查第二项")
	addressBounds, foundAddress := tt.Find("· SSH two")
	exitBounds, foundExit := tt.Find("exit 7")
	if !foundPurpose || !foundAddress || !foundExit || addressBounds.X < purposeBounds.X+purposeBounds.W || addressBounds.X-purposeBounds.X-purposeBounds.W > 16 || exitBounds.X <= addressBounds.X+addressBounds.W {
		t.Fatalf("remote address should follow the purpose, before the right-side status: %v %v %v", purposeBounds, addressBounds, exitBounds)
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
	if err := tt.Click("工具分组 ssh-tree-explore-0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText(purpose) || tt.HasText("检查第二项") || tt.HasText("OUTPUT-first") {
		t.Fatal("collapsed tree still draws its commands")
	}
	if _, ok := tt.Find(toolStatusLabel("error")); ok {
		t.Fatal("collapsed SSH tree header shows a redundant failure label")
	}
	if header, ok := tt.AccessNamed("工具分组 ssh-tree-explore-0"); !ok || header.Description != toolStatusLabel("error") {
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
	if !tt.HasText("first") || tt.HasText("· de") {
		t.Fatal("complete purpose or partial SSH address rendered incorrectly")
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
	if next.W <= 0 || next.H <= 0 || second.W <= 0 || second.Y <= next.Y || conv.cachedTranscriptRows().commandGroups[0].count != 2 {
		t.Fatalf("single inline call did not become two tree branches: %v -> %v, %v", first, next, second)
	}
}
