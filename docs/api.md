# Ally 本地 HTTP API 文档（v1）

Ally 提供一组本地 HTTP API，供 Ally 插件、脚本、IDE 与自动化平台调用 AI、会话、模型、MCP 与 Skill 等能力。这是插件调用业务能力的统一契约，不另提供 AI / 会话函数 SDK；插件接线方式见 [插件开发指南 §4.5](plugin-system.md#45-调用-ally-的-ai会话等-http-api)。

无窗口部署、启动参数及同端口 SSE / 轮询事件接口见 [无头运行](headless.md)。
其他桌面产品可直接启动无头子进程并调用本 API，无需额外启动器或 Windows 服务，见[作为其他桌面产品的依赖](headless.md#作为其他桌面产品的依赖)。

通过 `ally-native --headless --port 47821` 启动时，API 始终开启，并在监听成功后打印地址；`api.json` 中的 `enabled` 和 `port` 只用于桌面版。看到 `"enabled": false` 无需修改。按[无头模式快速上手](headless.md#快速上手)验证实际连接。

桌面模式服务首次默认关闭，由 **设置 → API** 页开启；端口、Token 与开关保存到 `~/.ally_agent/api.json`，重启 Ally 自动恢复已启用的服务。默认端口 `47821`，仅监听 `127.0.0.1`。端口冲突等启动失败会记录日志，设置页显示实际未运行状态；正常退出不会清除启用偏好。

## 接口范围

桌面 API 与无头模式复用同一份业务路由。接口设置页从实际路由清单读取，
不再另行维护路径。API 层负责鉴权、JSON 解码、错误状态和脱敏；模型事务、
技能扫描、SSH 授权、任务调度及服务进程仍由既有业务入口实现。

所有需要解析请求体的业务操作使用 JSON 对象；`null`、数组和多份连续 JSON 返回 400。
更新接口区分未提供和显式空集合，避免用脱敏 GET 响应覆盖掉凭据。
字段名按文档书写；大小写不符或文档未列出的字段返回 400，不会被静默忽略。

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
| 400 | 参数缺失/非法，或模型配置不完整（如未配置模型、API Key） |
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

## 典型调用流程

外部工具最常用的闭环：创建会话 → 发消息 → 轮询状态 → 取结果。

```bash
TOKEN="Authorization: Bearer <token>"
BASE="http://127.0.0.1:47821/api/v1"

# 1. 创建会话（也可以直接对已有会话发消息，跳过此步）
SID=$(curl -s -H "$TOKEN" -H "Content-Type: application/json" \
  -d '{"title":"重构任务"}' "$BASE/sessions" | jq -r .data.id)

# 2. 新任务带上业务方生成的唯一键。请求超时后用同一键、同一内容重试。
RUN=$(curl -fsS -H "$TOKEN" -H "Content-Type: application/json" -H 'Idempotency-Key: refactor-001' \
  -d '{"message":"把 utils.js 重构成 TypeScript","timeoutSeconds":900}' \
  "$BASE/sessions/$SID/messages" | jq -r .data.runId)

# 3. 轮询本次任务。waitingForAnswer=true 时查询 /questions 并 POST /answers。
curl -s -H "$TOKEN" "$BASE/sessions/$SID/result?runId=$RUN"

# 4. 确认结束后可释放内存，保留历史与最近一次任务结果。
curl -s -X POST -H "$TOKEN" "$BASE/sessions/$SID/release"
```

---

## 会话

### `GET /api/v1/sessions` — 查询会话列表

Query 参数（均可选）：

| 参数 | 类型 | 说明 |
|------|------|------|
| `workspace` | string | 按工作区路径精确过滤 |
| `indexOnly` | bool | `true` 只查最近 2000 条索引，跳过磁盘恢复扫描。省略或传 `false` 时执行恢复扫描，空值返回 400。更早的 API 会话仍可按 ID 查询。 |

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
| `sessions[].running` | 是否有活跃 run |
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
| `extraRoots` | string[] | 否 | 会话附加工作区，发送时与主工作区一起生效 |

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

返回 `data.{id,title,workspace,createdAt,updatedAt,contextTokens,messages}`。有后端模型历史时优先返回该历史，避免 API 执行后仍读到旧 UI 快照。`messages[]` 包含 `role`、`content`、`done`；assistant 工具调用为 `toolCalls: [{id,name,arguments}]`（arguments 是 JSON 字符串），tool 结果带 `toolCallId`。不含系统提示词或供应商思考签名。重启后工具输出使用落盘占位内容，图片不恢复；模型历史缺失或无法读取时回退到可用的 UI 快照（可能带界面展示字段）；完整可读的空历史仍优先于旧快照。这不是实时 token 流，只返回已保存的检查点；只要回答用 `/result`。没有消息时 `messages` 为 `[]`。

### `GET /api/v1/sessions/{id}/todos` — 查询会话计划

响应 `data.todos`：`[{ "title": "步骤一", "status": "in_progress" }]`，`status` 取值 `pending` / `in_progress` / `done`。

计划为当前进程内状态，重启后未恢复运行时可能为空；会话不存在返回 404。

### 会话任务遇到 `ask` 时怎么处理

1. 发送消息后保存 `runId`，轮询 `GET /api/v1/sessions/{id}/result?runId=...`。当 `waitingForAnswer: true` 时，`status` 仍是 `running`，不是任务卡死。
2. `GET /api/v1/sessions/{id}/questions`，选出同一个 `runId` 的问题，展示给用户。
3. `POST /api/v1/sessions/{id}/answers` 提交该批问题的 `askId` 和每题答案，再继续查询原 `runId`。不要用普通消息代替回答，也不要重发任务。

无头模式默认每批等待 300 秒，仍受本轮总时限约束。无人值守且遇到提问应直接失败时，在发送消息时传 `"askTimeoutSeconds": 0`；本轮会以 `E_ASK_TIMEOUT` 结束。`POST /api/v1/tasks` 创建的定时任务不提供 `ask` 工具。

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
| `askTimeoutSeconds` | int | 否 | 每批 `ask` 的等待秒数 0–86400。无头默认 300，0 立即结束本轮并报告 `E_ASK_TIMEOUT`。 |
| `attachments` | array | 否 | 空闲和运行中均接收；每项 `{name,id?,type?,size?,kind?,dataUrl?,imageRef?,text?,filePath?,truncated?,error?}`，kind 为 image/text/file，图片使用 data URL |
| `modelId` | string | 否 | 本轮主代理的模型配置 ID，省略时使用最近使用模型 |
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

新回合的工作区与附加根目录取自该会话，不随用户当前打开的工作区变化。运行中可同时追加文本与附件，在下一步边界注入；压缩中不能启动新回合。会话必须先创建，不存在返回 404。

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

请求 `{ "prompt": "待处理文本", "system": "可选系统指令", "modelId": "m_11d0be98fc634201" }`。`prompt` 必填且不能全为空白，prompt / system 各限 64 KiB。`modelId` 可选，省略时使用最近使用模型，找不到指定模型时返回 404。

复用 Ally 已配置模型的三协议适配、密钥池、代理、自定义请求头和思考档位；不创建会话、不注入工作区提示词、不运行工具、不改全局模型选择。同步等待完成，最长 120 秒，客户端断连或 Ally 退出会取消该请求，互不影响其它调用。

响应 `data`：`{ "reply": "生成文本", "promptTokens": 12, "completionTokens": 3, "totalTokens": 15 }`。用量来自供应商回报，未回报时为 0。配置不完整返回 400，模型请求失败返回 502，超时返回 504。该接口不是 OpenAI 兼容转发端点；需要 Agent / 多轮历史时使用会话接口。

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
| `models[].hasApiKey` / `apiKeyCount` | 密钥配置状态（**响应永不回传密钥明文**） |
| `models[].customHeaderNames` | 该条目自定义请求头的键名列表（**只回传键名，永不回传值**，值可能携带网关凭据） |

模型配置的 `modelId` 在服务重启、增删其他模型、排序、编辑或改名后保持不变。删除该配置后再创建同名模型会分配新 ID，旧 ID 返回 404。旧配置自动获得 ID。请原样保存并传回 ID，不要根据模型名称或列表位置推算。旧版数字下标参数已移除，传入会返回 400。

### `POST /api/v1/models` — 新建或更新模型配置

请求体：

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `modelId` | string | 否 | 顶层提供时更新指定条目，找不到返回 404。省略则新增，由 Ally 分配 ID |
| `model` | object | 是 | 模型配置，字段见下 |

`model` 对象字段（对应 `ModelConfig`）：

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `model` | string | 新建时必填 | 供应商的模型名称，如 `gpt-4o`、`claude-sonnet-4` |
| `providerName` | string | 否 | 供应商标签 |
| `apiFormat` | string | 否 | `openai_chat` / `openai_responses` / `anthropic_messages`（兼容别名 `chat`、`responses`、`anthropic`，自动归一化） |
| `baseUrl` | string | 否 | 缺省按 apiFormat 取默认值 |
| `apiKey` | string | 否 | 密钥；多 key 用 `apiKeys` 数组（首个优先） |
| `apiKeys` | string[] | 否 | 密钥池 |
| `maxTokens` / `contextWindow` | int | 否 | 输出上限 / 上下文窗口 |
| `reasoningTag` / `reasoningEffort` / `tokenParam` | string | 否 | 推理内容标签 / 思考强度（`auto`/`off`/`low`/`medium`/`high`/`xhigh`/`max`；`off` 表示关闭思考，`auto` 交给供应商决定）/ token 参数风格（`auto`/`max_tokens`/`max_completion_tokens`/`omit`；`omit` 在 OpenAI Chat 和 Responses 协议中不发送输出上限） |
| `customHeaders` | object | 否 | 自定义请求头（`{"X-Api-Version": "2023-06-01"}`），随该模型每个 API 请求发送；可覆盖 Authorization/User-Agent，Host/Content-Length 等传输层头部会被丢弃，最多 32 条 |

更新按字段合并：未提供的字段（含密钥与自定义请求头）保留。显式空字符串或空集合可清空；提供 `apiKey` 会替换原密钥池，提供 `apiKeys` 会替换单密钥。保留显式 `max_tokens` / `max_completion_tokens` / `auto` 选择，不因编辑自动改写。配置字段名按文档大小写书写（如 `apiKey`，不能写成 `APIKey`）；错误大小写返回 400，避免密钥合并歧义；`GET` 返回的只读字段（`modelId`、`hasApiKey`、`apiKeyCount`、`customHeaderNames`）可以原样回传、写回时忽略，其余未知字段返回 400。同一供应商、同一模型名称下，`baseUrl`（忽略首尾空格和路径末尾斜杠，协议和主机名不区分大小写，路径区分大小写）不同的条目视为不同来源，可以同时存在；供应商、模型名称、`baseUrl` 和 OAuth 账号都相同的重复身份返回 409。响应 `data`：`{ "modelId": "m_11d0be98fc634201" }`。

例如，只修改某个模型的输出上限可发送 `{"modelId":"m_11d0be98fc634201","model":{"maxTokens":8192}}`。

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
| `config` | `mcp.json` 文件原文（字符串），修改后可直接通过 `PUT /mcp/config` 传回 |

### `PUT /api/v1/mcp/config` — 更新并应用 MCP 配置

请求体：

| 字段 | 类型 | 必填 | 说明 |
|------|------|------|------|
| `config` | string | 是 | `mcp.json` 完整原文（JSON 字符串，顶层结构 `{"mcpServers": {...}}`） |

保存后自动执行增量 reconcile：只重连新增/删除/变更的服务器，未动的保持连接。`GET /mcp` 返回的只读 `servers` 可以原样回传，保存时忽略。响应 `data`：`{ "applied": true }`；JSON 非法返回 400，保存或应用失败返回 500。

---

### `PUT /api/v1/mcp/servers/{name}`、`DELETE /api/v1/mcp/servers/{name}` — 新增、替换或删除单个 MCP 服务器

- `PUT` 请求体示例：`{"config":{"command":"python","args":["my_mcp.py"],"enabled":true}}`。`config` 是单个服务器的完整配置对象，字段和 `mcp.json` 中的服务器条目相同；已有同名条目时替换该条目，不做字段合并。
- `DELETE` 无请求体；服务器已经不存在时也返回成功。服务器名区分大小写，包含特殊字符时按 URL 路径段编码。
- 两个接口只更改同名条目，保留其他服务器和顶层字段，并增量应用配置。成功返回 `{"name":"my-tool","applied":true}`；连接仍在后台建立，请通过 `GET /api/v1/mcp` 确认 `connected` 和工具清单。请求格式错误返回 400；保存或应用失败返回 500，应用失败时配置可能已保存，可重试。
- 旧的 `PUT /api/v1/mcp/config` 保持兼容，仍会整份覆盖。多个客户端分别管理不同服务器时，请统一使用新接口，避免拿陈旧副本覆盖新修改。

## Skill

### `GET /api/v1/skills` — 查询 skill 列表

响应包含 `data.count` 和 `data.skills[]`：`{ name, description, source, type, whenToUse, enabled }`，`source` 取值 `project` / `user` / `builtin`。

### `GET /api/v1/skills/{name}` — 读取 skill 内容

路径参数：`name`（大小写不敏感）。返回 `data.{name,description,source,content}`，其中 `content` 为 SKILL.md 正文。不存在返回 404。

### `POST /api/v1/skills/{name}/enable`、`POST /api/v1/skills/{name}/disable` — 启停 skill

无请求参数。可启停项目、用户及内置 skill，影响后续技能注入；已冻结的会话前缀不会在中途改写。响应 `data`：`{ "name": "...", "enabled": true/false }`。

---

## 工具 / 子代理 / 工作区

### `GET /api/v1/tools` — 查询工具清单

返回 `data.count` 和 `data.tools[]`，每项包含 `{name,description,source,server?,enabled,protected,availabilityReason?}`。`protected` 保留作兼容字段，目前为 false，`availabilityReason` 说明不可用原因，`source` 为 `built-in` 或 `mcp`（MCP 条目带 `server` 名，`name` 保留原有 `mcp__...` 清单标识，模型调用使用目录里的 `server_id.tool_name`）；`enabled=false` 表示当前配置下未启用该工具，已禁用的内置工具和 MCP 工具在清单中仍可见。关闭 `ToolExec` 后，MCP 工具在此清单中显示 `enabled:false`，不会改动服务器自身的开关；查找 MCP 工具依赖执行 MCP 工具。网络请求与抓取网页共享禁用项，读取到的规范 ID 为 `fetch`。

### `GET /api/v1/subagents` — 查询子代理运行状态

返回 `data.count` 和 `data.subagents[]`。每项包含 `id`、`description`、`profile`、`status`、`steps` 和 `startTime`。可选字段包括 `sessionId`、`name`、`role`、`model`、`providerName`、`reasoningEffort`、`independentModel`、`stopReason`、`summary`、`filesRead`、`filesEdited`、`error`、`totalTokens` 和 `toolCalls`。可通过 `sessionId` 在客户端筛选。此接口返回当前 Ally 进程保留的运行状态，重启后不能用它查询历史子代理。此接口只读；当前没有单独取消或控制子代理的 HTTP 接口。

聊天子代理的 `status` 包括 `queued`、`running`、`waiting`、`completed`、`failed`、`cancelled` 和 `timed_out`。结合 `stopReason` 判断是否达到步数上限。`task` 给出任务，`filesEdited` 为实际改动。失败或取消时仍可包含部分成果。`progress`、`latestTool` 和 `blocker` 分别记录进展、最近的工具和卡点。`latestToolName` 与 `latestToolPurpose` 将最近一次实际工具调用和用途分开。`steps` / `maxSteps` 表示已用和可用步数，`contextTokens` / `contextWindow` 表示当前上下文用量和已知窗口上限，`durationMs` 是耗时。模型窗口未知时不显示上限。

`exchange` 提供最近 16 条主子通信。每条有 `seq`、`kind`、`text` 和 `received`。派活消息使用顶层 `task`。接收方模型返回有效响应后，`received` 才变为 true。

### `GET /api/v1/workspace` — 查询工作区配置

响应 `data`：`{ "workspace": "F:/work/demo", "extraRoots": [...] }`（脱敏，不含任何密钥）。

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
| `userAgent` | 出站请求的 User-Agent；空字符串使用默认值。 |
| `sendSessionIdHeader`、`sendXSessionIdHeader` | 是否发送对应的会话亲和请求头，布尔值。 |
| `llmRetries` | 模型请求重试次数，0 表示不重试，默认 6 次，范围 0–10。 |
| `toolConcurrency` | 单次工具批次的并发上限，范围 1–16；不限制并发会话数。 |
| `autoValidationPython`、`autoValidationGo`、`autoValidationJavaScript`、`autoValidationTypeScript`、`autoValidationVue`、`autoValidationJava`、`autoValidationJson`、`autoValidationYaml`、`autoValidationXml` | 各语言文件写入后的自动校验开关，布尔值。 |
| `autoUpdate` | 桌面端自动下载更新的偏好，布尔值。无头模式不运行桌面更新检查或自动安装流程。 |

设置保存在实例配置中；已启动的模型调用或任务沿用它启动时取得的配置。上下文加载、全局提示词和自动压缩仍通过下面的 `/context/settings` 管理。

### `GET /api/v1/context/settings` — 查询自动加载选择

返回 `options[]`（`id`、`label`、`description`、`enabled`）、`disabledContext`、`disabledTools`、`subagentDisabledTools`、`customPrompt`，以及下表中的自动压缩设置。
不返回模型密钥、SSH 凭据或完整系统提示词。

### `PUT /api/v1/context/settings` — 修改上下文设置

请求可选字段包括 `disabledContext: string[]`、`disabledTools: string[]`、`subagentDisabledTools: string[]`、`customPrompt: string`，以及以下自动压缩设置。GET 查询、PUT 修改：

| 字段 | 可选值 / 范围 | 说明 |
|------|---------------|------|
| `autoCompactMethod` | `recent` / `summary` | 达到阈值时优先本地快速压缩或使用模型总结；默认 `recent`。快速压缩效果不足时回退总结；供应商上下文溢出恢复使用总结。 |
| `compactThresholdMode` | `ratio` / `tokens` | 按模型上下文窗口比例或固定 Token 数触发。 |
| `compactThreshold` | 0.2–0.95 | 比例阈值，仅 `ratio` 模式生效。 |
| `compactThresholdTokens` | 1–10000000 | Token 阈值，仅 `tokens` 模式生效；默认 300000。 |
| `compactTimeoutSeconds` | 30–3600 | 模型总结压缩超时秒数；默认 180。 |

例如 `{"autoCompactMethod":"summary","compactThresholdMode":"tokens","compactThresholdTokens":120000,"compactTimeoutSeconds":240}`。未提供的压缩字段保留原值，非法值返回 400；两个阈值分别保存，切换模式不会清除另一个。自动压缩配置用于后续启动的回合，运行中的回合继续使用启动时的配置。

更新时至少提供一个可编辑字段。成功后返回与 GET 相同结构的新设置。
未提供字段保留；显式 `[]` 清空禁用项，空字符串清空自定义提示词，`null` 和未知字段/名称返回 400。GET 返回的只读 `options` 可以原样回传，保存时忽略，不计入至少一个可编辑字段的要求。
包括文件与命令工具在内的所有内置工具均可禁用，复用现有规范化规则。`subagentDisabledTools` 为子代理额外禁用的内置工具；主工具列表已禁用的项无法在子代理中启用，固定不可用的项不存入额外禁用列表。
这些设置在 Ally 实例内共享，不按客户端、工作区或会话分别配置。选择对新会话生效，现有会话保持首次请求的选择，压缩重建也沿用该选择；快照在内存中，释放后清理。

将 `builtin_system_prompt` 加入 `disabledContext` 可关掉主会话的 Ally 内置系统提示词与运行环境。默认开启；不改变工具 Schema、执行权限或其他上下文加载项的配置。

### `GET /api/v1/sessions/{id}/context` — 查询会话上下文统计

返回 `ContextBreakdown`，含总量、系统提示词、工具、消息、测量值和分类估算。
`mcpCatalog` 是会话上下文中已注入的 MCP 目录 Token 估算，按需查询的 Schema 计入 `toolResults`。旧字段 `mcpToolSchemas` 保留为 0。查询不提前冻结配置。
`workspaceHandoff` 是本会话可发送的上次会话交接 Token 估算，计入 `estimated`。首轮捕获的交接在同一主工作区且预算足够时发送。成功压缩并保存改写后的历史、删除来源会话或因上下文溢出丢弃交接后，该字段省略。
不存在返回 404。

### `GET /api/v1/sessions/{id}/usage` — 查询会话和任务用量

返回 `sessionId`、`sessionUsage` 和 `context`。`sessionUsage` 是该会话已记录的模型用量汇总；`context` 与 `/context` 的当前上下文统计相同。可带 `?runId=<runId>`，额外返回 `runId` 和 `runUsage`，按发送消息时返回的运行 ID 统计该次任务。未知 runId 返回零用量，不表示任务一定存在。

用量包括 `inputTokens`、`outputTokens`、`totalTokens`、`cacheHitTokens`、`cacheMissTokens`、`cacheWriteTokens`、`requests`、`avgPerRequest` 和 `cacheHitRate`。包含归属于该会话或运行的主代理、子代理及模型总结压缩；手动压缩归入会话，不归入某次运行。缓存写入属于未命中的一部分，不应重复加到总量。供应商未提供输入、缓存命中或缓存写入用量时无法补出；未提供输出用量时可能使用估算，未提供缓存未命中数量时会依据输入与命中数推算。

该接口复用统计页面的有界异步记录：只包含升级后带会话身份的记录，历史旧记录不可按会话追溯；最多保留最近 90 天且受记录数量上限约束，高负载时队列可能丢弃统计。启动时统计数据后台加载，刚启动时查询可能尚未完整。它适合用量观测，不作为计费账本或完整审计记录。

### `POST /api/v1/sessions/{id}/compact/fast` — 本地快速压缩

无需请求体，复用本地快速压缩，不调用模型；运行或压缩中返回 409，不存在返回 404。
成功返回 `tier="fast"`、`changed`、`tokensBefore`、`tokensAfter`、`keepRecent`、`toolSummaries`、`toolRecords`、`reasoningCount`、`toolArgumentsCount` 和 `assistantCount`。`changed=false` 表示本次未改写历史。

### `GET /api/v1/stats/tokens` — 查询 Token 统计

直接返回 Token 统计页面使用的数据：`summaryToday`、`summary7Days`、`summaryMonth`、`daily`（最近 30 天）、`monthDaily`、`workspaceWeek`、`workspaceMonth`、`modelWeek` 和 `modelMonth`。`summary7Days` 是含今天的最近 7 天；`workspaceWeek` 和 `modelWeek` 按本周（周一至今）统计。统计模块未初始化返回 503。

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

请求 `{ "allowed":["节点ID"] }`，授权管理只接受稳定 ID。返回与 GET 相同的 `{workspace,allowed}`，可原样回传。请求体中的 `workspace` 为只读字段，以 URL 查询参数指定的工作区为准。
显式 `[]` 撤销全部；缺字段、`null`、未知节点或无效工作区返回 400，不会清空旧授权。
改别名不影响授权，删除节点清理其授权；复用桌面和远端工具使用的同一存储。

## 状态读取与接口边界

会话状态和结果读取会验证运行身份及历史版本，避免把上一轮状态与下一轮结果混用。
并发持续变化时可能返回 409，客户端应重新读取。快速压缩的历史记录按原角色展开，
`/messages` 读取已保存的检查点，实时过程使用事件流，最终答复按 `runId` 查询。

新增 API 不另建配置、任务或授权状态。桌面弹窗、托盘、剪贴板、OAuth 浏览器登录等界面专用功能
不转为服务器 API；无头专用的事件流与进程关闭接口见 [无头运行](headless.md)。
