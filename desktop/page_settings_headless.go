// SPDX-License-Identifier: GPL-3.0-only
package desktop

import (
	"ally-dev/desktop/uikit"
	"ally-dev/locales"
	"runtime"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type headlessExample struct {
	shell, start, health, stop, help string
}

// Keep the copied guide and the individual command buttons in sync. Commands
// read the token locally in the second terminal. Ally never copies its value.
func headlessExamples() []headlessExample {
	const ps = `$t = (Get-Content -Raw (Join-Path $HOME '.ally_agent/api.json') | ConvertFrom-Json).token; Invoke-RestMethod -Headers @{Authorization=('Bearer '+$t)} `
	const base = `http://127.0.0.1:47821/api/v1`
	const check = ps + `-Uri ` + base + `/health`
	const stop = ps + `-Method Post -Uri ` + base + `/shutdown`
	const cmd = `powershell.exe -NoProfile -Command "`
	const sh = `python3 -c 'import json, pathlib; print("Authorization: Bearer " + json.loads((pathlib.Path.home()/".ally_agent/api.json").read_text())["token"])' | curl -fsS -H @- `
	const linux = `./ally-native --headless`
	const mac = `/Applications/Ally.app/Contents/MacOS/Ally --headless`
	return []headlessExample{
		{"PowerShell", `Start-Process .\ally-native.exe -ArgumentList '--headless' -NoNewWindow -Wait`, check, stop, `Start-Process .\ally-native.exe -ArgumentList '--headless --help' -NoNewWindow -Wait`},
		{"CMD", `start "" /b /wait .\ally-native.exe --headless`, cmd + check + `"`, cmd + stop + `"`, `start "" /b /wait .\ally-native.exe --headless --help`},
		{"Linux", linux, sh + base + `/health`, sh + `-X POST ` + base + `/shutdown`, linux + ` --help`},
		{"macOS", mac, sh + base + `/health`, sh + `-X POST ` + base + `/shutdown`, mac + ` --help`},
	}
}

func (a *desktop) settingsHeadless() {
	c := ui.Current()
	examples := headlessExamples()
	labels := make([]string, len(examples))
	for i, ex := range examples {
		labels[i] = ex.shell
	}
	if a.settings.headlessShell == nil {
		index := 0
		switch runtime.GOOS {
		case "linux":
			index = 2
		case "darwin":
			index = 3
		}
		a.settings.headlessShell = ui.NewSignal(index)
	}
	selected := a.settings.headlessShell
	intro := locales.Text("无头模式启动成功后，API 就能用。api.json 中的 enabled 和 port 只管桌面版，看到 enabled: false 无需修改。")
	prepare := locales.Text("先把步骤复制到文本编辑器，再从托盘或菜单完全退出桌面版。同一数据目录只能运行一个 Ally 实例。")
	start := locales.Text("1. 在程序目录打开终端，启动 Ally")
	ready := locales.Text("看到 API is running 后，保持这个终端打开。记下实际地址和 Token 文件路径。仅生成 api.json 不能证明启动成功。")
	check := locales.Text("2. 另开同类终端，验证连接")
	defaults := locales.Text("以下命令按默认地址和数据目录读取 api.json 的 token。自定义配置时，请按启动输出调整命令。")
	instructions := func(i int) string {
		if examples[i].shell == "CMD" {
			return defaults + " " + locales.Text("CMD 通过系统自带的 Windows PowerShell 发送请求。")
		}
		if examples[i].shell == "Linux" || examples[i].shell == "macOS" {
			return defaults + " " + locales.Text("下方命令需要 Python 3 和 curl。")
		}
		return defaults
	}
	success := locales.Text("看到 ok 为 true（PowerShell 显示 True）就能调用 API。验证连接不需要模型，发送消息前请先配置模型。")
	stop := locales.Text("3. 用完后，在第二个终端停止服务")
	exit := locales.Text("也可在第一个终端按 Ctrl+C。等待进程退出后，再启动桌面版。")
	a.settingsCard("headless-start", locales.Text("启动无头模式"), intro, func() {
		ui.Row().Style(s.Wrap(true), s.Align(s.Center), s.Gap(gapInline), s.Padding(gapField, 0)).Children(func() {
			uikit.SegmentedSignal(selected, []s.Color{a.secondaryInk()}, labels...).Key("headless-shell")
			settingsAction(locales.Text("复制全部步骤")).Style(s.AlignSelf(s.Center)).OnClick(func() {
				i := selected.Peek()
				ex := examples[i]
				c.WriteClipboard(strings.Join([]string{"Ally · " + ex.shell, intro, prepare, "", start, ex.start, ready, "", check, instructions(i), ex.health, success, "", stop, ex.stop, exit}, "\n"))
				c.Toast(locales.Text("已复制"))
			})
		})
		a.headlessNote(prepare)
		ui.DynamicOn(selected.Get, func(i int) {
			ex := examples[i]
			a.headlessCommand("headless-start-"+ex.shell, start, ex.start, ready)
			a.headlessCommand("headless-health-"+ex.shell, check, ex.health, instructions(i)+" "+success)
			a.headlessCommand("headless-stop-"+ex.shell, stop, ex.stop, exit)
		})
	})
	a.settingsCard("headless-connect", locales.Text("连接与配置"), locales.Text("默认只允许本机访问。启动参数写在 --headless 后面，PowerShell 中请放在同一对单引号内。"), func() {
		a.headlessFact("headless-address", locales.Text("监听地址"), "127.0.0.1:47821", locales.Text("用 --host 和 --port 修改。端口占用时启动失败。连接被拒绝时，检查进程是否仍在运行、地址和端口是否正确。"))
		a.headlessFact("headless-data-dir", locales.Text("数据目录"), "~/.ally_agent", locales.Text("用 --data-dir 换位置。要和桌面版同时运行，请使用不同的数据目录和端口。新目录有独立的配置和历史。"))
		a.headlessFact("headless-workspace", locales.Text("工作区"), "--workspace <目录>", locales.Text("指定 Ally 操作文件的目录。省略时沿用已配置的工作区，也可在创建会话时指定。"))
		a.headlessFact("headless-token", "Token", "--token-file <文件>", locales.Text("默认复用 api.json 的 token，没有就生成。--token-file 只接受纯文本密钥，不能传 api.json。收到 401 时请核对本次启动使用的 Token。"))
		a.headlessFact("headless-auth", locales.Text("鉴权"), "Authorization: Bearer <Token>", locales.Text("所有业务与事件接口都需要；远程连接建议使用 HTTPS 反向代理或 SSH 隧道。"))
		ui.DynamicOn(selected.Get, func(i int) {
			a.headlessCommand("headless-help-"+examples[i].shell, locales.Text("查看全部启动参数"), examples[i].help, "")
		})
		a.settingsRow("headless-docs", locales.Text("接口文档"), locales.Text("端点清单、请求示例与事件流说明。"), settingsControlWidth, func() ui.Element {
			return settingsAction(locales.Text("打开文档")).OnClick(func() { c.OpenURL("https://github.com/Bronya0/ally-agent/blob/mygo/docs/headless.md") })
		})
		a.headlessNote(locales.Text("API 地址和事件流地址会打印在终端；远程访问时请将监听地址 0.0.0.0 替换为服务器 IP 或域名。无头模式不提供网页界面。"))
	})
}

// headlessFact is a read-only form row: the literal address, path or header sits
// where other settings put their control, in the mono face, so it reads as a
// value rather than as another paragraph of explanation.
func (a *desktop) headlessFact(key, title, value, note string) {
	a.settingsRow(key, title, note, settingsControlWidth, func() ui.Element {
		return ui.Text(value).Style(s.Font(monoFamily), s.FontSize(fsSmall)).Selectable()
	})
}

// headlessCommand keeps the command and its copy action in one box. The label
// stays a quiet caption above it, so a long label never pushes the action to the
// far edge of the card.
func (a *desktop) headlessCommand(key, label, command, note string) {
	c := ui.Current()
	ui.Column().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(gapField), s.Padding(gapSection, 0, gapSection, 0)).Children(func() {

		ui.Text(label).Style(s.FontSize(fsBody), s.FontWeight(s.Bold))
		fieldNote(note, a.secondaryInk())
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(gapField), s.Padding(4, 8), s.Radius(radiusSmall), s.Background(s.Palette.SurfaceHover)).Children(func() {
			ui.Text(command).Style(s.Font(monoFamily), s.FontSize(fsTiny), s.Grow(1), s.MinWidth(0)).Selectable()
			mutedIconAction(key+"-copy", locales.Text("复制"), "copy", 15, func() {
				c.WriteClipboard(command)
				c.Toast(locales.Text("已复制"))
			})
		})
	})
}

// headlessNote carries a trailing explanation inside a form card without
// borrowing the row layout, which expects a control.
func (a *desktop) headlessNote(note string) {
	ui.Column().Style(s.Padding(gapSection, 0, gapSection, 0)).Children(func() { fieldNote(note, a.secondaryInk()) })
}
