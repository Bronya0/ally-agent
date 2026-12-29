// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"fmt"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

// editPatch adapts the stored preview, never the live workspace file.
// An old preview may summarize unchanged lines inside a single hunk.
func editPatch(path, source string) (editor.FilePatch, bool) {
	if patch, _, ok := completeDiffPatch(source); ok {
		if patch.OldName == "" && patch.NewName == "" {
			patch.NewName = path
		}
		return patch, true
	}
	header, body, ok := strings.Cut(strings.TrimSuffix(source, "\n"), "\n")
	var old, oldLeft, next, newLeft int
	header = strings.TrimSuffix(header, "\r")
	if !ok {
		return editor.FilePatch{}, false
	}
	n, err := fmt.Sscanf(header, "@@ -%d,%d +%d,%d @@", &old, &oldLeft, &next, &newLeft)
	if err != nil || n != 4 || header != fmt.Sprintf("@@ -%d,%d +%d,%d @@", old, oldLeft, next, newLeft) ||
		old < 1 || next < 1 || oldLeft < 0 || newLeft < 0 ||
		oldLeft > int(^uint(0)>>1)-old || newLeft > int(^uint(0)>>1)-next {
		return editor.FilePatch{}, false
	}
	patch := editor.FilePatch{OldName: path, NewName: path}
	h := editor.PatchHunk{OldStart: old, NewStart: next}
	flush := func() {
		if len(h.Lines) == 0 {
			return
		}
		if h.OldLines == 0 {
			h.OldStart--
		}
		if h.NewLines == 0 {
			h.NewStart--
		}
		patch.Hunks = append(patch.Hunks, h)
	}
	folded := false
	for _, line := range strings.Split(body, "\n") {
		if gap := foldedDiffLineCount(strings.TrimSuffix(line, "\r")); gap > 0 {
			if gap > oldLeft || gap > newLeft {
				return editor.FilePatch{}, false
			}
			flush()
			old, next = old+gap, next+gap
			oldLeft, newLeft = oldLeft-gap, newLeft-gap
			h = editor.PatchHunk{OldStart: old, NewStart: next}
			folded = true
			continue
		}
		if line == "" || (line[0] != ' ' && line[0] != '-' && line[0] != '+') {
			// Samples, truncation notices and malformed historical output must
			// remain visible as raw text, not invented source lines.
			return editor.FilePatch{}, false
		}
		if line[0] != '+' {
			old++
			oldLeft--
			h.OldLines++
		}
		if line[0] != '-' {
			next++
			newLeft--
			h.NewLines++
		}
		if oldLeft < 0 || newLeft < 0 {
			return editor.FilePatch{}, false
		}
		h.Lines = append(h.Lines, line)
	}
	flush()
	return patch, folded && oldLeft == 0 && newLeft == 0 && len(patch.Hunks) > 0
}

// sampledEditPatch displays a bounded receipt as samples, not as a complete
// patch. The viewer gets only disclosed lines and no source numbers;
// the counts on the span marker come from the original edit, not its preview.
func sampledEditPatch(path, source string) (editor.FilePatch, string, bool) {
	header, body, ok := strings.Cut(strings.TrimSuffix(source, "\n"), "\n")
	if !ok || !strings.HasPrefix(header, "@@ ") {
		return editor.FilePatch{}, "", false
	}
	const suffix = "; the lines below sample both sides, they are not a line-by-line diff]"
	patch := editor.FilePatch{OldName: path, NewName: path}
	h := editor.PatchHunk{OldStart: 1, NewStart: 1}
	var sampled, truncated bool
	var removed, added, shownRemoved, shownAdded int
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if truncated {
			return editor.FilePatch{}, "", false
		}
		if totals, ok := strings.CutPrefix(line, "[span: "); ok {
			totals, ok = strings.CutSuffix(totals, suffix)
			n, err := fmt.Sscanf(totals, "%d removed, %d added", &removed, &added)
			if !ok || sampled || err != nil || n != 2 || removed < 0 || added < 0 ||
				totals != fmt.Sprintf("%d removed, %d added", removed, added) {
				return editor.FilePatch{}, "", false
			}
			sampled = true
			continue
		}
		if line == "[diff truncated: omitted remaining diff output]" || line == "[diff truncated]" {
			truncated = true
			continue
		}
		if line == "" || !strings.ContainsRune(" +-", rune(line[0])) {
			return editor.FilePatch{}, "", false
		}
		if line[0] != '+' {
			h.OldLines++
		}
		if line[0] != '-' {
			h.NewLines++
		}
		if line[0] == '-' {
			shownRemoved++
		} else if line[0] == '+' {
			shownAdded++
		}
		h.Lines = append(h.Lines, line)
	}
	if (!sampled && !truncated) || len(h.Lines) == 0 {
		return editor.FilePatch{}, "", false
	}
	if h.OldLines == 0 {
		h.OldStart = 0
	}
	if h.NewLines == 0 {
		h.NewStart = 0
	}
	patch.Hunks = []editor.PatchHunk{h}
	note := locales.Text("采样预览（非逐行对比）")
	if sampled && (removed != shownRemoved || added != shownAdded) {
		note += fmt.Sprintf(" · −%d +%d", removed, added)
	}
	if truncated {
		note += " · " + locales.Text("已截断")
	}
	return patch, note, true
}

func foldedDiffLineCount(line string) int {
	const prefix, suffix = " … ", " unchanged lines …"
	value, ok := strings.CutPrefix(line, prefix)
	if !ok {
		return 0
	}
	value, ok = strings.CutSuffix(value, suffix)
	n, err := strconv.Atoi(value)
	if !ok || err != nil || n <= 0 || strconv.Itoa(n) != value {
		return 0
	}
	return n
}

const (
	compactEditDiffRows  = 6
	expandedEditDiffRows = 15
)

type editSummaryLine struct {
	line   string
	number int
}

type editDiffPreview struct {
	lines         []editSummaryLine
	maxNumber     int
	hiddenChanges bool
}

func isEditChange(line string) bool {
	return strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-")
}

// Deletions use original line numbers; other rows use saved line numbers.
// Count hidden context too, but never count a missing-newline note.
func projectEditDiff(p editor.FilePatch, expanded bool) (out editDiffPreview) {
	for _, h := range p.Hunks {
		old, next := h.OldStart, h.NewStart
		prevChanged := false
		for i, line := range h.Lines {
			if strings.HasPrefix(line, "\\") {
				continue
			}
			changed := isEditChange(line)
			if !expanded && len(out.lines) == compactEditDiffRows {
				// Hidden context alone doesn't warrant an expand button.
				if changed {
					out.hiddenChanges = true
					return out
				}
				continue
			}
			number := next
			if line[0] == '-' {
				number = old
			} else {
				next++
			}
			if line[0] != '+' {
				old++
			}
			// Keep one line of context on either side of each change.
			show := expanded || changed || prevChanged || (i+1 < len(h.Lines) && isEditChange(h.Lines[i+1]))
			prevChanged = changed
			if !show {
				continue
			}
			out.lines = append(out.lines, editSummaryLine{line, number})
			out.maxNumber = max(out.maxNumber, number)
		}
	}
	return out
}

func (p editDiffPreview) render(key, note string, expanded bool) {
	var width float32
	if note == "" {
		width = max(32, float32(len(strconv.Itoa(p.maxNumber))*8+6))
	}
	box := ui.ScrollView().Label("Edit diff").Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true))
	if expanded {
		box.Key(key+"-expanded").Style(s.Overflow(s.ScrollBoth), s.MaxHeight(expandedEditDiffRows*uikit.DiffLineHeight))
	} else {
		box.Key(key + "-summary").Style(s.Overflow(s.ScrollX))
	}
	if note != "" {
		uikit.Tooltip(box, note)
	}
	size := box.Size()
	box.Children(func() {
		ui.Column().Style(s.MinWidth(func() float32 { return size.Get().Width }), s.NoShrink(true)).Children(func() {
			for _, row := range p.lines {
				uikit.DiffSummaryRow(row.line, monoFamily, row.number, width)
			}
		})
	})
}

func (a *desktop) diffBlock(key, path, source string, changeCount int) {
	if source == "" {
		return
	}
	patch, ok := editPatch(path, source)
	var sampleNote string
	if !ok {
		patch, sampleNote, ok = sampledEditPatch(path, source)
	}
	if !ok {
		fieldNote(locales.Text("无法预览改动"), a.secondaryInk())
		return
	}
	expanded := ui.NewSignal(false)
	ui.Column().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true)).Children(func() {
		ui.DynamicOn(expanded.Get, func(open bool) {
			preview := projectEditDiff(patch, open)
			preview.render(key, sampleNote, open)
			if !open && !preview.hiddenChanges {
				return
			}
			id, label := "-more", "Show more"
			if open {
				id, label = "-less", "Show less"
			} else if changeCount > 0 {
				label = "Show " + countLabel(changeCount, "change")
			}
			ui.Row().Style(s.Width(s.Fill), s.Align(s.Center)).Children(func() {
				transcriptAction(key+id, label).OnClick(func() {
					a.holdTranscriptPlace()
					expanded.Set(!open)
				})
			})
		})
	})
}
