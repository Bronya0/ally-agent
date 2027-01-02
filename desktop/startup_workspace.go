// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	backend "ally-dev/internal/app"
	"os"
)

// startupWorkspace uses the same history as both workspace menus, including a
// recent workspace that has never had a saved conversation.
func startupWorkspace(recent []string, sessions []backend.SessionIndexEntry, fallback string) string {
	// A valid recent workspace is the common case. Do not enumerate all
	// saved sessions merely to decide which folder the first tab opens.
	seen := make(map[string]bool)
	usable := func(root string) bool {
		if !historyWorkspace(root) {
			return false
		}
		key := workspaceKey(root)
		if seen[key] {
			return false
		}
		seen[key] = true
		info, err := os.Stat(root)
		// A temporarily inaccessible location should not be silently forgotten.
		return err == nil && info.IsDir() || err != nil && !os.IsNotExist(err)
	}
	for _, root := range recent {
		if usable(root) {
			return root
		}
	}
	for _, entry := range sessions {
		if usable(entry.Workspace) {
			return entry.Workspace
		}
	}
	return fallback
}
