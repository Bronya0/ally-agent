// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	toolshared "ally-dev/internal/tools/shared"
)

func TestBuiltinToolIcons(t *testing.T) {
	for _, tool := range toolshared.Builtins() {
		if tool.Function == nil {
			continue
		}
		name := tool.Function.Name
		glyph := toolIconName(name)
		if glyph == "toolbox" || compactToolIcons[glyph] == nil {
			t.Errorf("built-in tool %q has no dedicated glyph: %q", name, glyph)
		}
	}
	for _, names := range [][]string{
		{"read", "batch_read", "remote_read"},
		{"command", "bash"},
		{"list", "list_files"},
		{"toolexec", "mcp__example"},
		{"micro_compact", "microcompact"},
	} {
		for _, name := range names[1:] {
			if toolIconName(name) != toolIconName(names[0]) {
				t.Errorf("%q and %q should share a glyph", name, names[0])
			}
		}
	}
	if glyph := toolIconName("remote_run_command"); glyph != "ssh" || compactToolIcons[glyph] == nil || compactToolIcons[glyph] != iconImage("ssh") {
		t.Fatal("SSH command must reuse the navigation glyph")
	}
	for _, name := range []string{"run_code", "future_tool", "remote_run_command"} {
		glyph := toolIconName(name)
		if compactToolIcons[glyph] == nil {
			t.Errorf("%q has no glyph: %q", name, glyph)
		}
	}
}
