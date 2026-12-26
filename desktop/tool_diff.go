// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"fmt"
	"math"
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

// Mount only the visible prefix of a long patch; the transcript owns vertical
// scrolling. A native DiffView handles syntax and horizontal scrolling but
// never receives undisclosed lines.
const (
	compactEditDiffRows   = 12
	moreEditDiffRows      = 60
	maxInlineEditDiffRows = 120
	// MyGo beta.16 reserves a 32 DIP block for each patch header even when
	// RenderSeparator omits its content. Trim only the leading block.
	nativePatchHeaderHeight = 32
)

// previewPatch takes a prefix of the displayed rows, leaving the original
// patch immutable. Recount partial hunks so native line numbers stay exact.
// Keep newline notes attached to their preceding line.
func previewPatch(p editor.FilePatch, limit int) editor.FilePatch {
	out := p
	out.Hunks = nil
	for _, h := range p.Hunks {
		if limit <= 0 {
			break
		}
		cut, oldLines, newLines := 0, 0, 0
		for _, line := range h.Lines {
			if strings.HasPrefix(line, "\\") {
				cut++
				continue
			}
			if limit <= 0 {
				break
			}
			limit--
			cut++
			if line[0] != '+' {
				oldLines++
			}
			if line[0] != '-' {
				newLines++
			}
		}
		if cut == 0 {
			continue
		}
		if cut < len(h.Lines) {
			if oldLines == 0 && h.OldLines > 0 {
				h.OldStart--
			}
			if newLines == 0 && h.NewLines > 0 {
				h.NewStart--
			}
			h.Lines = h.Lines[:cut]
			h.OldLines, h.NewLines = oldLines, newLines
		}
		out.Hunks = append(out.Hunks, h)
	}
	return out
}

func patchPreviewRows(p editor.FilePatch) int {
	rows := 0
	for _, h := range p.Hunks {
		for _, line := range h.Lines {
			if !strings.HasPrefix(line, "\\") {
				rows++
			}
		}
	}
	return rows
}

func (a *desktop) diffBlock(key, path, source string) {
	if source == "" {
		return
	}
	patch, ok := editPatch(path, source)
	var raw []string
	rows := 0
	if ok {
		rows = patchPreviewRows(patch)
	} else {
		raw = strings.Split(strings.TrimSuffix(source, "\n"), "\n")
		rows = len(raw)
	}
	inlineEnd := min(rows, maxInlineEditDiffRows)
	limit := ui.NewSignal(min(rows, compactEditDiffRows))
	full := ui.NewSignal(false)
	ui.Column().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true)).Children(func() {
		ui.DynamicOn(limit.Get, func(n int) {
			if ok {
				preview := previewPatch(patch, n)
				state := nativePatchState(preview)
				state.NoInvisibleCharacters = true
				state.Inline = editor.DiffInlineNone
				// FitContent clips its own rendered rows to the old visible range
				// during a smooth-follow animation in a virtual transcript. A
				// fixed, full-height bounded preview paints all disclosed rows in
				// the first frame. The outer list alone clips and scrolls them.
				state.LineHeight = 1.5
				scale := ui.Current().Scale()
				visibleRows := patchPreviewRows(preview)
				height := func() float32 {
					k := max(scale.Get(), 0.01)
					lineHeight := float32(math.Round(float64(state.Font.Size*state.LineHeight*k))) / k
					// Match the editor's float64 accumulation. At fractional DPI,
					// a float32 sum can round down by a few millionths of a DIP,
					// enough to make the inner editor consume the vertical wheel.
					return float32(math.Ceil(float64(lineHeight)*float64(visibleRows) + nativePatchHeaderHeight*float64(len(preview.Hunks))))
				}
				state.RenderSeparator = func(el ui.Element, separator *editor.DiffSeparator) {
					if separator.Header != "" {
						el.Role(ui.RoleNone).Label("").PassThrough(true)
						return
					}
					editor.DefaultSeparator(el, separator)
				}
				ui.Column().Key(key+"-scroll").Label("Edit diff").Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Overflow(s.Clip)).Children(func() {
					uikit.DiffViewer(state).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Height(height), s.MarginTop(-nativePatchHeaderHeight))
				})
			} else {
				// Keep sampled/truncated receipts as original text. Horizontal
				// gestures remain native; ordinary vertical wheel passes through.
				ui.ScrollView().Key(key+"-scroll").Label("Edit diff").Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Direction(s.Horizontal), s.Overflow(s.ScrollX)).Children(func() {
					toolCodeLines(strings.Join(raw[:n], "\n"), "preview.diff", a.secondaryInk())
				})
			}
			if n < inlineEnd || n > compactEditDiffRows || rows > inlineEnd {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(gapField), s.Wrap(true)).Children(func() {
					if n < inlineEnd {
						next := min(inlineEnd, n+moreEditDiffRows)
						transcriptAction(key+"-more", fmt.Sprintf("Show more %d lines", next-n)).OnClick(func() { a.holdTranscriptPlace(); limit.Set(next) })
					}
					if n > compactEditDiffRows {
						transcriptAction(key+"-less", "Show less").OnClick(func() { a.holdTranscriptPlace(); limit.Set(compactEditDiffRows) })
					}
					if rows > inlineEnd {
						transcriptAction(key+"-full", "View full diff").OnClick(func() { a.holdTranscriptPlace(); full.Set(true) })
					}
				})
			}
		})
		if rows > inlineEnd {
			editFullDiffDialog(full, path, source, patch, ok)
		}
	})
}

// The full saved receipt mounts only while the dialog is open. Native editor
// scrolling is appropriate in this dedicated viewport, not the chat list.
func editFullDiffDialog(open *ui.Signal[bool], path, source string, patch editor.FilePatch, valid bool) {
	size := ui.Current().Size()
	uikit.Dialog(open, widthModalWide, func(panel ui.Element) {
		panel.Label("Full diff").Style(s.Width(func() float32 { return size.Get().Width * 0.9 }), s.Height(func() float32 { return size.Get().Height * 0.85 }))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(gapField)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(gapField)).Children(func() {
				ui.Text(path).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Font(monoFamily), s.FontSize(fsTool)).TooltipTruncated()
				iconAction("edit-full-diff-close", locales.Text("关闭"), "close", 24, func() { open.Set(false) })
			})
			if valid {
				state := nativePatchState(patch)
				state.Inline = editor.DiffInlineNone
				state.NoInvisibleCharacters = true
				uikit.DiffViewer(state).Label("Full edit diff").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
			} else {
				buffer := editor.NewBuffer(source)
				buffer.SetLanguage(editor.LanguageFor("preview.diff"))
				state := &editor.State{Buffer: buffer, ReadOnly: true, Font: editor.Font{Family: monoFamily, Size: fsSmall}, NoScrollPastEnd: true}
				uikit.CodeEditor(state).Label("Full edit diff").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
			}
		})
	})
}
