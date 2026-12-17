// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"errors"
	"fmt"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"strings"
	"testing"
	"time"
)

type fakePreviewSurface struct {
	loads, destroys int
	request         previewRequest
}

func (p *fakePreviewSurface) Load(r previewRequest)    { p.loads++; p.request = r }
func (p *fakePreviewSurface) Destroy()                 { p.destroys++ }
func (p *fakePreviewSurface) IsDestroyed() bool        { return p.destroys > 0 }
func (p *fakePreviewSurface) Native() ui.NativeWebView { return nil }
func (p *fakePreviewSurface) Status() (bool, error)    { return true, nil }

func TestPreviewRetentionAndCapacity(t *testing.T) {
	var pool previewPool
	var created []*fakePreviewSurface
	create := func() (previewSurface, error) {
		p := &fakePreviewSurface{}
		created = append(created, p)
		return p, nil
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	first := previewRequest{Key: "session:1", Kind: "mermaid", Source: "flowchart TD; A-->B"}
	pool.sync([]previewRequest{first}, now, create)
	expiry := pool.sync(nil, now, create)
	if expiry != now.Add(previewRetention) || created[0].destroys != 0 {
		t.Fatal("offscreen preview was not retained until its deadline")
	}
	pool.sync([]previewRequest{first}, now.Add(time.Second), create)
	if len(created) != 1 || created[0].loads != 1 {
		t.Fatal("returning preview was recreated or reloaded")
	}
	updated := first
	updated.Source = "flowchart TD; B-->C"
	pool.sync([]previewRequest{updated}, now.Add(time.Second), create)
	if len(created) != 1 || created[0].loads != 2 {
		t.Fatal("changed content did not reload its existing surface")
	}
	pool.release("other:")
	if len(pool.entries) != 1 {
		t.Fatal("unrelated session release removed a preview")
	}
	pool.sync(nil, now.Add(2*time.Second), create)
	pool.sync(nil, now.Add(2*time.Second+previewRetention), create)
	if len(pool.entries) != 0 || created[0].destroys != 1 {
		t.Fatal("expired preview was not destroyed")
	}

	var requests []previewRequest
	for i := 0; i < maxLivePreviews; i++ {
		requests = append(requests, previewRequest{Key: fmt.Sprint(i)})
	}
	targets := previewTargets(append(append([]previewRequest{requests[0]}, requests...), previewRequest{Key: "overflow"}))
	if len(targets) != maxLivePreviews {
		t.Fatal("preview target limit or deduplication failed")
	}
	pool.sync(targets, now, create)
	if !pool.matches(targets, now) {
		t.Fatal("stable visible previews triggered reconciliation")
	}
	pool.sync(requests[1:], now.Add(time.Second), create)
	replacement := previewRequest{Key: "replacement"}
	pool.sync(append(requests[1:], replacement), now.Add(2*time.Second), create)
	if len(created) != 1+maxLivePreviews || len(pool.entries) != maxLivePreviews {
		t.Fatal("new visible preview failed to reuse a retained slot")
	}
	if pool.entries[replacement.Key].surface != created[1] || created[1].loads != 2 {
		t.Fatal("offscreen surface was not transferred to visible preview")
	}
	pool.release("")
	for _, surface := range created {
		if surface.destroys != 1 {
			t.Fatal("release did not destroy each surface exactly once")
		}
	}
}

func TestPreviewOverflowShowsDeferredMessage(t *testing.T) {
	a := &desktop{}
	tt := ui.NewTester(func() {
		a.previewRequests = nil
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {

			for i := 0; i <= maxLivePreviews; i++ {
				ui.Column().Key(fmt.Sprint(i)).Style(s.Width(150)).Children(func() {
					a.previewView(previewRequest{Key: fmt.Sprint(i)})
				})
			}
		})
	}, 1000, 500)
	tt.Frame()
	tt.Frame()
	if err := tt.Click("同屏最多加载 4 个预览，滚动后自动加载"); err != nil {
		t.Fatal("overflow preview must explain why it is waiting:", err)
	}
	if previewDeferred(a.previewRequests[1:], "4") {
		t.Fatal("preview did not become eligible after an earlier block left view")
	}
}

func TestPreviewCreationFailureDoesNotRetryEveryFrame(t *testing.T) {
	var pool previewPool
	targets := []previewRequest{{Key: "failed"}}
	attempts := 0
	create := func() (previewSurface, error) { attempts++; return nil, errors.New("unavailable") }
	pool.sync(targets, time.Now(), create)
	if !pool.matches(targets, time.Now()) {
		t.Fatal("creation failure schedules unbounded retries")
	}
	pool.sync(targets, time.Now(), create)
	if attempts != 1 {
		t.Fatal("failed preview retried without user action")
	}
}

func TestMermaidDocumentEscapesSourceAndUsesLocalEngine(t *testing.T) {
	source := `flowchart TD; A["</script><script>alert(1)</script>"]`
	for _, dark := range []bool{false, true} {
		doc := mermaidDocument(source, dark)
		if strings.Contains(doc, source) || strings.Contains(doc, "<script>alert(1)") {
			t.Fatal("source escaped script context")
		}
		for _, required := range []string{"mermaid.initialize", "mermaid.render", "securityLevel:'strict'", "connect-src 'none'", "out.textContent=", "htmlLabels:false"} {
			if !strings.Contains(doc, required) {
				t.Fatalf("missing %s", required)
			}
		}
	}
}

func TestPreviewDemandOnlyAfterVisibleGeometry(t *testing.T) {
	a := &desktop{}
	show := ui.NewSignal(true)
	req := previewRequest{Key: "session:visible", Kind: "mermaid", Source: "flowchart TD; A-->B"}
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Show(show, func() { a.previewView(req) })
		})
	}, 800, 500)
	tt.Frame()
	if len(a.previewRequests) != 1 || a.previewRequests[0] != req {
		t.Fatal("visible placeholder did not request preview")
	}
	show.Set(false)
	tt.Frame()
	if len(a.previewRequests) != 0 {
		t.Fatal("hidden preview retained demand")
	}
	if cap(a.previewRequests) > 0 && a.previewRequests[:1][0].Source != "" {
		t.Fatal("unmounted preview retained its source in the backing array")
	}
}

func TestMermaidMarkdownOpenFence(t *testing.T) {
	a := &desktop{prefs: defaultPrefs()}
	options := a.readingMarkdownOptions("session:markdown")
	a.configureReadingMarkdown(options)
	source := ui.NewSignal("```mermaid\nflowchart TD; A-->B\n")
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { markdown.View(source, options) })
	}, 800, 600)
	tt.Frame()
	if len(a.previewRequests) != 0 {
		t.Fatal("open fence requested heavy renderer")
	}
	source.Set(source.Peek() + "```")
	tt.Frame()
	tt.Frame()
	if len(a.previewRequests) != 1 {
		t.Fatal("closed fence did not request Mermaid preview")
	}
}

func TestPreviewDemandFollowsScrollVisibility(t *testing.T) {
	a := &desktop{}

	scroll := ui.NewScrollState()
	req := previewRequest{Key: "session:scrolled", Kind: "mermaid", Source: "flowchart TD; A-->B"}
	tt := ui.NewTester(func() {
		ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill)).TrackScroll(scroll).Children(func() {
			ui.Column().Style(s.Width(s.Fill)).Children(func() {
				ui.Box().Style(s.Height(900))
				a.previewView(req)
			})
		})
	}, 800, 500)
	tt.Frame()
	if len(a.previewRequests) != 0 {
		t.Fatal("offscreen block requested browser")
	}
	scroll.ScrollTo(0, 900)
	tt.Frame()
	tt.Frame()
	if len(a.previewRequests) != 1 {
		t.Fatal("scrolling into view did not request browser")
	}
	scroll.ScrollTo(0, 0)
	tt.Frame()
	tt.Frame()
	if len(a.previewRequests) != 0 {
		t.Fatal("scrolling out retained browser demand")
	}
}

func TestPreviewReadinessIgnoresRetiredLoads(t *testing.T) {
	var state previewLoadState
	old := state.begin()
	current := state.begin()
	if state.complete(old) || state.ready {
		t.Fatal("late completion revealed reused surface")
	}
	if !state.complete(current) || !state.ready {
		t.Fatal("current render did not reveal surface")
	}
	if state.complete(current) {
		t.Fatal("duplicate completion was not ignored")
	}
	token := state.begin()
	state.err = errors.New("timeout")
	if state.complete(token) {
		t.Fatal("late completion dismissed timeout")
	}
	token = state.begin()
	if state.err != nil || state.ready {
		t.Fatal("new load retained previous state")
	}
	state.generation++ // destroy invalidates callbacks
	if state.complete(token) {
		t.Fatal("destroyed surface accepted callback")
	}
}

func TestPreviewReadinessDocuments(t *testing.T) {
	for _, mermaid := range []bool{true, false} {
		document := "<head><meta charset=\"utf-8\"></head><body>chart</body>"
		ready := previewReadyDocument(document, "test-token", mermaid)
		for _, required := range []string{"document.fonts.ready", "requestAnimationFrame", "setTimeout(once,120)", "document.title=\"test-token\""} {
			if !strings.Contains(ready, required) {
				t.Fatalf("missing readiness step: %s", required)
			}
		}
		if strings.Contains(ready, "addEventListener('load'") == mermaid {
			t.Fatal("Mermaid must wait for async renderer, HTML for page load")
		}
	}
}

func TestPreviewLoadingKeepsFixedGeometry(t *testing.T) {
	a := &desktop{}
	req := previewRequest{Key: "loading"}
	var bounds ui.Rect
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			a.previewView(req)
			marker := ui.Box().Key("after").Style(s.Height(20))
			bounds = marker.Bounds()
		})
	}, 800, 600)
	tt.Frame()
	if err := tt.Click("正在加载图表预览"); err != nil {
		t.Fatal("loading indicator is missing:", err)
	}
	before := bounds.Y
	a.previews.entries = map[string]*previewEntry{"loading": {request: req, err: errors.New("failed")}}
	tt.Frame()
	tt.Frame()
	if bounds.Y != before {
		t.Fatalf("loading/error changed neighboring layout: %v -> %v", before, bounds.Y)
	}
}
