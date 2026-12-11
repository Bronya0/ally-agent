package desktop

import (
	"bytes"
	"image"

	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestWelcomePopoverAppearsOverActualChat(t *testing.T) {
	conv := &conversation{ID: "welcome-animation"}
	a := &desktop{page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}, mcpSummary: "mcp-trigger"}
	tt := ui.NewTester(func() {
		c := ui.Current()
		c.SetTheme(a.theme())

		width := c.Size().Get().Width
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.chatColumn(width) })
	}, 1280, 850)
	if err := tt.Click("mcp-trigger"); err != nil {
		t.Fatal(err)
	}
	capture := func() *image.RGBA {
		img := tt.Image()
		copyImage := image.NewRGBA(img.Bounds())
		copy(copyImage.Pix, img.Pix)
		return copyImage
	}
	start := capture()
	tt.Advance(90 * time.Millisecond)
	mid := capture()
	tt.Advance(200 * time.Millisecond)
	end := capture()
	r, ok := tt.Find("管理 MCP 服务")
	if !ok || r.W < 1 || r.H < 1 {
		t.Fatalf("popup has no visible action: %v", r)
	}
	area := image.Rect(int(r.X), int(r.Y), int(r.X+r.W), int(r.Y+r.H))
	regionEqual := func(a, b *image.RGBA) bool {
		for y := area.Min.Y; y < area.Max.Y; y++ {
			from := a.PixOffset(area.Min.X, y)
			to := a.PixOffset(area.Max.X, y)
			if !bytes.Equal(a.Pix[from:to], b.Pix[from:to]) {
				return false
			}
		}
		return true
	}
	if regionEqual(start, mid) || regionEqual(mid, end) {
		t.Fatal("actual welcome popup skipped its visible transition")
	}
}

func TestWelcomeSwitchesBetweenPopovers(t *testing.T) {
	conv := &conversation{ID: "welcome-switch"}
	a := &desktop{page: "chat", prefs: defaultPrefs(), tabs: []*conversation{conv}, mcpSummary: "mcp-trigger", builtinToolCount: 37}
	tt := ui.NewTester(func() {
		c := ui.Current()

		width := c.Size().Get().Width
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() { a.chatColumn(width) })
	}, 1280, 850)
	if err := tt.Click("mcp-trigger"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(250 * time.Millisecond)
	if err := tt.Click("0 个可用"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(250 * time.Millisecond)
	if a.welcomeMCP.Peek() || !a.welcomeSkills.Peek() {
		t.Fatalf("switch left incorrect popup state: mcp=%t skills=%t", a.welcomeMCP.Peek(), a.welcomeSkills.Peek())
	}
	if r, ok := tt.Find("管理技能"); !ok || r.W == 0 || r.H == 0 {
		t.Fatalf("skills popup not visible: %v", r)
	}
}
