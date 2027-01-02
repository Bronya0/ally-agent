// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"slices"

	"ally-dev/desktop/uikit"
	backend "ally-dev/internal/app"
	"ally-dev/locales"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
)

type webViewState struct {
	backend.WebServiceState
	qr   *ui.Bitmap
	busy bool
}

// Only one refresh/toggle can own the form. Generate the address-only QR
// outside rendering, and always read back the actual listener state.
func (a *desktop) updateWeb(toggle *bool) {
	api := &a.settings.api
	if a.core == nil || a.win == nil || api.web.peek().busy {
		return
	}
	ip := api.webIP.Peek()
	enabled := toggle != nil && *toggle
	api.web.change(func(v *webViewState) { v.busy = true })
	go func() {
		var err error
		if toggle != nil {
			err = a.core.SetWebServiceEnabled(enabled, ip)
		}
		v := webViewState{WebServiceState: a.core.GetWebServiceState()}
		if v.URL != "" {
			if png, e := qrcode.Encode(v.URL, qrcode.Medium, 360); e == nil {
				v.qr, _ = ui.DecodeBitmap(png)
			}
		}
		a.win.Update(func() {
			if len(v.Addresses) > 0 && !slices.Contains(v.Addresses, ip) {
				api.webIP.Set(v.Addresses[0])
			}
			api.web.set(v)
			if err != nil {
				a.notifyError(err.Error())
			}
			if a.settings.Tab == "API" {
				a.loadAPIService()
			}
		})
	}()
}

func (a *desktop) settingsWeb() {
	api := &a.settings.api
	c := ui.Current()
	a.settingsCard("settings-web", locales.Text("Web 端"), locales.Text("用手机在同一局域网内访问 Ally。仅在可信网络开启，持有 Token 的设备可读取会话、执行任务和授权 SSH。"), func() {
		api.web.show(func(v webViewState) {
			enabled := v.URL != ""
			a.settingsRow("web-enabled", locales.Text("启用 Web 端"), locales.Text("仅本次运行有效。自动启用本机 API 并共用端口和 Token，关闭后恢复原状态。"), 40, func() ui.Element {
				return uikit.Switch(&enabled, locales.Text("启用 Web 端")).Key("web-switch").Disabled(v.busy || !enabled && len(v.Addresses) == 0).OnChange(func() { a.updateWeb(&enabled) })
			})
			ui.DynamicOn(func() string { return v.AccessURL(api.webIP.Get()) }, func(url string) {
				if url == "" || !enabled && len(v.Addresses) == 0 {
					return
				}
				label := locales.Text("手机访问地址")
				if !enabled {
					label = locales.Text("手机访问地址（启用后可用）")
				}
				uikit.TitleText(label, uikit.TitleItem)
				uikit.CommandValue(url, monoFamily, func() {
					settingsAction(locales.Text("复制地址")).OnClick(func() {
						c.WriteClipboard(url)
						c.Toast(locales.Text("已复制"))
					})
				})
			})
			if !enabled {
				if len(v.Addresses) > 0 {
					options := make([]uikit.Option, 0, len(v.Addresses))
					for _, ip := range v.Addresses {
						options = append(options, uikit.Option{Label: ip, Value: ip})
					}
					a.settingsRow("web-ip", locales.Text("局域网地址"), locales.Text("只监听选中的 IPv4 地址，仅允许同网段设备使用 HTTPS 访问。"), settingsControlWidth, func() ui.Element {
						return uikit.SelectSignal(api.webIP.signal(), options, uikit.SelectConfig{Ink: []s.Color{a.secondaryInk()}}).Label(locales.Text("局域网地址")).Disabled(v.busy)
					})
				} else if !v.busy {
					fieldNote(locales.Text("未找到局域网 IPv4 地址，请连接网络后刷新。"), a.secondaryInk())
				}
				settingsAction(locales.Text("刷新")).Disabled(v.busy).OnClick(func() { a.updateWeb(nil) })
				return
			}
			ui.Row().Style(s.Wrap(true), s.Align(s.Center), s.Gap(gapField), s.Padding(gapField, 0)).Children(func() {
				uikit.Action(locales.Text("在浏览器打开"), uikit.ActionOptions{
					Style: uikit.Solid, Icon: iconImage("external"),
				}).Key("web-open").OnClick(func() { c.OpenURL(v.URL) })
				uikit.Action(locales.Text("复制 API Token"), uikit.ActionOptions{
					Tone: uikit.Primary, Style: uikit.Ghost, Icon: iconImage("copy"),
				}).Key("web-copy-token").OnClick(func() {
					if state, err := a.core.GetApiServiceState(); err == nil && state.Enabled {
						c.WriteClipboard(state.Token)
						c.Toast(locales.Text("Token 已复制"))
					}
				})
			})
			if v.qr != nil {
				ui.Image(v.qr).Fit(ui.Contain).Style(s.Width(180), s.Height(180))
			}
			fieldNote(locales.Text("扫码仅包含地址。每次启用都会生成自签名证书，请先在手机浏览器核对证书 SHA-256 指纹，再输入 API Token。无法核对时请勿继续。"), a.secondaryInk())
			fieldNote(v.Fingerprint[:32]+"\n"+v.Fingerprint[32:], a.secondaryInk())
		})
	})
}
