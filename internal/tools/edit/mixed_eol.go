// SPDX-License-Identifier: GPL-3.0-only
package edit

import (
	"bytes"
	"errors"
	"strings"
	"unicode/utf8"

	"ally-dev/internal/tools/read"
	toolerrors "ally-dev/internal/tools/shared"

	"github.com/sergi/go-diff/diffmatchpatch"
)

// mixedLineEndings consumes the original terminators in source order while the
// existing edit engine assembles normalized text. It is allocated only for a
// genuinely mixed file; no per-line or per-match metadata is retained.
type mixedLineEndings struct {
	remaining []byte
	nextAt    int // -1 until the next terminator is located
	last      string
	output    bytes.Buffer
}

func newMixedLineEndings(decoded []byte) *mixedLineEndings {
	cr := bytes.Count(decoded, []byte{'\r'})
	if cr == 0 {
		return nil // all LF or no line endings
	}
	lf := bytes.Count(decoded, []byte{'\n'})
	crlf := bytes.Count(decoded, []byte("\r\n"))
	if lf == 0 || (cr == crlf && lf == crlf) {
		return nil // all legacy CR or all CRLF
	}
	m := &mixedLineEndings{remaining: decoded, nextAt: -1}
	if bytes.HasPrefix(decoded, []byte("\uFEFF")) {
		m.output.WriteString("\uFEFF")
	}
	return m
}

func (m *mixedLineEndings) peek() string {
	if m.nextAt < 0 {
		m.nextAt = bytes.IndexAny(m.remaining, "\r\n")
		if m.nextAt < 0 {
			m.nextAt = len(m.remaining) // cache EOF, even for many insertions
		}
	}
	if m.nextAt == len(m.remaining) {
		return ""
	}
	if m.remaining[m.nextAt] == '\n' {
		return "\n"
	}
	if m.nextAt+1 < len(m.remaining) && m.remaining[m.nextAt+1] == '\n' {
		return "\r\n"
	}
	return "\r"
}

func (m *mixedLineEndings) consume() string {
	ending := m.peek()
	if ending != "" {
		m.remaining = m.remaining[m.nextAt+len(ending):]
		m.nextAt = -1
		m.last = ending
	}
	return ending
}

func (m *mixedLineEndings) nearby() string {
	if ending := m.peek(); ending != "" {
		return ending // the source line which contains this insertion
	}
	if m.last != "" {
		return m.last
	}
	return "\n"
}

func (m *mixedLineEndings) unchanged(text string) {
	for {
		part, tail, found := strings.Cut(text, "\n")
		m.output.WriteString(part)
		if !found {
			return
		}
		m.output.WriteString(m.consume())
		text = tail
	}
}

// replacement retains shared boundary text (including its exact terminators),
// then pairs the intentionally replaced region's old and new terminators in
// order. Newly added lines inherit the adjacent source line's style. Edits
// outside this region never pass through the replacement path.
func (m *mixedLineEndings) replacement(old, replacement string) {
	prefix := 0
	for prefix < min(len(old), len(replacement)) && old[prefix] == replacement[prefix] {
		prefix++
	}
	for prefix > 0 && prefix < len(old) && !utf8.RuneStart(old[prefix]) {
		prefix--
	}
	m.unchanged(old[:prefix])
	old, replacement = old[prefix:], replacement[prefix:]
	suffix := 0
	for suffix < min(len(old), len(replacement)) && old[len(old)-1-suffix] == replacement[len(replacement)-1-suffix] {
		suffix++
	}
	for suffix > 0 && !utf8.RuneStart(old[len(old)-suffix]) {
		suffix--
	}
	tail := old[len(old)-suffix:]
	m.replaceMiddle(old[:len(old)-suffix], replacement[:len(replacement)-suffix])
	m.unchanged(tail)
}

// A multiline replacement can contain unchanged lines between changes. Align
// them only within this replaced span (the surrounding source never needs
// diffing). If its old terminators are uniform, simple streaming pairing is
// exact regardless of shifted lines; only genuinely mixed spans need alignment.
func (m *mixedLineEndings) replaceMiddle(old, replacement string) {
	oldCount := strings.Count(old, "\n")
	newCount := strings.Count(replacement, "\n")
	// Use the same small window bounds as the edit preview. For a very
	// large explicitly replaced region, keep one streaming pass and pair
	// terminators in order; the immutable source outside is still exact.
	if oldCount < 2 || newCount == 0 || len(old)+len(replacement) > editDiffWindowMaxBytes ||
		oldCount+newCount > editDiffChangedLineLimit*2 || !m.mixedRange(oldCount) {
		m.changed(old, replacement)
		return
	}
	dmp := diffmatchpatch.New()
	a, b, lines := dmp.DiffLinesToChars(old, replacement)
	diffs := dmp.DiffCharsToLines(dmp.DiffMain(a, b, false), lines)
	for i := 0; i < len(diffs); {
		if diffs[i].Type == diffmatchpatch.DiffEqual {
			m.unchanged(diffs[i].Text)
			i++
			continue
		}
		var before, after strings.Builder
		for i < len(diffs) && diffs[i].Type != diffmatchpatch.DiffEqual {
			if diffs[i].Type == diffmatchpatch.DiffDelete {
				before.WriteString(diffs[i].Text)
			} else {
				after.WriteString(diffs[i].Text)
			}
			i++
		}
		m.changed(before.String(), after.String())
	}
}

func (m *mixedLineEndings) mixedRange(count int) bool {
	probe := mixedLineEndings{remaining: m.remaining, nextAt: m.nextAt, last: m.last}
	first := probe.consume()
	for i := 1; i < count; i++ {
		if probe.consume() != first {
			return true
		}
	}
	return false
}

func (m *mixedLineEndings) finish(content string) ([]byte, error) {
	out := m.output.Bytes()
	// Joining a standalone CR and LF can collapse two source line breaks.
	// Never send a receipt for different canonical content than was written.
	if normalized, _, _ := read.NormalizeText(out); normalized != content {
		return nil, toolerrors.New("E_EDIT_ENCODING", errors.New("edit would merge incompatible mixed line endings; include the adjacent lines in the replacement or normalize the file explicitly"))
	}
	return out, nil
}

func (m *mixedLineEndings) changed(old, replacement string) {
	remaining := strings.Count(old, "\n")
	style := m.nearby()
	for {
		part, tail, found := strings.Cut(replacement, "\n")
		m.output.WriteString(part)
		if !found {
			break
		}
		if remaining > 0 {
			style = m.consume()
			remaining--
		}
		m.output.WriteString(style)
		replacement = tail
	}
	for range remaining {
		m.consume()
	}
}

// EncodeLike verifies the intended decoded text in the source encoding before
// callers publish it, and returns those decoded bytes for the receipt hash.
func (r *Result) EncodeLike(original []byte) ([]byte, []byte, error) {
	if r.mixedContent != nil {
		return read.EncodeDecodedLike(original, r.mixedContent)
	}
	return read.EncodeLikeWithDecoded(original, r.Content)
}
