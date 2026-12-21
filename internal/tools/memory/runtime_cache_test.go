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

func TestListReportsBytesOfLinkedMarkdown(t *testing.T) {
	root := t.TempDir()
	const text = "---\ndescription: the memory\n---\nsome text\n"
	if err := os.WriteFile(filepath.Join(root, "body.txt"), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("body.txt", filepath.Join(root, "note.md")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	list, err := List(cacheTestRuntime(root))
	if err != nil || len(list.Memories) != 1 || list.Memories[0].Size != int64(len(text)) || list.Memories[0].Description != "the memory" {
		t.Fatalf("link metadata must describe the same bytes as the index: %+v, %v", list, err)
	}
}

func TestMemoryFrontmatterNeedsWholeDelimiterLines(t *testing.T) {
	for _, text := range []string{
		"-----\n- language: 中文\n-----\n- style: short",
		"---\n- language: 中文\n----\n- style: short",
	} {
		if desc, body := ParseMarkdown(text); desc != "" || body != text {
			t.Errorf("ordinary Markdown changed: desc %q, body %q", desc, body)
		}
	}
	if desc, body := ParseMarkdown("--- \r\ndescription: sample\r\n--- \r\n\ntext"); desc != "sample" || body != "\ntext" {
		t.Errorf("lost header or changed body: desc %q, body %q", desc, body)
	}
}

func TestIndexCacheInvalidatesNestedMemoryChanges(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "project")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	// Make the timestamps deterministic on filesystems with coarse resolution.
	old := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(nested, old, old); err != nil {
		t.Fatal(err)
	}
	rt := cacheTestRuntime(root)
	cache := &indexCache{}
	result, err := List(rt)
	if err != nil {
		t.Fatal(err)
	}
	cache.Store(result, rt)
	if _, ok := cache.Lookup(rt); !ok {
		t.Fatal("cache missed unchanged directory")
	}
	if err := os.WriteFile(filepath.Join(nested, "new.md"), []byte("---\ndescription: nested memory\n---\nbody"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := cache.Lookup(rt); ok {
		t.Fatal("cache accepted stale index after memory added to an existing subdirectory")
	}
	result, err = List(rt)
	if err != nil || len(result.Memories) != 1 || result.Memories[0].Description != "nested memory" {
		t.Fatalf("unexpected new memory: %+v, %v", result, err)
	}
	cache.Store(result, rt)
	if _, ok := cache.Lookup(rt); !ok {
		t.Fatal("cache missed refreshed directory")
	}
}
