# Ally 无头运行

桌面与无头模式共用同一个程序，无需单独下载服务器版本。默认启动窗口；
传入 `--headless`（放在哪个位置都识别，习惯上写在第一个），直接启动 Agent、API、MCP 和调度服务，
不初始化 MyGo 图形环境，不创建窗口、托盘或桌面通知；Linux 无需 X11 / Wayland。

**看到 `"enabled": false` 无需修改。** `api.json` 中的 `enabled` 和 `port` 只用于桌面版。无头模式默认复用同一文件中的 `token`，首次缺少 Token 时会生成并保存。生成文件后仍有可能因端口占用而启动失败，请用下面的步骤确认。

## 快速上手

### 1. 在第一个终端启动 Ally

先从托盘或菜单完全退出桌面版。同一数据目录只能运行一个实例。如果需要同时使用桌面版，给无头实例指定独立的 `--data-dir` 和 `--port`，并在第 2 步调整路径和端口。

在程序所在目录打开终端，按使用的终端选一条命令。

| 终端 | 启动命令 |
| --- | --- |
| Windows PowerShell | `Start-Process .\ally-native.exe -ArgumentList '--headless' -NoNewWindow -Wait` |
| Windows CMD | `start "" /b /wait .\ally-native.exe --headless` |
| Linux | `./ally-native --headless` |
| macOS | `/Applications/Ally.app/Contents/MacOS/Ally --headless` |

看到 Ally 字符图和 `API is running` 后，保持第一个终端打开。默认地址为 `http://127.0.0.1:47821/api/v1`。实际地址和 Token 文件路径以启动输出为准。无头模式不提供网页界面。

### 2. 另开同类终端验证连接

以下示例适用于默认地址和数据目录。它们在本机读取 `api.json` 的 `token` 字段，无需复制密钥。使用 `--token-file` 时请改从指定的纯文本文件读取。使用 `--token` 时请使用本次传入的值。

**PowerShell**

```powershell
$t = (Get-Content -Raw (Join-Path $HOME '.ally_agent/api.json') | ConvertFrom-Json).token
Invoke-RestMethod -Headers @{Authorization=('Bearer '+$t)} -Uri http://127.0.0.1:47821/api/v1/health
```

**CMD**（直接粘贴完整一行，调用系统自带的 Windows PowerShell）

```bat
powershell.exe -NoProfile -Command "$t = (Get-Content -Raw (Join-Path $HOME '.ally_agent/api.json') | ConvertFrom-Json).token; Invoke-RestMethod -Headers @{Authorization=('Bearer '+$t)} -Uri http://127.0.0.1:47821/api/v1/health"
```

**Linux / macOS**（需要 Python 3 和 curl）

```bash
python3 -c 'import json, pathlib; print("Authorization: Bearer " + json.loads((pathlib.Path.home()/".ally_agent/api.json").read_text())["token"])' | curl -fsS -H @- http://127.0.0.1:47821/api/v1/health
```

| 结果 | 接下来怎么做 |
| --- | --- |
| `ok` 为 `true`，PowerShell 显示 `True` | API 已可用。检查连接无需模型。配置并选择模型后，即可[创建会话并发送任务](#下任务查看过程和结果)。 |
| `401` | 核对 Token 来源和端口。浏览器直接访问不会自动带上 Bearer 请求头。 |
| 连接被拒绝 | 检查第一个终端是否仍在运行，核对监听地址和端口。 |
| `data directory already in use` | 完全退出占用同一数据目录的 Ally 实例，或换用独立数据目录。 |
| `API listen` 报错 | 检查地址和端口是否可用。改用 `--port 49000` 时，验证和停止命令也要换成 `49000`。 |

### 3. 用完后停止服务

在第一个终端按 Ctrl+C，或在第二个终端运行下面的命令。看到 `Ally headless API stopped.` 表示已完成清理，可以重新启动或打开桌面版。如果只看到 `^C`，请用下面的命令停止。

**PowerShell**

```powershell
$t = (Get-Content -Raw (Join-Path $HOME '.ally_agent/api.json') | ConvertFrom-Json).token
Invoke-RestMethod -Headers @{Authorization=('Bearer '+$t)} -Method Post -Uri http://127.0.0.1:47821/api/v1/shutdown
```

**CMD**

```bat
powershell.exe -NoProfile -Command "$t = (Get-Content -Raw (Join-Path $HOME '.ally_agent/api.json') | ConvertFrom-Json).token; Invoke-RestMethod -Headers @{Authorization=('Bearer '+$t)} -Method Post -Uri http://127.0.0.1:47821/api/v1/shutdown"
```

**Linux / macOS**

```bash
python3 -c 'import json, pathlib; print("Authorization: Bearer " + json.loads((pathlib.Path.home()/".ally_agent/api.json").read_text())["token"])' | curl -fsS -H @- -X POST http://127.0.0.1:47821/api/v1/shutdown
```

## 程序与构建

使用正常发布产物即可，也可以构建同一入口：

```bash
CGO_ENABLED=0 go build -trimpath -o ally-native .
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o ally-native-linux-amd64 .
```

macOS 安装包可从终端运行 `/Applications/Ally.app/Contents/MacOS/Ally --headless`；
应用安装在其他位置时替换对应路径。

## 启动参数

```bash
./ally-native --headless --host 127.0.0.1 --port 47821   --data-dir /srv/ally/data --workspace /srv/projects/demo   --token-file /srv/ally/token
```

PowerShell 把参数写在 `-ArgumentList` 的同一对单引号内。路径中有空格时，给路径加双引号。用 `--headless --help` 查看所有参数。

```powershell
Start-Process .\ally-native.exe -ArgumentList '--headless --data-dir .tmp1/' -NoNewWindow -Wait
```

CMD 示例（参数含空格时加引号）。

```bat
start "" /b /wait .\ally-native.exe --headless --port 47821 --data-dir "D:\AllyData" --workspace "D:\projects\demo" --token-file "D:\AllyData\token"
```

也可传 `--config server.json`。这是单独编写的启动配置文件，不能直接传入 `api.json`。

```json
{
  "host": "127.0.0.1",
  "port": 47821,
  "dataDir": "/srv/ally/data",
  "workspace": "/srv/projects/demo",
  "tokenFile": "/srv/ally/token"
}
```

- 监听参数优先级：命令行 > 指定的 JSON 文件 > `ALLY_SERVER_HOST` /
  `ALLY_SERVER_PORT` 环境变量（兼容旧 `WAILS_SERVER_HOST` / `WAILS_SERVER_PORT`） > 默认值（127.0.0.1:47821）。
- `--workspace` 可省略：保留已有配置的工作区；创建会话时可以指定各自的服务器工作区。
- 数据目录默认 `~/.ally_agent`，也可用 `ALLY_DATA_DIR`；`--data-dir` 优先。
- 认证可用 `--token` / JSON 的 `token`，或 `--token-file` / `tokenFile`，
  两者不同时指定。文件内容是 Token 本身，不是 JSON。
- 不提供认证参数时使用数据目录 `api.json` 的 Token；首次自动生成并保存，
  控制台只打印文件路径，不打印密钥。
- 无头服务始终启用；不依赖、不改写桌面 API 的 `enabled` 开关。
  CLI 的端口和 Token 覆盖不会写回桌面配置。
- 路径相对进程工作目录解析。固定端口绑定失败时退出，不自动换端口。
- 一个数据目录只能由一个 Ally 实例占用（桌面和无头共用锁）。
  多实例使用不同数据目录、端口。
- 远程部署可显式监听 `0.0.0.0`；跨不可信网络时用 HTTPS 反向代理或 SSH 隧道。
  所有业务和事件接口要求 `Authorization: Bearer <token>`。

监听成功后输出 API 和事件地址，例如：

```text
Ally headless API listening: http://127.0.0.1:47821/api/v1
Health: http://127.0.0.1:47821/api/v1/health (Bearer authentication required)
Events: http://127.0.0.1:47821/api/v1/events
API token file: /home/ally/.ally_agent/api.json (token field)
api.json: enabled and port apply only to desktop mode.
API is running. Keep this terminal open. Stop: Ctrl+C or POST /api/v1/shutdown.
```

使用 `--token-file` 时输出该文件路径；使用 `--token` 时不回显密钥。
监听 `0.0.0.0` / `::` 时，远程客户端应把输出地址中的通配主机替换为服务器 IP 或域名。
例如 `--host 0.0.0.0 --port 49000` 对应客户端地址 `http://服务器IP:49000/api/v1`。

无头入口不提供网页界面或桌面 bindings。API、同端口事件流和生成图片资源
均使用 Bearer 鉴权；没有旧 Wails 的框架路由。
Windows 发布的同一个 GUI exe 会尝试附着调用终端以输出地址，不会另开控制台窗口。
PowerShell 7 直接运行 GUI 程序时可能提前返回提示符。推荐使用上面的 `Start-Process` 命令，让终端等待 Ally 退出。避免用 `| Out-Host` 启动服务，按 Ctrl+C 中断管道时 PowerShell 可能强制终止进程。
部署为服务时可重定向 stdout / stderr，并通过鉴权的关闭接口停止。

## 下任务、查看过程和结果

完整业务接口见 [API 文档](api.md)。下面使用 Bash：

```bash
BASE=http://127.0.0.1:47821/api/v1
TOKEN='<token>'

# 1. 创建会话；工作区是服务端路径。
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json'   -d '{"title":"构建检查","workspace":"/srv/projects/demo"}' "$BASE/sessions"

# 2. 将返回的 data.id 填入 SESSION，再发送任务。接口返回 data.runId。
SESSION='<sessionId>'
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json'   -d '{"message":"检查项目构建并修复错误"}' "$BASE/sessions/$SESSION/messages"

# 3. SSE 实时过程；也可以在发送任务前就建立订阅。
curl -N -H "Authorization: Bearer $TOKEN" "$BASE/events"

# 4. 查询运行状态与结果，以及完整消息快照。
curl -H "Authorization: Bearer $TOKEN" "$BASE/sessions/$SESSION/result"
curl -H "Authorization: Bearer $TOKEN" "$BASE/sessions/$SESSION/messages"

# 5. 取消，或查询待回答问题（包括人工审批）。
curl -X POST -H "Authorization: Bearer $TOKEN" "$BASE/sessions/$SESSION/cancel"
curl -H "Authorization: Bearer $TOKEN" "$BASE/sessions/$SESSION/questions"
```

首次使用需先通过 API 配置模型并选择最近使用模型，或在发送消息时指定 `modelIndex`。
发送消息时可用 `subagentModelIndex` 为本轮子代理选择模型，并在 `X-Subagent-Model-Identity` 中传入对应条目的 `identity`。省略时子代理跟随本轮主代理。详见[发送消息接口](api.md#post-apiv1sessionsidmessages--给会话发送消息)。
MCP 配置通过 `PUT /api/v1/mcp/config` 注册并应用，业务扩展无需重新编译 Ally。
未选择默认工作区时，MCP 仍会加载用户配置；stdio 子进程的默认工作目录是独立的空临时目录，退出时清理。
这不是文件系统沙箱：MCP 进程仍拥有服务账户的文件权限。
MCP 配置、服务凭证和事件流是实例共享的，不提供多租户隔离。

不同会话可同时执行；同一会话只能有一个运行，运行中发纯文本会排队追加。
同工作区的并行会话共享文件，需要文件隔离时使用不同目录或 Git worktree。

## 事件协议与断线恢复

`GET /api/v1/events` 和 `GET /api/v1/events/poll` 与业务 API 同端口、同 Token。
沿用现有事件名，例如 `run:start`、`run:stream`、`tool:result`、
`tool:error`、`run:done`、`run:error`。按 payload 的 `sessionId` /
`runId` 在客户端分流；这是全实例事件流。

`ToolExec` 的超长错误在 `tool:error`（子代理为 `sub:tool:error`）中提供 `details`。
成功保留日志时，`details.outputFilePath` 是 Ally 本机工作区中的日志路径，不是下载 URL；
`details.outputFileIncomplete` 表示日志不完整。若错误预览使事件超过大小上限，
事件可省略 `error` 并标记 `truncated: true`，仍保留可容纳的日志元数据。

`run:stream` 的 `content` 是回答正文增量，`reasoning` 是供应商返回的思考文本增量，
`reasoningLen` 是该批思考文本的 UTF-8 字节数。字段可能省略；客户端分别按事件顺序
拼接增量。只有供应商实际提供可读思考内容时才有 `reasoning`，不保证每个模型都返回。
思考内容不会作为持久历史保存；断线超过事件回放范围后不能完整恢复。

SSE 消息示例：

```text
id: <instance>:12
event: run:start
data: {"name":"run:start","payload":{"sessionId":"...","runId":"..."},"seq":12,"instance":"...","ts":"..."}
```

- SSE 重连传 `Last-Event-ID: <instance>:<最后收到的seq>`，从下一条续传。
- 也可使用 `?since=<下次seq>&instance=<instance>`。`since` 是包含式游标。
- 轮询返回 `{events: [], next, instance, resyncRequired}`，下一次传返回的
  `next` 和 `instance`，没有事件时为数组 `[]`。
- 只保留最近 200 条事件，每条 payload 上限 64 KiB，不作为永久审计日志。
  大 payload 可能是 `{truncated:true,size:...}`，完整内容通过会话快照等接口读取。
- 历史已被覆盖、服务实例发生变化或游标超前时，轮询的 `resyncRequired` 为 true，
  SSE 发送 `stream:reset`。客户端应重新拉取会话状态、消息、计划和待回答问题。
- 慢客户端的订阅队列溢出时发送 `stream:reset` 并结束连接，不能静默当成完整过程。
- 事件流有 15 秒心跳；断线不取消任务。浏览器原生 EventSource 不能直接设置
  Bearer header，可用支持流式读取的 fetch 客户端。
- 消息和事件里出现的产物地址（`/generated-images/...`）同样要带 Bearer，
  浏览器直接打开会 401；用带 Token 的请求下载。
- 该协议也兼容已有的独立网络事件服务 `/events`、`/poll`；桌面环境变量
  `ALLY_NETWORK_EVENTS` 行为保留，无头不另外开启该监听器。

## 退出与恢复

Linux/macOS 的 Ctrl+C / SIGTERM、Windows 的 Ctrl+C / Ctrl+Break 会关闭事件流、停止接收工作，取消聊天、压缩和定时任务，
等待聊天检查点及会话索引落盘，然后关闭后台服务、MCP 并刷新统计。
定时任务退出会等待实际执行 worker，不只停止 cron 触发器。
等待超时会记录错误，无头程序以非零状态退出。

正常关闭后可在同一端口、同一数据目录重新启动并读取历史。
中断的任务不会自动重新执行；需要业务确认后继续发送消息。
强制终止进程（kill -9、任务管理器强杀）不能保证执行有序关闭。


Windows 服务管理器应在强制终止前调用带鉴权的关闭接口，并等待进程退出：

```bash
curl -X POST -H "Authorization: Bearer <token>" http://127.0.0.1:47821/api/v1/shutdown
```

接口返回 `{"ok":true,"data":{"shuttingDown":true}}` 后进入有序关闭。
Windows 不提供通用的 SIGTERM 投递通道，不能把发送 SIGTERM 当作保存保证。
