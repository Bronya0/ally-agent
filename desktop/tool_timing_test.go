// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"testing"
	"time"
)

func TestToolElapsedPolicy(t *testing.T) {
	for _, name := range []string{"command", "bash", "remote_read", "remote_edit", "remote_create_file", "remote_delete_path", "remote_run_command", "remote_transfer", "fetch", "http_request", "web_fetch", "run_code", "toolexec", "mcp__lookup", "image_generate", "image_edit", "wait"} {
		if got := toolElapsedText(name, false, 37); got != "1s" {
			t.Errorf("%s: useful sub-second timing missing: %q", name, got)
		}
	}
	for _, name := range []string{"read", "edit", "create", "delete", "calculate", "grep", "list", "plan", "skill", "service", "scheduled_task", "ssh_cluster", "toolsearch", "render_html", "screenshot", "micro_compact"} {
		if got := toolElapsedText(name, false, 37); got != "" {
			t.Errorf("%s: unnecessary fast timing %q", name, got)
		}
		if got := toolElapsedText(name, false, 2000); got != "2s" {
			t.Errorf("%s: unusual delay hidden %q", name, got)
		}
	}
	if toolElapsedText("ask", false, 5000) != "" || toolElapsedText("command", false, 0) != "" ||
		toolElapsedText("unknown", true, 37) != "1s" {
		t.Fatal("human wait, missing timing or MCP envelope handled incorrectly")
	}
}

func TestToolHeaderUsesElapsedPolicy(t *testing.T) {
	for _, tc := range []struct {
		name string
		ms   int
		want string
	}{
		{"scheduled_task", 37, ""}, {"ssh_cluster", 37, ""},
		{"render_html", 37, ""}, {"calculate", 2000, "2s"},
		{"fetch", 37, "1s"}, {"remote_read", 37, "1s"},
		{"run_code", 2000, "2s"}, {"command", 37, "1s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := map[string]any{"name": tc.name, "toolCallId": "timing", "status": "success", "result": map[string]any{"durationMs": tc.ms}}
			tt := compactToolView(&desktop{}, msg)
			defer tt.Close()
			if tc.want == "" {
				if tt.HasExactText("1s") || tt.HasExactText("2s") {
					t.Fatalf("unnecessary timing: %v", tt.Texts())
				}
			} else if !tt.HasExactText(tc.want) {
				t.Fatalf("missing %s: %v", tc.want, tt.Texts())
			}
		})
	}
}

func TestCommandLiveTimeOnlyInExpandedGroup(t *testing.T) {
	for _, name := range []string{"command", "remote_run_command"} {
		t.Run(name, func(t *testing.T) {
			a := &desktop{}
			msg := groupCommand("timer", name, "running")
			msg["args"] = `{"alias":"dev","purpose":"timer probe","command":"echo timer"}`
			msg["result"] = map[string]any{}
			peer := groupCommand("peer", name, "success")
			peer["args"] = `{"alias":"dev","purpose":"peer","command":"echo peer"}`
			conv := &conversation{ID: "live-time", Messages: []map[string]any{msg, peer}}
			tt := ui.NewTester(func() {
				c := ui.Current()
				c.DisableAnimations()
				if msg["startedAt"] == nil {
					msg["startedAt"] = c.Now()
				}
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.chatMessages(conv, 0) })
			}, 800, 600)
			defer tt.Close()
			header := "工具分组 live-time-explore-0"
			if err := tt.Click(header); err != nil {
				t.Fatal(err)
			}
			tt.Advance(2 * time.Second)
			if tt.HasExactText("2s") || tt.HasExactText("1s") {
				t.Fatal("folded group shows live timer")
			}
			if err := tt.Click(header); err != nil {
				t.Fatal(err)
			}
			if !tt.HasExactText("2s") {
				t.Fatalf("expanded command timer did not use actual start: %v", tt.Texts())
			}
			if err := tt.Click("命令结果 timer"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if tt.HasText("正在读取上下文结果") {
				t.Fatal("running command pretends to load a result")
			}
			tt.Advance(2 * time.Second)
			timers := 0
			for _, text := range tt.Texts() {
				if text == "4s" {
					timers++
				}
			}
			if timers != 1 {
				t.Fatalf("expected one updating timer, got %d: %v", timers, tt.Texts())
			}
			a.applyToolEvent(conv, "tool:result", map[string]any{"toolCallId": "timer", "name": name, "durationMs": 4100, "result": map[string]any{"exitCode": 0}})
			tt.Frame()
			tt.Advance(3 * time.Second)
			if !tt.HasExactText("4s") || tt.HasExactText("7s") {
				t.Fatalf("completed timer did not freeze at receipt: %v", tt.Texts())
			}
			if err := tt.Click(header); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if tt.HasExactText("4s") {
				t.Fatal("collapsed group displays elapsed time")
			}
		})
	}
}

func TestLongRunningToolsUseUnifiedLiveTiming(t *testing.T) {
	for _, tc := range []struct {
		name string
		live bool
	}{
		{"fetch", true}, {"http_request", true}, {"web_fetch", true}, {"toolexec", true}, {"mcp__lookup", true}, {"image_generate", true}, {"image_edit", true}, {"remote_transfer", true}, {"remote_read", true}, {"read", false}, {"edit", false}, {"create", false}, {"calculate", false}, {"grep", false}, {"service", false}, {"scheduled_task", false}, {"ssh_cluster", false}, {"wait", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if toolShowsLiveElapsed(tc.name, false) != tc.live {
				t.Fatal("live rule differs")
			}
			a := &desktop{}
			m := map[string]any{"name": tc.name, "toolCallId": "timer", "status": "running", "args": `{"seconds":10}`}
			conv := &conversation{ID: "live"}
			tt := ui.NewTester(func() {
				c := ui.Current()
				if m["startedAt"] == nil {
					m["startedAt"] = c.Now()
				}
				a.toolCard(conv, 0, m)
			}, 800, 400)
			defer tt.Close()
			tt.Advance(2 * time.Second)
			if tt.HasExactText("2s") != tc.live {
				t.Fatalf("unexpected live elapsed: %v", tt.Texts())
			}
			if tc.name == "wait" && !tt.HasText("8s") {
				t.Fatalf("wait lost countdown: %v", tt.Texts())
			}
			tt.Advance(2 * time.Second)
			if tt.HasExactText("4s") != tc.live {
				t.Fatalf("unexpected second tick: %v", tt.Texts())
			}
		})
	}
	if !toolShowsLiveElapsed("opaque-target", true) {
		t.Fatal("MCP envelope must always show timing")
	}
}

func TestPTCLiveTimeOnlyInExpandedGroup(t *testing.T) {
	a := &desktop{}
	m := ptcGroupCell("ptc", "timer cell", "print(1)", "running")
	m["result"] = map[string]any{}
	conv := &conversation{ID: "ptc-timer", Messages: []map[string]any{m, ptcGroupCell("peer", "peer cell", "print(2)", "success")}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.DisableAnimations()
		if m["startedAt"] == nil {
			m["startedAt"] = c.Now()
		}
		a.chatMessages(conv, 800)
	}, 800, 600)
	defer tt.Close()
	const header = "工具分组 ptc-timer-explore-0"
	if err := tt.Click(header); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * time.Second)
	if tt.HasExactText("2s") {
		t.Fatal("folded PTC has timer")
	}
	if err := tt.Click(header); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasExactText("2s") {
		t.Fatalf("PTC timer missing: %v", tt.Texts())
	}
	tt.Advance(2 * time.Second)
	if !tt.HasExactText("4s") {
		t.Fatal("PTC timer not updating")
	}
	a.applyToolEvent(conv, "tool:result", map[string]any{"name": "run_code", "toolCallId": "ptc", "durationMs": 4100, "result": map[string]any{"output": "done"}})
	tt.Frame()
	tt.Advance(2 * time.Second)
	if !tt.HasExactText("4s") || tt.HasExactText("6s") {
		t.Fatal("PTC timer did not stop on completed receipt")
	}
	if err := tt.Click(header); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasExactText("4s") {
		t.Fatal("collapsed PTC kept timer")
	}
}

func TestInterruptedExpandedCommandStopsTimerWithoutFakeLoad(t *testing.T) {
	for _, state := range []string{"cancelled", "error"} {
		t.Run(state, func(t *testing.T) {
			a := &desktop{}
			m := groupCommand("interrupted", "command", "running")
			m["result"] = map[string]any{}
			m["startedAt"] = time.Now().Add(-5 * time.Second)
			conv := &conversation{ID: "interrupted", Messages: []map[string]any{m}}
			st := conv.uiState()
			st.ToolOpen["interrupted"] = true
			tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.chatMessages(conv, 0) }, 800, 600)
			defer tt.Close()
			settleRunningToolMessages(conv, state, "stopped")
			tt.Frame()
			if toolDuration(m, toolResult(m)) < 5000 {
				t.Fatalf("terminal event lost elapsed duration: %v", m)
			}
			if tt.HasText("正在读取上下文结果") {
				t.Fatal("interrupted command without receipt shows endless loading")
			}
			elapsed := toolElapsedText("command", false, toolDuration(m, toolResult(m)))
			if !tt.HasExactText(elapsed) {
				t.Fatalf("missing frozen timer: %v", tt.Texts())
			}
			tt.Advance(3 * time.Second)
			if !tt.HasExactText(elapsed) {
				t.Fatal("timer changed after interruption")
			}
		})
	}
}

func TestToolShineSurvivesRunCompletion(t *testing.T) {
	conv := &conversation{}
	st := conv.uiState()
	now := time.Now()
	start := now.Add(-time.Second)
	st.toolShines = map[int]uikit.ActivityShine{0: {Start: start}, 1: {Start: start}, 2: {Start: now}}
	st.finishToolShine(0, now)
	settleRunningToolMessages(conv, "cancelled", "")
	if got := st.toolShine(0, "success"); got.Start != start || got.Until != start.Add(uikit.ActivityShineSweep) {
		t.Fatalf("run completion reset an existing sweep: %v", got)
	}
	if got := st.toolShine(1, "cancelled"); got.Start != start || got.Until.IsZero() {
		t.Fatalf("cancelled tool lost its sweep: %v", got)
	}
	if got := st.toolShine(2, "success"); got.Start != now || got.Until != now.Add(uikit.ActivityShineSweep) {
		t.Fatalf("short tool lost its first sweep: %v", got)
	}
}

// Complete a later call while its earlier peer is still running. The mounted
// grouped rows must show each result and freeze only the completed timer.
func TestParallelToolResultsRefreshIndividually(t *testing.T) {
	conv := &conversation{ID: "parallel-live", Busy: true, RunID: "run"}
	a := &desktop{tabs: []*conversation{conv}}
	a.applyEvent("run:attempt", map[string]any{"sessionId": conv.ID, "runId": "run"})
	emit := func(event string, i int, fields map[string]any) {
		p := map[string]any{"sessionId": conv.ID, "runId": "run", "toolBatchId": "batch", "toolCallIndex": i, "toolCallId": []string{"slow", "fast", "read"}[i], "name": []string{"command", "command", "read"}[i]}
		for k, v := range fields {
			p[k] = v
		}
		a.applyEvent(event, p)
	}
	emit("tool:start", 0, map[string]any{"args": `{"command":"slow command","purpose":"slow purpose"}`, "streaming": true})
	emit("tool:start", 1, map[string]any{"args": `{"command":"fast command","purpose":"fast purpose"}`, "streaming": true})
	emit("tool:start", 2, map[string]any{"args": `{"files":[{"path":"read.txt"}],"purpose":"fast read"}`, "streaming": true})
	st := conv.uiState()
	st.ToolOpen["read"] = true
	var initial time.Time
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		initial = ui.Current().Now()
		a.chatMessages(conv, 800)
	}, 800, 600)
	t.Cleanup(tt.Close)
	tt.Advance(2 * time.Second)
	for _, m := range conv.Messages {
		if toolState(m) != "pending" || m["startedAt"] != nil {
			t.Fatalf("queued tool started early: %v", m)
		}
	}
	if tt.HasExactText("2s") {
		t.Fatal("queued time counted as execution")
	}
	if tt.HasExactText(toolStatusLabel("pending")) {
		t.Fatal("queued tools should not display an extra status label")
	}
	for _, i := range []int{0, 1, 2} {
		emit("tool:execute", i, map[string]any{"startedAtMs": initial.Add(2 * time.Second).UnixMilli()})
	}
	tt.Frame()
	tt.Advance(2 * time.Second)
	emit("tool:result", 1, map[string]any{"durationMs": 1000, "result": map[string]any{"ok": true, "outcome": "succeeded", "data": map[string]any{"exitCode": 0}}})
	emit("tool:update", 1, map[string]any{"argsStreaming": false, "streaming": true})
	emit("tool:execute", 1, map[string]any{"startedAtMs": initial.Add(4 * time.Second).UnixMilli()})
	emit("tool:result", 2, map[string]any{"durationMs": 100, "result": map[string]any{"ok": true, "outcome": "succeeded", "data": map[string]any{"files": []any{map[string]any{"path": "read.txt", "startLine": 1, "endLine": 2}}}}})
	tt.Frame()
	tt.Advance(2 * time.Second)
	if toolState(conv.Messages[0]) != "running" || toolState(conv.Messages[1]) != "success" || toolState(conv.Messages[2]) != "success" {
		t.Fatalf("wrong individual states: %v", conv.Messages)
	}
	if timer := conv.uiState().toolShines[0]; timer.Start.IsZero() || !timer.Until.IsZero() {
		t.Fatalf("running peer lost its timer: %v", timer)
	}
	for id, state := range map[string]string{"slow": "running", "fast": "success"} {
		if row, ok := tt.AccessNamed("命令结果 " + id); !ok || row.Description != toolStatusLabel(state) {
			t.Fatalf("mounted row %s has wrong status: %+v", id, row)
		}
	}
	if !tt.HasExactText("1s") || !tt.HasExactText("4s") || !tt.HasText("read.txt") {
		t.Fatalf("individual completion not shown while peer runs: %v", tt.Texts())
	}
}

func TestFastToolShineStartsWithVisiblePurpose(t *testing.T) {
	a, conv := &desktop{}, &conversation{ID: "fast"}
	emit := func(event, id, args string) {
		p := map[string]any{"toolCallId": id, "name": "command", "args": args, "argsStreaming": event == "tool:update"}
		if event == "tool:result" {
			p["result"] = map[string]any{"ok": true}
		}
		a.applyToolEvent(conv, event, p)
	}
	emit("tool:update", "stream", `{"command":"echo","purpose":"partial`)
	st := conv.uiState()
	if !st.toolShines[0].Start.IsZero() {
		t.Fatal("invisible placeholder consumed the sweep")
	}
	emit("tool:update", "stream", `{"command":"echo","purpose":"complete"}`)
	start := st.toolShines[0].Start
	if start.IsZero() {
		t.Fatal("complete purpose did not start sweep immediately")
	}
	emit("tool:result", "stream", `{"command":"echo","purpose":"complete"}`)
	if got := st.toolShine(0, "success"); got.Start != start || got.Until != start.Add(uikit.ActivityShineSweep) {
		t.Fatalf("fast result lost its first sweep: %v", got)
	}
	emit("tool:result", "direct", `{"command":"echo","purpose":"direct result"}`)
	got := st.toolShine(1, "success")
	if got.Start.IsZero() || got.Until != got.Start.Add(uikit.ActivityShineSweep) {
		t.Fatalf("result without prior start lost its first sweep: %v", got)
	}
	emit("tool:result", "direct", `{"command":"echo","purpose":"direct result"}`)
	if st.toolShine(1, "success") != got {
		t.Fatal("duplicate receipt restarted the sweep")
	}
}
