package main

import (
	"testing"

	"ally-dev/desktop/uikit"
	"github.com/egoist/mygo/ui"
)

func TestGalleryThemeAndMessage(t *testing.T) {
	g := newGallery()
	tt := ui.NewTester(g.view, 820, 760)
	t.Cleanup(tt.Close)
	if !tt.HasText("Ally UI Kit") {
		t.Fatal("gallery title is missing")
	}
	if err := tt.Click("深色主题"); err != nil {
		t.Fatal(err)
	}
	if !g.dark {
		t.Fatal("theme switch did not change the theme")
	}
	if err := tt.Click("主要操作"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("操作完成") {
		t.Fatal("action did not show its message")
	}
}

func TestComparisonInputsHaveIndependentValues(t *testing.T) {
	g := newGallery()
	tt := ui.NewTester(g.view, 1200, 1000)
	t.Cleanup(tt.Close)
	if err := tt.Click("原生输入"); err != nil {
		t.Fatal(err)
	}
	tt.Type("native")
	if g.native.text.Peek() != "native" || g.text != "" {
		t.Fatalf("native input changed the wrong state: native=%q kit=%q", g.native.text.Peek(), g.text)
	}
	if err := tt.Click("输入"); err != nil {
		t.Fatal(err)
	}
	tt.Type("kit")
	if g.native.text.Peek() != "native" || g.text != "kit" {
		t.Fatalf("kit input changed the wrong state: native=%q kit=%q", g.native.text.Peek(), g.text)
	}
}

func TestNativeComparisonRetainsSelectionAfterGalleryUpdate(t *testing.T) {
	g := newGallery()
	tt := ui.NewTester(g.view, 1200, 1000)
	t.Cleanup(tt.Close)
	// The first of the matching controls is on the native side.
	if err := tt.Click("高级"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("启用示例"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("深色主题"); err != nil {
		t.Fatal(err)
	}
	if g.native.selected.Peek() != 1 || !g.native.enabled.Peek() || g.selected != 0 || g.enabled {
		t.Fatal("gallery update lost native control state or changed the kit controls")
	}
	if tab, ok := tt.AccessByRole(ui.RoleTab, "高级"); !ok || !tab.Selected {
		t.Fatal("native tab no longer displays its selected state after the update")
	}
}

func TestGalleryAccentSelection(t *testing.T) {
	g := newGallery()
	tt := ui.NewTester(g.view, 1200, 800)
	t.Cleanup(tt.Close)
	before := galleryTheme(false, g.accent).Accent
	if err := tt.Click("蓝色"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("森林"); err != nil {
		t.Fatal(err)
	}
	if g.accent != string(uikit.ThemeForest) || galleryTheme(false, g.accent).Accent == before {
		t.Fatalf("accent selection did not update the theme: %q", g.accent)
	}
	if galleryTheme(true, g.accent).Accent == galleryTheme(false, g.accent).Accent {
		t.Fatal("dark and light appearances should use their respective accent colors")
	}
}

func TestGalleryPagePalettes(t *testing.T) {
	for _, p := range uikit.BuiltinThemes() {
		light, dark := galleryTheme(false, string(p.ID)), galleryTheme(true, string(p.ID))
		if !dark.Dark || dark.Background == light.Background || dark.Accent == light.Accent {
			t.Fatalf("%s does not switch to its dark palette", p.Name)
		}
	}
}

func TestGalleryCompositeControls(t *testing.T) {
	g := newGallery()
	tt := ui.NewTester(func() { ui.Column().Children(g.compositeSamples) }, 520, 500)
	t.Cleanup(tt.Close)
	if err := tt.Click("组件搜索"); err != nil {
		t.Fatal(err)
	}
	tt.Type("example")
	if g.query.Get() != "example" {
		t.Fatalf("filter field did not update host state: %q", g.query.Get())
	}
	if err := tt.Click("清空"); err != nil {
		t.Fatal(err)
	}
	if g.query.Get() != "" {
		t.Fatal("clear action did not update host state")
	}
	if err := tt.Click("折叠示例"); err != nil {
		t.Fatal(err)
	}
	if g.panelOpen.Get() {
		t.Fatal("disclosure did not update host state")
	}
	if err := tt.Click("详情"); err != nil {
		t.Fatal(err)
	}
	if !g.panelOpen.Get() {
		t.Fatal("card action did not reopen the disclosure")
	}
}
