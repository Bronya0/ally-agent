// The gallery compares MyGo primitives and Ally's shared controls.
// Run it with go run ./desktop/uikit/_gallery.
package main

import (
	"log"
	"time"

	"ally-dev/desktop/uikit"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type gallery struct {
	dark, enabled       bool
	accent, text, group string
	selected            int
	progress            float64
	native              nativeGallery
	dialog              *ui.Signal[bool]
	scroll              *ui.ScrollState
	editor              *editor.State
	query               *ui.Signal[string]
	panelOpen           *ui.Signal[bool]
	formName            string
	theme               *ui.Theme
	themeDark           bool
	themeAccent         string
}

var galleryAccentOptions = func() []uikit.Option {
	themes := uikit.BuiltinThemes()
	options := make([]uikit.Option, 0, len(themes))
	for _, theme := range themes {
		options = append(options, uikit.Option{Value: string(theme.ID), Label: theme.Name})
	}
	return options
}()

func galleryTheme(dark bool, accent string) *ui.Theme {
	return uikit.BuiltinTheme(uikit.ThemeID(accent), dark)
}

func (g *gallery) applyTheme() {
	if g.theme == nil || g.themeDark != g.dark || g.themeAccent != g.accent {
		g.theme = galleryTheme(g.dark, g.accent)
		g.themeDark, g.themeAccent = g.dark, g.accent
	}
	ui.Current().SetTheme(g.theme)
}

func (g *gallery) view() {
	g.applyTheme()
	action := func() { uikit.Message(uikit.Success, "操作完成", 2*time.Second) }
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(12), s.Background(s.Palette.Background)).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text("Ally UI Kit").Style(s.FontSize(uikit.FontPageTitle), s.FontWeight(s.Bold))
			ui.Spacer()
			uikit.SelectField(&g.accent, galleryAccentOptions).Label("主题").Style(s.Width(120)).OnChange(g.applyTheme)
			uikit.Switch(&g.dark, "深色主题").OnChange(g.applyTheme)
		})
		ui.ScrollView().TrackScroll(g.scroll).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill)).Children(func() {
			ui.Box().Style(s.Width(s.Fill), s.Columns(s.Tracks(s.Fr(1), s.Fr(1))), s.Gap(16)).Children(func() {
				ui.Column().Style(s.MinWidth(0), s.Gap(12)).Children(func() { g.native.view(action) })
				ui.Column().Style(s.MinWidth(0), s.Gap(12)).Children(func() {
					uikit.SectionTitle("Ally UI Kit")
					uikit.Action("主要操作", uikit.ActionOptions{Tone: uikit.Primary}).OnClick(action)
					uikit.Input(&g.text).Placeholder("输入任意文本").Label("输入").Style(s.Width(s.Fill))
					uikit.ComboboxField(g.group, []string{"项目", "团队"}, "分组", "选择或输入", func(v string) { g.group = v }).Style(s.Width(s.Fill))
					uikit.Tabs(&g.selected, "常规", "高级")
					uikit.Switch(&g.enabled, "启用示例")
					uikit.Slider(&g.progress, 0, 1)
					uikit.Action("打开对话框", uikit.ActionOptions{}).OnClick(func() { g.dialog.Set(true) })
					uikit.Markdown("## Markdown\n\n原生 **选择** 与代码：`fmt.Println`。", nil)
					uikit.CodeEditor(g.editor).Style(s.Height(300), s.Width(s.Fill))
					g.compositeSamples()
				})
			})
		})
	})
	uikit.Dialog(g.dialog, 420, func(panel ui.Element) {
		uikit.FormDialogPanel(panel, uikit.FormDialogOptions{Title: "对话框", Subtitle: "固定标题与底栏", PreferredHeight: 360}, func() {
			uikit.FormField("example-field", "名称", func() ui.Element { return uikit.Input(&g.formName).Element })
		}, func() { uikit.Action("关闭", uikit.ActionOptions{}).OnClick(func() { g.dialog.Set(false) }) })
	})
	uikit.Messages()
}

func newGallery() *gallery {
	return &gallery{accent: string(uikit.ThemeBlue), native: newNativeGallery(), query: ui.NewSignal(""), panelOpen: ui.NewSignal(true), dialog: ui.NewSignal(false), scroll: ui.NewScrollState(), editor: &editor.State{Buffer: editor.NewBuffer("package main\n\nfunc main() {}\n")}}
}

func main() {
	g := newGallery()
	mygo.App.WhenReady(func() {
		mygo.NewWindow(mygo.WindowOptions{Title: "Ally UI Kit", Width: 1200, Height: 800, Content: ui.View(g.view)})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
