package uikit

import (
	"github.com/egoist/mygo/ui"
	"testing"
)

func TestScrollableTabsDragThenClick(t *testing.T) {
	selected := ui.NewSignal(0)
	st := ui.NewScrollState()
	tt := ui.NewTester(func() {
		ScrollTabsSignal("strip", st, selected, TabOptions{Style: DefaultTabStyle}, nil, "First", "Second", "Third", "Fourth", "Fifth")
	}, 185, 100)
	t.Cleanup(tt.Close)
	tt.Frame()
	tab, ok := tt.Find("Second")
	if !ok {
		t.Fatal("missing tab")
	}
	from := tab.Center()
	to := from
	to.X -= 40
	tt.Drag(from, to)
	tt.Frame()
	if st.X() <= 0 || selected.Peek() != 0 {
		t.Fatalf("drag: scroll=%v max=%v selected=%v", st.X(), st.MaxX(), selected.Peek())
	}
	before := st.X()
	tt.FingerDown(to)
	tt.FingerMove(from)
	tt.FingerUp(from)
	tt.Frame()
	if st.X() >= before || selected.Peek() != 0 {
		t.Fatalf("touch drag: scroll=%v selected=%v", st.X(), selected.Peek())
	}
	if err := tt.Click("Second"); err != nil {
		t.Fatal(err)
	}
	if selected.Peek() != 1 {
		t.Fatal("click after drag did not select tab")
	}
}

func TestIconButtonDefaultHitTargetAndExplicitTightTarget(t *testing.T) {
	hits := 0
	tt := ui.NewTester(func() {
		ui.Row().Children(func() {
			IconButton("default", "default target", nil, 18, IconNormal, func() { hits++ })
			IconButtonSized("tight", "tight target", nil, 18, 11, IconNormal, func() { hits++ })
		})
	}, 240, 80)
	t.Cleanup(tt.Close)
	tt.Frame()
	a, aok := tt.Find("default target")
	b, bok := tt.Find("tight target")
	if !aok || !bok || a.W != IconButtonMinHit || a.H != IconButtonMinHit || b.W != 18 || b.H != 18 {
		t.Fatalf("default must preserve a minimum target, explicit tight must retain its size: %v %v", a, b)
	}
	if err := tt.Click("default target"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("tight target"); err != nil {
		t.Fatal(err)
	}
	if hits != 2 {
		t.Fatalf("hits = %d", hits)
	}
}

func TestMenuChoiceOnKeepsAccessibleRadioSemantics(t *testing.T) {
	open := ui.NewSignal(true)
	chosen := false
	tt := ui.NewTester(func() {
		ui.Current().DisableAnimations()
		MenuButtonSignal(open, MenuOptions{Width: 160}, func(trigger ui.Element) { trigger.Label("open") }, func(m *ui.MenuParts) {
			MenuItemOn(m.Item().Key("radio"), "custom choice", MenuItemOptions{Choice: true, Selected: true}).OnClick(func() { chosen = true })
		})
	}, 320, 220)
	t.Cleanup(tt.Close)
	tt.Frame()
	item, ok := tt.AccessByRole(ui.RoleMenuItemRadio, "custom choice")
	if !ok || !item.Checked {
		t.Fatalf("choice chrome omitted selected radio semantics: %+v", item)
	}
	if err := tt.Click("custom choice"); err != nil || !chosen || open.Peek() {
		t.Fatalf("action not chosen/dismissed: %v", err)
	}
}
