// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const contextToolListHeight float32 = 144

func (a *desktop) contextWorkspaceHandoff(st *chatUI) {
	contextPart(locales.UiContextWorkspaceHandoff(), st.Breakdown.WorkspaceHandoff, a.secondaryInk())
}

func (a *desktop) contextToolSchemas(st *chatUI) {
	b := st.Breakdown
	if len(b.ToolSchemaParts) == 0 {
		contextPart(locales.Text("工具 Schema · 内置"), b.ToolSchemas, a.secondaryInk())
		return
	}
	ui.Column().Key("context-schema-group").Style(s.Width(s.Fill)).Children(func() {
		expanded := ui.NewSignal(st.ToolSchemaPartsOpen)
		contextPartFold("tool-schemas", locales.Text("工具 Schema · 内置"), b.ToolSchemas, expanded, func(open bool) { st.ToolSchemaPartsOpen = open }, a.secondaryInk())
		uikit.Reveal(expanded, func() {

			ui.List(b.ToolSchemaParts, func(part backend.ContextBreakdownPart) string { return part.Label }, func(part backend.ContextBreakdownPart, _ ui.ListRow) {
				ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Gap(gapInline), s.Align(s.Center)).Children(func() {

					contextToolName(part.Label, a.secondaryInk())
					uikit.Tooltip(ui.Text(tokenUnits(part.Tokens)).Style(s.FontSize(fsTiny), s.NoShrink(true)), strconv.Itoa(part.Tokens)+" tokens")
				})
			}).RowHeight(24).Style(s.Width(s.Fill), s.Height(min(contextToolListHeight, float32(len(b.ToolSchemaParts))*24))).Key("schemas")
		}).Key("schema-parts")

	})
}

func (a *desktop) contextToolUsage(st *chatUI) {
	b := st.Breakdown
	if len(b.ToolUsage) == 0 {
		contextPart(locales.Text("工具结果"), b.ToolResults, a.secondaryInk())
		return
	}
	ui.Column().Key("context-tool-group").Style(s.Width(s.Fill)).Children(func() {
		expanded := ui.NewSignal(st.ToolUsageOpen)
		contextPartFold("tool-usage", locales.Text("工具结果"), b.ToolResults, expanded, func(open bool) { st.ToolUsageOpen = open }, a.secondaryInk())
		uikit.Reveal(expanded, func() {

			ui.Column().Style(s.Width(s.Fill)).Style(s.Padding(gapInline, 0, 0)).Children(func() {

				ui.Text(locales.Text("当前上下文估算；调用含参数，计入 AI 回复")).Style(s.FontSize(fsTiny), s.TextColor(a.secondaryInk()))
				ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Gap(gapInline), s.Align(s.Center)).Children(func() {

					ui.Text(locales.Text("工具")).Style(s.FontSize(fsTiny), s.Grow(1), s.Basis(0), s.MinWidth(0), s.TextColor(a.secondaryInk()))
					contextToolNumber(locales.Text("次数"), 32, a.secondaryInk())
					contextToolNumber(locales.Text("调用"), 44, a.secondaryInk())
					contextToolNumber(locales.Text("结果"), 44, a.secondaryInk())
				})

				ui.List(b.ToolUsage, func(item backend.ContextToolUsage) string { return item.Name }, func(item backend.ContextToolUsage, _ ui.ListRow) {
					ui.Row().Style(s.Width(s.Fill), s.Height(24), s.Gap(gapInline), s.Align(s.Center)).Children(func() {

						contextToolName(item.Name, a.secondaryInk())

						contextToolNumber(strconv.Itoa(item.Calls), 32, a.secondaryInk())

						uikit.Tooltip(contextToolNumber(tokenUnits(item.CallTokens), 44, s.Palette.Text), strconv.Itoa(item.CallTokens)+" tokens")

						uikit.Tooltip(contextToolNumber(tokenUnits(item.ResultTokens), 44, s.Palette.Text), strconv.Itoa(item.ResultTokens)+" tokens")
					})
				}).RowHeight(24).Style(s.Width(s.Fill), s.Height(min(contextToolListHeight, float32(len(b.ToolUsage))*24))).Key("tool-usage")
			})
		}).Key("tool-usage-parts")

	})
}

func contextToolName(name string, ink s.Color) {
	if name == "unknown" {
		name = locales.Text("未知工具")
	}
	uikit.Tooltip(ui.Text(name).Style(s.FontSize(fsTiny), s.TextColor(ink), s.SingleLine(true), s.Grow(1), s.Basis(0), s.MinWidth(0)), name)
}

func contextToolNumber(text string, width float32, ink s.Color) ui.Element {
	return ui.Text(text).Style(s.FontSize(fsTiny), s.TextColor(ink), s.SingleLine(true), s.Width(width), s.NoShrink(true), s.TextAlign(s.End))
}
