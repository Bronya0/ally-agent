// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestToolDetailOnlyMountedWhileOpen(t *testing.T) {
	for _, tc := range []struct {
		name, raw, detail string
		result            map[string]any
	}{
		{"service", `{"action":"read","name":"logs"}`, "hidden output", map[string]any{"output": "hidden output"}},
		{"scheduled_task", `{"action":"list"}`, "hidden task", map[string]any{"tasks": []any{map[string]any{"name": "hidden task"}}}},
		{"ssh_cluster", `{}`, "hidden server", map[string]any{"servers": []any{map[string]any{"alias": "hidden server"}}}},
		{"delete", `{"paths":["removed.txt"]}`, "removed.txt", map[string]any{"paths": []any{map[string]any{"path": "removed.txt", "ok": true}}}},
		{"remote_delete_path", `{"paths":["/tmp/removed.txt"]}`, "/tmp/removed.txt", map[string]any{"results": []any{map[string]any{"path": "/tmp/removed.txt", "ok": true}}}},
		{"render_html", `{"title":"page","html":"<p>hidden html</p>"}`, "hidden html", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := map[string]any{"role": "tool_call", "toolCallId": "lazy", "name": tc.name, "args": tc.raw, "status": "success", "result": tc.result}
			conv := &conversation{ID: "lazy", Messages: []map[string]any{m}}
			a := &desktop{tabs: []*conversation{conv}, prefs: defaultPrefs()}
			tt := ui.NewTester(func() {
				c := ui.Current()
				c.SetTheme(a.theme())
				c.DisableAnimations()
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.chatMessages(conv, 0) })
			}, 800, 650)
			defer tt.Close()
			for step := 0; step < 3; step++ {
				if step != 0 {
					if err := tt.Click("工具详情 lazy"); err != nil {
						t.Fatal(err)
					}
				}
				if tc.name == "render_html" {
					if strings.Contains(strings.Join(tt.Texts(), " "), tc.detail) || len(a.previewRequests) != 1-step%2 {
						t.Fatalf("step %d: previews=%d texts=%v", step, len(a.previewRequests), tt.Texts())
					}
					continue
				}
				wantOpen := step == 1
				if tc.name == "delete" || tc.name == "remote_delete_path" || tc.name == "ssh_cluster" {
					wantOpen = !wantOpen
				}
				if tt.HasText(tc.detail) != wantOpen {
					t.Fatalf("step %d: %v", step, tt.Texts())
				}
				if !wantOpen && len(a.previewRequests) > 0 {
					t.Fatal("closed card requested a WebView")
				}
			}
		})
	}
}

func TestToolHeaderAvoidsDetailArguments(t *testing.T) {
	for _, tc := range []struct{ name, key, raw string }{
		{"render_html", "html", `{"title":"page","purpose":"todo","html":"detail"}`},
		{"run_code", "code", `{"description":"todo","code":"detail"}`},
		{"micro_compact", "trims", `{"purpose":"todo","trims":[{"id":"a","reason":"detail"}]}`},
		{"scheduled_task", "instruction", `{"purpose":"todo","instruction":"detail"}`},
		{"delete", "paths", `{"purpose":"todo","paths":["detail"]}`},
	} {
		m := map[string]any{"name": tc.name, "args": tc.raw}
		args := toolCardArgs(tc.name, m, false)
		if args[tc.key] != nil || toolPurpose(m, args) != "todo" {
			t.Fatalf("%s header: %v", tc.name, args)
		}
	}
}

func BenchmarkMicrocompactHeader(b *testing.B) {
	raw := `{"purpose":"清理","trims":[` + strings.TrimSuffix(strings.Repeat(`{"id":"a","reason":"`+strings.Repeat("x", 256)+`"},`, 40), ",") + `]}`
	m := map[string]any{"name": "micro_compact", "args": raw, "body": "// micro_compact | cleared=40 | freed=106000"}
	for _, mode := range []string{"decodeAll", "headerOnly"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				var args map[string]any
				if mode == "decodeAll" {
					args = parseToolArgs(raw)
				} else {
					args = toolCardArgs("micro_compact", m, false)
				}
				if toolPurpose(m, args) != "清理" || microcompactSummary(m, args) == "" {
					b.Fatal("missing summary")
				}
			}
		})
	}
}

func TestToolGroupDefersCommandTextUntilPurposeOpens(t *testing.T) {
	m := map[string]any{"role": "tool_call", "name": "command", "toolCallId": "cmd", "args": `{"purpose":"check","command":"echo secret"}`}
	conv := &conversation{ID: "group", Messages: []map[string]any{m}}
	a := &desktop{}
	tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.chatMessages(conv, 700) }, 700, 400)
	defer tt.Close()
	if !tt.HasText("check") || tt.HasText("echo secret") {
		t.Fatal("eager command text")
	}
	if err := tt.Click("命令结果 cmd"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("echo secret") {
		t.Fatal("missing expanded command")
	}
}
