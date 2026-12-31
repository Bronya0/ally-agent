// SPDX-License-Identifier: GPL-3.0-only
//
// Copyright (C) 2026 tangssst <tangssst@qq.com>
// GitHub: https://github.com/Bronya0/ally-agent
//
// This file is part of ally-agent, licensed under the GNU General
// Public License v3. See the LICENSE file for details.
// Package read holds the read tool's pure helpers: bounded text reads, line
// ending normalization, line splitting, SHA-256 content hashes, and atomic
// file writes via temp-sibling rename.
//
// Nothing here may depend on App state, ConfigState, or any *App receiver.
// Errors that need a stable tool error code (E_BINARY_FILE, E_FILE_TOO_LARGE,
// E_EXISTS) use internal/tools/shared so callers can extract codes uniformly.
package read

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	toolerrors "ally-dev/internal/tools/shared"
)

// MaxReadBytes caps how much a single ReadTextFile call will read. Mirrors the
// historical app.maxReadFileBytes constant so callers can reference it by name.
const MaxReadBytes = 32 * 1024 * 1024

// ReadTextFile reads a text file at path, enforcing size and binary guards.
// UTF-8 is returned as-is; UTF-16 LE/BE (with or without a BOM) is transcoded
// to UTF-8 so the caller always works with UTF-8 bytes. Returns the bytes,
// file info, and an error. Error codes:
//   - E_IS_DIRECTORY: path is a directory
//   - E_FILE_TOO_LARGE: file exceeds MaxReadBytes
//   - E_BINARY_FILE: file contains NUL bytes, has a UTF-32 BOM, or is
//     malformed/non-text UTF-16
//   - E_NOT_UTF8: file is not valid UTF-8
func ReadTextFile(path string) ([]byte, os.FileInfo, error) {
	return ReadTextFileOrTail(path, false)
}

// ReadTextFileOrTail returns only the read-only tail for oversized files
// when requested. The opened file's size distinguishes a tail from a full read.
func ReadTextFileOrTail(path string, allowTail bool) ([]byte, os.FileInfo, error) {
	raw, info, err := readRawTextFile(path, allowTail)
	if err != nil {
		return nil, info, err
	}
	data, err := DecodeTextBytes(raw)
	return data, info, err
}

func openRegular(path string) (*os.File, os.FileInfo, error) {
	pre, err := os.Stat(path)
	if err != nil {
		return nil, nil, toolerrors.PathError(path, err)
	}
	if !pre.Mode().IsRegular() && !pre.IsDir() {
		return nil, nil, toolerrors.New("E_NOT_REGULAR_FILE", errors.New("path is not a regular file"))
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, toolerrors.PathError(path, err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, toolerrors.PathError(path, err)
	}
	if info.Mode().IsRegular() {
		return f, info, nil
	}
	f.Close()
	if info.IsDir() {
		return nil, nil, toolerrors.New("E_IS_DIRECTORY", errors.New("path is a directory; use command to inspect its entries"))
	}
	return nil, nil, toolerrors.New("E_NOT_REGULAR_FILE", errors.New("path is not a regular file"))
}

// MatchesSnapshot verifies the exact bytes before commit or rollback without
// allocating another full copy. Size alone cannot detect same-length changes.
func MatchesSnapshot(path string, expected []byte) bool {
	f, info, err := openRegular(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if info.Size() != int64(len(expected)) || len(expected) > MaxReadBytes {
		return false
	}
	buf := make([]byte, min(len(expected)+1, 64*1024))
	for len(expected) > 0 {
		chunk := buf[:min(len(buf), len(expected))]
		if _, err := io.ReadFull(f, chunk); err != nil || !bytes.Equal(chunk, expected[:len(chunk)]) {
			return false
		}
		expected = expected[len(chunk):]
	}
	n, err := f.Read(buf[:1])
	return n == 0 && err == io.EOF
}

// ReadRawTextFile returns original bytes for encoding-preserving writes and rollback.
func ReadRawTextFile(path string) ([]byte, os.FileInfo, error) {
	return readRawTextFile(path, false)
}

// FileTooLarge reports the normal read limit even when another range of
// the same file was served from a read-only tail.
func FileTooLarge(size int64) error {
	return toolerrors.Newf("E_FILE_TOO_LARGE", "file is too large: %d bytes (max %d); use tailLines to read the end of a file this size", size, MaxReadBytes)
}

func readRawTextFile(path string, allowTail bool) ([]byte, os.FileInfo, error) {
	f, info, err := openRegular(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	if info.Size() > MaxReadBytes {
		if allowTail {
			return readRawTail(f, info)
		}
		return nil, nil, FileTooLarge(info.Size())
	}
	// Leave room for ReadFrom's final EOF probe without growing the buffer.
	// Stat is only a sizing hint; the read limit still guards growing files.
	buf := bytes.NewBuffer(make([]byte, 0, max(0, info.Size())+bytes.MinRead))
	if _, err := buf.ReadFrom(io.LimitReader(f, MaxReadBytes+1)); err != nil {
		return nil, nil, err
	}
	data := buf.Bytes()
	if len(data) > MaxReadBytes {
		if allowTail {
			if current, err := f.Stat(); err == nil && current.Size() > MaxReadBytes {
				return readRawTail(f, current)
			}
		}
		return nil, nil, toolerrors.Newf("E_FILE_TOO_LARGE", "file grew past %d bytes while reading", MaxReadBytes)
	}
	return data, info, nil
}

const MaxTailBytes = 128 * 1024

func readRawTail(f *os.File, info os.FileInfo) ([]byte, os.FileInfo, error) {
	var header [2]byte
	if _, err := f.ReadAt(header[:], 0); err != nil {
		return nil, nil, err
	}
	if header == [2]byte{0xff, 0xfe} || header == [2]byte{0xfe, 0xff} {
		return nil, nil, toolerrors.New("E_FILE_TOO_LARGE", errors.New("large-file tails require UTF-8; convert this UTF-16 log before reading"))
	}
	data := make([]byte, MaxTailBytes)
	if _, err := f.ReadAt(data, info.Size()-MaxTailBytes); err != nil {
		return nil, nil, err
	}
	for len(data) > 0 && !utf8.RuneStart(data[0]) {
		data = data[1:]
	}
	return data, info, nil
}

// EncodeLike restores the source encoding, BOM and line endings. The edit
// engine works exclusively on UTF-8; both local and SSH writes use this boundary.
// Results must decode to the exact canonical text bytes used for read/edit.
// In particular, a BOM-less UTF-16 edit may lose the cues needed to recognize it.
func EncodeLike(original []byte, text string) ([]byte, error) {
	encoded, _, err := EncodeLikeWithDecoded(original, text)
	return encoded, err
}

// EncodeLikeWithDecoded also returns the verified UTF-8 representation used
// by file snapshots, so callers can hash or size it without encoding again.
// The two results may share storage when the original encoding was UTF-8.
func EncodeLikeWithDecoded(original []byte, text string) (encoded, decoded []byte, err error) {
	decoded, err = decodeTextBytes(original, true)
	if err != nil {
		return nil, nil, err
	}
	ending, bom := textFormat(decoded)
	return encodeDecodedLike(original, EncodeText(text, ending, bom))
}

// EncodeDecodedLike preserves the original byte encoding while accepting an
// already restored UTF-8 representation (including its UTF-8 BOM if any).
// Edit callers use this after preserving individual mixed line endings.
func EncodeDecodedLike(original, decoded []byte) ([]byte, []byte, error) {
	// Do not silently repair malformed original UTF-16 surrogate pairs.
	if _, err := decodeTextBytes(original, true); err != nil {
		return nil, nil, err
	}
	return encodeDecodedLike(original, decoded)
}

func encodeDecodedLike(original, expected []byte) ([]byte, []byte, error) {
	data := expected
	le, be := false, false
	bom16 := len(original) >= 2 && ((original[0] == 0xff && original[1] == 0xfe) || (original[0] == 0xfe && original[1] == 0xff))
	if bom16 {
		le, be = original[0] == 0xff, original[0] == 0xfe
	} else {
		le, be, _ = probeUTF16(original)
	}
	if le || be {
		units := utf16.Encode([]rune(string(data)))
		size := len(units) * 2
		if bom16 {
			size += 2
		}
		if size > MaxReadBytes {
			return nil, nil, toolerrors.New("E_FILE_TOO_LARGE", errors.New("edited file exceeds the 32 MiB text limit"))
		}
		data = make([]byte, 0, size)
		if bom16 {
			data = append(data, original[:2]...)
		}
		for _, u := range units {
			if le {
				data = append(data, byte(u), byte(u>>8))
			} else {
				data = append(data, byte(u>>8), byte(u))
			}
		}
	}
	if len(data) > MaxReadBytes {
		return nil, nil, toolerrors.New("E_FILE_TOO_LARGE", errors.New("edited file exceeds the 32 MiB text limit"))
	}
	roundTrip, decodeErr := DecodeTextBytes(data)
	if decodeErr != nil || !bytes.Equal(roundTrip, expected) {
		return nil, nil, toolerrors.New("E_EDIT_ENCODING", errors.New("edited text cannot be read back faithfully in the source encoding; nothing was written. Remove binary/NUL content, or explicitly convert the source to UTF-8 or BOM-marked UTF-16 before retrying"))
	}
	return data, expected, nil
}

// DecodeTextBytes decodes raw file bytes into UTF-8 text bytes. UTF-16 LE/BE
// input (with or without a BOM) is transcoded to UTF-8; UTF-8 input is
// returned unchanged. It is the single text-encoding boundary shared by the
// local and remote read pipelines, so both accept the same encodings and
// reject the same binaries. Input without a recognizable BOM is probed by
// NUL-byte parity: ASCII text in UTF-16 keeps NULs consistently on one side
// of each 16-bit unit, while real binary data spreads them evenly. Error
// codes:
//   - E_BINARY_FILE: data contains NUL bytes, starts with a UTF-32 BOM, has
//     odd UTF-16 byte length, or decodes to content that is not text-like
//   - E_NOT_UTF8: data is not valid UTF-8 after decoding
func DecodeTextBytes(data []byte) ([]byte, error) {
	return decodeTextBytes(data, false)
}

func decodeTextBytes(data []byte, forEdit bool) ([]byte, error) {
	if len(data) >= 4 {
		if data[0] == 0xFF && data[1] == 0xFE && data[2] == 0x00 && data[3] == 0x00 {
			return nil, toolerrors.New("E_BINARY_FILE", errors.New("UTF-32 files are not supported"))
		}
		if data[0] == 0x00 && data[1] == 0x00 && data[2] == 0xFE && data[3] == 0xFF {
			return nil, toolerrors.New("E_BINARY_FILE", errors.New("UTF-32 files are not supported"))
		}
	}
	if len(data) >= 2 {
		if data[0] == 0xFF && data[1] == 0xFE {
			return decodeUTF16(data[2:], true, forEdit)
		}
		if data[0] == 0xFE && data[1] == 0xFF {
			return decodeUTF16(data[2:], false, forEdit)
		}
	}
	if le, be, hasNUL := probeUTF16(data); le || be {
		return decodeUTF16(data, le, forEdit)
	} else if hasNUL {
		return nil, toolerrors.New("E_BINARY_FILE", errors.New("binary file is not supported; read handles text and images (jpg, png, gif, webp) only — use command (file, xxd) for other binaries"))
	}
	if !utf8.Valid(data) {
		return nil, toolerrors.New("E_NOT_UTF8", errors.New("file is not valid UTF-8"))
	}
	return data, nil
}

// probeUTF16 reports whether data's NUL bytes are strongly biased toward one
// side of each 16-bit unit, which indicates BOM-less UTF-16 text (LE when the
// low byte is nonzero for ASCII, BE when the high byte is). A 4:1 skew
// threshold keeps uniform binary NULs from being misread as UTF-16, and at
// least two NUL bytes are required so a lone NUL in otherwise-UTF-8 content
// is not silently re-paired into garbage.
func probeUTF16(data []byte) (le, be, hasNUL bool) {
	n := len(data) / 2 * 2
	if n < 4 {
		for _, b := range data {
			if b == 0 {
				hasNUL = true
				break
			}
		}
		return false, false, hasNUL
	}
	even, odd := 0, 0
	for i := 0; i < n; i += 2 {
		if data[i] == 0 {
			even++
		}
		if data[i+1] == 0 {
			odd++
		}
	}
	// The same pass that detects UTF-16 answers the NUL check: every byte
	// except an odd trailing one has been inspected already.
	hasNUL = even > 0 || odd > 0 || (len(data)%2 == 1 && data[len(data)-1] == 0)
	if even+odd < 2 {
		return false, false, hasNUL
	}
	if odd > even*4 {
		return true, false, hasNUL // UTF-16LE: ASCII occupies the low byte
	}
	if even > odd*4 {
		return false, true, hasNUL // UTF-16BE: ASCII occupies the high byte
	}
	return false, false, hasNUL
}

// decodeUTF16 transcodes UTF-16 code units (already stripped of any BOM) to
// UTF-8. Odd byte length is rejected (E_BINARY_FILE) instead of silently
// dropping a byte. Unpaired surrogates decode as U+FFFD. The decoded result
// must still look like text: binary whose 16-bit pairs happen to skew NULs
// (e.g. PCM samples) otherwise slips past the post-decode NUL guard.
func decodeUTF16(data []byte, littleEndian, forEdit bool) ([]byte, error) {
	if len(data)%2 != 0 {
		return nil, toolerrors.New("E_BINARY_FILE", errors.New("malformed UTF-16: odd byte length"))
	}
	units := make([]uint16, len(data)/2)
	for i := 0; i < len(data); i += 2 {
		if littleEndian {
			units[i/2] = uint16(data[i]) | uint16(data[i+1])<<8
		} else {
			units[i/2] = uint16(data[i])<<8 | uint16(data[i+1])
		}
	}
	decoded := string(utf16.Decode(units))
	// Keep lossy previews readable, but never turn an unrelated edit into
	// a silent rewrite of malformed UTF-16. A literal U+FFFD is valid.
	if forEdit && strings.ContainsRune(decoded, utf8.RuneError) {
		for i := 0; i < len(units); i++ {
			if !utf16.IsSurrogate(rune(units[i])) {
				continue
			}
			if i+1 == len(units) || utf16.DecodeRune(rune(units[i]), rune(units[i+1])) == utf8.RuneError {
				return nil, toolerrors.New("E_EDIT_ENCODING", errors.New("source contains unpaired UTF-16 surrogates; repair the encoding before editing. Nothing was written"))
			}
			i++
		}
	}
	if !plausibleText(decoded) {
		return nil, toolerrors.New("E_BINARY_FILE", errors.New("decoded content is not text"))
	}
	return []byte(decoded), nil
}

// plausibleText reports whether s looks like text rather than binary: control
// characters other than tab, LF, CR, and FF must stay at or below 10% of all
// runes. This stops NUL-skewed or BOM-prefixed binary that decodes to control
// bytes from passing the binary guard as garbage text. Content that decodes
// to printable characters (e.g. 16-bit PCM sampled values) is inherently
// indistinguishable from UTF-16 text and is accepted.
func plausibleText(s string) bool {
	controls := 0
	for _, r := range s {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' && r != 0x0C {
			controls++
		}
	}
	if controls == 0 {
		return true
	}
	total := utf8.RuneCountInString(s)
	return total > 0 && controls*10 <= total
}

// Encoding only needs the original format, not another normalized copy.
func textFormat(data []byte) (string, bool) {
	ending := "LF"
	if bytes.Contains(data, []byte("\r\n")) {
		ending = "CRLF"
	} else if bytes.IndexByte(data, '\n') < 0 && bytes.IndexByte(data, '\r') >= 0 {
		ending = "CR"
	}
	return ending, bytes.HasPrefix(data, []byte("\uFEFF"))
}

// NormalizeText normalizes CRLF/CR to LF, strips a leading UTF-8 BOM, and
// reports a write-back line ending ("LF", "CRLF", or legacy "CR") plus
// whether a BOM was present. For mixed files this is a preferred style, not
// a map of each original line ending.
//
// The BOM is stripped so read previews and edit matching never expose the
// invisible U+FEFF prefix to the model (the model cannot copy it into
// oldText). Writes must use EncodeText to restore it.
func NormalizeText(data []byte) (string, string, bool) {
	ending, hadBOM := textFormat(data)
	if hadBOM {
		data = data[len("\uFEFF"):]
	}
	s := string(data)
	if ending == "CRLF" {
		s = strings.ReplaceAll(s, "\r\n", "\n")
	}
	s = strings.ReplaceAll(s, "\r", "\n")
	return s, ending, hadBOM
}

// EncodeText re-encodes LF to the requested ending ("LF", "CRLF", or "CR") and
// re-prepends the UTF-8 BOM when the original had one. Used when writing
// edited or created files back to disk so round-trips preserve byte shape.
func EncodeText(text, ending string, hadBOM bool) []byte {
	if hadBOM {
		text = "\uFEFF" + text
	}
	return EncodeLineEnding(text, ending)
}

// EncodeLineEnding re-encodes LF to the requested ending ("LF", "CRLF", or "CR"),
// first normalizing any stray CR. Used when writing files back to disk.
func EncodeLineEnding(text, ending string) []byte {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	switch ending {
	case "CRLF":
		text = strings.ReplaceAll(text, "\n", "\r\n")
	case "CR":
		text = strings.ReplaceAll(text, "\n", "\r")
	}
	return []byte(text)
}

// LineStartOffset returns the start of a zero-based LF-delimited line, or
// len(text) if it is beyond EOF. It never allocates line metadata.
func LineStartOffset(text string, line int) int {
	offset := 0
	for ; line > 0; line-- {
		next := strings.IndexByte(text[offset:], '\n')
		if next < 0 {
			return len(text)
		}
		offset += next + 1
	}
	return offset
}

// LastLinesStart is the start of the last n visible LF-delimited lines.
// A final LF terminates a line but does not create another empty line.
func LastLinesStart(text string, n int) int {
	if n <= 0 {
		return len(text)
	}
	end := len(strings.TrimSuffix(text, "\n"))
	for ; n > 0; n-- {
		end = strings.LastIndexByte(text[:end], '\n')
		if end < 0 {
			return 0
		}
	}
	return end + 1
}

// CountLines counts the lines SplitLines would return without allocating a slice.
// An empty input and the extra empty segment after a final LF do not count.
func CountLines(text string) int {
	if text == "" {
		return 0
	}
	n := strings.Count(text, "\n")
	if !strings.HasSuffix(text, "\n") {
		n++
	}
	return n
}

// SplitLines splits text on \n and reports whether it ended with a trailing
// newline. An empty input returns ([], false). A trailing newline is not
// represented as an extra empty element.
func SplitLines(text string) ([]string, bool) {
	trailing := strings.HasSuffix(text, "\n")
	lines := strings.Split(text, "\n")
	if trailing && len(lines) > 0 {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 1 && lines[0] == "" && !trailing {
		return []string{}, false
	}
	return lines, trailing
}

// HashBytes returns the lowercase hex SHA-256 digest of data.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// HashFile hashes a file without holding its contents in memory.
func HashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// EvalExistingPrefix resolves the longest existing prefix of target through
// symlinks and returns the fully resolved path. Useful when target may not
// exist yet but its parent chain contains symlinks.
func EvalExistingPrefix(target string) (string, error) {
	clean := filepath.Clean(target)
	existing := clean
	for {
		if _, err := os.Lstat(existing); err == nil {
			resolved, err := filepath.EvalSymlinks(existing)
			if err != nil {
				return "", err
			}
			rel, err := filepath.Rel(existing, clean)
			if err != nil {
				return "", err
			}
			if rel == "." {
				return filepath.Clean(resolved), nil
			}
			return filepath.Clean(filepath.Join(resolved, rel)), nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return "", os.ErrNotExist
		}
		existing = parent
	}
}

// SafeWriteFile writes data to path atomically via a temp sibling and rename,
// creating parent directories as needed. perm is applied to the temp file; 0
// defaults to 0o644.
func SafeWriteFile(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return SafeWritePreparedFile(path, data, perm)
}

// SafeWriteNewFile writes data to path only if path does not already exist.
// Returns E_EXISTS (coded) if the destination is present.
func SafeWriteNewFile(path string, data []byte, perm os.FileMode) error {
	tmpName, err := writeTempSibling(path, data, perm)
	if err != nil {
		return err
	}
	defer os.Remove(tmpName)
	if err := os.Link(tmpName, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return toolerrors.New("E_EXISTS", fmt.Errorf("file already exists: %s", path))
		}
		return err
	}
	return nil
}

// SafeWritePreparedFile overwrites path atomically via temp sibling + rename.
// Caller is responsible for parent directory existence.
func SafeWritePreparedFile(path string, data []byte, perm os.FileMode) error {
	tmpName, err := writeTempSibling(path, data, perm)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func writeTempSibling(path string, data []byte, perm os.FileMode) (string, error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".agent-write-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if perm == 0 {
		perm = 0o644
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	cleanup = false
	return tmpName, nil
}
