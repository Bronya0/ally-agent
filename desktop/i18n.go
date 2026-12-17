// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Only fixed UI options use this adapter. Values stay unchanged across languages;
// model IDs, account names and other user data use the ordinary SelectField.
func localizedSelect(value *string, options []string, ink ...s.Color) ui.Element {
	items := make([]uikit.Option, len(options))
	for i, option := range options {
		items[i] = uikit.Option{Value: option, Label: locales.Text(option)}
	}
	return uikit.SelectField(value, items, ink...)
}

// Only the first item is application text; the rest are provider/model names.
func imageModelSelect(value *string, options []string, ink ...s.Color) ui.Element {
	items := make([]uikit.Option, len(options))
	for i, option := range options {
		items[i] = uikit.Option{Value: option, Label: option}
		if i == 0 {
			items[i].Label = locales.Text(option)
		}
	}
	return uikit.SelectField(value, items, ink...)
}

func (a *desktop) languageSetting() {
	// The effective language cannot distinguish following the system from
	// an explicit choice. ChosenLocale requires the running MyGo loop.
	current := ""
	if mygo.App.IsReady() {
		current = mygo.App.ChosenLocale()
	}
	uikit.Card("settings-language", uikit.PadForm, uikit.RadiusCard, func() {
		a.settingsRow("language", locales.Text("界面语言"), locales.Text("语言切换立即生效。聊天内容、代码和模型返回的消息保留原文。"), settingsControlWidth, func() ui.Element {
			options := []uikit.Option{
				{Value: "", Label: locales.Text("跟随系统")},
				{Value: "en", Label: "English"},
				{Value: "zh-Hans", Label: "简体中文"},
				{Value: "ja", Label: "日本語"},
				{Value: "ko", Label: "한국어"},
			}

			control := uikit.SelectField(&current, options, a.secondaryInk()).Key("ui-language").Label(locales.Text("界面语言"))
			control.OnChange(func() {
				mygo.App.SetLocale(current)
			})
			return control
		})
	}).Style(s.MinWidth(0)).Style(s.NoShrink(true)).Style(s.MaxWidth(settingsMaxWidth)).Role(ui.RoleGroup).Label(locales.Text("界面语言"))
}
