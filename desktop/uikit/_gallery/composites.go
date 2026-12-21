package main

import (
	"ally-dev/desktop/uikit"
	"github.com/egoist/mygo/ui"
)

// These examples use only public UIKit APIs and host-owned state. They also
// serve as a starting point when copying the library into another project.
func (g *gallery) compositeSamples() {
	uikit.SectionTitle("通用复合组件")
	uikit.FilterBar(uikit.FilterBarOptions{Key: "example-filter", Search: g.query, SearchKey: "example-query", SearchLabel: "组件搜索", Placeholder: "搜索"}, nil, func() {
		uikit.Action("清空", uikit.ActionOptions{}).OnClick(func() { g.query.Set("") })
	})
	uikit.ListItemCard("example-list", uikit.ListHeaderOptions{Title: "项目", Metadata: func() {
		uikit.ColorTag("就绪", uikit.TagOptions{Tone: uikit.Success})
	}, Actions: func() {
		uikit.Action("详情", uikit.ActionOptions{Style: uikit.Quaternary}).OnClick(func() { g.panelOpen.Set(true) })
	}}, func() { uikit.FieldNote("通用卡片：标题、状态、尾部操作、正文") })
	uikit.CollapsibleCard(uikit.CollapsibleCardOptions{Key: "example-card", Title: "折叠示例", Open: g.panelOpen, Ink: uikit.SecondaryInk(nil)}, func() {
		uikit.FormField("example-name", "项目名称", func() ui.Element { return uikit.Input(&g.formName).Element })
	})
	uikit.MessageBubble(uikit.MessageBubbleOptions{Key: "example-message", Label: "示例消息"}, func() {
		ui.Text("这是一条可复用的消息气泡。")
	}, nil)
	uikit.ActivityHeader("example-event", "事件示例", false).Children(func() {
		uikit.ActivityStatus("完成", uikit.IndicatorInk(uikit.Success), false)
		uikit.ActivityTitle("操作完成", uikit.StatusInk(uikit.Success))
	})

}
