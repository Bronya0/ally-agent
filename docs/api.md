# Ally 本地 HTTP API 文档（v1）

Ally 提供一组本地 HTTP API，供 Ally 插件、脚本、IDE 与自动化平台调用 AI、会话、模型、MCP 与 Skill 等能力。这是插件调用业务能力的统一契约，不另提供 AI / 会话函数 SDK；插件接线方式见 [插件开发指南 §4.5](plugin-system.md#45-调用-ally-的-ai会话等-http-api)。

无窗口部署、启动参数及同端口 SSE / 轮询事件接口见 [无头运行](headless.md)。
其他桌面产品可直接启动无头子进程并调用本 API，无需额外启动器或 Windows 服务，见[作为其他桌面产品的依赖](headless.md#作为其他桌面产品的依赖)。

通过 `ally-native --headless --port 47821` 启动时，API 始终开启，并在监听成功后打印地址；桌面 API 开关与端口只用于桌面版。按[无头模式快速上手](headless.md#快速上手)验证实际连接。

桌面模式服务首次默认关闭，由 **设置 → API** 页开启；端口、Token 与开关保存到 `~/.ally_agent/ally.db`，重启 Ally 自动恢复已启用的服务。默认端口 `47821`，仅监听 `127.0.0.1`。端口冲突等启动失败会记录日志，设置页显示实际未运行状态；正常退出不会清除启用偏好。

## 手机 Web 端

桌面版在 **设置 → Web 端** 选择电脑的局域网 IPv4 地址并开启。页面直接显示带端口的完整 HTTPS 地址，切换网卡时预览同步更新。手机连接同一子网，开启后复制地址或扫码打开。每次启用生成新的自签名证书，私钥只在内存中。请在手机浏览器的证书详情中核对 SHA-256 指纹与电脑显示的一致，再输入已保存的 API Token。无法核对或指纹不符时停止连接。二维码不含 Token，网页刷新后需要重新输入。

- 仅在可信网络开启。持有 Token 的设备能读会话、运行任务和修改工作区 SSH 授权。建议用「设置 → API」生成随机 Token，Web 端拒绝短于 16 字节的已有 Token。
- Web 端独立监听选中的私网 IPv4 地址，使用 TLS 1.3，与本机 API 共用端口号和认证。未启用本机 API 时会临时启动它。关闭 Web 端时恢复原状态。退出、关闭 API、修改端口或更换 Token 都会关闭 Web 端。
- 网页只使用路由清单中允许的会话、工作区、模型列表和 SSH 接口。浏览器通过带认证头的 `GET /api/v1/events` 接收会话 SSE，按会话和运行 ID 分流。断线可用 `Last-Event-ID` 续接，超出历史窗口则重新读取会话快照。运行中的部分输出可能要等本轮保存后才能补齐。
- 手机和桌面可操作同一会话。切换会话和断开网页不会终止任务。手机终止或追加消息时会指定当前任务的 `runId`。

## 最小接入实践

目标：把 Ally 当作宿主应用的无头服务。跑一轮实际的工作区任务，验证文件创建、读取、编辑和命令执行。需要接入外部工具时，再按需注册自定义 MCP。本节不使用 Ask、子代理或定时任务。只示范接口契约，不要求任何指定的 HTTP 客户端。

### 1. 启动并验证服务

以独立数据目录启动，避免覆盖桌面版设置。Windows 可执行文件名为 `ally-native.exe`，其他平台入口见 [无头运行](headless.md)。

```text
ally-native --headless --host 127.0.0.1 --port 49000 --data-dir .ally-mvp
```

后续请求均以 `http://127.0.0.1:49000/api/v1` 为前缀，带 `Authorization: Bearer <token>`。首次 Token 用 `--print-api-token` 读取（设置相同的 `ALLY_DATA_DIR`），也可在启动时用 `--token-file` 指定。先调用 `GET /health`，确认 `data.status` 为 `ok`。

### 2. 配置模型

`POST /models`：

```json
{
  "model": {
    "providerName": "本地模型",
    "apiFormat": "openai_chat",
    "baseUrl": "http://127.0.0.1:1234/v1",
    "model": "<支持工具调用的上游模型名称>",
    "contextWindow": 512000,
    "maxTokens": 131072,
    "reasoningEffort": "auto"
  }
}
```

本例显式填写 `contextWindow`（上下文总窗口）和 `maxTokens`（输出上限）；此处配置 512K 上下文（512000 Token）和 128K 输出上限（131072 Token），上游模型必须支持所填数值。思考档位选 `auto`，输出字段自动选择。保存响应的 `data.modelId`。已有模型从 `GET /models` 取对应 ID，不用重建或设置全局默认。上下文窗口、输出上限、思考等见[模型完整字段](#post-apiv1models--新建或更新模型配置)。上游需要凭据时在 `model.apiKey` 中传入，它和 Ally 的 Bearer Token 不是同一个。

### 3. 配置工具与自定义上下文

`PUT /context/settings`：

```json
{
  "disabledContext": [
    "user_instructions",
    "subdirectory_instructions",
    "user_profile",
    "skills",
    "memory_index",
    "project_lessons",
    "code_graph"
  ],
  "disabledTools": [
    "ask",
    "subagent",
    "scheduled_task",
    "service",
    "ssh_cluster",
    "remote_read",
    "remote_edit",
    "remote_create_file",
    "remote_delete_path",
    "remote_run_command",
    "remote_transfer"
  ],
  "subagentDisabledTools": [],
  "customPrompt": "只修改工作区中的 ally-mvp.txt。用文件工具写入和编辑，只运行任务指定的校验命令。",
  "autoCompactMethod": "recent",
  "compactThresholdMode": "ratio",
  "compactThreshold": 0.65,
  "compactTimeoutSeconds": 180
}
```

**这条示例要保留的上下文：** `builtin_system_prompt` 提供 Ally 的系统规则与运行环境，`custom_prompt` 让上面的任务约束生效。接入 MCP 时还要保留 `mcp_catalog`、`ToolExec` 和 `ToolSearch`，让模型能发现并调用 MCP 工具。示例还保留工作区结构和根目录项目指令，有对应内容才加载。

压缩示例在达到窗口的 65% 时优先用本地快速压缩；若改用绝对阈值，将 `compactThresholdMode` 改为 `tokens`，同时设置 `compactThresholdTokens`，例如 24000。

本例关闭 Ask、子代理、定时任务、后台服务和全部 SSH/SFTP 内置工具。普通工作区工具（包括 `read`、`create`、`edit`、`command` 和 `delete`）保持可用。其他内置工具名可从 `GET /tools` 的 `source: "built-in"` 条目查询。接口没有按次白名单；禁用列表是实例级、整表替换，对新会话生效。在已有实例上改之前先 `GET /context/settings`，避免覆盖原设置。要调整自动加载项，用同一接口的 `disabledContext`。提示词不是权限边界，演示请用隔离的实例和空工作区。

### 4. 按需注册自定义 MCP（可跳过）

不需要自定义工具时，直接进入第 5 步，无需启动或注册 MCP 服务。需要接入时，调用 `PUT /mcp/servers/mvp`：

```json
{
  "config": {
    "command": "C:/Python311/python.exe",
    "args": ["C:/demo/ally_mvp_mcp.py"],
    "enabled": true
  }
}
```

路径是 **Ally 服务端**的绝对路径。可使用仓库的 [MCP 示例](examples/ally_mvp_mcp.py)，也可替换成自己的 MCP 服务。配置返回 `applied: true` 后，用 `GET /mcp` 确认服务为 `connected`、工具列表出现 `project_info`。模型侧通过 `ToolSearch` / `ToolExec` 使用 `mvp.project_info`。

### 5. 创建会话、订阅事件、开始任务

`POST /sessions`，指定服务端已存在的空目录，保存 `data.id` 为会话 ID：

```json
{"title": "Ally API MVP", "workspace": "C:/demo/empty-workspace", "extraRoots": []}
```

建议先连接 `GET /events`（SSE），然后调用 `POST /sessions/{id}/messages`。宿主给每项新任务分配唯一的 `Idempotency-Key`；网络超时后用原键、原请求体重试。

```json
{
  "modelId": "<data.modelId>",
  "message": "用 create 新建 ally-mvp.txt，分别写入 Ally API MVP、demo 和 status=pending 三行。用 read 读取后，用 edit 把状态改成 status=verified。最后用 command 执行 rg -x status=verified ally-mvp.txt，报告结果。",
  "timeoutSeconds": 120,
  "askTimeoutSeconds": 0
}
```

如果执行了第 4 步，可把任务中的前一句换成：先调用 `mvp.project_info` 取得项目名和环境，再用 `create` 把这两个值与 `status=pending` 分三行写入 `ally-mvp.txt`。后面的读取、编辑和命令校验保持不变。

保存 `data.runId`。SSE 是实例级流，按事件的 `payload.sessionId` 分流，有 `runId` 的事件再匹配当前轮。可观察 `run:start`、`run:stream`、`tool:result`、`run:done` 和 `run:error`。断线后用 `Last-Event-ID` 续传；收到 `stream:reset` 重新查状态，不重发任务。

### 6. 确认结果

- `GET /sessions/{id}` 看会话当前状态；`GET /sessions/{id}/result?runId={runId}` 确认这一轮的状态和结果。仍为 `running` 或 `compacting` 时继续查，`done` 后保存 `data.result`；其他终态检查 `data.error`。遇到 `interrupted` 先核对实际效果，不自动重派。
- 本例应在工作区得到 `ally-mvp.txt`，内含 `Ally API MVP`、`demo` 和一行 `status=verified`，并在命令工具结果中确认退出码为 0。此校验需要服务端可执行 `rg`，也可以换成现场已有的等效命令。

## 进阶示例：开启 Ask 和子代理

先用 `GET /context/settings` 读取当前设置，从 `disabledTools` 移除 `ask` 和 `subagent`，再用 `PUT /context/settings` 写回修改后的列表。保留其他禁用项，**新建会话**。

`POST /sessions/{id}/messages`：

```json
{
  "modelId": "<data.modelId>",
  "message": "先用 ask 问我输出中文还是英文。拿到答案后，让子代理读取工作区中第 5 步生成的 ally-mvp.txt，再按所选语言汇总。",
  "timeoutSeconds": 180,
  "askTimeoutSeconds": 120
}
```

1. **面向用户提问。** 收到 `ask:ready` 或发现 `waitingForAnswer: true`，调用 `GET /sessions/{id}/questions`，从 `data.questions[]` 取匹配原 `runId` 的那批，展示 `request.questions`。
2. **提交用户选项。** 向 `POST /sessions/{id}/answers` 传真实的批次、题目和选项 ID。例子只含一题，多题每题答一次。看到 `data.submitted: true` 后继续跟踪原 `runId`，不要用普通消息回答，也不要重发任务。若返回 404，重新查询待答列表和任务状态，问题可能已过期或已被回答。

```json
{
  "askId": "<返回的 askId>",
  "answers": [
    {"questionId": "<题目 id>", "selectedOptionIds": ["<用户选中的选项 id>"]}
  ]
}
```

3. **观察子代理。** 通过 `sub:spawn` / `sub:state` 或 `GET /subagents`（客户端按 `sessionId` 筛选）观察。子代理由主代理派发，HTTP 没有单独控制接口。子代理内部提问会以 `sub:state` 报告给宿主，子代理状态变为 `waiting`；事件可带内部 `askId`、`questions` 和 `deadlineAt`。内部问题**不能**直接发给 `/answers`，也不出现在会话的 `GET /questions` 中。只有主代理另行调用会话级 `ask` 时，客户端才会收到面向用户的 `ask:ready`。单个子代理完成不代表整轮结束，最终仍查询原 `/result?runId=...`。子代理默认跟随主模型，可选传 `subagentModelId`；另外配置了 `subagentDisabledTools` 时，确保没有禁用本例所需的 `read`。若想改用子代理调用 MCP，先按第 4 步接入，并保留对应的 MCP 工具入口。

## 配置接口与生效范围

| 要配置的内容 | 接口 | 生效范围 |
|---|---|---|
| 上游模型、输入窗口、最大输出、图片、思考档位、认证 | `GET /models`、`POST /models` | 模型预设。修改同一个 `modelId`，后续启动的任务使用新配置。 |
| 未指明模型时用哪个 | `POST /models/activate` | 实例默认项。多客户端可在每轮显式传 `modelId`，不用争抢默认项。 |
| 上下文加载、自定义提示词、工具禁用、自动压缩 | `GET /context/settings`、`PUT /context/settings` | 实例配置；禁用列表在会话首次执行时冻结，详见[上下文与统计](#上下文与统计)。 |
| 代理、请求头开关、重试、工具/子代理并发、写入校验 | `GET /settings`、`PUT /settings` | 实例运行设置。不是某个模型的采样参数，也不是会话并发上限。 |
| 自定义 MCP 连接、命令、认证、工具过滤 | `GET /mcp`、`PUT /mcp/servers/{name}` | 实例共享；同名条目整条替换。 |
| 主工作区及附加目录 | `POST /sessions`；用 `GET /sessions/{id}` 确认 | 会话设置；`GET /workspace` 查询实例默认值，不是修改接口。 |
| 主模型、子代理模型、任务与 Ask 超时 | `POST /sessions/{id}/messages` | 新启动的这一轮。不会写回模型预设。 |
| 只做文本生成时的系统指令 | `POST /ai/complete` 的 `system` | 单次纯模型调用；无会话、工作区或工具。 |
| 监听地址、端口、数据目录、Bearer Token、无头任务并发上限 | [无头启动参数](headless.md#启动参数) | 启动时配置，无运行时 HTTP 修改接口。 |

## 接口范围

桌面 API 与无头模式复用同一份业务路由。接口设置页从实际路由清单读取，
不再另行维护路径。API 层负责鉴权、JSON 解码、错误状态和脱敏；模型事务、
技能扫描、SSH 授权、任务调度及服务进程仍由既有业务入口实现。

所有需要解析请求体的业务操作使用 JSON 对象；`null`、数组和多份连续 JSON 返回 400。
更新接口区分未提供和显式空集合，避免用脱敏 GET 响应覆盖掉凭据。
业务请求体字段按文档书写，通常拒绝错误大小写及未知字段。MCP 配置是保留扩展字段的原始配置格式；未支持的扩展字段不代表运行时会使用。

## 基础信息

| 项 | 说明 |
|----|------|
| Base URL | `http://127.0.0.1:<端口>`（默认 `http://127.0.0.1:47821`） |
| 请求格式 | 需要请求体的接口传 JSON（`Content-Type: application/json`）；无参数接口空请求体即可 |
| 响应格式 | 统一 JSON 信封：成功 `{"ok":true,"data":{...}}`，失败 `{"ok":false,"error":"错误说明"}` |
| 请求体上限 | 通常 4 MiB，提交 Ask 答案的 `/answers` 为 56 MiB，含图片编码和 JSON 开销 |

HTTP 状态码语义：

| 状态码 | 含义 |
|--------|------|
| 200 | 成功 |
| 400 | 参数缺失/非法，或模型配置不完整（如未选择模型、OAuth 未指定已授权账号） |
| 401 | 鉴权失败（token 缺失或错误） |
| 404 | 资源不存在（会话、模型、技能或服务等） |
| 429 | 无头服务达到 `--max-runs` 上限。新任务未接收，可退避重试。 |
| 409 | 冲突（会话运行 / 压缩中，或注入队列满；运行中切模型也返回 409；读取时会话并发变化可返回 409，客户端重试） |
| 500 | 服务端内部错误 |
| 503 | 服务正在关闭或尚未初始化 |
| 502 / 504 | 单次 AI 调用失败 / 超过 120 秒 |

### `GET /api/v1/health` — 健康检查

需要 Bearer 鉴权。运行正常返回 `{ "ok":true, "data":{ "service":"ally-api", "status":"ok" } }`；
应用正在退出时返回 503，不会继续接受新的业务操作。

## 认证

所有接口都要求携带 Bearer Token 请求头：

```
Authorization: Bearer <token>
```

Token 在 **Ally 设置 → API** 页查看和复制；留空保存会自动生成 32 位随机值，点「重新生成」会立即换新（旧 token 失效）。

curl 示例：

```bash
curl -H "Authorization: Bearer <token>" http://127.0.0.1:47821/api/v1/health
```

生成图片等产物地址（`/generated-images/...`）也要带同一个 Bearer Token：浏览器直接打开会返回 401，请用带 `Authorization` 的请求下载。

PowerShell 示例：

```powershell
Invoke-RestMethod -Uri "http://127.0.0.1:47821/api/v1/health" -Headers @{ Authorization = "Bearer <token>" }
```

## 业务接入速查

下文的返回字段均位于成功响应的 `data` 内。无头事件轮询直接返回事件对象，SSE 返回事件流，见[事件同步](headless.md#事件协议与断线恢复)。

| 操作 | 传什么 | 保存或检查什么 |
|---|---|---|
| 创建会话 | `workspace`、`extraRoots`、`title` 均可省略 | `id` 标识会话，可跨轮复用 |
| 启动一轮 | `message` 或 `attachments`，按需指定 `modelId`、`subagentModelId` 和超时。新任务用 `Idempotency-Key` 防重 | `runId` 标识这一轮。`queued=true` 表示追加，未启动新轮次 |
| 查结果 | 查询参数 `runId` | 先看 `status` 和 `waitingForAnswer`，完成后保存 `result`，失败查看 `error` |
| 回答 Ask | 从 `questions[]` 取本轮 `askId`，提交 `answers[]` | `submitted=true` 表示答案已投递，继续等原 `runId` 结束 |
| 追问或取消 | 查询参数 `runId`。追问另传消息，取消不传正文 | 追问看 `queued`，取消看 `wasRunning`，最终状态以结果查询为准 |
| 启动或重启后台服务 | 启动传 `description` 和 `command`，重启使用原服务 ID | 保存响应的 `id`。重启会换 ID，查输出和停止都用新 ID |
| 创建定时任务 | `name`、`schedule`，以及 `instruction` 或 `command` | `id` 标识定时任务，`nextRunAt` 和 `lastStatus` 反映调度状态 |
| 管理 SSH 节点 | 新建省略 `id`，修改、删除和授权均用节点 `id` | `alias` 可修改。工作区授权返回 `allowed[]`，元素是节点 ID |

查询参数按文档大小写传入，每项只传一次。支持查询参数的会话和 SSH 接口会拒绝未知、重复或编码错误的参数。`runId` 非空，最多 256 字节。时间戳默认使用 Unix 毫秒，调度表达式和事件时间另有说明。

## 会话

会话存储按主工作区划分 SQLite，裸会话 ID 和现有 API 路由保持不变。首次启动并发迁移及验证旧会话、模型上下文和任务幂等回执，完成后才接受请求；也可在 Ally 关闭后运行 `--migrate-sessions`。旧源文件仅在两类数据库验证通过后清理，新任务只写数据库。完成标记存在时不重复导入。

### `GET /api/v1/sessions` — 查询会话列表

Query 参数（均可选）：

| 参数 | 类型 | 说明 |
|------|------|------|
| `workspace` | string | 按工作区路径精确过滤 |
| `indexOnly` | bool | `true` 只查完整的已保存索引，跳过磁盘恢复扫描。省略或传 `false` 时执行恢复扫描，空值返回 400。更早的 API 会话仍可按 ID 查询。 |

响应 `data`：

| 字段 | 说明 |
|------|------|
| `sessions[]` | 会话条目数组 |
| `sessions[].id` | 会话 ID（后续所有会话接口用它） |
| `sessions[].title` / `firstPrompt` | 标题 / 首条提问 |
| `sessions[].workspace` | 工作区路径 |
| `sessions[].createdAt` / `updatedAt` | 毫秒时间戳 |
| `sessions[].messageCount` / `contextTokens` | 消息条数 / 上下文 token 估算 |
| `sessions[].hasSnapshot` | 是否已有完整快照 |
| `sessions[].running` / `runId` / `waitingForAnswer` | 是否有活跃任务、当前运行 ID 和是否等待回答 |
| `sessions[].runningModel` / `runningEffort` | 运行中的模型配置 ID 和思考档位，仅有活跃任务时提供 |
| `count` | 条数 |

```bash
curl -H "Authorization: Bearer <token>" "http://127.0.0.1:47821/api/v1/sessions?workspace=F:/work/demo"
```

### `POST /api/v1/sessions` — 创建新会话

请求体（全部字段可选，可传空对象 `{}`）：

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `title` | string | 否 | 缺省用工作区目录名 |
| `workspace` | string | 否 | 缺省用当前运行工作区（包括无头 --workspace） |
| `temporary` | boolean | 否 | 设为 true 时在服务端创建临时工作区，退出程序时清理目录。不能同时指定工作区或附加目录。 |
| `extraRoots` | string[] | 否 | 会话附加工作区；省略时为空，不继承实例默认附加根。使用服务端已存在的绝对目录，无效目录不能作为工具根。 |

响应 `data`：`{ "id": "...", "title": "...", "workspace": "...", "extraRoots": [], "createdAt": 1756500000000 }`

### `GET /api/v1/sessions/{id}` — 查询会话状态

路径参数：`id` = 会话 ID。

响应 `data`：

| 字段 | 说明 |
|------|------|
| `running` | 是否有活跃 run（AI 正在执行） |
| `runId` / `compacting` | 当前 run ID（无运行时空字符串）/ 是否正在压缩 |
| `lastRunId` / `lastRunStatus` / `lastRunError` | 当前或最近一轮 ID、状态及错误。HTTP 提交的最近一轮可在重启后查询。 |
| `waitingForAnswer` | 当前任务有待答问题时为 `true` |
| `queuedMessages` | 排队等待注入的用户消息数 |
| `modelId` / `model` / `modelProvider` | 模型配置 ID、供应商模型名和供应商名称。运行中显示本轮启动时的选择，空闲时显示默认选择。无对应配置时 `modelId` 为空字符串 |
| `id` / `title` / `workspace` / `extraRoots` / `createdAt` / `updatedAt` / `messageCount` / `contextTokens` | 会话元信息 |

会话不存在返回 404。

### `GET /api/v1/sessions/{id}/result` — 查询任务结果

并发调用建议带 `?runId=...`。每个会话只保留当前或最近一轮，ID 不符返回 409。开始下一轮前，业务方应保存需要长期查询的结果。没有任务记录的旧会话仍可不带 ID 读取历史最近答复，此时 `done` 只表示空闲。

| 字段 | 说明 |
|------|------|
| `status` | `running` / `compacting` / `done` / `error` / `cancelled` / `interrupted` |
| `sessionId` / `runId` / `error` | 会话 ID、当前或最近一轮 ID 和错误说明 |
| `result` | 本轮已生成的最终答复，无答复时为空，不会取上一轮填充。保存失败时仍需检查 `status`。 |
| `waitingForAnswer` | 等待 `ask` 时为 `true`，此时状态仍为 `running` |
| `updatedAt` | 开始或结束时间，毫秒时间戳 |
| `input` / `attachments` | 仅在 `interrupted` 时提供首条任务输入和附件。确认外部操作是否已生效后再决定是否发新任务。 |

### `GET /api/v1/sessions/{id}/messages` — 获取完整消息快照

返回 `data.{id,title,workspace,createdAt,updatedAt,contextTokens,messages}`。有后端模型历史时优先返回该历史，避免 API 执行后仍读到旧 UI 快照。`messages[]` 包含 `role`、`content`、`done`；assistant 工具调用为 `toolCalls: [{id,name,arguments}]`（arguments 是 JSON 字符串），tool 结果带 `toolCallId`，有记录时还包含 `purpose`、`status` 和 `durationMs`。不含系统提示词或供应商思考签名。重启后工具输出使用落盘占位内容，图片不恢复；模型历史缺失或无法读取时回退到可用的 UI 快照（可能带界面展示字段）；完整可读的空历史仍优先于旧快照。这不是实时 token 流，只返回已保存的检查点；只要回答用 `/result`。没有消息时 `messages` 为 `[]`。

### `GET /api/v1/sessions/{id}/todos` — 查询会话计划

响应 `data.todos`：`[{ "title": "步骤一", "status": "in_progress" }]`，`status` 取值 `pending` / `in_progress` / `done`。

计划为当前进程内状态，重启后未恢复运行时可能为空；会话不存在返回 404。

### 会话任务遇到 `ask` 时怎么处理

1. 发送消息后保存 `runId`，轮询 `GET /api/v1/sessions/{id}/result?runId=...`。当 `waitingForAnswer: true` 时，`status` 仍是 `running`，不是任务卡死。
2. `GET /api/v1/sessions/{id}/questions`，选出同一个 `runId` 的问题，展示给用户。
3. `POST /api/v1/sessions/{id}/answers` 提交该批问题的 `askId` 和每题答案，再继续查询原 `runId`。不要用普通消息代替回答，也不要重发任务。

无头模式默认每批等待 300 秒，仍受本轮总时限约束。无人值守且遇到提问应直接失败时，在发送消息时传 `"askTimeoutSeconds": 0`；本轮会以 `E_ASK_TIMEOUT` 结束。`POST /api/v1/tasks` 创建的 LLM 定时任务不提供 `ask`、`subagent` 或 `scheduled_task`；普通会话不受这项限制。

### `GET /api/v1/sessions/{id}/questions` — 查询待回答的问题

响应 `data.questions` 为 `[{askId, runId, deadlineAt?, request: {questions: [{id, question, options: [{id,label,description,recommended}]}]}}]`。`deadlineAt` 是截止时间的毫秒时间戳。没有等待中的问题时返回空数组。Agent 使用 ask 工具等待用户时，插件应展示这些问题并提交答案；单纯追加消息不会解除等待。

### `POST /api/v1/sessions/{id}/answers` — 回答问题

```json
{"askId":"...","answers":[{"questionId":"q1","selectedOptionIds":["o1"],"customText":"补充说明"}]}
```

`askId` 从当前会话的待答列表获取。可选的 `sessionId` 必须与路径一致。每个问题必须答一次。可提交选项 ID、`customText`、`images`（图片 data URL，整批最多 8 张），可以组合。`imageNames` 可省略，提供时与图片一一对应。响应 `data.submitted=true`。不存在、已关闭或不属于该会话的问题返回 404。答案非法返回 400，可修正后重试。重复提交不会再次投递，返回 400 或 404。

### `POST /api/v1/sessions/{id}/messages` — 给会话发送消息

请求体：

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `message` | string | 是* | 消息文本，运行中默认排队追加 |
| `timeoutSeconds` | int | 否 | 本轮执行总时限 1–86400 秒，包括工具和等待时间。无头默认 3600 秒，超时取消执行并报告 `E_RUN_TIMEOUT`。 |
| `askTimeoutSeconds` | int | 否 | 每批 `ask` 的等待秒数 0–86400。无头默认 300，0 表示主代理若真正发起会话 Ask，则立即结束本轮并报告 `E_ASK_TIMEOUT`。 |
| `attachments` | array | 否 | 空闲和运行中均接收；每项 `{name,id?,type?,size?,kind?,dataUrl?,imageRef?,text?,filePath?,truncated?,error?}`，kind 为 image/text/file，图片使用 data URL |
| `modelId` | string | 否 | 本轮主代理的模型配置 ID，省略时使用最近使用模型 |
| `reasoningEffort` | string | 否 | 本轮思考等级，可选 auto、off、low、medium、high、xhigh、max。省略时沿用模型配置，运行中追加消息不能改变档位。 |
| `subagentModelId` | string | 否 | 本轮子代理的模型配置 ID，使用该条目配置的思考强度。省略时跟随本轮主代理 |

*带 `attachments` 时 `message` 可为空；否则必填。

从 `GET /models` 的 `data.models` 里取 `modelId`，可在业务端长期保存。会话空闲时，在每轮新任务的 JSON 中指定主代理或子代理模型。两项可独立传入，无需额外的模型请求头，也不会修改全局选择。

下面的示例为主代理和子代理分别指定模型。请将示例 ID 换成自己的 `modelId`。

```bash
curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"message":"请让子代理复查方案","modelId":"m_11d0be98fc634201","subagentModelId":"m_15bbef03ae12ff02"}' \
  "$BASE/sessions/$SID/messages"
```

**业务提交与重试**

- 新任务带 `Idempotency-Key` 请求头（最多 128 字节）。每个会话持久保存最近 64 个键，同键同请求返回原 `runId`，同键不同请求返回 409。重试时保留原请求中的模型 ID。并发提交时若会话正在变更，稍后用原键重试。新键遇到运行中任务返回 409，不会追加。已淘汰的键或已删除会话不提供防重保证。
- 追加到指定任务用 `POST /sessions/{id}/messages?runId=...`，目标已结束或变更返回 409。追加不能带幂等键、模型或超时参数。追加消息没有新任务的持久防重保证，避免盲目重发。
- `timeoutSeconds` 和 `askTimeoutSeconds` 仅在新任务开始时设置。桌面模式省略时不额外限时。到期后由工具响应取消，清理和落盘可能需要额外时间。

不传幂等键和 `runId` 时沿用交互模式：

- 会话空闲 → 直接开始新回合（首次发送与继续是同一条持久化历史路径），返回 `{"runId":"...","queued":false}`
- 会话运行中 → 排队追加到当前 run，下一步边界注入模型上下文，返回 `{"runId":"...","queued":true}`

运行已进入收尾时拒绝追加并返回 409，客户端可等待会话空闲后重试。取消或失败时尚未处理的已接受消息仍保留在历史中；历史或会话索引写入失败会以 `status:"error"` 和错误说明报告，已有回答仍可读取。

新回合的工作区与附加根目录取自该会话，不随用户当前打开的工作区变化。此请求只接受上表字段，不能传入 `workspace`、`extraRoots`、`system`、`customPrompt` 或工具开关。运行中可同时追加文本与附件，在下一步边界注入；压缩中不能启动新回合。会话必须先创建，不存在返回 404。

主代理配置不完整、消息为空或模型 ID 为空、类型错误时返回 400。指定的模型不存在时返回 404，不会回退到默认模型。运行中指定模型或追加消息失败（如队列满）时返回 409。

### `POST /api/v1/sessions/{id}/cancel` — 终止会话当前运行

推荐 `?runId=...`，只取消对应任务，已结束或 ID 不符返回 409。省略时取消当前整轮或手动压缩。HTTP 取消整轮时也会停掉本轮子代理，不采用桌面 ESC 先停主代理的交互。响应 `data.wasRunning` 表示是否发出取消，取消聊天时还返回 `runId`，取消压缩另带 `compacting=true`。取消是异步的，继续轮询至空闲；空闲时幂等 no-op，不存在返回 404。

### `POST /api/v1/sessions/{id}/compact` — 压缩会话历史

请求体（可选）：

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `instruction` | string | 否 | 压缩时给 LLM 的总结要求 |

成功返回 `{"tier":"summary","summary":"…","tokensBefore":12000,"tokensAfter":2500}`。应用已开始退出时返回 503。

**同步接口**：等待 LLM 完成历史总结才返回，断开 HTTP 连接会取消。使用会话本进程冻结的模型配置，没有记录时用最近使用模型；原样保留思考档位。不存在返回 404，运行 / 压缩中返回 409，条件不满足返回 400。可能超过插件 HTTP 代理的 120 秒上限，调用方应处理超时。

### `POST /api/v1/sessions/{id}/release` — 释放会话内存

空请求体或 `{}`，成功返回 `data.released=true`。运行或压缩中返回 409，未知会话返回 404。清除内存中的历史、工具及提示词快照、计划与模型缓存。保留磁盘历史、最近一轮 API 结果和幂等键。下次发消息重新建立快照。无头服务每分钟回收空闲超过 30 分钟或超出最近 128 个空闲名额的会话。

### `DELETE /api/v1/sessions/{id}` — 删除会话

成功返回 `data.deleted=true`。删除持久化历史、快照、运行记录和幂等键。会话运行或压缩中返回 409；对不存在的会话重复调用幂等成功。

---

## 单次 AI 调用

### `POST /api/v1/ai/complete` — 生成文本

请求 `{ "prompt": "待处理文本", "system": "可选系统指令", "modelId": "m_11d0be98fc634201" }`。`prompt` 必填且不能全为空白，prompt / system 各限 64 KiB。`modelId` 可选，省略时使用最近使用模型，找不到指定模型时返回 404。 显式传空、`null` 或数字 ID 返回 400。不接受逐请求的 `maxTokens`、`temperature`、历史消息、工具声明等字段。

复用 Ally 已配置模型的三协议适配、密钥池、代理、自定义请求头和思考档位；不创建会话、不注入工作区提示词、不运行工具、不改全局模型选择。同步等待完成，最长 120 秒，客户端断连或 Ally 退出会取消该请求，互不影响其它调用。

响应 `data`：`{ "reply": "生成文本", "promptTokens": 12, "completionTokens": 3, "totalTokens": 15 }`。用量来自供应商回报，未回报时为 0；`totalTokens` 为输入和输出之和。配置不完整返回 400，模型请求失败返回 502，超时返回 504。该接口不是 OpenAI 兼容转发端点；需要 Agent / 多轮历史时使用会话接口。

## 模型

### `DELETE /api/v1/models/{modelId}` — 删除模型

使用 `GET /models` 返回的 `modelId` 删除模型。删除最近使用模型时清理该选择，正在运行的请求继续使用已取得的配置。
响应 `data.deleted` 为被删除的 ID。找不到该模型时返回 404。

### `GET /api/v1/models` — 查询模型列表与最近使用模型

响应 `data`：

| 字段 | 说明 |
|------|------|
| `active` | 本地 HTTP API 默认使用的模型配置，字段与 `models[]` 相同。未选定时 `active.modelId` 为空字符串 |
| `models[]` | 每个条目的 `modelId` 是 Ally 分配的稳定 ID，`model` 是发给供应商的模型名称 |
| `count` | 模型配置数，即 `models.length`。 |
| 条目公开字段 | `modelId`、`authType`、`oauthAccountId`、`displayName`、`providerName`、`apiFormat`、`baseUrl`、`model`、`maxTokens`、`contextWindow`、`reasoningEffort`、`tokenField`、`customBodyNames`，以及下列凭据摘要。 |
| `models[].hasApiKey` / `apiKeyCount` | 密钥配置状态（**响应永不回传密钥明文**） |
| `models[].customHeaderNames` / `customBodyNames` | 自定义请求头和请求体字段名（**只回传键名，永不回传值**，值可能携带网关凭据） |

模型配置的 `modelId` 在服务重启、增删其他模型、排序、编辑或改名后保持不变。删除该配置后再创建同名模型会分配新 ID，旧 ID 返回 404。旧配置自动获得 ID。请原样保存并传回 ID，不要根据模型名称或列表位置推算。旧版数字下标参数已移除，传入会返回 400。

### `POST /api/v1/models` — 新建或更新模型配置

请求体：

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `modelId` | string | 否 | 顶层提供时更新指定条目，找不到返回 404。省略则新增，由 Ally 分配 ID |
| `model` | object | 是 | 模型配置，字段见下 |

`model` 对象中的可写字段如下。更新只覆盖传入字段；例如只调上下文窗口，发送 `{"modelId":"m_11d0be98fc634201","model":{"contextWindow":512000}}`。

| 字段 | 类型 | 含义 / 默认 |
|---|---|---|
| `model` | string | 上游模型名称，新建必填。它不是 Ally 的 `modelId`。 |
| `displayName` | string | Ally 中显示的名称，不改上游模型名。 |
| `providerName` | string | 供应商标签。 |
| `apiFormat` | string | `openai_chat`（缺省）、`openai_responses`、`anthropic_messages`。也接受 `chat`、`responses`、`anthropic` 等兼容别名；未识别值归一为 `openai_chat`。 |
| `baseUrl` | string | 上游 API 根地址。留空时分别使用 `https://api.deepseek.com`、`https://api.openai.com/v1`、`https://api.anthropic.com`，以协议为准；配置读取仍可能为空。接本地模型或网关建议显式传入。 |
| `apiKey` | string | 单密钥。提交此字段会替换原密钥池。 |
| `apiKeys` | string[] | 有序密钥池，优先用首项；两字段都传时以此为准。空数组或 `null` 清空密钥池。 |
| `maxTokens` | int | **输出**上限，不是上下文窗口。未配置或不为正时，模型请求的回退值为 131072；发送字段由协议、自动适配及高级设置 `tokenField` 决定。建议填上游实际支持的值。 |
| `contextWindow` | int | **上下文总窗口**（Token），影响 Ally 的上下文用量判断和比例压缩阈值，不会改变供应商模型的原生窗口。填模型实际支持的值；留为 0 不声明窗口（ChatGPT OAuth 运行时回退到 512000）。 |
| `reasoningEffort` | string | `auto`、`off`、`low`、`medium`、`high`、`xhigh`、`max`。空值或未识别值归一为 `auto`，不主动指定档位；`off` 表示关闭思考，能否生效取决于上游协议及模型。 |
| `tokenField` | string | 高级设置，空或 auto 自动选择；Chat 可用 max_tokens、max_completion_tokens、omit；Responses 可用 omit；Messages 必须发送 max_tokens。旧 tokenParam 被忽略。 |
| `customBody` | object | 高级请求体顶层覆盖（提交整个对象，不做深度合并），支持任意 JSON 值；对象内的 null 删除对应上游请求字段；空对象或 null 清空配置。最多 32 项、64 KiB，不允许覆盖消息、工具、模型 ID、流式开关或输出上限等核心字段。GET 仅返回字段名 customBodyNames。 |
| `customHeaders` | object | 字符串到字符串的映射，最多 32 项。提交整个映射，不按单个 header 合并；`{}` 清空。可覆盖 Authorization / User-Agent；Host / Content-Length 等由 HTTP 传输层管理，不会采用。 |
| `authType` | string | 普通供应商省略或留空；`chatgpt_oauth` 引用 Ally 中已授权的 ChatGPT 账号。 |
| `oauthAccountId` | string | `chatgpt_oauth` 调用所需的已授权账号 ID，不是 OAuth Token。授权流程不由此 API 发起。 |

桌面主动选择内置 models.dev V2 预设时自动填充协议、地址和 Token 上限；自定义模型及 HTTP API 的模型配置由调用者填写，不会按模型名称擅自覆盖已保存的数值。默认协议适配仍会在发请求时执行。详细规则见[模型协议字段](model-protocol-fields.md#configuration)。ChatGPT OAuth 采用订阅协议，不启用这些手动覆盖。

包括窗口、输出上限和思考设置的典型配置：

```json
{
  "model": {
    "displayName": "本地工作模型",
    "providerName": "本地模型",
    "apiFormat": "openai_chat",
    "baseUrl": "http://127.0.0.1:1234/v1",
    "model": "<上游模型名>",
    "contextWindow": 512000,
    "maxTokens": 131072,
    "reasoningEffort": "auto"
  }
}
```

返回 `data.modelId`。顶层 `modelId` 是唯一更新标识，缺省为新增；空字符串、`null` 和数字 ID 返回 400。内层 `modelId` 和只读字段 `hasApiKey`、`apiKeyCount`、`customHeaderNames`、`customBodyNames` 会忽略，方便用列表项回填。省略密钥、自定义头或自定义请求体就保留原值。旧客户端提交的 `reasoningTag`、`tokenParam` 和 `visionCapable` 会被忽略。字段区分大小写，其他未知字段返回 400。重复配置身份（供应商、模型名、规范化地址及 OAuth 账号）返回 409。

### `POST /api/v1/models/activate` — 设置最近使用模型

请求体 `{"modelId":"m_11d0be98fc634201"}`。响应 `data.activated` 返回选中的 ID，模型不存在时返回 404。

激活会修改全局最近使用模型。后续没有指定 `modelId` 的 HTTP 请求将使用它。桌面切换模型或发送时也会更新这一选择，已打开的 Tab 各自保留原有模型。并发调用时建议直接在任务中指定 `modelId`。

---

## MCP

### `GET /api/v1/mcp` — 查询 MCP 列表与配置

响应 `data`：

| 字段 | 说明 |
|------|------|
| `servers[]` | 各服务器状态：`name`、`status`（connected/connecting/failed/disabled）、`transport`、`toolCount`、`enabledToolCount`、`error`、`tools[]`（每项 `{name, description, disabled}`，`description` 截断到 200 字符，`disabled` 表示该工具在注入黑名单中） |
| `config` | MCP 配置原文（字符串），修改后可直接通过 `PUT /mcp/config` 传回 |

### `PUT /api/v1/mcp/config` — 更新并应用 MCP 配置

请求体：

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `config` | string | 是 | MCP 配置完整原文（JSON 字符串，顶层结构 `{"mcpServers": {...}}`） |

保存后自动执行增量 reconcile：只重连新增/删除/变更的服务器，未动的保持连接。`GET /mcp` 返回的只读 `servers` 可以原样回传，保存时忽略。响应 `data`：`{ "applied": true }`；JSON 非法返回 400，保存或应用失败返回 500。

---

### `PUT /api/v1/mcp/servers/{name}`、`DELETE /api/v1/mcp/servers/{name}` — 新增、替换或删除单个 MCP 服务器

- `PUT` 请求体示例：`{"config":{"command":"python","args":["my_mcp.py"],"enabled":true}}`。`config` 是单个服务器的完整配置对象，字段和 `mcp.json` 中的服务器条目相同；已有同名条目时替换该条目，不做字段合并。
- `DELETE` 无请求体；服务器已经不存在时也返回成功。服务器名区分大小写，包含特殊字符时按 URL 路径段编码。
- 两个接口只更改同名条目，保留其他服务器和顶层字段，并增量应用配置。成功返回 `{"name":"my-tool","applied":true}`；连接仍在后台建立，请通过 `GET /api/v1/mcp` 确认 `connected` 和工具清单。请求格式错误返回 400；保存或应用失败返回 500，应用失败时配置可能已保存，可重试。
- 旧的 `PUT /api/v1/mcp/config` 保持兼容，仍会整份覆盖。多个客户端分别管理不同服务器时，请统一使用新接口，避免拿陈旧副本覆盖新修改。

#### MCP 单个服务器的配置字段

`PUT /mcp/servers/{name}` 的 `config` 是下表对象；`PUT /mcp/config` 的 `config` 则是包含 `mcpServers` 映射的**完整 JSON 字符串**。两种接口最终使用同一份服务器选项。

| 字段 | 类型 | 含义 / 默认 |
|---|---|---|
| `transport` | string | `stdio`、`streamable-http`、`sse`；`http` / `rest` 是 `streamable-http` 的别名。缺省先按 `command` 推断 stdio，否则按 `url` 推断 streamable-http。 |
| `command` | string | stdio 必填，服务端可执行文件；与 `args` 分开，不是整段 shell 命令。 |
| `args` | string[] | stdio 进程参数列表。 |
| `env` | object | stdio 进程额外的环境键值，可放该进程需要的凭据；无需给宿主预设环境变量。 |
| `cwd` | string | stdio 工作目录。绝对路径原样使用，不展开 `~`；相对路径按 Ally 的默认工作区解析。留空取默认工作区，未指定默认工作区时使用实例专用的临时目录，不跟随某轮会话的 `workspace`。 |
| `url` | string | streamable-http / SSE 地址，网络传输必填。 |
| `headers` | object | 网络传输的 HTTP 请求头，字符串键值。 |
| `enabled` | boolean | 缺省为 `true`；`false` 不启用该服务器。 |
| `disabledTools` | string[] | 此服务器额外禁用的工具，使用对端**原始工具名**，不加 `mcp__` 或 `server.`。新发现的工具默认启用；这不是白名单。与全局内置工具同名的配置字段作用不同。 |
| `startupTimeoutSec` | number | 启动、握手及列工具阶段的超时设置，单位秒，默认 30。 |
| `toolTimeoutSec` | number | 单次工具调用超时，单位秒，默认 300。两个超时字段均支持小数，非正值采用默认值，最高 43200 秒。 |

已注册的网络 MCP 示例：

```json
{
  "config": {
    "transport": "streamable-http",
    "url": "https://mcp.example.com/mcp",
    "headers": {"Authorization": "Bearer <MCP 服务自己的 Token>"},
    "enabled": true,
    "disabledTools": ["internal_diagnostics"],
    "startupTimeoutSec": 20,
    "toolTimeoutSec": 45
  }
}
```

`GET /mcp` 的 `data.config` 是**未脱敏**的配置原文，可能含 headers / env 凭据，不应写入日志或直接透传给前端。若只隐藏目录，不要关闭服务器；使用 `disabledContext` 的 `mcp_catalog`。若要禁止模型通过 MCP 执行，可禁用内置 `ToolExec` 或关闭对应 MCP 服务器。

## Skill

### `GET /api/v1/skills` — 查询 skill 列表

响应包含 `data.count` 和 `data.skills[]`：`{ name, description, source, type, whenToUse, enabled }`，`source` 取值 `project` / `user` / `builtin`。

### `GET /api/v1/settings/skill-scan`、`PUT /api/v1/settings/skill-scan` — 技能扫描配置

GET 返回 `disabledRules` 与 `extraDirs` 两个数组。PUT 替换完整扫描配置，两个数组必须显式提供；空数组分别恢复全部默认规则和清空额外目录，未知规则、相对路径、null 或未知字段返回 400。

```json
{"disabledRules":["claude","codex"],"extraDirs":["/opt/shared/skills","/home/user/custom-skills"]}
```

默认规则 `agents`、`claude`、`codex` 分别对应工作区和用户主目录下的 `.agents/skills`、`.claude/skills`、`.codex/skills`，旧配置默认全部启用。额外路径为本机绝对路径，每个目录包含 `<skill>/SKILL.md`，按数组顺序扫描；不可访问目录不阻断其他来源。扫描规则不影响内置技能。优先级：项目 > 用户 > 额外 > 内置，同一级默认规则按 agents、claude、codex 顺序。列表接口中额外目录的 `source` 为 `extra`。关闭规则或移除目录不删除文件，不开启任何额外工作区写权限。保存后技能列表立即更新，新会话使用新规则，已冻结的会话保持原技能快照。

### `GET /api/v1/skills/{name}` — 读取 skill 内容

路径参数：`name`（大小写不敏感）。返回 `data.{name,description,source,content}`，其中 `content` 为 SKILL.md 正文。不存在返回 404。

### `POST /api/v1/skills/{name}/enable`、`POST /api/v1/skills/{name}/disable` — 启停 skill

无请求参数。可启停项目、用户及内置 skill，影响后续技能注入；已冻结的会话前缀不会在中途改写。响应 `data`：`{ "name": "...", "enabled": true/false }`。

---

## 工具 / 子代理 / 工作区

### `GET /api/v1/tools` — 查询工具清单

返回 `data.count` 和 `data.tools[]`，每项包含 `{name,description,source,server?,enabled,protected,availabilityReason?}`。`protected` 保留作兼容字段，目前为 false，`availabilityReason` 说明不可用原因，`source` 为 `built-in` 或 `mcp`（MCP 条目带 `server` 名，`name` 保留原有 `mcp__...` 清单标识，模型调用使用目录里的 `server_id.tool_name`）；`enabled=false` 表示当前配置下未启用该工具，已禁用的内置工具，以及启用的 MCP 服务器中被单独禁用的已发现工具，在清单中仍可见；禁用整台 MCP 服务器则不列出其工具。关闭 `ToolExec` 后，MCP 工具在此清单中显示 `enabled:false`，不会改动服务器自身的开关；查找 MCP 工具依赖执行 MCP 工具。网络请求与抓取网页共享禁用项，读取到的规范 ID 为 `fetch`。

### `GET /api/v1/subagents` — 查询子代理运行状态

返回 `data.count` 和 `data.subagents[]`。每项包含 `id`、`description`、`profile`、`status`、`steps`、`startTime` 和 `durationMs`。可选字段包括 `sessionId`、`role`、`model`、`providerName`、`reasoningEffort`、`independentModel`、`stopReason`、`summary`、`error`、`totalTokens` 和 `toolCalls`。可通过 `sessionId` 在客户端筛选。此接口返回当前 Ally 进程保留的运行状态（全局最多 50 个结束记录），重启后不能用它查询历史子代理。展示淘汰不影响未确认报告在当前实例同会话内的补投。此接口只读；当前没有单独取消或控制子代理的 HTTP 接口。

聊天子代理的 `status` 包括 `queued`、`running`、`waiting`、`completed`、`failed`、`cancelled` 和 `timed_out`。结合 `stopReason` 判断是否达到步数上限。`task` 给出任务。失败或取消时仍可包含部分成果。`progress`、`latestTool` 和 `blocker` 分别记录进展、最近的工具和卡点。`latestToolName` 与 `latestToolPurpose` 将最近一次实际工具调用和用途分开。`steps` / `maxSteps` 表示已用和可用步数，`contextTokens` / `contextWindow` 表示当前上下文用量和已知窗口上限，`durationMs` 是耗时。模型窗口未知时不显示上限。`inputTokens`、`outputTokens`、`totalTokens` 是整次运行的累计用量；`cacheHitTokens`、`cacheMissTokens` 是供应商报告的缓存用量。

`exchange` 提供最近 16 条主子通信。每条有 `seq`、`kind`、`text` 和 `received`。派活消息使用顶层 `task`。接收方模型返回有效响应后，`received` 才变为 true。

旧客户端不应依赖已移除的 `name`、`filesRead`、`filesEdited`、`blackboardSent`、
`blackboardReceived` 和 `blackboardEvents` 字段。展示任务时优先使用 `role` 或 `task`。
实时转交通知的迁移及事件截断后的恢复方式见[事件协议与断线恢复](headless.md#事件协议与断线恢复)。

### `GET /api/v1/workspace` — 查询工作区配置

响应 `data`：`{ "workspace": "F:/work/demo", "extraRoots": [...] }`，表示实例默认工作区和实例配置的附加根，不是当前某个会话的工作区。无头 `--workspace` 只覆盖进程默认工作区，不写回。会话实际值用 `GET /sessions/{id}`。

---

## 后台服务 / 计划任务

### `POST /api/v1/services` — 启动后台服务

请求：`{ "name":"dev", "description":"项目开发服务", "command":"npm run dev", "workspace":"/srv/project" }`。服务固定在工作区根目录启动；需要子目录就把 `cd 子目录 && 命令` 写进 `command`。
`description`、`command` 必填，`workspace` 缺省使用当前运行工作区；复用原有命令检查和路径边界。
服务属于应用运行时，HTTP 请求结束或客户端断开不会结束它。启动、查询详情、重启和停止均直接返回 `ServiceInfo`。

| `ServiceInfo` 字段 | 含义 |
|---|---|
| `id`、`workspace`、`command`、`cwd`、`pid` | 服务 ID、所属工作区、启动命令、启动目录、进程号 |
| `name`、`description` | 可选名称和描述 |
| `status`、`startedAt` | 状态和启动时间。常见状态有 `running`、`stopped` 和 `exited` |
| `stoppedAt`、`exitCode`、`error` | 结束时间、退出码和错误。零值可能省略，判断是否结束请看 `status` |
| `outputTail`、`outputBytes`、`outputTruncated` | 可选输出尾部、字节数和截断标记 |

### `GET /api/v1/services/{id}` — 查询单个后台服务

响应为现有 `ServiceInfo`；不存在返回 404。

### `POST /api/v1/services/{id}/restart` — 重启后台服务

请求体可省略，或传 `{ "workspace":"/srv/project" }`。缺省沿用原服务工作区。
复用既有停止、进程树回收和启动流程，返回新服务的信息（包括新的 ID）；不存在返回 404。

### `GET /api/v1/services` — 查询后台服务

返回 `data.services[]`，每项为 `ServiceInfo`。没有服务时为空数组。

### `GET /api/v1/services/{id}/output` — 获取服务输出

响应为 `{id,output,bytes,truncated}`。输出缓冲有大小上限，`truncated=true` 表示只保留了部分输出。不存在返回 404。

### `POST /api/v1/services/{id}/stop` — 停止后台服务

请求体可省略。立即强制终止服务所属的进程，不等待优雅退出。Windows 的 Job 句柄仍打开时会等待退出确认；Unix 发送 `SIGKILL` 后不额外等待。停止失败会返回错误。请求体不接受参数，旧 `graceSeconds` 已移除。不存在返回 404。

### `POST /api/v1/tasks` — 创建计划任务

请求：`{ "name":"daily", "instruction":"检查项目", "schedule":"24h", "workspace":"/srv/project", "modelId":"m_11d0be98fc634201" }`。
`name`、`schedule` 必填；`instruction` 和 `command` 必须且只能提供一个。
命令任务示例：`{ "name":"build", "command":"go test ./...", "schedule":"24h" }`。
调度表达式沿用内置工具：时长、一次性 RFC3339 时间或 cron（支持范围由现有解析器决定）。
工作区缺省沿用当前运行工作区，模型缺省使用最近使用模型。LLM 任务需要已配置的模型及凭据。新任务保存创建时的 `modelId`，执行时使用该配置的最新参数。删除该配置后任务会失败，即使重建同名模型也不会切换过去。
创建和查询详情直接返回任务对象。`schedule` 在请求中为字符串，响应中为对象，例如 `{"type":"interval","every":"24h"}`。一次性任务返回 `type=once` 和 `at`，cron 任务返回 `type=cron` 和 `cron`。

任务对象含 `id`、`name`、`workspace`、`schedule`、`instruction` 或 `command`、`maxSteps`、`timeoutSeconds`、`createdAt`、`updatedAt`、`running`、`runCount`、`consecutiveFailures`、`lastStatus`。按实际状态还会返回 `nextRunAt`、`lastRunAt`、`lastSummary`、`lastError`，模型任务还可带 `modelId` 和创建时的 `model` 身份对象。`maxSteps` 和 `timeoutSeconds` 是服务端设置的执行限制，创建接口不接受这两个字段。

### `GET /api/v1/tasks/{id}` — 查询单个计划任务

返回任务记录；不存在返回 404。调度器未初始化或退出中返回 503。

### `GET /api/v1/tasks` — 查询计划任务

返回 `data.{tasks,count}`，每项与详情结构一致。调度器未初始化时，计划任务接口统一返回 503。计划任务持久化在配置目录，重新启动 Ally 后继续运行。

### `DELETE /api/v1/tasks/{id}` — 删除计划任务

无请求参数。响应 `data`：`{ "deleted": true }`。任务不存在返回 404。

### ChatGPT OAuth 模型

模型管理中的 `chatgpt_oauth` 条目可参与 `modelId` 选择和 Agent 调用，使用 Ally 桌面端已经授权的账号。普通配置只包含账号注册引用，不包含 OAuth Token；本地 API 不提供登录、刷新或读取 Token 的端点，原有本地服务鉴权保持不变。OAuth 失败不会使用条目里的 API Key 或其他模型支付请求。账号登录、退出和刷新模型目录均在桌面设置完成，见 [ChatGPT Auth 对接实现](chatgpt-auth.md)。


## 上下文与统计

### `GET /api/v1/settings`、`PUT /api/v1/settings` — 实例运行设置

GET 查询，PUT 至少提供一个可编辑字段，只修改提供的字段，返回更新后的设置；`null`、未知字段和无效值返回 400。可以将 GET 结果原样传回 PUT：只读 `proxyHasCredentials` 会被忽略。代理 URL 含用户名或密码时，GET 不返回 `proxyUrl`，并将 `proxyHasCredentials` 设为 `true`；省略 `proxyUrl` 保留已有凭据，显式传入新 URL 则替换原值，空字符串清除。手动模式需要有效代理地址。

| 字段 | 含义 |
|------|------|
| `proxyMode`、`proxyUrl`、`proxyNoProxy` | 代理模式 `off` / `system` / `manual`、代理地址和例外地址。变更复用现有代理连接刷新及 MCP 重连流程。 |
| `userAgent` | 出站请求的 User-Agent；空字符串使用默认值，不接受换行。 |
| `sendSessionIdHeader`、`sendXSessionIdHeader` | 是否发送 `Session-Id` / `X-Session-Id` 会话亲和请求头，均为布尔值，默认开启。 |
| `llmRetries` | 模型请求重试次数，0 表示不重试，默认 6 次，范围 0–10。 |
| `toolConcurrency` | 单个模型响应内工具批次及批量读取的并发上限，范围 1–128，默认 4；不限制整个实例的并发会话数。文件读取仍有独立的实例级 IO 限流。 |
| `subagentConcurrency` | 全实例委派模型执行槽数量，范围 1–1000，默认 4；聊天子代理、专用委派模型任务和模型定时任务共用。待处理任务数量不限，超出可用槽时排队；修改即时生效，缩小时不取消已启动任务。 |
| `autoValidationPython`、`autoValidationGo`、`autoValidationJavaScript`、`autoValidationTypeScript`、`autoValidationVue`、`autoValidationJava`、`autoValidationJson`、`autoValidationYaml`、`autoValidationXml` | 各语言文件写入后的自动校验开关，布尔值。 |
| `workspaceSessionLimit` | 每个工作区保留的最近会话数，非负整数、默认 200、0 表示不限。正常退出后下次运行空闲时自动清理旧会话，保留打开的会话和带草稿的记录。 |
| `autoUpdate` | 桌面端自动下载更新的偏好，布尔值。无头模式不运行桌面更新检查或自动安装流程。 |

设置保存在实例配置中；已启动的模型调用或任务沿用它启动时取得的配置。上下文加载、全局提示词和自动压缩仍通过下面的 `/context/settings` 管理。

### `GET /api/v1/context/settings` — 查询自动加载选择

返回 `options[]`（`id`、`label`、`description`、`enabled`）、`disabledContext`、`disabledTools`、`subagentDisabledTools`、`customPrompt`，以及下表中的自动压缩设置。
不返回模型密钥、SSH 凭据或完整系统提示词。

### `PUT /api/v1/context/settings` — 修改上下文设置

请求接受下列 **9 个可写字段**。成功返回与 GET 同结构的设置。

| 字段 | 类型 / 可选值 | 含义 / 默认 |
|---|---|---|
| `disabledContext` | string[] | 不自动加载的来源 ID，见下表；默认 `[]`。 |
| `disabledTools` | string[] | 禁用的内置工具；从 `GET /tools` 取 `source:"built-in"` 的规范名，默认 `[]`。包含文件、命令与 `ToolSearch` / `ToolExec`。不接受 MCP 工具名。 |
| `subagentDisabledTools` | string[] | 子代理额外禁用的内置工具，默认 `[]`。不能重新启用全局禁用或固定不可用的工具；固定不可用项不会存入列表。 |
| `customPrompt` | string | 实例级自定义指令；默认空。只有 `custom_prompt` 来源启用时才注入，不是工具权限。 |
| `autoCompactMethod` | `recent` / `summary` | 达到阈值时优先本地快速压缩或使用模型总结；默认 `recent`。快速压缩不够时回退总结；上游溢出恢复使用总结。 |
| `compactThresholdMode` | `ratio` / `tokens` | 按模型上下文窗口比例或固定 Token 数触发，默认 `ratio`。 |
| `compactThreshold` | number，0.2–0.95 | 仅 `ratio` 模式生效，默认 0.60。填写 0.60 表示 60%，不是 60。 |
| `compactThresholdTokens` | int，1–10000000 | 仅 `tokens` 模式生效，默认 300000。 |
| `compactTimeoutSeconds` | int，30–3600 | 模型总结压缩超时，默认 180 秒。 |

```json
{
  "disabledContext": ["memory_index"],
  "disabledTools": ["ask", "subagent"],
  "subagentDisabledTools": ["command"],
  "customPrompt": "用中文简要汇报实际改动与验证结果。",
  "autoCompactMethod": "recent",
  "compactThresholdMode": "ratio",
  "compactThreshold": 0.65,
  "compactThresholdTokens": 24000,
  "compactTimeoutSeconds": 180
}
```

PUT 至少提供一个可写字段。未提供的字段保留；三个数组是**整表替换**，`[]` 清空禁用项，`customPrompt: ""` 清空文字。可写字段的 `null`、未知字段和未知来源 / 工具名返回 400。GET 的 `options` 是只读元数据，回传时忽略。两种压缩阈值分别存储，切换模式不清除另一项。比例模式在模型窗口未知时按 1000000 Token 计算；固定阈值达到或超过已知的模型窗口时，触发阈值改为该窗口的 95%（至少 1 Token）。没有单独关闭自动压缩的 HTTP 开关。

#### `disabledContext` 支持的来源 ID

这些来源默认都未被禁用。GET 返回的 `options[].enabled` 是配置开关，不代表文件已存在或当前模型请求实际注入了该项。

| ID | 自动加载内容和前提 |
|---|---|
| `builtin_system_prompt` | 主会话内置规则和运行环境。关闭它不改变工具声明、权限或其他来源。 |
| `user_instructions` | 有工作区时读取用户级 `~/.agents/AGENTS.md`，兼容小写文件名。 |
| `project_instructions` | 工作区根指令，支持 `AGENTS.md`、`CLAUDE.md` 及小写文件名。 |
| `subdirectory_instructions` | 工作区下一级非隐藏子目录的指令。 |
| `custom_prompt` | 来自 `customPrompt` 的自定义指令；禁用注入不会清掉已存文字。 |
| `user_profile` | 数据目录 `USER.md` 中的跨项目偏好。 |
| `skills` | 已启用技能的索引；主会话需启用 `skill`，正文按需读取。 |
| `mcp_catalog` | 已发现的 MCP 工具目录；需启用 `ToolExec`。完整定义按需查询，关闭目录不会断开 MCP 或授权/禁用工具。 |
| `workspace_map` | 工作区根路径及子目录结构。 |
| `memory_index` | 记忆文件的路径和简述，不自动加载正文。 |
| `project_lessons` | `LESSONS.md` 近期条目的索引，正文按需读取。 |
| `code_graph` | `CODEGRAPH.md` 中的项目导航。 |

旧 `workspace_handoff` ID 仍可接收以兼容客户端，但不再执行自动历史注入；当前工作区的历史正文与 Explore 信息通过 `memory` 按需获取，传 `keywords` 数组搜索，传 `id` 和可选的 `offset` 分页读取。

**生效时机：** 三个禁用列表在会话首次构建请求时冻结，压缩重建仍沿用；释放会话内存才清掉该快照。修改 `customPrompt` 不会替换当前已构建的前缀，后续按新配置重建前缀时才读取新文字。自动压缩设置用于后续启动的任务，运行中沿用启动时配置。要立即验证更改，用新会话。

会话接口不接受逐请求的 `system`、`customPrompt`、`disabledTools` 或上下文来源覆盖。自动上下文整体有 256 KiB 字节预算，和模型的 Token 窗口是两回事；设置保存成功不代表任意工作区的合并上下文都能发送。超出时会报错、不会静默丢弃指令。HTTP 不提供专门读写自动加载源文件或导出完整系统提示词的接口；`GET /sessions/{id}/context` 查看用量构成。

### `GET /api/v1/sessions/{id}/context` — 查询会话上下文统计

返回 `data` 为会话下一次请求的上下文用量，而非累计账单；查询不会提前冻结配置。

| 字段 | 含义 |
|---|---|
| `total` / `estimated` | 权威总量 / 分项文本估算合计。无供应商测量值时两者相同；有测量值时 `total` 为 `measuredTokens + trailingTokens`，分项不一定与它相加相等。 |
| `measuredTokens` / `measuredMessages` / `trailingTokens` | 分别为供应商最近一次测得的输入加输出 Token、覆盖的会话消息数、测量后新增部分的估算；可省略。 |
| `systemPrompt` / `systemPromptParts` | 系统前缀估算及可选分类明细 `[{label,tokens}]`。 |
| `toolSchemas` / `toolSchemaParts` | 内置工具声明估算及可选明细 `[{label,tokens}]`。 |
| `mcpCatalog` / `mcpToolSchemas` | MCP 目录估算，后者为兼容保留的 0；按需查询的 Schema 计入 `toolResults`。 |
| `workspaceHandoff` | 工作区会话交接的估算，可能省略。 |
| `userMessages` / `assistantMsgs` / `toolResults` / `reasoning` | 用户消息、助手消息、工具结果和推理内容的估算。 |
| `toolUsage` | 可选的按工具拆分的用量统计。 |
`workspaceHandoff` 是已记录的工作区交接 Token 估算，计入 `estimated`。仅非 HTTP 对话首轮会捕获交接，在同一主工作区且预算足够时发送；由桌面发起的会话可能在此接口显示已记录的交接，但 HTTP 任务本身不加载它。成功压缩并保存改写后的历史、删除来源会话或因上下文溢出丢弃交接后，该字段省略。
不存在返回 404。

### `GET /api/v1/sessions/{id}/usage` — 查询会话和任务用量

返回 `sessionId`、`sessionUsage` 和 `context`。`sessionUsage` 是该会话已记录的模型用量汇总；`context` 与 `/context` 的当前上下文统计相同。可带 `?runId=<runId>`，额外返回 `runId` 和 `runUsage`，按发送消息时返回的运行 ID 统计该次任务。未知 runId 返回零用量，不表示任务一定存在。

用量包括 `inputTokens`、`outputTokens`、`totalTokens`、`cacheHitTokens`、`cacheMissTokens`、`cacheWriteTokens`、`requests`、`avgPerRequest` 和 `cacheHitRate`。包含归属于该会话或运行的主代理、子代理及模型总结压缩；手动压缩归入会话，不归入某次运行。缓存写入属于未命中的一部分，不应重复加到总量。供应商未提供输入、缓存命中或缓存写入用量时无法补出；未提供输出用量时可能使用估算，只有供应商报告了缓存计数时才依据输入与命中数推算缺失的未命中量；完全缺失缓存遥测的请求不参与命中率分母。

该接口复用统计页面的有界异步记录：只包含升级后带会话身份的记录，历史旧记录不可按会话追溯；最多保留最近 90 天且受记录数量上限约束，高负载时队列可能丢弃统计。启动时统计数据后台加载，刚启动时查询可能尚未完整。它适合用量观测，不作为计费账本或完整审计记录。

### `POST /api/v1/sessions/{id}/compact/fast` — 本地快速压缩

无需请求体，复用本地快速压缩，不调用模型；运行或压缩中返回 409，不存在返回 404。
成功返回 `tier="fast"`、`changed`、`tokensBefore`、`tokensAfter`、`keepRecent`、`toolSummaries`、`toolRecords`、`reasoningCount`、`toolArgumentsCount` 和 `assistantCount`。`changed=false` 表示本次未改写历史。

### `GET /api/v1/stats/tokens` — 查询 Token 统计

返回 Token 统计页面使用的数据，包含 `ok: true`、`summaryToday`、`summary7Days`、`summaryMonth`、`daily`（最近 30 天）、`monthDaily`、`workspaceWeek`、`workspaceMonth`、`modelWeek` 和 `modelMonth`。`summary7Days` 是含今天的最近 7 天；`workspaceWeek` 和 `modelWeek` 按本周（周一至今）统计。统计模块未初始化返回 503。

## 技能刷新与 MCP 重连

### `POST /api/v1/skills/refresh` — 强制刷新技能

绕过扫描 TTL，返回与 `GET /skills` 相同的技能与启用状态结构。
无头模式的技能读取、刷新和启停均以 `--workspace` 的运行工作区为准，不改写持久化工作区。

### `POST /api/v1/mcp/reconnect` — 手动重连 MCP

读取新配置失败时返回 500，并保留当前连接。重连流程完成后仍返回 `{ "reconnected":true }`；该字段不保证每个服务器握手成功，请用 `GET /api/v1/mcp` 检查各服务器状态。
普通 MCP 配置保存仍按增删改增量应用，工具黑名单勾选不重启未变化连接。

## SSH 节点与工作区授权

### `GET /api/v1/ssh/servers` — 查询节点

可选 `?workspace=/srv/project`。返回 `servers[]`、`workspace` 和稳定节点 ID 的 `allowed[]`。
节点返回 `id`、`alias`、`authType`、`hasPassword`、`hasKey`、`group`、`summary`；
`summary` 为地址、端口、用户名、用途、风险及状态。不返回密码、私钥内容或私钥路径。

### `POST /api/v1/ssh/servers` — 新建或更新节点

直接传节点字段：`id?`、`alias`、`host`、`port?`、`username`、`description`、`authType`、`password?`、`keyPath?`、`group?`、`riskLevel?`。
有 ID 时按稳定 ID 编辑；没有 ID 时创建新节点，同名节点不能隐式覆盖。新建需提供别名、地址、用户名和用途。完整新建请求与已有别名重复时返回 409，别名不区分大小写。
认证模式为 `agent` / `key` / `password`，新建时端口为 0 或省略表示默认 22。编辑时省略端口保留原值，显式传 0 重置为 22。配置字段名需使用规范大小写，如 `authType`；错误大小写返回 400。
编辑时未提供的凭据保留，空字符串显式清空；切换认证模式会清理旧模式凭据，私钥口令不会转作登录密码。
响应为脱敏节点；ID 不存在返回 404，并发编辑冲突返回 409，未知字段返回 400。
`GET` 列表里的 `summary`、`hasPassword`、`hasKey` 是只读字段，可以原样回传，保存时忽略；修改地址、端口等配置请用平铺字段。
审批状态、创建者及时间由服务端管理。请求里的 `status`、`createdBy`、`createdAtMs`、`updatedAtMs` 不能修改这些信息。

### `DELETE /api/v1/ssh/servers/{id}` — 删除节点

只接受稳定 ID，成功返回 `data.id`，不存在返回 404。

### `GET /api/v1/ssh/authorizations?workspace=...` — 查询工作区授权

工作区必须是绝对路径，返回 `{ "workspace":"...", "allowed":["ssh_..."] }`。

### `PUT /api/v1/ssh/authorizations?workspace=...` — 替换工作区授权

请求 `{ "allowed":["节点ID"] }`，授权管理只接受稳定 ID。可额外传 `expectedAllowed` 数组指定编辑前的授权集合，服务端保存时若集合已变化则返回 409 并保留当前授权。返回与 GET 相同的 `{workspace,allowed}`，可原样回传。请求体中的 `workspace` 为只读字段，以 URL 查询参数指定的工作区为准。
显式 `[]` 撤销全部；缺字段、`null`、未知节点或无效工作区返回 400，不会清空旧授权。
改别名不影响授权，删除节点清理其授权；复用桌面和远端工具使用的同一存储。

## 无头专用接口

无头模式提供下列接口，使用与业务 API 相同的 Bearer Token。桌面 Web 端仅复用其中的会话 SSE，桌面回环端口不提供这些接口。

| 方法和路径 | 请求及响应 |
|---|---|
| `GET /api/v1/events` | SSE。支持 `Last-Event-ID`，也可传 `since`（包含式序号）和 `instance`。普通事件的 `data:` 为 `{name,payload,seq,instance,ts}`；`stream:reset` 是例外，无事件 ID，数据为 `{instance,resyncRequired:true,reason}`。心跳是 SSE 注释，不是业务事件。 |
| `GET /api/v1/events/poll` | 同样可传 `since`、`instance`；直接返回 `{events,next,instance,resyncRequired}`，不包 `ok/data`。 |
| `POST /api/v1/shutdown` | 空请求体或 `{}`；`data.shuttingDown: true` 表示已开始关闭，宿主应再等进程退出。 |

`run:waiting_children`（正常回复后等待）、`run:done`、`run:error` 的 `payload.steps` 为本轮主代理累计有效模型步骤数，不等于 `modelRequests`，不包括失败重试、压缩或子代理工作。主代理步数只用于统计，不设硬上限；运行超时和取消机制不变。

详见[事件协议与断线恢复](headless.md#事件协议与断线恢复)及[退出与恢复](headless.md#退出与恢复)。生成图片的 `/generated-images/…` 资源地址不在 `/api/v1` 下，但也要携带 Bearer Token。

## 状态读取与接口边界

会话状态和结果读取会验证运行身份及历史版本，避免把上一轮状态与下一轮结果混用。
并发持续变化时可能返回 409，客户端应重新读取。快速压缩的历史记录按原角色展开，
`/messages` 读取已保存的检查点，实时过程使用事件流，最终答复按 `runId` 查询。

新增 API 不另建配置、任务或授权状态。桌面弹窗、托盘、剪贴板、OAuth 浏览器登录等界面专用功能
不转为服务器 API；无头专用的事件流与进程关闭接口见 [无头运行](headless.md)。
