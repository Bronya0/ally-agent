// SPDX-License-Identifier: GPL-3.0-only
package diagnostics

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMemoryCapture(t *testing.T) {
	root := t.TempDir()
	dir, err := capture(root, map[string]int{"tabs": 2})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(dir) != root || !strings.HasPrefix(filepath.Base(dir), "ally-memory-") {
		t.Fatalf("unexpected export directory: %s", dir)
	}
	for _, name := range []string{"memory.json", "heap.pprof", "allocs.pprof", "goroutine.pprof"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Size() == 0 {
			t.Fatalf("missing or empty profile %s: %v", name, err)
		}
	}
}
