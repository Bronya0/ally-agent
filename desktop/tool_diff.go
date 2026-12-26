// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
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

// Keep long previews bounded; fit-content DiffView owns horizontal scrolling,
// line numbers, syntax colors and changed-line backgrounds. Raw output reuses the
// standard code preview instead of maintaining another diff renderer.
const (
	compactEditDiffRows = 12
	// MyGo v1.0.0-beta.16 reserves a 32 DIP block for every patch header,
	// even if RenderSeparator omits its content. Trim only the leading
	// block in the enclosing viewport. Between hunks, the space denotes
	// a discontinuity rather than suggesting contiguous source lines.
	nativePatchHeaderHeight = 32
)

func (a *desktop) diffBlock(key, path, source string) {
	if source == "" {
		return
	}
	patch, ok := editPatch(path, source)
	rows := strings.Count(strings.TrimSuffix(source, "\n"), "\n") + 1
	if ok {
		rows = 0
		for _, h := range patch.Hunks {
			rows += len(h.Lines) + 1
		}
	}
	expanded := ui.NewSignal(false)
	height := func() float32 {
		if expanded.Get() {
			return min(520, float32(rows+2)*20)
		}
		return 260
	}
	ui.Column().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true)).Children(func() {
		if ok {
			state := nativePatchState(patch)
			state.NoInvisibleCharacters = true
			state.Inline = editor.DiffInlineNone
			state.FitContent = true
			state.RenderSeparator = func(el ui.Element, separator *editor.DiffSeparator) {
				if separator.Header != "" {
					el.Role(ui.RoleNone).Label("").PassThrough(true)
					return
				}
				editor.DefaultSeparator(el, separator)
			}
			body := func() {
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Overflow(s.Clip)).Children(func() {
					uikit.DiffViewer(state).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.MarginTop(-nativePatchHeaderHeight))
				})
			}
			if rows > compactEditDiffRows {
				ui.ScrollView().Key(key+"-scroll").Label("Edit diff").Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Height(height), s.Overflow(s.Scroll)).Children(body)
			} else {
				ui.Column().Key(key+"-scroll").Label("Edit diff").Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true)).Children(body)
			}
		} else {
			// No synthetic line numbers or omitted sample diagnostics.
			uikit.CodePreview(uikit.CodePreviewOptions{Key: key + "-scroll", Label: "Edit diff", Expanded: true, Height: 260, Maximum: true},
				func() { toolCodeLines(source, "preview.diff", a.secondaryInk()) }).Style(s.MaxHeight(height))
		}
		if rows > compactEditDiffRows {
			ui.DynamicOn(expanded.Get, func(open bool) {
				label := "Expand diff"
				if open {
					label = "Show less"
				}
				transcriptAction(key+"-size", label).OnClick(func() { a.holdTranscriptPlace(); expanded.Set(!open) })
			})
		}
	})
}
