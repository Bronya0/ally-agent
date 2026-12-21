//go:build ally_explorer

// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// Verify the native tree preserves its semantic hierarchy and row layout.
// Exact pixel colors and the old Outline implementation are not contracts.
func TestOnDemandExplorerRowStyle(t *testing.T) {
	a, tt := explorerInteraction(t)
	dir, ok := tt.AccessByRole(ui.RoleTreeItem, "src")
	if !ok || !dir.Expandable || !dir.Expanded {
		t.Fatalf("missing expanded directory row: %+v", dir)
	}
	file, ok := tt.AccessByRole(ui.RoleTreeItem, "app.go")
	if !ok || file.Expandable || file.Level != dir.Level+1 {
		t.Fatalf("file has the wrong accessible hierarchy: %+v", file)
	}
	if file.Bounds.Y < dir.Bounds.Y+dir.Bounds.H-1 || file.Bounds.H <= 0 {
		t.Fatalf("directory and file rows overlap: %+v %+v", dir.Bounds, file.Bounds)
	}
	clickRow(t, tt, "docs")
	if !a.expandedFiles().Has("docs") || a.fileChosenPath() != "docs" {
		t.Fatal("directory row is no longer interactive")
	}
}
