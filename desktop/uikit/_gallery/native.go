package main

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type nativeGallery struct {
	text     *ui.Signal[string]
	selected *ui.Signal[int]
	enabled  *ui.Signal[bool]
	progress *ui.Signal[float64]
}

func newNativeGallery() nativeGallery {
	return nativeGallery{
		text: ui.NewSignal(""), selected: ui.NewSignal(0),
		enabled: ui.NewSignal(false), progress: ui.NewSignal(0.5),
	}
}

func (n *nativeGallery) view(action func()) {
	ui.Text("MyGo 原生").Style(s.FontSize(20), s.FontWeight(s.Bold))
	ui.Button("原生主要操作").OnClick(action)
	ui.TextInput(n.text).Placeholder("输入任意文本").Label("原生输入").Style(s.Width(s.Fill))
	ui.Tabs(n.selected, "常规", "高级")
	ui.Checkbox(n.enabled, "启用示例")
	ui.Slider(n.progress, 0, 1)
	rows := make([]int, 32)
	for i := range rows {
		rows[i] = i
	}
	ui.List(rows, func(i int) int { return i }, func(i int, _ ui.ListRow) { ui.Textf("项目 %d", i+1) }).RowHeight(28).Style(s.Height(300), s.Width(s.Fill)).Label("原生虚拟列表")
}
