// SPDX-License-Identifier: GPL-3.0-only
package desktop

import "testing"

func TestToolElapsedPolicy(t *testing.T) {
	for _, name := range []string{"command", "bash", "remote_read", "remote_edit", "remote_create_file", "remote_delete_path", "remote_run_command", "remote_transfer", "fetch", "http_request", "web_fetch", "run_code", "toolexec", "mcp__lookup", "image_generate", "image_edit", "wait"} {
		if got := toolElapsedText(name, false, 37); got != "<1s" {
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
		toolElapsedText("unknown", true, 37) != "<1s" {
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
		{"fetch", 37, "<1s"}, {"remote_read", 37, "<1s"},
		{"run_code", 2000, "2s"}, {"command", 37, "<1s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := map[string]any{"name": tc.name, "toolCallId": "timing", "status": "success", "result": map[string]any{"durationMs": tc.ms}}
			tt := compactToolView(&desktop{}, msg)
			defer tt.Close()
			if tc.want == "" {
				if tt.HasExactText("<1s") || tt.HasExactText("2s") {
					t.Fatalf("unnecessary timing: %v", tt.Texts())
				}
			} else if !tt.HasExactText(tc.want) {
				t.Fatalf("missing %s: %v", tc.want, tt.Texts())
			}
		})
	}
}
