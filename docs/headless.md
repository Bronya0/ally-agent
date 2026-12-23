# Ally 无头运行

桌面与无头模式共用同一个程序，无需单独下载服务器版本。默认启动窗口；
传入 `--headless`（放在哪个位置都识别，习惯上写在第一个），直接启动 Agent、API、MCP 和调度服务，
不初始化 MyGo 图形环境，不创建窗口、托盘或桌面通知；Linux 无需 X11 / Wayland。

macOS 的钥匙串若锁定或长时间未响应，不会一直阻塞会话保存。普通会话历史和任务结果仍会保存；需要钥匙串的受保护模型状态会略过，不会改为明文保存。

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
  "maxRuns": 16,
  "dataDir": "/srv/ally/data",
  "workspace": "/srv/projects/demo",
  "tokenFile": "/srv/ally/token"
}
```

- 监听参数优先级：命令行 > 指定的 JSON 文件 > `ALLY_SERVER_HOST` /
  `ALLY_SERVER_PORT` 环境变量（兼容旧 `WAILS_SERVER_HOST` / `WAILS_SERVER_PORT`） > 默认值（127.0.0.1:47821）。
- `--max-runs 16` 或 JSON 的 `maxRuns` 限制同时运行的会话任务数，默认 0 不限。等待答题也占名额，满载时新任务返回 429。这个上限不覆盖直接模型补全、定时任务或子代理并行调用。
- 委派模型执行并发与会话数分别控制：通过 `PUT /api/v1/settings` 设置 `subagentConcurrency`（默认 4，范围 1–1000），超出执行容量的子代理排队，不限制待处理数量。模型定时任务也共用执行槽；降低并发不取消已经开始的任务。`toolConcurrency`（默认 4，范围 1–128）控制单代理每批工具及批量读取的并发数，文件读取仍有独立的实例级 IO 限流。两个字段均为实例持久化设置，而非 `--config` 启动参数。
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

## 作为其他桌面产品的依赖

宿主产品可以直接把 Ally 当作后台子进程使用：启动 `ally-native.exe --headless`，通过本机 HTTP API 调用能力，退出时调用关闭接口。**不需要额外开发启动器、SDK，也不需要注册 Windows 服务**；启动与退出逻辑直接放在宿主产品里即可。

Windows 使用正常发布产物或 `python scripts/build.py dev` 构建的 GUI exe。无头模式不创建窗口、任务栏按钮、托盘图标或桌面通知，任务管理器仍能看到 Ally 进程。它只尝试附着已有控制台，不会新建控制台；宿主直接创建子进程并重定向 stdout / stderr 即可。自行用默认 `go build` 构建的控制台 exe 不具备相同的窗口行为。

例如，宿主通过进程 API 分别传入可执行文件路径和以下参数（路径按实际安装位置替换）：

```text
ally-native.exe --headless --host 127.0.0.1 --port 49000 --data-dir "C:\Users\Alice\AppData\Local\MyProduct\ally" --token-file "C:\Users\Alice\AppData\Local\MyProduct\ally-token"
```

接入顺序：

1. 为产品指定独立数据目录和端口。使用 `--token-file` 时，宿主先生成随机 Token 并写入仅当前用户可访问的纯文本文件；也可省略该参数，让 Ally 在独立数据目录的 `api.json` 中生成 Token。
2. 直接启动 Ally 子进程，保存进程句柄并持续读取或重定向 stdout / stderr。带 Bearer Token 请求 `/api/v1/health`，确认就绪后再提交任务；就绪前若子进程退出，读取退出码和日志报告启动失败。
3. 按 [API 文档](api.md) 创建会话、提交任务、接收事件和查询结果。不同业务任务使用独立会话。
4. 宿主正常退出时调用 `POST /api/v1/shutdown`，等待进程退出。接口返回只表示开始关闭，不能立即强杀；当前 HTTP 关闭和运行时收尾分别最多等待 10 秒、20 秒，宿主等待应留出余量。

固定端口被占用时 Ally 会启动失败，不会自动换端口；宿主应报告冲突或重新选择端口，不能仅凭端口上已有健康响应就把其他实例当作自己的子进程。同一数据目录不能同时由宿主子进程和 Ally 桌面版占用。

若宿主崩溃后也必须回收 Ally 及其子进程，可由宿主增加 Windows Job Object 管理，作为异常退出的兜底；它不能替代正常退出时的关闭接口。只有需要开机常驻、无人登录也持续运行时，才考虑另行接入 Windows 服务生命周期，普通桌面产品集成无需这一步。

## 下任务、查看过程和结果

从空数据目录接入模型、自定义工具和实时事件，请先看 [API 最小接入实践](api.md#最小接入实践)。下面是已有配置后的简版流程，使用 Bash：

```bash
BASE=http://127.0.0.1:47821/api/v1
TOKEN='<token>'

# 1. 创建会话；工作区是服务端路径。
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json'   -d '{"title":"构建检查","workspace":"/srv/projects/demo"}' "$BASE/sessions"

# 2. 填入 data.id。为每个新任务分配唯一业务键，网络重试沿用原键。
SESSION='<sessionId>'
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: build-check-001' \
  -d '{"message":"检查项目构建并修复错误","timeoutSeconds":900,"askTimeoutSeconds":120}' \
  "$BASE/sessions/$SESSION/messages"

# 3. 填入 data.runId。按需重复查询直到结束，实时事件流可在另一个终端订阅。
RUN='<runId>'
curl -H "Authorization: Bearer $TOKEN" "$BASE/sessions/$SESSION/result?runId=$RUN"

# 4. 仅在 waitingForAnswer=true 或收到 ask:ready 时执行。使用返回的实际 ID。
curl -H "Authorization: Bearer $TOKEN" "$BASE/sessions/$SESSION/questions"
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"askId":"<askId>","answers":[{"questionId":"<问题ID>","selectedOptionIds":["<选项ID>"]}]}' \
  "$BASE/sessions/$SESSION/answers"

# 5. 如果要中止，指定本轮 ID。正常执行无需取消。
# curl -X POST -H "Authorization: Bearer $TOKEN" "$BASE/sessions/$SESSION/cancel?runId=$RUN"

# 6. 确认本轮结束后保存结果，按需释放内存。
curl -H "Authorization: Bearer $TOKEN" "$BASE/sessions/$SESSION/messages"
curl -X POST -H "Authorization: Bearer $TOKEN" "$BASE/sessions/$SESSION/release"
```

首次使用请先配置模型。调用 `GET /models`，保存目标条目的 `modelId`，以后每次下任务直接传 `{"message":"检查构建","modelId":"m_11d0be98fc634201"}`（替换为实际 ID）。重启、排序和编辑配置都不会改变 ID。删除重建会产生新 ID。

省略 `modelId` 时使用最近使用模型。子代理默认跟随主代理，单独选择时传 `subagentModelId`。详见[发送消息接口](api.md#post-apiv1sessionsidmessages--给会话发送消息)。可用 `GET /api/v1/subagents` 查询运行记录；没有单独的 HTTP 派活、发消息或取消子代理接口。HTTP 取消会话任务仍会停掉该轮及所属子代理，不使用桌面 Esc 的两层规则。

MCP 可通过 `PUT /api/v1/mcp/servers/{name}` 新增或替换单个服务器，或通过 `DELETE /api/v1/mcp/servers/{name}` 删除；原 `PUT /api/v1/mcp/config` 仍用于整份替换。业务扩展无需重新编译 Ally。
未选择默认工作区时，MCP 仍会加载用户配置；stdio 子进程的默认工作目录是独立的空临时目录，退出时清理。
这不是文件系统沙箱：MCP 进程仍拥有服务账户的文件权限。
MCP 配置、服务凭证和事件流是实例共享的，不提供多租户隔离。

宿主提交会话任务后，如果结果返回 `waitingForAnswer:true`，应查询问题、提交答案，再继续查询同一个 `runId`；详见 [API 的 ask 处理流程](api.md#会话任务遇到-ask-时怎么处理)。

### 并发和无人值守

- 每个独立业务任务使用独立会话。API 任务不自动带入同工作区上个会话的问答。用一条 SSE 连接按 `sessionId` 和 `runId` 分流，断线后按任务查询状态。
- 每个会话保留最近 64 个新任务幂等键和最近一轮结果。开始下一轮前保存本轮结果。追问用 `/messages?runId=...`，不要带幂等键。普通 `/messages` 在运行中会排队，无法代答 `ask`。
- 无头默认每批问题等 300 秒，整轮最多 3600 秒。无人值守可设 `askTimeoutSeconds: 0`，遇到需要回答的问题立即报错，不替用户选择。`ask:closed` 通知已回答、取消或超时。
- 每分钟自动清理闲置 30 分钟或超出 128 个空闲名额的会话缓存。释放后可读磁盘历史和最近任务结果，下次发送会重建提示词和工具快照。高频列表查询用 `/sessions?indexOnly=true`。

同工作区的并行会话共享文件，需要文件隔离时使用不同目录或 Git worktree。

## 事件协议与断线恢复

`GET /api/v1/events` 和 `GET /api/v1/events/poll` 与业务 API 同端口、同 Token。
沿用现有事件名，例如 `run:start`、`run:stream`、`tool:result`、
`tool:error`、`run:done`、`run:error`。按 payload 的 `sessionId` /
`runId` 在客户端分流；这是全实例事件流。

`run:waiting_children`（主代理正常回复后等待子代理）、`run:done`、`run:error` 的
`payload.steps` 是本轮主代理累计有效模型步骤数（含最终正常回复）。一次并行工具批次
仍算一个模型步骤；失败重试、切换 Key、压缩请求及子代理工作不计入。等待后继续运行
时累计而非清零；`modelRequests` 仍是供应商请求次数，不能代替步数。主代理不设固定步数上限，API 配置的运行超时及取消机制仍然有效。

`ToolExec` 的超长错误在 `tool:error`（子代理为 `sub:tool:error`）中提供 `details`。
成功保留日志时，`details.outputFilePath` 是 Ally 本机工作区中的日志路径，不是下载 URL；
`details.outputFileIncomplete` 表示日志不完整。若错误预览使事件超过大小上限，
事件可省略 `error` 并标记 `truncated: true`，仍保留可容纳的日志元数据。

子代理结束事件 `sub:done` 或 `sub:error` 超过大小上限时，省略报告正文并标记
`truncated: true`；`sessionId`、子代理 `id` 和 `status` 仍可用。如果
`sub:exchange` 等其他子代理事件被截断，则可能不含子代理 `id`。需要完整报告或通信状态时，
调用 `GET /api/v1/subagents`，在返回列表中按 `sessionId` 和 `id` 匹配记录。
此接口只返回当前进程保留的结果。

`run:stream` 的 `content` 是回答正文增量，`reasoning` 是供应商返回的思考文本增量，
`reasoningLen` 是该批思考文本的 UTF-8 字节数。字段可能省略；客户端分别按事件顺序
拼接增量。只有供应商实际提供可读思考内容时才有 `reasoning`，不保证每个模型都返回。
思考内容不会作为持久历史保存；断线超过事件回放范围后不能完整恢复。

`run:attempt` 标记同一轮内一次模型请求的开始。收到带
`discardCurrentResponse: true` 的 `run:retry` 时，只丢弃从最近一次
`run:attempt` 开始收到的临时正文、思考和未执行的工具调用，保留之前步骤的结果。
若最终取消或出错而不再重试，已收到的最后一段正文仍可从会话历史读取；
任务状态仍为取消或错误，尚未形成完整调用的工具不会执行。
若供应商已交付正式图片，Ally 不会因随后断流而自动重跑生成；仅有预览时仍按正常规则重试。

子代理更新的预览与接收回执分两步：`run:attempt` 可带
`delegateUpdatePendingCount` 和 `delegateUpdates`，其中 `delegateUpdates` 列出本批更新
对应的子代理 `id`、`role`、`status`，结束报告如有停止原因还带 `stopReason`。
客户端可在回复前逐条展示，不包含报告正文，也不是接收回执。
`run:delegate_received` 只在主代理对这批更新返回有效模型响应后发出，
payload 包含 `sessionId`、`runId` 和 `delegateUpdateCount`。
大量报告按主模型估算上下文余量一次投递或分批，待回答的提问优先。每批独立确认，保留完整报告，尚未确认的更新仍按原规则补投。
收到带 `discardCurrentResponse: true` 的重试、下一次 `run:attempt` 或最终取消/错误时，
清除上一请求尚未确认的提示；无 discard 标记的底层重试（含切换 Key）沿用本次待确认提示。
若重试期间子代理提问已失效，Ally 会重建请求并发出新的 `run:attempt`。
接收回执不表示子代理成果已通过验收或整轮任务已经完成。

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
API 接受新任务前写入首条输入及附件，结束后用结果替换。若进程异常退出，重启后 `/result?runId=...` 对未完成的记录返回 `interrupted` 和原始输入，不自动重放。先核对工具已执行的操作，再决定是否用新键重新提交。进行中的工具进度、追问和等待中的答题表单无法从该记录恢复。
强制终止进程（kill -9、任务管理器强杀）不能保证执行有序关闭。


Windows 服务管理器应在强制终止前调用带鉴权的关闭接口，并等待进程退出：

```bash
curl -X POST -H "Authorization: Bearer <token>" http://127.0.0.1:47821/api/v1/shutdown
```

接口返回 `{"ok":true,"data":{"shuttingDown":true}}` 后进入有序关闭。
Windows 不提供通用的 SIGTERM 投递通道，不能把发送 SIGTERM 当作保存保证。
