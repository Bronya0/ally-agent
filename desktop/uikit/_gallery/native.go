package main

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type nativeGallery struct{ text string }

func (n *nativeGallery) view(action func()) {
	ui.Text("MyGo 原生").Style(s.FontSize(20), s.FontWeight(s.Bold))
	ui.Button("原生主要操作").OnClick(action)
	text := ui.NewSignal(n.text)
	ui.TextInput(text).Placeholder("输入任意文本").OnChange(func() { n.text = text.Peek() }).Label("原生输入").Style(s.Width(s.Fill))
	selected := ui.NewSignal(0)
	ui.Tabs(selected, "常规", "高级")
	ui.Checkbox(ui.NewSignal(false), "启用示例")
	ui.Slider(ui.NewSignal(0.5), 0, 1)
	rows := make([]int, 32)
	for i := range rows {
		rows[i] = i
	}
	ui.List(rows, func(i int) int { return i }, func(i int, _ ui.ListRow) { ui.Textf("项目 %d", i+1) }).RowHeight(28).Style(s.Height(300), s.Width(s.Fill)).Label("原生虚拟列表")
}
