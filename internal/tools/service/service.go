// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
// Package service holds pure helpers for the service tool: a
// thread-safe rolling output buffer.
//
// Nothing here may depend on App state, ConfigState, or *App receivers.
// App-owned orchestration (process lifecycle, output streaming, service
// registry) stays in internal/app.
package service

import (
	"math"
	"strings"
	"sync"
	"unicode/utf8"
)

// Output limits used by the app layer while managing a service.
const (
	OutputLimit   = 128 * 1024
	OutputPreview = 8 * 1024
	MaxActive     = 32
)

// RollingBuffer is a thread-safe byte buffer that exposes at most `limit` bytes
// of the most recent output. Writes beyond the limit drop the oldest bytes and
// mark the buffer as truncated. It is safe for concurrent use.
type RollingBuffer struct {
	mu        sync.Mutex
	buf       []byte
	head      int // oldest byte; nonzero only when storage is full
	limit     int
	total     int64
	truncated bool
}

// NewRollingBuffer returns a buffer that retains the last `limit` bytes.
func NewRollingBuffer(limit int) *RollingBuffer {
	return &RollingBuffer{limit: max(0, limit)}
}

// Keep up to three bytes before the visible window to tell whether the
// first retained byte actually belonged to a split UTF-8 rune.
func (b *RollingBuffer) storageLimit() int {
	const extra = utf8.UTFMax - 1
	return min(b.limit, math.MaxInt-extra) + extra
}

// Write appends p to the buffer, dropping older bytes if needed.
func (b *RollingBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.total += int64(len(p))
	if b.limit <= 0 {
		return len(p), nil
	}
	b.truncated = b.truncated || len(p) > b.limit-len(b.buf)
	keep := b.storageLimit()
	if len(p) >= keep {
		b.buf = append(b.buf[:0], p[len(p)-keep:]...)
		b.head = 0
		return len(p), nil
	}
	// Grow lazily, then overwrite only the bytes that leave the window.
	n := min(keep-len(b.buf), len(p))
	b.buf = append(b.buf, p[:n]...)
	if rest := p[n:]; len(rest) > 0 {
		written := copy(b.buf[b.head:], rest)
		b.head += written
		if b.head == keep {
			b.head = copy(b.buf, rest[written:])
		}
	}
	return len(p), nil
}

// String returns the current buffered output as a string.
func (b *RollingBuffer) String() string {
	output, _, _ := b.Snapshot()
	return output
}

// Snapshot returns the current buffered output, the total bytes ever written,
// and whether the buffer was truncated.
func (b *RollingBuffer) Snapshot() (string, int64, bool) {
	return b.TailSnapshot(0)
}

// TailSnapshot copies only the requested recent bytes, rather than slicing a
// full snapshot whose backing string would stay live with a small preview.
// A non-positive limit returns the entire retained buffer. Total and truncated
// describe the rolling buffer, not the smaller preview window.
func (b *RollingBuffer) TailSnapshot(limit int) (string, int64, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if limit <= 0 || limit > b.limit {
		limit = b.limit
	}
	n := min(len(b.buf), limit)
	if n == 0 {
		return "", b.total, b.truncated
	}
	if n < len(b.buf) && !utf8.RuneStart(b.buf[b.tailStart(n)]) {
		n += min(utf8.UTFMax-1, len(b.buf)-n)
	}
	start := b.tailStart(n)
	if n <= len(b.buf)-start {
		return TailString(string(b.buf[start:start+n]), limit), b.total, b.truncated
	}
	var tail strings.Builder
	tail.Grow(n)
	tail.Write(b.buf[start:])
	tail.Write(b.buf[:b.head])
	return TailString(tail.String(), limit), b.total, b.truncated
}

func (b *RollingBuffer) tailStart(n int) int {
	start := b.head - n
	if start < 0 {
		start += len(b.buf)
	}
	return start
}

// Restore replaces the buffer state with the given output. Used when
// restoring service history on startup.
func (b *RollingBuffer) Restore(output []byte, total int64, truncated bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(output) > b.limit {
		output = output[max(0, len(output)-b.storageLimit()):]
		truncated = true
	}
	b.buf = append(b.buf[:0], output...)
	b.head = 0
	b.total = max(total, int64(min(len(output), b.limit)))
	b.truncated = truncated
}

// TailString returns the last `limit` bytes of s, with the cut aligned to a
// rune boundary (see AlignRuneStart). If limit <= 0 or s is shorter than
// limit, s is returned unchanged.
func TailString(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	// If not even the last rune fits, all retained bytes are continuations.
	// AlignRuneStart alone cannot distinguish this case from a raw GBK tail.
	if limit < utf8.UTFMax {
		if _, size := utf8.DecodeLastRuneInString(s); size > limit {
			return ""
		}
	}
	tail := s[len(s)-limit:]
	aligned := AlignRuneStart(tail)
	// A GBK lead byte can also look like a UTF-8 continuation. Require
	// a complete UTF-8 rune spanning the cut, not just a valid suffix.
	if dropped := len(tail) - len(aligned); dropped > 0 {
		if _, size := utf8.DecodeLastRuneInString(s[:len(s)-len(aligned)]); size > dropped {
			return aligned
		}
	}
	return tail
}

// AlignRuneStart repairs a tail produced by a byte-boundary cut: such a tail can
// begin in the middle of a multi-byte character, and that leading partial rune
// makes the whole string invalid UTF-8 — callers that then guess the encoding
// (decodeConsoleOutput's GB18030 fallback) or JSON-encode it turn readable text
// into mojibake (zh-CN logs land on a mid-character cut roughly two times out of
// three). Without the preceding bytes this is necessarily a heuristic:
// remove only leading continuation bytes followed by valid UTF-8. Call
// TailString instead when the original bytes are available.
func AlignRuneStart(tail string) string {
	n := 0
	for n < len(tail) && n < utf8.UTFMax-1 && !utf8.RuneStart(tail[n]) {
		n++
	}
	if n > 0 && n < len(tail) && utf8.ValidString(tail[n:]) {
		return tail[n:]
	}
	return tail
}
