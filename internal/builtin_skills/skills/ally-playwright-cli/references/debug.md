# 定位与排错

以下子命令沿用当前工作目录和 `-s`。参数有差异时看本机 `playwright-cli <子命令> --help`。

## 定位不到或匹配多个

- 按真实标签用 `getByLabel`，占位文字用 `getByPlaceholder`。按角色定位时核对无障碍名称，注意图标和字间空格，如 `click "getByRole('button', { name: /^保\s*存$/ })"`。
- 限定目标表单、行或可见弹窗，例如 `snapshot '[role=dialog]:visible'`。下拉菜单可能挂在 `body`，按实际触发方式展开，选择后核对字段值。原生确认框用 `dialog-accept` 或 `dialog-dismiss`，按用户授权选择。
- 新标签页用 `tab-list` 确认后 `tab-select`，内嵌页面用 `page.frameLocator(...)`。用户明确要求连接已有浏览器时，按 `attach --help` 操作，结束用 `detach` 保留窗口。
- 浅快照只限制深度。大列表可用 `--raw eval '() => Array.from(document.querySelectorAll("tbody tr")).slice(0,3).map(r => r.innerText.slice(0,120))'`。虚拟列表只含已渲染的行。

## 点击超时或页面没变

先查实际地址、登录跳转、控件禁用和遮挡。按问题发生时的尺寸截图，包含周边浮层。强制点击或改用键盘无法证明鼠标问题已修复。

按预期变化等 `page.waitForURL(...)`、`locator.waitFor({ state: 'visible' })` 或 `page.waitForFunction(...)`。即时读数、初始就隐藏的加载图标和短暂提示都可能误导判断。

## 查本次操作的错误

先保存相关旧证据，再按需 `console --clear`、`requests --clear`。复现后查 `console error` 和 `requests --filter 'api'`，按实际 URL 调整过滤条件。区分网络失败、HTTP 错误、业务错误和渲染异常。只摘录相关且已脱敏的信息，报告预期、实际结果及未验证项。
