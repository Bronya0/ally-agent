# Ally Agent Core：工具系统代码导读

> 本文是 `agent-core-loop.md` 的续篇，讲「模型说要调工具」到「模型看到工具结果」之间的全部代码。
> 工具系统是 agent 中唯一有副作用的一环，也是最容易写歪的一环。
> 行号基于撰写时的工作区版本，重构后可能漂移；定位以「函数名 + 文件」为准。

## 一、管道全景

```mermaid
flowchart LR
  A["builtins.go 静态 schema"]:::core --> B["请求 tools 参数（session 冻结）"]:::core
  B --> C["模型流式返回 tool_calls"]:::llm
  C --> D["executeTool 唯一分发"]:::exec
  D --> E["decodeJSON 宽容解码 / 截断拒绝"]:::core
  E --> F["orch_* 编排：路径·锁·安全围栏·批次策略"]:::risk
  F --> G["internal/tools 纯算法"]:::exec
  G --> H["toolResult 信封"]:::core
  H --> I["UI 通道 fullJSON → tool:result / tool:error"]:::ev
  H --> J["模型通道 压缩视图 → role=tool 消息"]:::core
```

| 环节 | 位置 |
|---|---|
| schema 声明 | `internal/tools/shared/builtins.go` |
| schema 查找（按工具名） | `builtins.go:98` `BuiltinSchema` |
| 内置工具集组装 | `biz_mcp.go` 的 `buildToolsForSession` 和 `buildToolsForConfig` |
| MCP 注册、目录与调用 | `biz_mcp.go` 和 `biz_mcp_registry.go` |
| 分发（前缀校验 + 查表） | `app.go` 的 `executeTool` |
| 工具清单（执行体 / 模型正文 / 摘要 / 历史卡片头） | `internal/app/tool_specs.go` 的 `toolSpecs`；执行体在 `tool_exec_specs.go` |
| 参数契约（宽容解码 + schema 闸门） | `decodeToolArguments`（各执行体调用）+ `internal/tools/schemautil/validate.go` + `internal/tools/toolcall/` |
| 编排（绑定 `*App` 状态） | `internal/app/orch_*.go` |
| 纯算法 | `internal/tools/<name>/` |
| 结果信封 | `internal/app/infra_result.go`；模型正文与摘要见 `tool_specs.go` |
| 批次策略 | `internal/app/orch_batch_policy.go` |

本地内容搜索统一通过 `command` 执行 `rg`；内置 `grep` 已移除。本地命令和后台服务在执行前拒绝 `grep` / `egrep` / `fgrep`，返回 `E_COMMAND_BLOCKED`。英文用法由 `ContentSearchRule` 与 `ContentSearchGuidance` 提供，主对话和子代理共用定位与批量读取规则。远端通过 `remote_run_command` 默认使用 `grep`；仅在已知服务器安装了 `rg` 时使用它，不为搜索额外探测或安装。本地 `command` 与后台 `service` 都优先使用 Ally 可执行文件旁的 `tools/rg` 和 `tools/fd`（Windows 带 `.exe` 后缀）：有可执行的随包版才把该目录置于命令的 `PATH` 最前，否则保持原有顺序并回退到系统版。不会修改系统 `PATH`。本地 `command` 自带随包的 `fd` 和 ripgrep（`rg`），按需直接使用，不依赖用户自行安装的版本；前置 `user` 的 `platform` 块说明这一点。

本地 `command` 每次在主工作区根目录启动 shell，根目录下直接执行命令即可；进入子目录用 `cd`，切目录只影响本次调用。工具没有 `cwd` 参数，围栏解析相对目标也以工作区根为基准。

搜索时传相对路径，尽量限到相关子目录。输出匹配行用 `-n --heading`，显示行号且不在每行重复路径；只列路径不用这两个参数。

```bash
rg --files 目录/ | rg -i -F -- '关键词'            # 按路径筛关键词
rg -n --heading -F -- '要找的文字' 目录/             # 查原文
rg -n --heading -- 'func \(a \*App\) \w+' 目录/     # 查正则
rg -l -F -- '要找的文字' 目录/                        # 只列有匹配的文件
```

`--` 防止以 `-` 开头的模式被当成选项。用管道筛文件列表能保留默认忽略规则；`-g` 适合明确指定路径 glob。`-g` 能让被 ignore 的单个文件重新参与匹配，但整个目录被排除的（如 `node_modules`）仍进不来——目录在遍历时已剪枝，实测连 `-g 'ignored/*.go'` 也拿不到；只有 `-g '*'` 这类万能 glob 会连目录一起放开。

## 二、声明层：schema 是静态的、共享的、strict 的

`internal/tools/shared/builtins.go`：

```go
func Builtins() []openai.Tool {           // :78
    chatToolsCache.once.Do(func() { chatToolsCache.tools = chatToolsUncached() })
    return chatToolsCache.tools            // 共享只读：调用方不得改 slice 或 Parameters
}
func functionTool(name, desc string, params map[string]any) openai.Tool {  // :490
    if ex := builtinToolExamples[name]; ex != "" { desc += " Canonical JSON example(s): " + ex }
    return RawFunction(name, desc, enforceStrictSchema(params))
}
```

几个值得学的做法：

1. **示例写进描述**（`builtinToolExamples`，`builtins.go`）。参数描述说一百句，不如给一条能直接抄的样例 JSON——提升工具调用成功率最便宜的手段。
2. **平坦 Schema 与网关最大兼容**：内置工具 Schema 全面使用平坦的 `type: "object"`，彻底避免顶层与嵌套的 `oneOf` / `anyOf` / `allOf` / `not` 等复合关键字，防止中转网关（OneAPI、NewAPI、Cloudflare AI Gateway）或不同模型端点 400 拒绝。参数互斥（如 `body` 与 `json`、`instruction` 与 `command`）直接在参数 description 中说明，并由执行层统一校验。`edit` 与 `remote_edit` 统一用非空 `oldText`、必填 `newText` 和可选 `replaceAll` 做文本替换，搜索整份原始快照，读取的行范围不限制替换范围，不支持按行编辑。参数是字面文本，不是正则表达式或替换模板；匹配不识别单词边界，应包含完整标识符或相邻语法，避免误改更长名称中的片段。`oldText` 太短、太常见容易多处匹配；默认必须唯一，否则返回有界候选行号和上下文，应增加相邻文本定位，只有确实要改所有精确匹配才设 `replaceAll=true`。复制源文本时保留全部原始字符（包括 tab、空格、引号和换行），去掉展示行号与截断标记，不猜未读取内容；源文本可以来自 read 或 command 输出，无匹配时查看当前内容。`newText` 替换整个 `oldText`，仅用于定位的上下文及其空白必须保留；空 `newText` 删除源文本，删除整行时将换行也包含在 `oldText` 中，插入时在替换文本中保留定位锚点。同一调用的全部变更基于原始快照，实际替换不得重叠；保留编码、原子写入与提交期间的并发修改保护，编辑参数中的未知字段明确拒绝。混合 LF/CRLF/CR 文件按原始编辑区间保留未修改行的换行符，新插入行沿用附近风格；不因单个 CRLF 整体改写文件。

   编辑先精确匹配，单次替换的唯一性也检查重叠位置；`replaceAll` 仍只替换非重叠的精确匹配。精确失败后可定位 Unicode NFC 等价文本，只有边界能映射到完整规范化片段时才自动修改，未变的上下文保留原始字节。弯引号、横线、特殊空格与行尾空白的归一化仅用于寻找有界原文候选，返回 `E_NO_MATCH` 后须复制实际字符精确重试，避免猜测标点含义。忽略缩进后若只有一处匹配，末行缩进一致且追加内容不会与后续原文粘成一行时，允许保留原块并纯追加；无法安全调整 `newText` 时返回 `E_NO_MATCH` 和有界的原文候选行段，该文件不写入。参数 JSON 正常转义一次：`\n` 表示真实换行，`\\n` 表示字面的反斜杠加 n。不二次解码反斜杠，不解码 HTML 实体、不删除零宽字符，也不折叠全角标识符或大小写。

3. **入参门禁放宽与按需取用**：针对多 action 工具（如 `service`、`scheduled_task`、`ssh_cluster`），顶层仅强制要求基础 action 字段（`required: ["action"]`）。调用时若携带了当前 action 不需要但在 properties 中有声明的冗余参数，后端自动忽略而不拒绝；仅当当前 action 真正需要的必选参数缺失或互斥参数冲突时，才在执行层返回针对性报错。
4. **strict schema 递归规范化**（`enforceStrictSchema` → `normalizeSchemaNode`）。遍历 `properties` / `items` 等，给每个 `type: object` 补 `additionalProperties: false` 与 `properties: {}`，确保在 OpenAI strict 模式下行为确定。

主会话首次请求固定内置工具集合。子代理和定时任务按各自获得的工具集合执行。LLM 定时任务不提供 `ask`、`subagent` 或 `scheduled_task`；普通会话仍可派发子代理。交互式子代理额外受「子代理工具」设置限制：`ask` 只向主代理转交问题，`skill` 按冻结清单加载；不开放嵌套派活、父会话计划或共享后台服务。主代理不调用 `wait` 或轮询来等子代理，宿主会转交需要处理的更新；`status` 仍可按需查看进度。MCP 启停与刷新保持协议工具声明稳定。管理器分页读取服务端的原始工具定义，连接恢复或收到列表变更通知后按服务器更新。

MCP 目录按服务器和工具名排序。「上下文加载 → MCP 工具清单」开启且 ToolExec 可用时，目录随请求放在前置 `user` 的 `mcp-tools` 子块，不进入聊天历史。会话内复用同一快照，成功压缩后重建。关闭清单不停止连接、不改变工具权限；目录和系统前缀共用自动加载总预算，超限拒发而不静默隐藏工具。用 `ToolSearch({"query":["github.search_repositories","mysql.list_tables"]})` 按需取完整定义。每项是精确 `server_id.tool_name` 或服务器 ID，后者展开该服务器已启用工具；按请求顺序分页，每页最多 20 项、64KiB JSON，`nextOffset` 非零时用相同 query 和该 offset 继续。单个超大定义返回明确错误，不截断 Schema。页面只复制本页定义；查询读取当前本地注册表，不固定跨页版本。没有模糊匹配，不确定名字就看目录。已知参数时可以直接用 `ToolExec({"name":"mysql.list_tables","arguments":{}})`。执行时检查目标是否仍可用，并按当前服务端 InputSchema 校验。工具名区分大小写，服务器 ID 中的点转义为 `%2E`。

## 三、分发层：`executeTool` 是唯一入口

主循环、子代理、计划任务三条路径都调用它，因此所有公共契约在这里收口：

```go
defer func(){ if r := recover(); r != nil {       // ① handler panic → E_TOOL_PANIC
    result = toolErrorResult(codedToolError("E_TOOL_PANIC", ...)) } }()
name = normalizeToolName(name)                     // ② 小写 + 别名/弃用名归一
if toolcall.IsTruncatedArguments(string(args)) {   // ③ 流式截断参数一律不执行
    return toolErrorResult(codedToolError("E_TRUNCATED_ARGS", ...)) }
spec, ok := toolSpecs[name]                        // ④ 按工具名查一次表
if !ok || spec.execute == nil {
    return toolErrorResult(fmt.Errorf("unknown tool: %s", name)) }
data, argWarnings, err := spec.execute(a, toolCall{ctx: ctx, cfg: cfg, sessionID: sessionID, name: name, args: args})
if err != nil { return toolErrorResult(err) }
return toolResult{OK: true, Data: data, Warnings: argWarnings}
```

表是一项工具的全部知识：执行体、给模型看的正文、界面摘要、历史卡片头都在同一个条目里，按工具名分发不再散在多份 switch。新增工具时漏登记会直接让 `TestEveryBuiltinToolHasOneTableEntry` 红掉。

要点：

- **① panic 隔离**：循环跑在独立 goroutine 里，一次 handler panic 逃逸就会带走整个应用；文件变更阶段 panic 还会带着悬空 `tool_calls` 进入 deferred 检查点落盘。这里统一转成工具错误，循环继续。
- **② 归一化收在一处**（`NormalizeName`）：历史会话里的旧工具名靠别名映射继续可用；不要在别处用排除式补丁（`!= 'specal_case'`）替代归一。
- **③ 截断参数的唯一契约**是 `toolcall.TruncatedArgumentsMarker`。
- **④ MCP 调用**在 `toolexec` 的执行体里按实时注册表检查目标权限，历史目录和已查询的 Schema 供模型参考。

## 四、参数契约：`decodeToolArguments` + schema 闸门 + `toolcall` 包

`decodeToolArguments`（每个工具的执行体调用它）是「宽容解码、严格报错」的示范：

| 情况 | 处理 |
|---|---|
| 未知参数键 | 忽略并进 `Warnings`（报出键名与路径），工具照常执行；缺必填、类型、范围、枚举等仍然失败 |
| 值被双重编码（`{"files":"[{...}]"}`） | 返回参数类型错误，由模型按声明的格式重试 |
| JSON 被流截断（`isIncompleteStreamJSON`） | 明确报 "tool arguments JSON was truncated"，edit 类工具附可操作建议 |
| 类型 / schema 错 | 失败报错，且**不能**误标成截断（历史上这个混淆让老的 `oldString` 调用看起来像耗尽了 max_tokens） |
| 参数是截断标记 | `E_TRUNCATED_ARGS` 直接拒绝执行 |

**schema 闸门**（`decodeToolArguments` 内 → `schemautil.ValidateArgs`，`internal/tools/schemautil/validate.go`）：内置工具的入参在解码后按它自己的 schema 校验一次，支持 `type` / `required` / `additionalProperties` / `items` / `min–maxItems` / `min–maxLength`（按字符）/ `pattern` / `enum` / `const` / `minimum` / `maximum` / `anyOf` / `oneOf` / `allOf` / `not`，报告带路径（`changes[0].newText`）且一次列多个问题。两条约定：**`null` 等于「没提供」**（跳过类型检查，也不再满足 `required`），未被声明用到的关键字忽略不拒。它针对「模型看到的就是它要遵守的」这件事——同名规则不再一处写在提示词、一处写在 handler：

- `ToolExec` 的外层参数按内置工具契约校验。嵌套的 `arguments` 保留原样，按服务端原始 JSON Schema 校验。
- 每条声明必须能过闸才能存在：`TestEveryBuiltinSchemaIsEnforceable`（strict object + pattern 可编译）、`TestExecuteToolGatesEveryBuiltinTool`（25 个名字逐个验闸）守住。

`internal/tools/toolcall`（179 行）是「适配器产出 / 会话加载修复 / 执行前拒绝」三条路径共享的规则源——包注释说明了原因：这套知识曾经散在三处，改一份就会和另两份静默不一致。内容包括：

- `ForAnthropic` / `ForResponsesCall` / `Effective`：id 归一化，共用同一个 `sanitize` 核心（保留 `[a-zA-Z0-9_-]`，超 64 字符截 56 + sha256 前 7 位防碰撞）；
- `DecodeArguments`：非 object 的 JSON 包成 `_raw` 而不是丢弃；
- `MergeRepeatedDelta`：中转重发全名时不会拼出 `http_requesthttp_request`；
- `TruncatedArgumentsMarker` / `RepairTruncatedArguments` / `IsTruncatedArguments`。

## 五、编排层：`orch_*` 是纯算法与 App 状态之间唯一的粘合点

| 关注点 | 收口位置 |
|---|---|
| 工作区写串行 | `withFileOpsLock`（`app.go:2369`）；用 defer 解锁，因为 executeTool 会把 panic 转成错误，手写 Unlock 会在那条路径上永久卡死 |
| 编辑后验证 | `attachValidation` + `validateChangedFiles`（`orch_validation.go`）；每次成功写入后独立校验，完成后发布该调用结果 |
| 命令安全围栏 | `checkCommandSafetyAtCwd`（`orch_fence.go:48`）：**唯一入口**，本地命令与后台服务共用；受保护位置是一张表（`protectedLocations`：每项带 `remove` / `scan` 两列，删除守卫只登记深度规则兜不住的目标，搜索守卫没有深度概念、逐个点名一级系统树；远端删除也使用 `protectedLocations`），`isDangerousDeletePath` / `isDangerousSearchRoot` 各取一列，同在 `orch_fence.go` |
| 密钥/凭据禁读（三平台） | `pathutil.SensitiveReadReason`（`internal/tools/pathutil`）：`~/.ssh`、`~/.aws`、`~/.gnupg`、`~/.kube`、`~/.docker/config.json`、`~/.netrc`、`~/.git-credentials`、`~/.npmrc`、`~/.pypirc`、`~/.config/{gcloud,gh,glab-cli}`、平台钥匙串、Ally 自己的 `config/api/mcp/ssh_clusters.json`。读取与命令搜索共用同一份判定：命令围栏（`firstSensitiveReadTarget` + `command.DisclosingPathOperands`，只算「可能把内容交回来」的操作数：`ssh -i KEY`、`chmod 600 KEY`、`ls ~/.ssh` 这类只是用密钥不算读，照常放行；`cat ~/.ssh/id_rsa` 仍拦）、`read`；`memories/` 与 `USER.md` 照旧可读 |
| 路径保护 | `pathutil`：`CanonicalPath` 统一路径形态；本地、SSH 工具与传输不对 `.git/.svn/.hg` 做特殊限制或跳过 |
| 删除多路径 | `resolveDeletePathList` / `planDeleteExecution` / `applyDeletePlanSlots`（`orch_file_ops.go`）：`paths` 先归一成一条候选列表，再按「去重 + 深的先删」排出执行计划（同一路径的两种写法只执行一次；父子同时列出时深的先删，两条都真删掉），结果按请求槽位摊回去；本地与远端共用这一份。单条路径的落盘判定仍各自留在自己的信任域（本地问本机文件系统，远端只能在 SSH 另一头问）。「本来就不存在」两端一致：不是失败、不拦同批其它路径，只报 `DeleteResult.Absent`（本地 `resolveDeleteTarget`，远端 `prepareSFTPDeletion` 的 `absent` 标记） |

命令围栏的三道检查都是「拒绝并解释」，不是「尝试纠正」：

1. 显式删除命令 → 拦截，要求改用 `delete` 工具（delete 工具自带工作区边界与递归范围检查）；
2. 写入目标在工作区外**且已存在** → `E_PATH_OUTSIDE`（允许读、允许写 `/dev/null`、允许创建新路径；并解析符号链接，拦截「经工作区内软链逃逸到外面」的写法）；
3. 高危模式（`MatchRiskPattern`）→ `E_COMMAND_BLOCKED`。

远端命令保留第 1、3 道：`ContainsExplicitDeleteCommand` 拦裸删除，`validateRemoteCommandSafety` 检查高危语义；不对 VCS 元数据做特殊检查。远端不再设置项目目录边界，也不再检查“目录外已有目标”。`alias` 原样使用 `ssh_cluster` 返回的唯一昵称，每次调用必传，只选服务器，文件工具与传输使用绝对路径；命令每次在登录用户家目录启动独立 shell，通过 `cd /绝对目录 && 命令` 切目录。远端命令不再提取写目标来检查 VCS。不兼容旧 `target`、带目录端点和远端 `cwd`；读取统一使用 `files`。主代理和子代理共用的新提示词说明此契约。

`sshclient` 复用认证连接，每个命令或 SFTP 批次使用独立通道。exec 负责命令和退出回执，SFTP 负责文件读写及传输，两个入口可独立使用。POSIX 命令在 Bash 或 sh 中运行，Windows 使用 SSH 服务端配置的 Shell。SFTP 写入在临时文件校验通过后提交，编辑在提交前复核文件快照。Windows 文件路径使用盘符绝对路径。Win32 OpenSSH 的目录联接点无法通过 SFTP 可靠识别，专用删除会返回 `E_UNSUPPORTED`。

写根是主工作区 + 会话级附加工作区（`roots` 全量，不是只有 `roots[0]`），且**每条命令现算**：在 Tab 上加/删附加工作区，下一条命令立即生效。

错误文案是写给模型看的：**说清原因 + 给出下一步该怎么做**。

## 六、结果层：一个信封、两条通道（`infra_result.go`）

```go
type toolResult struct {                       // infra_result.go:19
    OK        bool   `json:"ok"`
    Outcome   toolOutcomeState `json:"outcome,omitempty"`
    Data      any    `json:"data,omitempty"`
    Error     string `json:"error,omitempty"`
    ErrorCode string `json:"errorCode,omitempty"`
    Details   any    `json:"details,omitempty"`
    Warnings  []string `json:"warnings,omitempty"`   // 非致命提示（如被忽略的未知参数）
}
```

- **UI 通道**：`tool:start` / `tool:update` 即时展示流式参数，`tool:execute` 在对应调用获得并发执行槽时发出，携带实际开始时间 `startedAtMs`；每个调用各自通过 `tool:result` / `tool:error` 结算，无须等并行同伴。桌面在事件入口保留卡片所需的有界元数据。敏感凭据不进入 `ssh_cluster` 的模型摘要。
- **模型通道**：`compactToolResultForModel`（`infra_result.go`）产出 `role=tool` 消息的 `Content`。

`ok` 保留处理函数是否报错的兼容含义；`outcome` 表达操作结果：`succeeded`、`failed`、`partial`、`unknown`、`cancelled`、`skipped`。结构化业务失败（如 HTTP 404、命令非零退出、部分读失败）不再视为成功。批次调度、历史状态和桌面卡片共用该结论。

压缩是逐工具定制的——**给模型的视图和给人的视图本来就该不一样**：

| 工具 | 模型视图 |
|---|---|
| `read` / `remote_read` | `// read | path | lines | total` 标签块，行号正文零转义；每次返回本次读取的有界正文，远端结果带节点别名 |
| `read` 图片 | 内容转为后续 user 消息的图片输入，块里只留 `image="…"` 说明 |
| 历史 `grep` 结果（仅保留显示） | `<ally-grep mode matched hits files next-offset>` 头 + `path:line: text` 行（count 模式为 `path: count=N`）；命中行文本按预算裁剪（`capGrepLineTexts`） |
| `command` | 同步等待，`// command` 首行报告退出码、耗时及超时/取消状态；正文保留约 12 KiB，较大的完整输出写到有配额的本地日志，可用 `read` 读取。超时终止进程树，不转后台 |
| `remote_run_command` | 命令结果首行带节点别名、退出码或信号、超时和取消。缺少退出回执时带 `remote-exit=unconfirmed`。有完整日志时标记 `log-location=local`，用本地 `read` 回看 |
| `remote_transfer` | 按请求顺序报告每个文件的结果，区分已完成、失败与未执行。远端提交回执丢失时标记 `E_SSH_RESULT_UNKNOWN` |
| `service` read/info | `<ally-svc-read>` / `<ally-svc>` 块（字节账目走属性），`list` 仍走 JSON |
| `edit` / `create` | 自闭合属性标签；summary/validation 走属性，warnings 走尾部行（自由文本经 `neutralizeClosingMarkers` 中和标记形状） |
| `delete` / `remote_delete_path` | `<ally-deleted deleted failed absent>` 块 + 每条路径一行 `<path value ok absent kind files dirs bytes error>`：单路径调用就是一个单槽批量，本地与远端同一份渲染（失败槽一眼可见，不用数行）。本来就不存在的路径报 `absent="true"`（`ok` 仍为 true，两个计数都不含它）——不报错、也不必重试 |
| `fetch`（兼容历史 `http_request` / `web_fetch`） | `<ally-http>` / `<ally-fetch>` 块（砍 url/statusText 回显，链接作尾部行） |
| `ToolExec` | 在事件/历史 JSON 序列化前保留约 12KiB 预览，完整文本复用命令日志的大小配额和淘汰；超大错误同样有界并返回日志路径。MCP SDK 初次接收时的分配仍由 SDK 决定 |
| 失败 | 保留错误代码、outcome 和有界诊断；需要完整文本时读取返回的日志路径 |

正文或自由文本自带闭合标记形状时统一就地转义（`</ally-x` → `&lt;/ally-x`，收口在 `escapeClosingMarker`）：字面闭合标记只允许渲染器自己写的那一个，外部内容无法伪造块边界，也没有任何回退路径需要保 cap。转义在 cap 之后发生，极端对抗性内容（密集标记）最多膨胀约 1/3，测试按 1.5 倍上限覆盖。

`injectEnvelopeWarnings` 把参数警告合并进 `data.warnings`，解析失败就退化成追加一行纯文本——**通知必须送达模型**。

`toolResultSummary`（`tool_specs.go`）是给人看的短摘要（如 `3 files · +12 -4`、`exit 0 (2s)`），子代理卡片用它展示进度（`orch_subagent.go:333`）。时长统一走 `FormatDurationMS` 的整秒格式，卡片、摘要与任务中心读同一个数。

## 七、批次策略：一次回复并发执行

主循环与子代理共用 `orch_tool_batch.go` 的 `executeToolBatch`。一次回复里的所有工具调用在配置的并发上限内并行执行；工具错误、部分失败、命令非零退出、超时或取消只影响自己这一次调用，不会阻断同伴，已完成的写入、安装和服务不回滚。

- 每个调用都会得到一个结果；用户取消才阻止尚未启动的工作。
- 需要先后的工作分轮发起：这一轮做，下一轮看到结果再做下一步。并行不传值，依赖前一步返回的服务 ID 等参数时仍需分轮调用。
- `wait` 是普通调用，没有隐式排尾；要等前面的操作，就把它放到下一轮回复里。 等待只需 `seconds`，用途由通用 `purpose` 表达。
- 目录探索统一使用 `command`，`list_files` 不再向任何代理下发；资源管理器和插件的内部文件列举不受影响。
- `ask` 的问题和选项 ID 由宿主生成，选项说明可省略。`service` 启动直接保存 `purpose` 为服务说明，读取日志固定最近 8 KiB。`screenshot` 列窗口与按名称截图统一使用 `windowTitle`。

`orch_batch_policy.go` 的 `detectToolBatchConflicts` 保留执行前校验：

1. **独占工具**：`ask` / `suggest` 必须独占整个响应，否则所有调用均返回相应的独占冲突码，不产生副作用。
2. **同路径多写**：本地和远端按规范化目标检测，只允许最早的调用执行，其他返回 `E_WRITE_BATCH_CONFLICT`；仍需满足文本匹配、路径与授权契约。
3. **计划写入**：`steps` / `finish` 每次响应最多一个写操作，其余返回 `E_PLAN_BATCH_CONFLICT`；只读计划调用不算写入。

相同参数的独立调用不会通用去重；同路径写冲突仍按上述规则处理。

参数被截断或无法解析的调用由 `executeTool` 单独报错，同伴照常执行。每次调用都保留模型侧结果。

本地 `edit` 和 `create` 成功写入后分别运行已启用的自动校验，每次校验最多 12 秒，完成后立即发布该调用的结果。同批其他调用继续并发执行，整个批次结束后才开始下一轮模型请求。

## 八、可复用的设计原则

1. **双视图**：给人看的（保真）与给模型看的（省 token、可读）分开生成，别共用一份 JSON。
2. **规则下沉、编排只绑定**：跨路径共享的判定（工具名归一、id 归一、截断标记、路径保护）放进 `internal/tools/*` 纯函数包，`orch_*` 只负责接 App 状态（锁、工作区、授权）。改一处即全局生效。
3. **护栏式拒绝 + 可操作文案**：安全判定一律「拒绝 + 解释原因 + 告诉模型该改用哪个工具」。
4. **把模型输出当不可信输入**：工具参数可能被截断、可能双重编码；命令与路径要过静态分析围栏。
5. **冻结与共享只读**：schema 缓存、session 工具集都是「建一次、只读共享」，既省开销又保住请求前缀稳定。

## 九、建议阅读顺序

1. `app.go` 的 `executeTool` —— 前缀校验 + 查表；`tool_specs.go` / `tool_exec_specs.go` —— 工具清单与执行体
2. `internal/tools/toolcall/toolcall.go` 全文（179 行，规则最集中）
3. `infra_result.go` 的信封与各工具格式化函数，`tool_specs.go` 的模型正文/摘要投影
4. `orch_batch_policy.go` 全文 —— 批次策略
5. `orch_fence.go` 全文 —— 安全围栏
6. `builtins.go:117-512` + `514-763` —— schema 生成与 strict 化
