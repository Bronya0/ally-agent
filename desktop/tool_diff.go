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

// sampledEditPatch displays a bounded receipt as samples, not as a complete
// patch. The native viewer gets only disclosed lines and no source numbers;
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

// patchGapLabels maps native hunk headers to the context omitted between
// adjacent displayed hunks. A zero-count side starts after its named line.
func patchGapLabels(p editor.FilePatch) map[string]string {
	labels := make(map[string]string, max(0, len(p.Hunks)-1))
	start := func(line, count int) int {
		if count == 0 {
			return line
		}
		return line - 1
	}
	for i := 1; i < len(p.Hunks); i++ {
		prev, h := p.Hunks[i-1], p.Hunks[i]
		oldGap := start(h.OldStart, h.OldLines) - start(prev.OldStart, prev.OldLines) - prev.OldLines
		newGap := start(h.NewStart, h.NewLines) - start(prev.NewStart, prev.NewLines) - prev.NewLines
		header := fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.OldStart, h.OldLines, h.NewStart, h.NewLines)
		if h.Section != "" {
			header += " " + h.Section
		}
		label := "…"
		if oldGap == newGap && oldGap > 0 {
			label = fmt.Sprintf("… %d unchanged lines …", oldGap)
			if oldGap == 1 {
				label = "… 1 unchanged line …"
			}
		}
		labels[header] = label
	}
	return labels
}

// Chat diffs are supporting material, not the main reading surface. Keep
// native syntax hues and diff markers, but soften the bright foreground in dark
// appearance. Light syntax inks are already dark enough for small text.
func chatEditDiffTheme(window *ui.Theme) *editor.Theme {
	theme := editor.DefaultTheme(window)
	if window.Dark {
		theme.Text = theme.Text.Mix(theme.Background, 0.16)
		// Diff gutter numbers use the change colors directly, not Text or a
		// token, so soften them together or they stay brighter than the code.
		theme.Added = theme.Added.Mix(theme.Background, 0.16)
		theme.Deleted = theme.Deleted.Mix(theme.Background, 0.16)
		theme.Modified = theme.Modified.Mix(theme.Background, 0.16)
		for kind := range theme.Tokens {
			color := theme.Tokens[kind].Color
			if color.A != 0 && kind != int(editor.TokenComment) && kind != int(editor.TokenInvalid) {
				theme.Tokens[kind].Color = color.Mix(theme.Background, 0.12)
			}
		}
	} else {
		theme.Text = theme.Text.Mix(theme.Background, 0.08)
	}
	return theme
}

// Keep a retained native viewer in sync when the system or Ally theme changes.
func bindChatDiffTheme(theme **editor.Theme, refresh func()) {
	ui.Watch(ui.Current().Theme, func(current, previous *ui.Theme) {
		*theme = chatEditDiffTheme(current)
		if previous != nil {
			refresh()
		}
	})
}

func chatPatchSeparators(p editor.FilePatch, ink s.Color) func(ui.Element, *editor.DiffSeparator) {
	gaps := patchGapLabels(p)
	return func(el ui.Element, separator *editor.DiffSeparator) {
		if separator.Header != "" {
			el.Role(ui.RoleNone).Label("").PassThrough(true)
			if label := gaps[separator.Header]; label != "" {
				el.Style(s.Direction(s.Horizontal), s.Align(s.Center), s.Padding(0, 12))
				ui.Text(label).Style(s.FontSize(fsTiny), s.TextColor(ink), s.SingleLine(true)).Unselectable().PassThrough(true)
			}
			return
		}
		editor.DefaultSeparator(el, separator)
	}
}

func (a *desktop) diffBlock(key, path, source string) {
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
	rows := patchPreviewRows(patch)
	inlineEnd := min(rows, maxInlineEditDiffRows)
	limit := ui.NewSignal(min(rows, compactEditDiffRows))
	full := ui.NewSignal(false)
	ui.Column().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true)).Children(func() {
		ui.DynamicOn(limit.Get, func(n int) {
			preview := previewPatch(patch, n)
			state := nativePatchState(preview)
			bindChatDiffTheme(&state.Theme, state.Refresh)
			state.NoInvisibleCharacters = true
			state.NoLineNumbers = sampleNote != ""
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
			state.RenderSeparator = chatPatchSeparators(preview, a.secondaryInk())
			box := ui.Column().Key(key+"-scroll").Label("Edit diff").Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Overflow(s.Clip))
			if sampleNote != "" {
				uikit.Tooltip(box, sampleNote)
			}
			box.Children(func() {
				uikit.DiffViewer(state).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Height(height), s.MarginTop(-nativePatchHeaderHeight))
			})
			if n < inlineEnd || n > compactEditDiffRows || rows > inlineEnd {
				ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(gapField), s.Wrap(true)).Children(func() {
					if n < rows {
						transcriptAction(key+"-more", "Show more").OnClick(func() {
							a.holdTranscriptPlace()
							if n < inlineEnd {
								limit.Set(min(inlineEnd, n+moreEditDiffRows))
							} else {
								full.Set(true)
							}
						})
					}
					if n > compactEditDiffRows {
						transcriptAction(key+"-less", "Show less").OnClick(func() { a.holdTranscriptPlace(); limit.Set(compactEditDiffRows) })
					}
				})
			}
		})
		if rows > inlineEnd {
			editFullDiffDialog(full, path, patch, sampleNote)
		}
	})
}

// The full saved receipt mounts only while the dialog is open. Native editor
// scrolling is appropriate in this dedicated viewport, not the chat list.
func editFullDiffDialog(open *ui.Signal[bool], path string, patch editor.FilePatch, sampleNote string) {
	size := ui.Current().Size()
	uikit.Dialog(open, widthModalWide, func(panel ui.Element) {
		panel.Label("Full diff").Style(s.Width(func() float32 { return size.Get().Width * 0.9 }), s.Height(func() float32 { return size.Get().Height * 0.85 }))
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(gapField)).Children(func() {
			ui.Row().Style(s.Align(s.Center), s.Gap(gapField)).Children(func() {
				ui.Text(path).Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.Font(monoFamily), s.FontSize(fsTool)).TooltipTruncated()
				iconAction("edit-full-diff-close", locales.Text("关闭"), "close", 24, func() { open.Set(false) })
			})
			state := nativePatchState(patch)
			bindChatDiffTheme(&state.Theme, state.Refresh)
			state.Inline = editor.DiffInlineNone
			state.NoInvisibleCharacters = true
			if sampleNote != "" {
				state.NoLineNumbers = true
				state.RenderSeparator = chatPatchSeparators(patch, uikit.SecondaryInk(nil))
			}
			viewer := uikit.DiffViewer(state).Label("Full edit diff").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0))
			if sampleNote != "" {
				uikit.Tooltip(viewer, sampleNote)
			}
		})
	})
}
