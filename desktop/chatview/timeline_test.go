// SPDX-License-Identifier: GPL-3.0-only
package chatview

import (
	"fmt"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

func integers(n int) []int {
	a := make([]int, n)
	for i := range a {
		a[i] = i
	}
	return a
}

func newTestTimeline() *Timeline[int, int] {
	return NewTimeline(nil, func(i int) int { return i })
}

func TestStreamUpdatesOnlyTheMountedBody(t *testing.T) {
	feed := newTestTimeline()
	const n = 200
	feed.SetRows(integers(n))
	built := 0
	latest := Body{Markdown: "original answer"}
	options := &markdown.Options{Reveal: &markdown.Reveal{Unit: markdown.AtOnce}}
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		feed.Mount(func(i int, _ ui.ListRow) {
			built++
			if i != n-1 {
				ui.Textf("history %d", i).Style(s.Height(24))
				return
			}
			source := feed.Stream(i, latest)
			markdown.Stream(func() string { return source.Get().Markdown }, func() bool { return source.Get().Done }, options).Style(s.Width(s.Fill))
		}).Style(s.Width(s.Fill), s.Grow(1))
	}, 370, 166)
	defer tt.Close()
	tt.Frame()
	if !tt.HasText("original answer") || len(feed.streams) != 1 || built >= n {
		t.Fatalf("initial range: source mounted=%v, subscribers=%d, builds=%d, text=%q", tt.HasText("original answer"), len(feed.streams), built, tt.Texts())
	}
	count := built
	latest = Body{Markdown: "original answer with a delta"}
	feed.Publish(n-1, func() Body { return latest })
	tt.Frame()
	if got := built; got != count {
		t.Errorf("a text-only delta rebuilt rows: before %d, after %d", count, got)
	}
	if !tt.HasText("original answer with a delta") {
		t.Fatalf("delta not visible: %v", tt.Texts())
	}
	feed.View().ScrollTo(0, s.Start)
	tt.Frame()
	if len(feed.streams) != 0 || tt.HasText("original answer with a delta") {
		t.Fatal("an unmounted row kept its stream subscriber")
	}
	latest = Body{Markdown: "reply finished while hidden", Done: true}
	feed.Publish(n-1, func() Body {
		t.Error("computed a body for an unmounted row")
		return latest
	})
	feed.FollowLatest()
	tt.Frame()
	if !tt.HasText("reply finished while hidden") {
		t.Fatalf("remount did not use current history: %v", tt.Texts())
	}
}

func TestFollowAnimatesGrowthUnlessMotionIsReduced(t *testing.T) {
	const n = 24
	feed := newTestTimeline()
	feed.SetRows(integers(n))
	replyHeight := ui.NewSignal(float32(28))
	tt := ui.NewTester(func() {
		feed.Mount(func(i int, _ ui.ListRow) {
			if i == n-1 {
				ui.Box().Style(s.Height(replyHeight))
				return
			}
			ui.Box().Style(s.Height(28))
		}).Style(s.Width(s.Fill), s.Grow(1))
	}, 340, 210)
	t.Cleanup(tt.Close)
	scroll := feed.scroll
	before := scroll.Y()
	replyHeight.Set(108)
	tt.Frame()
	tt.Advance(120 * time.Millisecond)
	if y := scroll.Y(); y <= before || y >= scroll.MaxY() {
		t.Fatalf("stream growth should glide toward the end: before=%v, now=%v, end=%v", before, y, scroll.MaxY())
	}
	tt.Advance(time.Second)
	if !feed.View().AtEnd() || scroll.Y() != scroll.MaxY() {
		t.Fatal("the glide did not finish at the end")
	}

	settled := scroll.Y()
	tt.SetReduceMotion(true)
	replyHeight.Set(150)
	tt.Frame()
	if !feed.View().AtEnd() || scroll.Y() <= settled || scroll.Y() != scroll.MaxY() {
		t.Fatal("growth should follow the end immediately with reduced motion")
	}
}

func TestFollowUsesScrollIntentAndRestoresTheConversation(t *testing.T) {
	feed := newTestTimeline()
	feed.SetRows(integers(80))
	shown := ui.NewSignal(true)
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Show(shown, func() {
				list := feed.Mount(func(i int, _ ui.ListRow) { ui.Text(fmt.Sprint(i)).Style(s.Height(16 + float32(i%3)*6)) }).Style(s.Grow(1), s.Width(s.Fill))
				ui.Show(func() bool { return !list.AtEnd() }, func() { ui.Button("Latest").OnClick(feed.FollowLatest) })
			})
		})
	}, 340, 210)
	defer tt.Close()
	if !feed.View().AtEnd() || !tt.HasText("79") {
		t.Fatal("a new conversation did not start at the end")
	}
	tt.Scroll(ui.Point{X: 80, Y: 90}, 0, -380)
	tt.Advance(500 * time.Millisecond) // virtual tester clock
	first, _ := feed.View().Visible()
	if feed.View().AtEnd() || !tt.HasText("Latest") {
		t.Fatal("reading history did not stop following")
	}
	feed.SetRows(integers(84))
	tt.Frame()
	if after, _ := feed.View().Visible(); after != first || feed.View().AtEnd() {
		t.Fatalf("append moved the reader: first %d -> %d", first, after)
	}
	shown.Set(false)
	tt.Frame()
	if feed.View() != nil {
		t.Fatal("hiding the conversation kept the viewport mounted")
	}
	feed.SetRows(integers(88))
	shown.Set(true)
	tt.Frame()
	if after, _ := feed.View().Visible(); after != first || feed.View().AtEnd() {
		t.Fatalf("return moved the reader: first %d -> %d", first, after)
	}
	if err := tt.Click("Latest"); err != nil {
		t.Fatal(err)
	}
	if !feed.View().AtEnd() || !tt.HasText("87") {
		t.Fatal("jump did not resume following")
	}
	shown.Set(false)
	tt.Frame()
	feed.SetRows(integers(90))
	shown.Set(true)
	tt.Frame()
	if !feed.View().AtEnd() || !tt.HasText("89") {
		t.Fatal("a following conversation returned at its old end")
	}
}

func TestFollowLatestUsesRowsPublishedInSameEvent(t *testing.T) {
	feed := newTestTimeline()
	feed.SetRows(integers(80))
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			feed.Mount(func(i int, _ ui.ListRow) {
				ui.Text(fmt.Sprint(i)).Style(s.Height(32))
			}).Style(s.Grow(1), s.Width(s.Fill))
			ui.Button("Send").OnClick(func() {
				feed.SetRows(integers(81))
				feed.FollowLatest()
			})
		})
	}, 340, 210)
	t.Cleanup(tt.Close)
	feed.View().ScrollTo(0, s.Start)
	tt.Frame()
	if feed.View().AtEnd() {
		t.Fatal("did not leave the end before sending")
	}
	if err := tt.Click("Send"); err != nil {
		t.Fatal(err)
	}
	if !feed.View().AtEnd() || !tt.HasText("80") {
		t.Fatal("send did not scroll to the new last row")
	}
	feed.SetRows(integers(82))
	tt.Frame()
	if !feed.View().AtEnd() || !tt.HasText("81") {
		t.Fatal("the next reply did not follow the sent row")
	}
}

func TestToolFragmentChangesWithoutRemountingRows(t *testing.T) {
	const last = 79
	feed := newTestTimeline()
	feed.SetRows(integers(last + 1))
	state := "running"
	rows, tool, other := 0, 0, 0
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		feed.Mount(func(i int, _ ui.ListRow) {
			rows++
			if i < last-1 {
				ui.Textf("history %d", i)
				return
			}
			feed.Fragment(i, func() {
				if i != last {
					other++
					ui.Text("another tool")
					return
				}
				tool++
				ui.Text("tool " + state)
			})
		}).RowHeight(23).Style(s.Width(s.Fill), s.Grow(1))
	}, 350, 150)
	defer tt.Close()
	if !tt.HasText("tool running") || !tt.HasText("another tool") {
		t.Fatalf("initial tool rows missing: %q", tt.Texts())
	}
	wantRows, wantTool, wantOther := rows, tool+1, other
	state = "finished"
	feed.Refresh(last)
	tt.Frame()
	if !tt.HasText("tool finished") || tt.HasText("tool running") {
		t.Fatalf("result did not replace progress: %q", tt.Texts())
	}
	if rows != wantRows || tool != wantTool || other != wantOther {
		t.Fatalf("update mounted rows=%d, updated tool=%d, neighboring tool=%d; want %d, %d, %d", rows, tool, other, wantRows, wantTool, wantOther)
	}
	feed.View().ScrollTo(0, s.Start)
	tt.Frame()
	if len(feed.fragments) != 0 {
		t.Fatal("unmounted tool fragments are still subscribed")
	}
	state = "cleared"
	feed.Refresh(last)
	tt.Frame()
	if tool != wantTool {
		t.Fatal("offscreen tool was rebuilt")
	}
	feed.FollowLatest()
	tt.Frame()
	if !tt.HasText("tool cleared") {
		t.Fatalf("remounted tool did not use current result: %q", tt.Texts())
	}
}

func TestFollowLatestIncludesReplyQueuedBeforeLayout(t *testing.T) {
	feed := newTestTimeline()
	feed.SetRows(integers(80))
	replyHeight := ui.NewSignal(float32(180))
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			feed.Mount(func(i int, _ ui.ListRow) {
				switch i {
				case 80:
					ui.Text("Follow-up").Style(s.Height(32))
				case 81:
					ui.Text("Subagent update").Style(s.Height(32))
				case 82:
					ui.Box().Style(s.Height(replyHeight))
				default:
					ui.Text(fmt.Sprint(i)).Style(s.Height(32))
				}
			}).Style(s.Grow(1), s.Width(s.Fill))
			ui.Button("Send").OnClick(func() {
				feed.SetRows(integers(81))
				feed.FollowLatest()
				// The delivery notice and first reply chunk are published
				// before the native list lays out the sent message.
				feed.SetRows(integers(82))
				feed.SetRows(integers(83))
			})
		})
	}, 340, 210)
	t.Cleanup(tt.Close)
	if err := tt.Click("Send"); err != nil {
		t.Fatal(err)
	}
	if !feed.View().AtEnd() {
		t.Fatal("send stopped at the prompt and left the queued reply below the viewport")
	}
	replyHeight.Set(300)
	tt.Frame()
	if !feed.View().AtEnd() {
		t.Fatal("stream growth lost the end after sending")
	}
}
