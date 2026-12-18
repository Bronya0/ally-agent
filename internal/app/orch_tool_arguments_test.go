// SPDX-License-Identifier: GPL-3.0-only
package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestMalformedToolArraysAreRejectedWithoutWriting(t *testing.T) {
	app := newIsolatedTestApp(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := ConfigState{Workspace: dir}
	for _, tc := range []struct{ name, args string }{
		{"read", `{"files":"[{\"path\":\"sample.txt\"}]"}`},
		{"edit", `{"path":"sample.txt","changes":"[{\"oldText\":\"original\",\"newText\":\"changed\"}]"}`},
		{"edit", `{"path":"sample.txt","changes":{"oldText":"original","newText":"changed"}}`},
	} {
		result := app.executeTool(context.Background(), cfg, "test", tc.name, []byte(tc.args))
		if result.OK || result.ErrorCode != "E_BAD_ARGS" {
			t.Fatalf("%s: %+v", tc.name, result)
		}
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != "original" {
		t.Fatalf("file changed: %q %v", content, err)
	}
}
