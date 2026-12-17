// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package service

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRollingBufferRetainsLatest128KiB(t *testing.T) {
	buffer := NewRollingBuffer(OutputLimit)
	first := strings.Repeat("a", 128*1024)
	_, _ = buffer.Write([]byte(first))
	_, _ = buffer.Write([]byte("latest"))
	output, total, truncated := buffer.Snapshot()
	if want := first[len("latest"):] + "latest"; output != want {
		t.Fatalf("buffer must retain exactly the latest 128 KiB, got %d bytes", len(output))
	}
	if total != int64(len(first)+len("latest")) || !truncated {
		t.Fatalf("lifetime output count must survive clipping: total=%d truncated=%v", total, truncated)
	}
}

func TestRollingBufferTailSnapshot(t *testing.T) {
	for _, text := range []string{
		strings.Repeat("a", OutputLimit) + "latest",
		"abc中文中文",
		string([]byte{0xD6, 0xD0, 0xCE, 0xC4, 0xD6, 0xD0}),
		"short",
		"",
	} {
		buffer := NewRollingBuffer(OutputLimit)
		_, _ = buffer.Write([]byte(text))
		full, total, truncated := buffer.Snapshot()
		for _, limit := range []int{-1, 0, 4, 10, OutputPreview} {
			got, gotTotal, gotTruncated := buffer.TailSnapshot(limit)
			if got != TailString(full, limit) || gotTotal != total || gotTruncated != truncated {
				t.Fatalf("tail limit %d: got %q (%d, %v), want %q (%d, %v)", limit, got, gotTotal, gotTruncated, TailString(full, limit), total, truncated)
			}
		}
		preview, _, _ := buffer.TailSnapshot(4)
		_, _ = buffer.Write([]byte(strings.Repeat("z", OutputLimit)))
		if preview != TailString(full, 4) {
			t.Fatal("a snapshot must not alias the mutable rolling buffer")
		}
	}
}

var rollingSnapshotSink string

func BenchmarkRollingBufferSnapshot(b *testing.B) {
	buffer := NewRollingBuffer(OutputLimit)
	_, _ = buffer.Write([]byte(strings.Repeat("x", OutputLimit)))
	for _, check := range []struct {
		name  string
		limit int
	}{{"full", 0}, {"preview", OutputPreview}} {
		b.Run(check.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				rollingSnapshotSink, _, _ = buffer.TailSnapshot(check.limit)
			}
		})
	}
}

// TestTailStringKeepsRuneBoundaries 锁定截尾的字符边界契约：按字节切会让尾巴以
// 半个多字节字符开头，进请求 JSON 时变成 U+FFFD（中文日志 3 字节/字，约 2/3 的
// 切割点都落在字符中间）。非 UTF-8 输入（GBK 日志、二进制）必须原样返回字节。
func TestTailStringKeepsRuneBoundaries(t *testing.T) {
	// "abc" + 4 个汉字 = 15 字节；截 10 字节正好落在第 2 个字中间。
	zh := "abc中文中文"
	tail := TailString(zh, 10)
	if !utf8.ValidString(tail) {
		t.Fatalf("tail must stay valid UTF-8, got %q", tail)
	}
	if tail != "文中文" {
		t.Fatalf("expected the partial rune to be dropped, got %q", tail)
	}
	if len(tail) > 10 {
		t.Fatalf("tail must not exceed the limit, got %d bytes", len(tail))
	}

	// 不需要回退的情况保持原有的按字节语义。
	if got := TailString("abcdef", 3); got != "def" {
		t.Fatalf("ascii tail changed: %q", got)
	}
	if got := TailString("abc", 3); got != "abc" {
		t.Fatalf("short input must pass through: %q", got)
	}
	if got := TailString("abc", 0); got != "abc" {
		t.Fatalf("non-positive limit must pass through: %q", got)
	}
	if got := TailString("中文中文", 6); got != "中文" {
		t.Fatalf("an aligned cut must be untouched: %q", got)
	}

	// 非 UTF-8（GBK 的「中文」= D6 D0 CE C4）：原样返回，字节不丢。
	gbk := string([]byte{0xD6, 0xD0, 0xCE, 0xC4, 0xD6, 0xD0})
	if got, want := TailString(gbk, 4), string([]byte{0xCE, 0xC4, 0xD6, 0xD0}); got != want {
		t.Fatalf("non-UTF-8 tail must keep its bytes: got % x want % x", got, want)
	}
}

func TestRollingBufferAlignsActualCutsOnly(t *testing.T) {
	b := NewRollingBuffer(5)
	_, _ = b.Write([]byte("hello"))
	if text, total, truncated := b.Snapshot(); text != "hello" || total != 5 || truncated {
		t.Fatalf("exact fit must not be reported as clipped: %q %d %v", text, total, truncated)
	}
	for _, chunks := range [][]string{
		{"中文"}, {"中", "文"}, {"prefix中", "文"}, {"prefix\xe4", "\xb8\xad文"},
	} {
		log := NewRollingBuffer(5)
		for _, chunk := range chunks {
			_, _ = log.Write([]byte(chunk))
		}
		if text, total, truncated := log.Snapshot(); text != "文" || total != int64(len(strings.Join(chunks, ""))) || !truncated {
			t.Errorf("UTF-8 cut must not corrupt the rest of the snapshot: % x %d %v", text, total, truncated)
		}
	}
	// The latest window starts at the last byte of a four-byte rune.
	restored := NewRollingBuffer(4)
	const text = "prefix🚀文"
	restored.Restore([]byte(text), int64(len(text)), false)
	if got, total, clipped := restored.Snapshot(); got != "文" || total != int64(len(text)) || !clipped {
		t.Errorf("restored output: % x %d %v", got, total, clipped)
	}
	// A complete GBK character is not a split UTF-8 rune, even when
	// its lead byte could look like a UTF-8 continuation byte.
	for _, gbk := range []string{"\xd6\xd0 ok", "\x81\x40 ok"} {
		if tail := TailString("prefix"+gbk, len(gbk)); tail != gbk {
			t.Errorf("lost GBK bytes: got % x, want % x", tail, gbk)
		}
		log := NewRollingBuffer(len(gbk))
		_, _ = log.Write([]byte("prefix"))
		_, _ = log.Write([]byte(gbk))
		if text, _, _ := log.Snapshot(); text != gbk {
			t.Errorf("lost GBK bytes after rollover: got % x, want % x", text, gbk)
		}
	}
}

func TestTailStringEntireCutIsPartialRune(t *testing.T) {
	for _, r := range []string{"é", "中", "🚀"} {
		for n := 1; n < len(r); n++ {
			if got := TailString("log"+r, n); got != "" {
				t.Errorf("last %d bytes of %q contain no complete rune: got % x", n, r, got)
			}
		}
		if got := TailString("log"+r, len(r)); got != r {
			t.Errorf("exact fit %q: got % x", r, got)
		}
	}
	if got := TailString("log\x81\x81", 1); got != "\x81" {
		t.Errorf("lost non UTF-8 bytes: % x", got)
	}
}
