package uikit

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestFindBarUsesHostSignalsAndCallbacks(t *testing.T) {
	for _, mode := range []struct {
		name    string
		compact bool
	}{{"framed", false}, {"compact", true}} {
		t.Run(mode.name, func(t *testing.T) {
			query, flag := ui.NewSignal("initial"), ui.NewSignal(false)
			var changes int
			var steps []int
			var closed bool
			tt := ui.NewTester(func() {
				ui.Current().DisableAnimations()
				FindBar(FindBarOptions{
					Key: "find", Placeholder: "Query", Query: query, Compact: mode.compact,
					Ink: s.Palette.Text, Flags: []FindFlag{{Label: "Aa", Hint: "Case", Value: flag, OnChange: func() { changes++ }}},
					Status: func() string { return query.Get() }, PrevLabel: "Previous", NextLabel: "Next", CloseLabel: "Close",
					OnChange: func() { changes++ }, OnStep: func(n int) { steps = append(steps, n) }, OnClose: func() { closed = true },
				})
			}, 900, 200)
			t.Cleanup(tt.Close)
			tt.Frame()
			for _, glyph := range []string{"↑", "↓", "×"} {
				if bounds, ok := tt.Find(glyph); !ok || bounds.W <= 0 || bounds.H <= 0 {
					t.Fatalf("missing visible fallback %q: %+v", glyph, bounds)
				}
			}
			if err := tt.Click("Query"); err != nil {
				t.Fatal(err)
			}
			tt.Key(ui.Cmd, ui.KeyA)
			tt.Type("needle")
			if query.Peek() != "needle" || changes == 0 {
				t.Fatalf("query=%q changes=%d", query.Peek(), changes)
			}
			tt.Key(0, ui.KeyEnter)
			tt.Key(ui.Shift, ui.KeyEnter)
			if len(steps) != 2 || steps[0] != 1 || steps[1] != -1 {
				t.Fatalf("steps=%v", steps)
			}
			if err := tt.Click("Case"); err != nil {
				t.Fatal(err)
			}
			if !flag.Peek() {
				t.Fatal("toggle did not update host state")
			}
			if err := tt.Click("Next"); err != nil {
				t.Fatal(err)
			}
			if got := steps[len(steps)-1]; got != 1 {
				t.Fatalf("next step=%v", got)
			}
			if err := tt.Click("Previous"); err != nil {
				t.Fatal(err)
			}
			if got := steps[len(steps)-1]; got != -1 {
				t.Fatalf("previous step=%v", got)
			}
			// Option toggles and navigation leave focus with the query.
			if q, ok := tt.AccessByRole(ui.RoleTextField, "Query"); !ok || !q.Focused {
				t.Fatalf("search actions lost input focus: %+v", q)
			}
			tt.Type("!")
			if query.Peek() != "needle!" {
				t.Fatalf("typing after navigation: %q", query.Peek())
			}
			tt.Key(0, ui.KeyEscape)
			if !closed {
				t.Fatal("Esc did not request close")
			}
		})
	}
}

func TestChoiceCardNativeAndDescriptionClicksToggleOnce(t *testing.T) {
	value := ui.NewSignal(false)
	tt := ui.NewTester(func() {
		ChoiceCard(ChoiceCardOptions{Key: "opt", Label: "Option", Description: "Details", Checked: value, Ink: s.Palette.Text})
	}, 360, 160)
	t.Cleanup(tt.Close)
	if err := tt.Click("Option"); err != nil {
		t.Fatal(err)
	}
	if !value.Peek() {
		t.Fatal("checkbox did not toggle")
	}
	if err := tt.Click("Details"); err != nil {
		t.Fatal(err)
	}
	if value.Peek() {
		t.Fatal("description did not toggle whole card")
	}
}

func TestCollapsibleCardPreservesHostState(t *testing.T) {
	open, hidden := ui.NewSignal(true), ui.NewSignal(false)
	draft := ui.NewSignal("")
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		CollapsibleCard(CollapsibleCardOptions{Key: "card", Title: "Details", Open: open, Hidden: hidden.Get, Ink: s.Palette.Text}, func() {
			InputSignal(draft).Label("Draft")
		})
	}, 360, 240)
	t.Cleanup(tt.Close)
	if err := tt.Click("Draft"); err != nil {
		t.Fatal(err)
	}
	tt.Type("remember")
	if err := tt.Click("Details"); err != nil {
		t.Fatal(err)
	}
	if open.Peek() {
		t.Fatal("card did not close")
	}
	tt.Frame()
	if _, ok := tt.AccessNamed("Draft"); ok {
		t.Fatal("collapsed body remains accessible")
	}
	if err := tt.Click("Details"); err != nil {
		t.Fatal(err)
	}
	if !open.Peek() || draft.Peek() != "remember" {
		t.Fatal("reopening lost host state")
	}
	hidden.Set(true)
	tt.Frame()
	if _, ok := tt.AccessNamed("Details"); ok {
		t.Fatal("hidden card remains accessible")
	}
}

func TestAdaptiveInputCardPreservesFocusedEditorAndDrop(t *testing.T) {
	integrated, draft := ui.NewSignal(true), ui.NewSignal("")
	hover := ui.NewSignal(false)
	var paths []string
	drops := 0
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		AdaptiveInputCard("card", integrated.Get, hover.Get).Children(func() {
			ui.Show(integrated.Get, func() { AdaptiveInputHeader("greeting", nil).Children(func() { ui.Text("Welcome") }) })
			AdaptiveInputBody(integrated.Get).Children(func() {
				input := ui.TextAreaBase(draft)
				input.Label("Draft").Key("draft")
				AdaptiveTextAreaChrome(input, AdaptiveTextAreaOptions{
					Integrated: integrated.Get, IntegratedHeight: func() (float32, float32) { return 140, 200 },
					InlineMinHeight: 58, InlineMaxHeight: 200, FileHover: hover,
					OnFileDrop: func(p []string) { paths = p; drops++ },
				})
				ui.Text("Footer")
			})
		})
	}, 500, 260)
	t.Cleanup(tt.Close)
	if err := tt.Click("Draft"); err != nil {
		t.Fatal(err)
	}
	tt.Type("AB")
	tt.Key(0, ui.KeyLeft)
	before, _ := tt.Find("Draft")
	if !tt.DragFiles(before.Center()) || !hover.Peek() {
		t.Fatal("integrated input did not accept the drag and indicate hover")
	}
	tt.Frame()
	during, _ := tt.Find("Draft")
	if before != during {
		t.Fatal("hover changed the input's layout")
	}
	footer, _ := tt.Find("Footer")
	if tt.DragFiles(footer.Center()) || hover.Peek() {
		t.Fatal("non-drop footer falsely advertised a drop")
	}
	integrated.Set(false)
	tt.Frame()
	after, ok := tt.Find("Draft")
	if !ok || after.H >= before.H || !tt.Focused("Draft") {
		t.Fatalf("mode switch lost focused input: before=%v after=%v", before, after)
	}
	tt.Type("X")
	if draft.Peek() != "AXB" {
		t.Fatalf("lost caret: %q", draft.Peek())
	}
	if !tt.DragFiles(after.Center()) || !hover.Peek() {
		t.Fatal("inline drop target inactive")
	}
	tt.DragFilesOut()
	if hover.Peek() {
		t.Fatal("hover remained after drag leave")
	}
	if !tt.DropFiles(after.Center(), "/example.txt") || len(paths) != 1 || paths[0] != "/example.txt" || drops != 1 || hover.Peek() {
		t.Fatalf("drop callbacks=%d paths=%v hover=%v", drops, paths, hover.Peek())
	}
}

func TestMessageBubbleReservesActionsWithinNarrowWidth(t *testing.T) {
	clicks := 0
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			MessageBubble(MessageBubbleOptions{Key: "message", Label: "Message", BodyLabel: "Body", ActionsLabel: "Actions"}, func() {
				ui.Text("A much longer message intended to wrap inside the available width without breaking the transcript layout.")
			}, func(hidden func() bool) {
				ui.Button("Copy").IgnoreInput(hidden).OnClick(func() { clicks++ })
			})
			ui.Text("After")
		})
	}, 240, 220)
	t.Cleanup(tt.Close)
	tt.Frame()
	body, _ := tt.Find("Body")
	if body.W > 240*.85+1 || body.W <= 0 {
		t.Fatalf("bubble width %v", body)
	}
	after, _ := tt.Find("After")
	tt.MoveTo(body.Center())
	tt.Frame()
	if next, _ := tt.Find("After"); next != after {
		t.Fatalf("revealing actions moved row: %v -> %v", after, next)
	}
	if err := tt.Click("Copy"); err != nil {
		t.Fatal(err)
	}
	if clicks != 1 {
		t.Fatalf("click count=%d", clicks)
	}
}

func TestAttachmentChipSupportsOptionalDisplayErrorAndRemoveIcon(t *testing.T) {
	calls := 0
	tt := ui.NewTester(func() {
		AttachmentChip(AttachmentChipOptions{Key: "file", Name: "report.txt", DisplayError: "Unavailable", RemoveLabel: "Remove", OnRemove: func() { calls++ }})
	}, 280, 100)
	t.Cleanup(tt.Close)
	if !tt.HasText("Unavailable") || !tt.HasText("×") {
		t.Fatal("display-only error or remove fallback missing")
	}
	if err := tt.Click("Remove"); err != nil || calls != 1 {
		t.Fatalf("remove action: %v (%d)", err, calls)
	}
}

func TestDisclosureBodiesMountOnlyWhenVisible(t *testing.T) {
	open, hidden := ui.NewSignal(false), ui.NewSignal(false)
	selected := ui.NewSignal(0)
	var builds, live [3]int
	body := func(i int) {
		builds[i]++
		live[i]++
		ui.OnCleanup(func() { live[i]-- })
		ui.Text("pane")
	}
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Column().Children(func() {
			CollapsibleCard(CollapsibleCardOptions{Title: "Details", Open: open, Hidden: hidden.Get}, func() { body(0) })
			TabbedCard(TabbedCardOptions[int]{Open: open, Selected: selected, Tabs: func() []int { return []int{1, 2} }, Label: func(i int) string { return []string{"", "A", "B"}[i] }, Header: func(int, func() float32) {}}, body)
		})
	}, 400, 300)
	t.Cleanup(tt.Close)
	check := func(want [3]int) {
		t.Helper()
		tt.Frame()
		if live != want {
			t.Fatalf("mounted %v, want %v; builds %v", live, want, builds)
		}
	}
	check([3]int{})
	if builds != [3]int{} {
		t.Fatalf("built before opening: %v", builds)
	}
	open.Set(true)
	check([3]int{1, 1, 0})
	selected.Set(1)
	hidden.Set(true)
	check([3]int{0, 0, 1})
	open.Set(false)
	check([3]int{})
	selected.Set(0)
	check([3]int{})
	if builds != [3]int{1, 1, 1} {
		t.Fatalf("unexpected rebuilds: %v", builds)
	}
}
