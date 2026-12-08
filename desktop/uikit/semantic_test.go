package uikit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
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
