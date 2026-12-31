// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
package read

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	toolerrors "ally-dev/internal/tools/shared"
)

func TestEncodeLikeRejectsUnreadableResults(t *testing.T) {
	for _, tc := range []struct {
		name     string
		original []byte
		text     string
	}{
		{"UTF16LE ambiguous text", utf16LE("a\n汉字\n"), "汉字"},
		{"UTF16LE insufficient NUL cues", utf16LE("a\n汉字\n"), "汉字\n"},
		{"UTF16BE ambiguous text", utf16BE("a\n汉字\n"), "汉字"},
		{"UTF8 binary NUL", []byte("old\n"), "a\x00b"},
		{"UTF8 mistaken for UTF16", []byte("old\n"), "a\x00b\x00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, err := EncodeLike(tc.original, tc.text)
			if toolerrors.Code(err) != "E_EDIT_ENCODING" || data != nil {
				t.Fatalf("unreadable result must be refused before write: bytes=%x err=%v", data, err)
			}
		})
	}
}

func TestEncodeLikeAllowsBOMMarkedChineseOnlyUTF16(t *testing.T) {
	for _, le := range []bool{true, false} {
		original := append([]byte{0xfe, 0xff}, utf16BE("a\n汉字\n")...)
		if le {
			original = append([]byte{0xff, 0xfe}, utf16LE("a\n汉字\n")...)
		}
		encoded, err := EncodeLike(original, "汉字\n")
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := DecodeTextBytes(encoded)
		if err != nil || string(decoded) != "汉字\n" {
			t.Fatalf("readable UTF16 was changed/refused: LE=%v text=%q err=%v", le, decoded, err)
		}
	}
}

func TestEncodeLikePreservesUTF16EncodingAndBOM(t *testing.T) {
	for _, le := range []bool{true, false} {
		for _, bom := range []bool{true, false} {
			var original, want []byte
			if le {
				original = utf16LE("a\r\n中文😀\r\n")
				want = utf16LE("b\r\n中文😀\r\n")
			} else {
				original = utf16BE("a\r\n中文😀\r\n")
				want = utf16BE("b\r\n中文😀\r\n")
			}
			if bom {
				prefix := []byte{0xfe, 0xff}
				if le {
					prefix = []byte{0xff, 0xfe}
				}
				original = append(append([]byte{}, prefix...), original...)
				want = append(append([]byte{}, prefix...), want...)
			}
			actual, err := EncodeLike(original, "b\n中文😀\n")
			if err != nil || !bytes.Equal(actual, want) {
				t.Fatalf("LE=%v BOM=%v: got %x want %x err=%v", le, bom, actual, want, err)
			}
		}
	}
}

func TestEncodeLikeWithDecodedMatchesReadSnapshot(t *testing.T) {
	for _, tc := range []struct {
		original, disk, decoded []byte
	}{
		{[]byte("\uFEFFone\r\n"), []byte("\uFEFFtwo\r\n"), []byte("\uFEFFtwo\r\n")},
		{[]byte("one\r"), []byte("two\r"), []byte("two\r")},
		{append([]byte{0xff, 0xfe}, utf16LE("one\r\n")...), append([]byte{0xff, 0xfe}, utf16LE("two\r\n")...), []byte("two\r\n")},
	} {
		disk, decoded, err := EncodeLikeWithDecoded(tc.original, "two\n")
		if err != nil || !bytes.Equal(disk, tc.disk) || !bytes.Equal(decoded, tc.decoded) {
			t.Fatalf("source %x: disk=%x decoded=%x err=%v", tc.original, disk, decoded, err)
		}
		reopened, err := DecodeTextBytes(disk)
		if err != nil || !bytes.Equal(decoded, reopened) {
			t.Fatalf("snapshot changed after reopening: %x != %x, %v", decoded, reopened, err)
		}
	}
}

func TestNormalizeTextStripsBOMAndReportsIt(t *testing.T) {
	cases := []struct {
		name   string
		data   []byte
		want   string
		ending string
		hadBOM bool
	}{
		{"no bom lf", []byte("a\nb\n"), "a\nb\n", "LF", false},
		{"bom lf", []byte("\uFEFFa\nb\n"), "a\nb\n", "LF", true},
		{"bom crlf", []byte("\uFEFFa\r\nb\r\n"), "a\nb\n", "CRLF", true},
		{"bom only", []byte("\uFEFF"), "", "LF", true},
		{"cr only", []byte("a\rb\r"), "a\nb\n", "CR", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ending, hadBOM := NormalizeText(c.data)
			if got != c.want || ending != c.ending || hadBOM != c.hadBOM {
				t.Fatalf("NormalizeText(%q) = (%q, %q, %v), want (%q, %q, %v)",
					c.data, got, ending, hadBOM, c.want, c.ending, c.hadBOM)
			}
		})
	}
}

func TestCountLinesMatchesSplitLines(t *testing.T) {
	for _, tc := range []struct {
		text     string
		count    int
		trailing bool
	}{
		{"", 0, false},
		{"one", 1, false},
		{"one\n", 1, true},
		{"\n", 1, true},
		{"\n\n", 2, true},
		{"one\n\nthree", 3, false},
		{"one\n\nthree\n", 3, true},
	} {
		lines, trailing := SplitLines(tc.text)
		if count := CountLines(tc.text); count != tc.count || len(lines) != tc.count || trailing != tc.trailing {
			t.Errorf("text %q: count=%d, split=%q, trailing=%v", tc.text, count, lines, trailing)
		}
	}
}

func TestEncodeTextRestoresBOMAndLineEnding(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		ending string
		hadBOM bool
		want   []byte
	}{
		{"lf no bom", "a\nb\n", "LF", false, []byte("a\nb\n")},
		{"crlf no bom", "a\nb\n", "CRLF", false, []byte("a\r\nb\r\n")},
		{"cr no bom", "a\nb\n", "CR", false, []byte("a\rb\r")},
		{"lf bom", "a\nb\n", "LF", true, []byte("\uFEFFa\nb\n")},
		{"crlf bom", "a\nb\n", "CRLF", true, []byte("\uFEFFa\r\nb\r\n")},
		{"empty with bom", "", "LF", true, []byte("\uFEFF")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := EncodeText(c.text, c.ending, c.hadBOM)
			if string(got) != string(c.want) {
				t.Fatalf("EncodeText(%q, %q, %v) = %q, want %q", c.text, c.ending, c.hadBOM, got, c.want)
			}
		})
	}
}

func TestNormalizeEncodeRoundTripPreservesBOMAndEnding(t *testing.T) {
	original := []byte("\uFEFFline1\r\nline2\r\n")
	text, ending, hadBOM := NormalizeText(original)
	roundTrip := EncodeText(text, ending, hadBOM)
	if string(roundTrip) != string(original) {
		t.Fatalf("round-trip = %q, want %q", roundTrip, original)
	}
}

// utf16LE/utf16BE encode s as UTF-16 bytes (no BOM) using utf16.Encode so
// runes beyond the BMP (surrogate pairs) are encoded correctly.
func utf16LE(s string) []byte {
	units := utf16.Encode([]rune(s))
	out := make([]byte, 0, len(units)*2)
	for _, u := range units {
		out = append(out, byte(u), byte(u>>8))
	}
	return out
}

func utf16BE(s string) []byte {
	units := utf16.Encode([]rune(s))
	out := make([]byte, 0, len(units)*2)
	for _, u := range units {
		out = append(out, byte(u>>8), byte(u))
	}
	return out
}

func TestReadTextFileTranscodesUTF16(t *testing.T) {
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"utf16le bom", append([]byte{0xFF, 0xFE}, utf16LE("hello\nworld\n")...), "hello\nworld\n"},
		{"utf16be bom", append([]byte{0xFE, 0xFF}, utf16BE("hello\nworld\n")...), "hello\nworld\n"},
		{"utf16le no bom", utf16LE("line1\nline2\n"), "line1\nline2\n"},
		{"utf16be no bom", utf16BE("line1\nline2\n"), "line1\nline2\n"},
		{"utf16le mixed cjk", append([]byte{0xFF, 0xFE}, utf16LE("你好 world\n")...), "你好 world\n"},
		{"utf16be mixed cjk", append([]byte{0xFE, 0xFF}, utf16BE("你好 world\n")...), "你好 world\n"},
		{"utf16le emoji", append([]byte{0xFF, 0xFE}, utf16LE("hi 😀\n")...), "hi 😀\n"},
		{"utf16be emoji", append([]byte{0xFE, 0xFF}, utf16BE("hi 😀\n")...), "hi 😀\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "f.txt")
			if err := os.WriteFile(p, c.data, 0o644); err != nil {
				t.Fatal(err)
			}
			got, _, err := ReadTextFile(p)
			if err != nil {
				t.Fatalf("ReadTextFile(%s) error: %v", c.name, err)
			}
			if string(got) != c.want {
				t.Fatalf("ReadTextFile(%s) = %q, want %q", c.name, got, c.want)
			}
		})
	}
}

func TestReadTextFileRejectsBinaryAndUTF32(t *testing.T) {
	cases := []struct {
		name    string
		data    []byte
		wantErr string
	}{
		{"utf8 text", []byte("plain utf8\n"), ""},
		{"empty file", []byte{}, ""},
		{"utf16 bom only", []byte{0xFF, 0xFE}, ""},
		// 16-bit PCM-style samples decode to printable runes ("D¬3"); this is
		// the inherently undecidable boundary between binary and UTF-16 text.
		{"pcm-like samples decode as text", []byte{0x44, 0x00, 0xAC, 0x00, 0x33, 0x00}, ""},
		{"utf32le bom", []byte{0xFF, 0xFE, 0x00, 0x00, 'a', 0, 0, 0}, "E_BINARY_FILE"},
		{"utf32be bom", []byte{0x00, 0x00, 0xFE, 0xFF, 0, 0, 0, 'a'}, "E_BINARY_FILE"},
		{"utf8 with one nul", []byte("ab\x00cd"), "E_BINARY_FILE"},
		{"nul skew below threshold", []byte{0x61, 0x00, 0x62, 0x00, 0x63, 0x00, 0x00, 0x01}, "E_BINARY_FILE"},
		{"binary uniform nuls", []byte{0x00, 0x01, 0x02, 0x00, 0x00, 0x03, 0x04, 0x00, 0x05, 0x00, 0x00, 0x06}, "E_BINARY_FILE"},
		{"skewed binary control chars", []byte{0x01, 0x00, 0x02, 0x00, 0x03, 0x00}, "E_BINARY_FILE"},
		{"bom binary control chars", []byte{0xFF, 0xFE, 0x01, 0x00, 0x02, 0x00, 0x03, 0x00}, "E_BINARY_FILE"},
		{"odd length utf16", []byte{0xFF, 0xFE, 0x61, 0x00, 0x62}, "E_BINARY_FILE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "f.txt")
			if err := os.WriteFile(p, c.data, 0o644); err != nil {
				t.Fatal(err)
			}
			_, _, err := ReadTextFile(p)
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("ReadTextFile(%s) unexpected error: %v", c.name, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("ReadTextFile(%s) error = %v, want containing %q", c.name, err, c.wantErr)
			}
		})
	}
}

func TestEncodeLikeDoesNotSilentlyRepairUnpairedSurrogates(t *testing.T) {
	for _, tc := range []struct{ source, valid []byte }{
		{append([]byte{0xff, 0xfe, 0x00, 0xd8}, utf16LE(" old")...), append([]byte{0xff, 0xfe}, utf16LE("\uFFFD old")...)},
		{append([]byte{0xfe, 0xff, 0xdc, 0x00}, utf16BE(" old")...), append([]byte{0xfe, 0xff}, utf16BE("\uFFFD old")...)},
	} {
		if preview, err := DecodeTextBytes(tc.source); err != nil || string(preview) != "\uFFFD old" {
			t.Fatalf("lossy preview must stay available: %q %v", preview, err)
		}
		if got, err := EncodeLike(tc.source, "\uFFFD new"); got != nil || toolerrors.Code(err) != "E_EDIT_ENCODING" {
			t.Errorf("unrelated edit silently rewrote unpaired surrogate: %x %v", got, err)
		}
		got, err := EncodeLike(tc.valid, "\uFFFD new")
		if err != nil || len(got) != len(tc.valid) || !bytes.Equal(got[:4], tc.valid[:4]) {
			t.Errorf("literal replacement character did not round-trip: %x %v", got, err)
		}
	}
}

func TestMatchesSnapshotChecksExactBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "original.txt")
	data := bytes.Repeat([]byte("0123456789"), 15000)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if !MatchesSnapshot(path, data) || MatchesSnapshot(path, data[:len(data)-1]) || MatchesSnapshot(path, append(data, 'x')) {
		t.Fatal("snapshot length check failed")
	}
	data[len(data)-1] = 'x'
	if MatchesSnapshot(path, data) {
		t.Fatal("missed a same-length change at the end of a multi-chunk file")
	}
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	if !MatchesSnapshot(path, nil) || MatchesSnapshot(filepath.Dir(path), nil) {
		t.Fatal("empty file was not distinguished from a directory")
	}
}
