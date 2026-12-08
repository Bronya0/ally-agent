// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"testing"
)

// A failed asset load must not silently fall back to the old navigation artwork.
func TestNavigationIconArtworkUsesSharedSource(t *testing.T) {
	for _, name := range []string{"skills", "models", "tasks", "plugins", "folderopen"} {
		icon := originalRailIcons[name]
		if icon == nil {
			t.Fatalf("navigation artwork %q was not loaded", name)
		}
		if iconImage(name) != icon {
			t.Fatalf("navigation artwork %q is not the shared action source", name)
		}
		if w, h := icon.Size(); w != 24 || h != 24 {
			t.Fatalf("navigation artwork %q has size %vx%v, want 24x24", name, w, h)
		}
	}
}
