// SPDX-License-Identifier: GPL-3.0-only
package memory

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

type cacheTestRuntime string

func (r cacheTestRuntime) MemoriesDir() string { return string(r) }

func TestParseMemoryFrontmatterWithUTF8BOM(t *testing.T) {
	if description, body := ParseMarkdown("\uFEFF---\r\ndescription: fixture\r\n---\r\nTest"); description != "fixture" || body != "Test" {
		t.Fatalf("frontmatter did not survive UTF-8 BOM: %q / %q", description, body)
	}
}

func TestIndexCacheKeepsMemoryRootsSeparate(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	ts := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, dir := range []string{first, second} {
		if err := os.Chtimes(dir, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	cache := &indexCache{}
	cache.Store(ListResult{Dir: filepath.ToSlash(first)}, cacheTestRuntime(first))
	if _, ok := cache.Lookup(cacheTestRuntime(first)); !ok {
		t.Fatal("cache missed the original, unchanged directory")
	}
	if _, ok := cache.Lookup(cacheTestRuntime(second)); ok {
		t.Fatal("cache returned another directory's index")
	}
	if err := os.Chtimes(first, ts.Add(-time.Hour), ts.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, ok := cache.Lookup(cacheTestRuntime(first)); ok {
		t.Fatal("cache retained an index after directory mtime moved backwards")
	}
}
