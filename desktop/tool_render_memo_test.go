package desktop

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"ally-dev/internal/tools/edit"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestEditHeaderOpensEditorWithoutResettingDiffExpansion(t *testing.T) {
	conv := &conversation{ID: "edit", Workspace: t.TempDir()}
	file := &workspaceFile{Path: "edited.go", Editor: &editor.State{Buffer: editor.NewBuffer("package edited")}}
	a := &desktop{tabs: []*conversation{conv}, prefs: defaultPrefs(), workspaceFiles: map[string]*workspaceFile{workspaceKey(conv.Workspace): file}}
	var diff strings.Builder
	diff.WriteString("@@ -0,0 +1,30 @@\n")
	fmt.Fprintf(&diff, "+%s\n", strings.Repeat("x", 250))
	for i := 1; i < 30; i++ {
		fmt.Fprintf(&diff, "+change-%02d\n", i)
	}
	msg := map[string]any{"name": "edit", "toolCallId": "edit-call", "status": "success", "args": `{"files":[{"path":"edited.go"}]}`, "result": map[string]any{"diff": strings.TrimSuffix(diff.String(), "\n")}}
	conv.Messages = []map[string]any{msg}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24)).Children(func() { a.chatMessages(conv, 0) })
	}, 900, 1000)
	initial := scrollAnchor(t, tt, "Edit diff").H
	if initial > 280 || initial < 200 {
		t.Fatalf("unexpected compact diff height: %v", initial)
	}
	if err := tt.Click("Show more"); err != nil {
		t.Fatalf("%v; texts=%v", err, tt.Texts())
	}
	expanded := scrollAnchor(t, tt, "Edit diff").H
	if expanded <= initial || expanded > 700 {
		t.Fatalf("diff expansion height %v -> %v", initial, expanded)
	}
	if err := tt.Click("工具详情 edit-call"); err != nil {
		t.Fatal(err)
	}
	if !a.explorer || a.activeFile() != file || len(conv.uiState().ToolOpen) != 0 || scrollAnchor(t, tt, "Edit diff").H != expanded {
		t.Fatal("header did not open the retained editor independently of diff expansion")
	}
	conv.mountedChatList().ScrollToEnd()
	tt.Frame()
	tt.Scroll(scrollAnchor(t, tt, "Edit diff").Center(), 400, 0)
	if err := tt.Click("Show less"); err != nil {
		t.Fatal(err)
	}
	if scrollAnchor(t, tt, "Edit diff").H != initial {
		t.Fatal("diff collapse stopped working")
	}
	// An old frame's callback must not interpret its relative path in a new tab.
	a.tabs = append(a.tabs, &conversation{ID: "other", Workspace: t.TempDir()})
	a.active = 1
	a.explorer = false
	a.openToolFile(conv, "edited.go")
	if a.explorer || a.activeFile() != nil {
		t.Fatal("queued file navigation changed a different workspace")
	}
}

// A short native preview must fit its actual code rows, not the chat viewport.
func TestEditShortDiffFitsContent(t *testing.T) {
	conv := &conversation{ID: "short-edit", Workspace: t.TempDir()}
	a := &desktop{tabs: []*conversation{conv}, prefs: defaultPrefs()}
	conv.Messages = []map[string]any{{
		"name": "edit", "toolCallId": "short-edit", "status": "success",
		"args":   `{"files":[{"path":"main.go"}]}`,
		"result": map[string]any{"path": "main.go", "diff": "@@ -11,2 +11,3 @@\n \n+// main starts the program.\n func main() {"},
	}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24)).Children(func() { a.chatMessages(conv, 0) })
	}, 1000, 760)
	defer tt.Close()
	h := scrollAnchor(t, tt, "Edit diff").H
	if h < 55 || h > 70 {
		t.Fatalf("three-line diff occupies %v DIPs, want compact 55-70 without header", h)
	}
	for _, label := range tt.Texts() {
		if strings.HasPrefix(label, "@@ ") {
			t.Fatalf("chat diff exposes redundant header: %q", label)
		}
	}
	if tt.HasText("Show more") {
		t.Fatal("short diff should not need expansion")
	}
}

func TestFinishedCreateReleasesLargeArgumentsAndKeepsPreviewNavigation(t *testing.T) {
	conv := &conversation{ID: "large-create", Workspace: t.TempDir()}
	file := &workspaceFile{Path: "new.txt", Editor: &editor.State{Buffer: editor.NewBuffer("created content")}}
	a := &desktop{tabs: []*conversation{conv}, prefs: defaultPrefs(), workspaceFiles: map[string]*workspaceFile{workspaceKey(conv.Workspace): file}}
	content := strings.Repeat("old line\n", 3000) + "last-1\nlast-2\nlast-3\nlast-4\nlast-5\nlast-6\n"
	raw, _ := json.Marshal(map[string]any{"path": "new.txt", "content": content, "overwrite": true})
	a.applyToolEvent(conv, "tool:start", map[string]any{"name": "create", "toolCallId": "call", "args": string(raw)})
	if str(conv.Messages[0], "args") != string(raw) {
		t.Fatal("streaming arguments changed before completion")
	}
	a.applyToolEvent(conv, "tool:result", map[string]any{"name": "create", "toolCallId": "call", "result": map[string]any{"path": "new.txt"}})
	m := conv.Messages[0]
	if len(str(m, "args")) > 1024 || !boolOf(parseToolArgs(str(m, "args")), "overwrite") {
		t.Fatal("completed create retained the file body or lost other argument fields")
	}
	a.applyToolEvent(conv, "tool:update", map[string]any{"name": "create", "toolCallId": "call", "args": string(raw)})
	if len(str(m, "args")) > 1024 {
		t.Fatal("a late update restored the completed file body")
	}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.chatMessages(conv, 0) })
	}, 800, 600)
	if !tt.HasText("last-1\nlast-2\nlast-3\nlast-4\nlast-5\nlast-6") || !tt.HasText("3001\n3002\n3003\n3004\n3005\n3006") {
		t.Fatalf("trimmed create lost its tail or original line numbers: %v", tt.Texts())
	}
	if err := tt.Click("工具详情 call"); err != nil {
		t.Fatal(err)
	}
	if a.activeFile() != file || len(conv.uiState().ToolOpen) != 0 {
		t.Fatal("trimmed create lost its file editor action")
	}
}

func TestMultiEditFileLinkOpensItsOwnPath(t *testing.T) {
	conv := &conversation{ID: "multi-edit", Workspace: t.TempDir()}
	file := &workspaceFile{Path: "second.go", Editor: &editor.State{Buffer: editor.NewBuffer("package second")}}
	a := &desktop{tabs: []*conversation{conv}, prefs: defaultPrefs(), workspaceFiles: map[string]*workspaceFile{workspaceKey(conv.Workspace): file}}
	msg := map[string]any{"name": "edit", "toolCallId": "multi-call", "status": "success", "result": map[string]any{"files": []any{
		map[string]any{"path": "first.go", "diff": "+first"},
		map[string]any{"path": "second.go", "diff": "+second"},
	}}}
	conv.Messages = []map[string]any{msg}
	// Choosing an already-open file leaves another path's load independent.
	ctx, _ := a.workspacePreview.beginLoad(conv.Workspace, "first.go")
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24)).Children(func() { a.chatMessages(conv, 0) })
	}, 900, 500)
	if err := tt.Click("second.go"); err != nil {
		t.Fatal(err)
	}
	if !a.explorer || a.activeFile() != file || ctx.Err() != nil || a.workspacePreview.pending == nil || len(conv.uiState().ToolOpen) != 0 {
		t.Fatal("file link did not choose its own editor or preserve the independent load")
	}
}

func TestDiffShowsRealLineNumbersAcrossOmittedContext(t *testing.T) {
	var old []string
	for i := 1; i <= 100; i++ {
		old = append(old, fmt.Sprintf("line %d", i))
	}
	updated := append([]string{}, old[:2]...)
	updated = append(updated, "inserted")
	updated = append(updated, old[2:]...)
	updated[90] = "changed"
	diff, _, _ := edit.GenerateEditDiffPreviewWithCounts(strings.Join(old, "\n"), strings.Join(updated, "\n"), 1<<20)
	patch, ok := editPatch("example.go", diff)
	if !ok || len(patch.Hunks) < 2 {
		t.Fatalf("folded preview was not converted: %s", diff)
	}
	want := map[string]int{"+inserted": 3, "-line 90": 90, "+changed": 91}
	for _, h := range patch.Hunks {
		old, next := h.OldStart, h.NewStart
		for _, line := range h.Lines {
			if strings.Contains(line, "unchanged lines") {
				t.Fatalf("omitted context is displayed as code: %s", line)
			}
			number := old
			if line[0] == '+' {
				number = next
			}
			if expected, ok := want[line]; ok {
				if number != expected {
					t.Fatalf("%q has line number %d, want %d", line, number, expected)
				}
				delete(want, line)
			}
			if line[0] != '+' {
				old++
			}
			if line[0] != '-' {
				next++
			}
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing diff rows: %v", want)
	}
}

func TestEditOmittedContextHasVisibleSeparator(t *testing.T) {
	a := &desktop{}
	// A pure insertion changes the new-side offset; the gap is still 95 lines.
	source := "@@ -4,0 +5,1 @@\n+insert\n@@ -100,1 +101,1 @@ second\n-old\n+new"
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Column().Style(s.Width(s.Fill)).Children(func() { a.diffBlock("gap", "test.go", source) })
	}, 800, 300)
	t.Cleanup(tt.Close)
	tt.Frame()
	if !tt.HasText("95 unchanged lines") || tt.HasText("@@") {
		t.Fatalf("expected a context gap without patch headers: %v", tt.Texts())
	}
}

func TestEditPreviewWheelScrollsOuterTranscript(t *testing.T) {
	for _, truncated := range []bool{false, true} {
		var b strings.Builder
		b.WriteString("@@ -0,0 +1,100 @@\n")
		for i := 0; i < 100; i++ {
			fmt.Fprintf(&b, "+line-%03d\n", i)
		}
		if truncated {
			b.WriteString("[diff truncated]\n")
		}
		a := &desktop{}
		state := ui.NewScrollState()
		tt := ui.NewTester(func() {
			ui.Current().DisableAnimations()
			ui.ScrollView().TrackScroll(state).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.NoShrink(true)).Children(func() {
					a.diffBlock("edit-wheel", "example.txt", strings.TrimSuffix(b.String(), "\n"))
					ui.Box().Style(s.Height(1000), s.NoShrink(true))
				})
			})
		}, 700, 400)
		before := state.Y()
		tt.Scroll(scrollAnchor(t, tt, "Edit diff").Center(), 0, 100)
		if state.Y() <= before {
			t.Errorf("vertical wheel trapped by diff (truncated=%t)", truncated)
		}
		tt.Close()
	}
}

// A full-height preview must not acquire even a one-pixel vertical range on
// other patch shapes (pure deletion, no newline, separated hunks).
func TestEditPreviewWheelPassesThroughPatchShapes(t *testing.T) {
	for _, source := range []string{
		"@@ -1,2 +0,0 @@\n-old a\n-old b",
		"@@ -1,1 +1,1 @@\n-old\n\\ No newline at end of file\n+new\n\\ No newline at end of file",
		"@@ -1,2 +1,2 @@\n-old\n+new\n context\n@@ -100,1 +100,1 @@\n-last-old\n+last-new",
	} {
		for _, scale := range []float32{1, 1.25, 1.5} {
			a := &desktop{}
			st := ui.NewScrollState()
			tt := ui.NewTester(func() {
				ui.Current().DisableAnimations()
				ui.ScrollView().TrackScroll(st).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.NoShrink(true)).Children(func() { a.diffBlock("patch", "main.go", source); ui.Box().Style(s.Height(1000), s.NoShrink(true)) })
				})
			}, 700, 400)
			tt.SetScale(scale)
			tt.Frame()
			r := scrollAnchor(t, tt, "Edit diff")
			before := st.Y()
			tt.Scroll(r.Center(), 0, 100)
			if st.Y() <= before {
				t.Errorf("wheel trapped scale=%v patch=%q", scale, source)
			}
			tt.Close()
		}
	}
}

// A streaming tool result arrives while the transcript follows the bottom.
// Test real painted pixels during the glide, not merely completed layout.
func TestEditDiffPaintsAllVisibleRowsDuringFollow(t *testing.T) {
	for _, scale := range []float32{1, 1.25, 1.5} {
		t.Run(fmt.Sprint(scale), func(t *testing.T) {
			a := &desktop{prefs: defaultPrefs()}
			a.prefs.Appearance = "dark"
			conv := &conversation{ID: "paint-edit", Busy: true, Workspace: t.TempDir()}
			a.tabs = []*conversation{conv}
			for i := 0; i < 15; i++ {
				conv.Messages = append(conv.Messages, map[string]any{"role": "assistant", "content": fmt.Sprintf("prior message %d", i)})
			}
			tt := ui.NewTester(func() {
				ui.Current().SetTheme(a.theme())
				ui.Column().Style(s.Height(s.Fill), s.Width(s.Fill)).Children(func() { a.chatMessages(conv, 0) })
			}, 900, 420)
			defer tt.Close()
			tt.SetScale(scale)
			tt.Advance(time.Second)
			a.applyToolEvent(conv, "tool:start", map[string]any{"name": "edit", "toolCallId": "paint", "args": `{"files":[{"path":"notrail.txt"}]}`})
			tt.Frame()
			tt.Advance(time.Second)
			a.applyToolEvent(conv, "tool:result", map[string]any{"name": "edit", "toolCallId": "paint", "result": map[string]any{"files": []any{map[string]any{"path": "notrail.txt", "diff": "@@ -1,3 +1,5 @@\n+zero 0\n first a\n middle b\n last c\n+new d"}}}})
			tt.Frame()
			checked := 0
			for _, dt := range []time.Duration{16 * time.Millisecond, 32 * time.Millisecond, 64 * time.Millisecond, 128 * time.Millisecond, 256 * time.Millisecond} {
				tt.Advance(dt)
				img := tt.Image()
				r, ok := tt.Find("Edit diff")
				if !ok || r.Y < 0 || (r.Y+r.H)*scale > float32(img.Bounds().Dy()) {
					continue
				}
				// The first and last inserted rows have green backgrounds separated by
				// three neutral context rows. The center column contains no glyphs.
				x := int((r.X + r.W/2) * scale)
				bands := 0
				prev := false
				for y := int(r.Y * scale); y < int((r.Y+r.H)*scale); y++ {
					red, g, blue, _ := img.At(x, y).RGBA()
					green := g > red+1500 && g > blue+700
					if green && !prev {
						bands++
					}
					prev = green
				}
				checked++
				if bands != 2 {
					t.Fatalf("visible patch painted %d of 2 inserted rows during follow, scale=%v rect=%+v", bands, scale, r)
				}
			}
			if checked == 0 {
				t.Fatal("fixture never exposed the whole patch during the glide")
			}
		})
	}
}

func TestEditPreviewCapAndFullDialog(t *testing.T) {
	for _, truncated := range []bool{false, true} {
		t.Run(fmt.Sprint(truncated), func(t *testing.T) {
			var b strings.Builder
			b.WriteString("@@ -0,0 +1,200 @@\n")
			for i := 0; i < 200; i++ {
				fmt.Fprintf(&b, "+line-%03d\n", i)
			}
			if truncated {
				b.WriteString("[diff truncated]\n")
			}
			a := &desktop{}
			st := ui.NewScrollState()
			tt := ui.NewTester(func() {
				ui.Current().DisableAnimations()
				ui.ScrollView().TrackScroll(st).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.diffBlock("cap", "large.go", strings.TrimSuffix(b.String(), "\n")) })
			}, 1000, 680)
			defer tt.Close()
			if _, ok := tt.Find("Full edit diff"); ok {
				t.Fatal("full viewer mounted eagerly")
			}
			if err := tt.Click("Show more"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			st.ScrollTo(0, st.MaxY())
			tt.Frame()
			if _, ok := tt.Find("Full edit diff"); ok {
				t.Fatal("first expansion opened the full viewer early")
			}
			if err := tt.Click("Show more"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			st.ScrollTo(0, st.MaxY())
			tt.Frame()
			if _, ok := tt.Find("Full edit diff"); ok {
				t.Fatal("second expansion opened the full viewer early")
			}
			if h := scrollAnchor(t, tt, "Edit diff").H; h > 2700 {
				t.Fatalf("inline preview exceeded height budget: %v", h)
			}
			if err := tt.Click("Show more"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			dialog := scrollAnchor(t, tt, "Full edit diff")
			if dialog.H < 100 || dialog.H > 680 {
				t.Fatalf("unbounded dialog: %+v", dialog)
			}
			tt.Scroll(dialog.Center(), 0, 1000)
			if err := tt.Click("关闭"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if _, ok := tt.Find("Full edit diff"); ok {
				t.Fatal("closed viewer retained")
			}
			if err := tt.Click("Show less"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if h := scrollAnchor(t, tt, "Edit diff").H; h > 300 {
				t.Fatalf("collapse retained expanded rows: %v", h)
			}
		})
	}
}
