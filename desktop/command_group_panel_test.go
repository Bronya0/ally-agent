package desktop

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The open panel is sized by the rows it draws. A guessed height left a blank
// band under a short run, and a long detail was clipped.
func TestCommandGroupPanelFitsItsRows(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "fit", Messages: []map[string]any{
		groupCommand("one", "command", "success"),
		groupCommand("two", "command", "success"),
		{"role": "assistant", "content": "AFTER-GROUP"},
	}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(20)).Children(func() {
			a.chatMessages(conv, 0)
		})
	}, 700, 700)
	defer tt.Close()
	tt.Frame()

	header, _ := tt.Find("工具分组 fit-explore-0")
	after, ok := tt.Find("AFTER-GROUP")
	if !ok {
		t.Fatalf("row after the group is missing: %v", tt.Texts())
	}
	gap := after.Y - (header.Y + header.H)
	// Two 24px rows plus the 2px gap between the card's parts; anything near a
	// fixed 240px band means the panel is still guessed rather than fitted.
	if gap > 60 {
		t.Fatalf("open panel leaves %vpx between its rows and the next row", gap)
	}
	if gap <= 0 {
		t.Fatalf("the group's rows overlap the next row: gap %v", gap)
	}
}

// A tool event rebuilds the group's row. The panel is open: its rows must stay
// where the reader scrolled them, not jump back to the first call.
func TestCommandGroupKeepsPanelScrollOnToolEvent(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "keep"}
	for i := 0; i < 20; i++ {
		conv.Messages = append(conv.Messages, groupCommand(fmt.Sprintf("c%d", i), "command", "success"))
	}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(20)).Children(func() {
			a.chatMessages(conv, 0)
		})
	}, 700, 400)
	defer tt.Close()

	key := "keep-explore-0"
	tt.Frame()

	scroll := conv.uiState().panelScroll(key)
	scroll.ScrollTo(0, 120)
	tt.Frame()
	tt.Frame()
	if y := scroll.Y(); y < 100 {
		t.Fatalf("the panel did not scroll: y=%v", y)
	}

	conv.Messages[3]["status"] = "error"
	conv.refreshTranscriptTool(3, -1)
	tt.Frame()
	tt.Frame()

	if y := conv.uiState().panelScroll(key).Y(); y < 100 {
		t.Fatalf("a tool event put the open panel back at y=%v", y)
	}
	if !tt.HasText("purpose c7") {
		t.Fatalf("the open panel lost the rows it was showing: %v", tt.Texts())
	}
}

// A disclosure takes the room of its rows in the same frame, with no motion:
// the transcript list measures a row once, so a panel that grew afterwards
// would keep the old slot and be clipped away.
func TestCommandGroupOpenTakesItsHeightAtOnce(t *testing.T) {
	a := &desktop{}
	conv := &conversation{ID: "fold", Messages: []map[string]any{
		groupCommand("a", "command", "success"),
		groupCommand("b", "command", "success"),
		{"role": "assistant", "content": "AFTER-GROUP"},
	}}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(20)).Children(func() {
			a.chatMessages(conv, 0)
		})
	}, 700, 900)
	defer tt.Close()
	tt.Frame()
	tt.Frame()

	if err := tt.Click("工具分组 fold-explore-0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	before, _ := tt.Find("AFTER-GROUP")
	if err := tt.Click("工具分组 fold-explore-0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("purpose a") || !tt.HasText("purpose b") {
		t.Fatalf("the open panel lost its rows: %v", tt.Texts())
	}
	opened, _ := tt.Find("AFTER-GROUP")
	if moved := opened.Y - before.Y; moved < 40 {
		t.Fatalf("the open panel did not take its height: the next row moved %v", moved)
	}

	if err := tt.Click("工具分组 fold-explore-0"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	closed, _ := tt.Find("AFTER-GROUP")
	if closed.Y != before.Y {
		t.Fatalf("the closed panel kept its height: %v, want %v", closed.Y, before.Y)
	}
}

func TestCommandTreeFollowsLatestUntilReaderScrollsUp(t *testing.T) {
	for _, kind := range []string{"command", "remote_run_command"} {
		t.Run(kind, func(t *testing.T) {
			a := &desktop{}
			conv := &conversation{ID: "follow-tree"}
			add := func(i int) {
				m := groupCommand(fmt.Sprint(i), kind, "success")
				if kind == "remote_run_command" {
					m["args"] = fmt.Sprintf(`{"alias":"dev","command":"echo %d"}`, i)
				}
				conv.Messages = append(conv.Messages, m)
			}
			for i := 0; i < 12; i++ {
				add(i)
			}
			tt := ui.NewTester(func() { ui.Current().DisableAnimations(); a.chatMessages(conv, 800) }, 800, 600)
			defer tt.Close()
			tt.Frame()
			key := "follow-tree-explore-0"
			scroll := conv.uiState().panelScroll(key)
			if scroll.MaxY() <= 0 || scroll.Y() < scroll.MaxY()-1 {
				t.Fatalf("tree did not start at end: %v/%v", scroll.Y(), scroll.MaxY())
			}
			add(12)
			conv.refreshTranscriptTool(12, -1)
			tt.Frame()
			tt.Frame()
			if scroll.Y() < scroll.MaxY()-1 {
				t.Fatalf("new branch did not follow: %v/%v", scroll.Y(), scroll.MaxY())
			}
			scroll.ScrollTo(0, 24)
			tt.Frame()
			tt.Frame()
			before := scroll.Y()
			add(13)
			conv.refreshTranscriptTool(13, -1)
			tt.Frame()
			tt.Frame()
			if scroll.Y() != before || scroll.Y() >= scroll.MaxY() {
				t.Fatalf("reader position changed: %v -> %v/%v", before, scroll.Y(), scroll.MaxY())
			}
		})
	}
}
