# 环境与启动

## CLI 或浏览器不可用

- 找不到全局 CLI 时，在任务目录检查项目依赖和 `npx --no-install playwright cli --help`。可用时，`service` 和 `command` 都用 `npx --no-install playwright cli` 替换 `playwright-cli`。安装或下载须符合用户授权。
- 遇到参数差异时查 `playwright-cli --version` 和对应子命令的 `--help`。依本机 `open --help` 选已安装的浏览器。`--browser=chrome` 要求 Chrome。使用 Playwright 下载的 Chromium 时，可在任务目录写 `browser.json`，内容为 `{"browser":{"browserName":"chromium"}}`，用 `--config=browser.json` 替换 `--browser=...`。
- Windows 先确认实际 shell。PowerShell 用 `Set-Location .tmp/pw -ErrorAction Stop` 切目录，保活循环可写 `if ($LASTEXITCODE -eq 0) { while ($true) { Start-Sleep -Seconds 3600 } }`，紧接在 `open` 命令后。Git Bash 可能改写传给 Node 的 `/` 开头参数，遇到时可给该命令加 `MSYS_NO_PATHCONV=1`。

## 需要启动本地项目时

用 Ally `service` 的 `{"action":"list"}` 检查可复用的服务。按项目说明分别启动缺少的服务，记录各自的 id。下面的示例从工作区根进入前端目录。

```json
{"action":"start","name":"frontend","description":"启动待测页面","command":"cd frontend && npm run dev"}
```

用 `{"action":"read","id":"实际 id"}` 查看日志和实际端口。分别确认前端内容、后端已知接口的预期响应，再开页面。开发服务器可能自动换端口。全程使用同一 origin，避免混用 localhost 和 127.0.0.1。

## 找不到会话

读浏览器服务日志，确认 `open` 已完成且保活进程仍在。核对目录、CLI 和会话名，再用 `list` 检查。上级 `.playwright` 目录可能影响会话范围。不要反复 `open` 或用 `close-all`、`kill-all` 清场。
