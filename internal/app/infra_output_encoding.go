// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package app

// Console output encoding repair. Git Bash does not transcode child output:
// MSYS2 tools and git emit UTF-8, but native Windows executables (ipconfig,
// netstat, tasklist, ...) and locale-encoded runtimes (Python < 3.15 writing
// to pipes) emit bytes in the system ANSI codepage — GBK/CP936 on a stock
// zh-CN installation — through the same pipe. Those bytes are not valid UTF-8
// and previously reached the model as U+FFFD mojibake.

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// decodeConsoleOutput converts captured command output to UTF-8 text. Valid
// UTF-8 passes through unchanged, so the common case costs one validity scan.
// Decode invalid lines as GB18030 independently so a native tool's output or
// an invalid byte cannot corrupt unrelated, valid UTF-8 lines.
// Non-GBK invalid bytes decode to replacement characters, no worse than the
// previous lossy pass-through.
func decodeConsoleOutput(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	var out strings.Builder
	for _, line := range strings.SplitAfter(s, "\n") {
		out.WriteString(decodeConsoleLine(line))
	}
	return out.String()
}

func decodeConsoleLine(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	// 纯 UTF-8 输出在「末尾」被切开（缓冲区写入截断、spill、保留头部的切片）
	// 不是 GBK：若无效字节恰好构成一个尾部未终结序列，且剥除后其余全部
	// 有效，则按 UTF-8 返回（丢的只是至多 3 个不可显示字节）。注意方向——
	// 取「最后 N 字节」坏的是开头，不在本函数职责内，各截尾点在切片时就用
	// service.AlignRuneStart 对齐了。其余情况（含真正的 GBK 输出）不受影响，
	// 继续走 GB18030。
	if b := []byte(s); len(b) > 0 {
		if n := incompleteTrailingUTF8Len(b); n > 0 && utf8.Valid(b[:len(b)-n]) {
			return string(b[:len(b)-n])
		}
	}
	decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes([]byte(s))
	if err != nil || len(decoded) == 0 {
		return s
	}
	return string(decoded)
}

// transcodeSpillFileForRead rewrites the command full-output spill file as
// UTF-8 in place when the file is not valid UTF-8, so `read` — which rejects
// non-UTF-8 text with E_NOT_UTF8 — can open the complete output on
// codepage-936 systems. Valid files are left byte-identical.
func transcodeSpillFileForRead(path string) error {
	valid, err := fileIsUTF8(path)
	if err != nil || valid {
		return err
	}
	src, err := os.Open(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(sameDir(path), "ally-run-*.utf8")
	if err != nil {
		src.Close()
		return err
	}
	tmpName := tmp.Name()
	reader := bufio.NewReader(src)
	var copyErr error
	for {
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			if _, copyErr = io.WriteString(tmp, decodeConsoleLine(line)); copyErr != nil {
				break
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				copyErr = readErr
			}
			break
		}
	}
	// Close both handles before the rename: on Windows renaming over an open
	// file fails with a sharing violation.
	srcErr := src.Close()
	tmpErr := tmp.Close()
	if copyErr != nil || srcErr != nil || tmpErr != nil {
		_ = os.Remove(tmpName)
		return errors.Join(copyErr, srcErr, tmpErr)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// fileIsUTF8 reports whether the whole file is valid UTF-8 without loading it
// into memory. Chunks are validated with at most a 3-byte partial-sequence
// carry between reads, so a chunk boundary split mid-character cannot
// misreport valid UTF-8 as invalid; the final carry is validated whole at EOF,
// which also rejects a file whose last character was cut off.
func fileIsUTF8(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	chunk := make([]byte, 64*1024)
	scan := make([]byte, 0, len(chunk)+3)
	var carry []byte
	for {
		n, readErr := f.Read(chunk)
		if n > 0 {
			scan = append(scan[:0], carry...)
			scan = append(scan, chunk[:n]...)
			drop := 0
			if readErr == nil {
				drop = incompleteTrailingUTF8Len(scan)
			}
			if !utf8.Valid(scan[:len(scan)-drop]) {
				return false, nil
			}
			carry = append(carry[:0], scan[len(scan)-drop:]...)
		}
		if readErr != nil {
			if readErr != io.EOF {
				return false, readErr
			}
			// EOF: a leftover carry is a truncated final character.
			return len(carry) == 0, nil
		}
	}
}

// incompleteTrailingUTF8Len reports how many trailing bytes of p form an
// unterminated multi-byte UTF-8 sequence. Complete and invalid sequences
// report 0.
func incompleteTrailingUTF8Len(p []byte) int {
	for i := len(p) - 1; i >= 0 && i >= len(p)-3; i-- {
		c := p[i]
		if c < 0x80 {
			return 0
		}
		if c&0xC0 == 0x80 {
			continue // continuation byte, look further back
		}
		var want int
		switch {
		case c&0xE0 == 0xC0:
			want = 2
		case c&0xF0 == 0xE0:
			want = 3
		case c&0xF8 == 0xF0:
			want = 4
		default:
			return 0
		}
		if len(p)-i < want {
			return len(p) - i
		}
		return 0
	}
	return 0
}

func sameDir(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' || path[i] == '\\' {
			return path[:i]
		}
	}
	return "."
}
