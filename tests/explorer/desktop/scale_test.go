//go:build ally_explorer

// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"fmt"
	"testing"
	"time"

	backend "ally-dev/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// onDemandTree builds the explorer on a workspace holding one expanded
// directory with rows entries, laid out once.
func onDemandTree(t *testing.T, rows int) (*desktop, *ui.Tester) {
	t.Helper()
	a := &desktop{prefs: defaultPrefs(), page: "chat", tabs: []*conversation{{Workspace: "/work/scale"}}}
	a.files = []backend.FileEntry{
		{Path: "src", Name: "src", Dir: true},
		{Path: "README.md", Name: "README.md"},
	}
	a.expandedFiles().Add("src")
	children := make([]backend.FileEntry, 0, rows)
	for i := range rows {
		name := fmt.Sprintf("f-%05d.go", i)
		children = append(children, backend.FileEntry{Path: "src/" + name, Name: name})
	}
	a.fileChildren = map[string][]backend.FileEntry{"src": children}
	a.reindexFileTree()
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())
		c.DisableAnimations()
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Stretch)).Children(func() { a.viewRegion("file-tree", a.fileTree) })
	}, 320, 500)
	t.Cleanup(tt.Close)
	tt.Frame()
	return a, tt
}

// frameCost measures an idle frame, where retained views should do no work.
func frameCost(tt *ui.Tester) (float64, time.Duration) {
	allocs := testing.AllocsPerRun(20, tt.Frame)
	start := time.Now()
	for range 50 {
		tt.Frame()
	}
	return allocs, time.Since(start) / 50
}

// scrollCost measures actual viewport changes rather than idle frames that
// no longer build any rows on MyGo's retained rendering path. Jump between
// two disjoint, equally sized windows and then restore the top for assertions.
func scrollCost(t *testing.T, tt *ui.Tester, state *ui.ScrollState) (float64, time.Duration) {
	t.Helper()
	end := min(state.MaxY(), 23*32)
	state.ScrollTo(0, end)
	tt.Frame()
	tt.Frame()
	if state.Y() <= 0 {
		t.Fatal("scroll benchmark failed to move the viewport")
	}
	step := func() {
		y := end
		if state.Y() > 0 {
			y = 0
		}
		state.ScrollTo(0, y)
		tt.Frame()
		tt.Frame()
	}
	allocs := testing.AllocsPerRun(20, step)
	start := time.Now()
	for range 50 {
		step()
	}
	duration := time.Since(start) / 50
	state.ScrollTo(0, 0)
	tt.Frame()
	tt.Frame()
	return allocs, duration
}

// TestOnDemandExplorerTreeScale reports what a frame of the tree costs at
// 1000 to 10000 open rows: the rows outside the view must not be built, so
// only the flattening of the open rows may grow.
func TestOnDemandExplorerTreeScale(t *testing.T) {
	smallest := 0.0
	for _, rows := range []int{1000, 2000, 8000, 10000} {
		a, tt := onDemandTree(t, rows)
		idle, _ := frameCost(tt)
		allocs, perFrame := scrollCost(t, tt, a.fileScroll)
		t.Logf("rows=%d  %.2fms/jump  %.0f allocs/jump  %.0f idle allocs  scroll extent=%.0f", rows, float64(perFrame.Microseconds())/1000, allocs, idle, a.fileScroll.MaxY())
		if a.fileScroll.MaxY() < float32(rows-30)*23 {
			t.Fatalf("rows=%d: scroll extent only %.0f", rows, a.fileScroll.MaxY())
		}
		if rows == 1000 {
			smallest = allocs
			continue
		}
		if allocs > smallest*1.2 {
			t.Fatalf("rows=%d: %.0f allocations a frame against %.0f at 1000 rows", rows, allocs, smallest)
		}
	}

	a, tt := onDemandTree(t, 10000)
	if !tt.HasText("f-00000.go") {
		t.Fatal("the first row in view was not built")
	}
	if tt.HasText("f-09000.go") {
		t.Fatal("a row far below the view was built")
	}
	a.fileScroll.ScrollTo(0, a.fileScroll.MaxY())
	tt.Frame()
	tt.Frame()
	if !tt.HasText("f-09999.go") || tt.HasText("f-00000.go") {
		t.Fatal("scrolling to the bottom did not reveal the last file and release the first")
	}
}

// TestOnDemandExplorerSearchScale searches a workspace whose tree already holds
// ten thousand rows: the results replace the rows and build only those in view.
func TestOnDemandExplorerSearchScale(t *testing.T) {
	a, tt := onDemandTree(t, 10000)
	entries, children, opened := explorerSearchTree([]backend.FileEntry{
		{Path: "src/one.go"}, {Path: "src/two.go"}, {Path: "deep/three.go"},
	})
	a.files, a.fileChildren = entries, children
	a.resetFileOutline()
	for path := range opened {
		a.expandedFiles().Add(path)
	}
	a.reindexFileTree()
	allocs, perFrame := frameCost(tt)
	t.Logf("search results: %.2fms/frame  %.0f allocs/frame", float64(perFrame.Microseconds())/1000, allocs)
	if !tt.HasText("one.go") || !tt.HasText("three.go") {
		t.Fatal("the search results are missing")
	}
}
