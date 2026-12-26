package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"math"
	"testing"
)

func TestSemanticControls(t *testing.T) {
	selected, on, clicks := 0, false, 0
	tt := chineseTester(func() {
		ui.Column().Style(s.Gap(12)).Children(func() {

			Action("运行", ActionOptions{Tone: Primary, Style: Secondary}).OnClick(func() { clicks++ })

			Action("禁用", ActionOptions{Disabled: true}).OnClick(func() { clicks++ })

			Radios(&selected, []RadioOption[int]{{0, "第一项", false}, {1, "第二项", false}}, true)

			Switch(&on, "启用")

			ColorTag("可移除", TagOptions{Tone: Success, OnClose: func() { clicks++ }})
		})
	}, 480, 300)
	for _, label := range []string{"运行", "第二项", "启用", "移除 可移除"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if clicks != 2 || selected != 1 || !on {
		t.Fatalf("clicks=%d selected=%d on=%v", clicks, selected, on)
	}
	if err := tt.Click("禁用"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if clicks != 2 {
		t.Fatal("disabled action activated")
	}
}

func TestNotificationActionAndClose(t *testing.T) {
	actions, closed := 0, 0
	tt := chineseTester(func() {
		c := ui.Current()
		c.DisableAnimations()
		ui.Column().Style(s.Padding(60)).Children(func() {
			ui.Button("show notification").OnClick(func() {
				Notification(NotificationOptions{Title: "连接成功", Description: "服务器已连接", Timeout: -1, Action: "查看详情", OnAction: func() { actions++ }, OnClose: func() { closed++ }})
			})
		})
		Messages()
	}, 500, 300)
	if err := tt.Click("show notification"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("连接成功") || !tt.HasText("服务器已连接") {
		t.Fatal("notification content missing")
	}
	if err := tt.Click("查看详情"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if actions != 1 || closed != 1 || tt.HasText("连接成功") {
		t.Fatalf("action=%d closed=%d", actions, closed)
	}
	if err := tt.Click("show notification"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("关闭通知"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if actions != 1 || closed != 2 || tt.HasText("连接成功") {
		t.Fatalf("action=%d closed=%d", actions, closed)
	}
}

func TestRadioKeyboardAndSwitchLock(t *testing.T) {
	selected, on := 0, false
	tt := chineseTester(func() {
		ui.Column().Children(func() {

			Radios(&selected, []RadioOption[int]{{0, "One", false}, {1, "Two", true}, {2, "Three", false}}, false)

			SwitchWithOptions(&on, "Locked", SwitchOptions{Loading: true})
		})
	}, 480, 160)
	if err := tt.Click("One"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyRight)
	tt.Frame()
	if selected != 2 {
		t.Fatalf("keyboard should skip disabled option: %d", selected)
	}
	if err := tt.Click("Locked"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if on {
		t.Fatal("loading switch changed")
	}
}

func TestStatusMarkContrast(t *testing.T) {
	luminance := func(c s.Color) float64 {
		linear := func(v uint8) float64 {
			n := float64(v) / 255
			if n <= 0.04045 {
				return n / 12.92
			}
			return math.Pow((n+0.055)/1.055, 2.4)
		}
		return 0.2126*linear(c.R) + 0.7152*linear(c.G) + 0.0722*linear(c.B)
	}
	ratio := func(fg, bg s.Color) float64 {
		a, b := luminance(fg), luminance(bg)
		return (max(a, b) + 0.05) / (min(a, b) + 0.05)
	}
	for _, choice := range BuiltinThemes() {
		for _, dark := range []bool{false, true} {
			theme := BuiltinTheme(choice.ID, dark)
			for _, tone := range []Tone{Info, Success, Warning, Error} {
				if cr := ratio(theme.Resolve(statusMarkInk), ToneColorForTheme(theme, tone)); cr < 4.5 {
					t.Errorf("theme=%s dark=%t tone=%v: mark contrast %.2f", choice.ID, dark, tone, cr)
				}
			}
			if cr := ratio(theme.AccentText, theme.Accent); cr < 4.5 {
				t.Errorf("theme=%s dark=%t: primary action contrast %.2f", choice.ID, dark, cr)
			}
		}
	}
}

func TestToastLongTitleKeepsActionVisible(t *testing.T) {
	clicked := false
	tt := chineseTester(func() {
		ui.Current().DisableAnimations()
		ui.Button("show long toast").OnClick(func() {
			ui.Current().AddToast(ui.Toast{Title: "The connection could not be completed. Check the configuration and try again.", Type: "error", Timeout: -1, Action: "Try again", OnAction: func() { clicked = true }})
		})
		Messages()
	}, 320, 240)
	t.Cleanup(tt.Close)
	if err := tt.Click("show long toast"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	action, ok := tt.AccessNamed("Try again")
	if !ok || action.Offscreen || action.Bounds.X < 0 || action.Bounds.X+action.Bounds.W > 321 {
		t.Fatalf("toast action clipped: %+v", action)
	}
	if err := tt.Click("Try again"); err != nil || !clicked {
		t.Fatalf("action not reachable: %v", err)
	}
}
