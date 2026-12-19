// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"strings"
	"testing"
)

func TestBuiltinToolSettingsLabelEveryRegisteredTool(t *testing.T) {
	for _, tool := range backend.NewApp().ListTools() {
		if !isBuiltinToolEntry(tool) {
			continue
		}
		if label := builtinToolLabel(tool.Name); strings.TrimSpace(label) == "" || strings.EqualFold(label, tool.Name) {
			t.Errorf("built-in %q has no readable settings title: %q", tool.Name, label)
		}
	}
}
