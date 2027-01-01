# 全量测试

运行 `python scripts/test.py`，对 `./...` 的全部包运行测试。脚本设置 `CGO_ENABLED=0`、`-count=1`，保留 Go 构建缓存，不复用测试结果缓存。

默认 `-p 2`、`GOMAXPROCS=2`、`-parallel 2`。需要更低占用时运行 `python scripts/test.py --jobs 1`；`--jobs` 同时控制包构建、CPU 和包内测试并行度。未显式设置 `GOMEMLIMIT` 时使用 `512MiB`，这是单进程 Go 运行时的软内存目标，不是整个命令的硬内存上限。

测试直接交给 Go 枚举、执行和汇总，包含子测试、Example 和 Fuzz 种子；失败返回非零退出码。TestMain 和 t.TempDir 继续负责环境与临时文件隔离。最后一行报告包含构建和链接的总耗时。

日常改动只执行必要的对应检查，不默认运行全套。MyGo UI 检查为 `go tool mygo vet .`，不要与全套测试并行运行。较重的性能和资源管理器检查分别位于 `tests/performance/run.py` 和 `tests/explorer/run.py`，按需单独执行。

## 回归测试收敛

- 生产路径的回归使用真实的临时 SQLite 数据库；旧 JSON/GZIP 只测试仍受支持的迁移读入、校验和异常恢复，不重复验证已经废弃的运行时写入路径。
- 同一行为优先复用现有测试和独立用例表。边界测试直接验证共同的判定逻辑，交互测试使用最小可见样本；禁止用实际长时间等待模拟防抖、限流或动画。
- 自动化回归不得启动用户已安装的 Edge、Chrome 或访问真实系统钥匙串。Web 回归使用本地 HTTP 测试与模拟浏览器；确需真实浏览器时，使用独立测试浏览器和隔离环境，不触发系统权限弹窗。
- 普通构建不编译 `*_test.go`。大规模读写、长时间负载或内存基准放在独立按需套件，默认回归只保留能定位故障的关键断言。

## SDK 升级与遥测边界

2026-12-30 的依赖升级曾将 Anthropic SDK 从 `v1.68.0` 更新至 `v1.84.0`。审查发现该 SDK 从 `v1.81.0` 开始内置 OpenTelemetry 链路追踪；按用户“不使用遥测”的要求，最终采用此前的 `v1.80.0`，并在 `go.mod` 标注版本限制。其余本轮依赖升级保留，后续升级继续遵守无遥测要求。

旧 SDK 也会自动发送 `X-Stainless-*` 请求头，包含 SDK 版本、操作系统、架构和运行时信息。Anthropic 适配器通过 `WithHeaderDel` 删除这些自动头，保留认证与协议版本头。行为回归为 `internal/app/prov_headers_test.go` 中的 `TestAnthropicRequestOmitsSDKTelemetryHeaders`：本地 HTTP 服务检查实际收到的请求，原实现会因发送七项 SDK 元数据而失败。

升级时检查 `go list -deps -test ./...` 的实际编译依赖，并在构建后用 `go version -m dist/ally-native.exe` 核对产物。本次 Windows 验证均不含 OpenTelemetry、OpenCensus 或 go-logr，`go mod tidy` 后 `go.mod` / `go.sum` 中相应项也已清除。可选 Google Cloud 依赖仍可能在完整模块图声明这些包，模块图出现不等于应用实际引用；不能以运行时关闭开关代替依赖与产物检查。

本次最终版本通过 `python scripts/test.py`（含 gallery）、`python tests/performance/run.py`（9 个压力场景、43 项基准）及 `python scripts/build.py dev`。本地 token 用量统计继续在本机保存；上述检查不等于真实供应商或外部 MCP/SSH 联调。

## MyGo 升级回归

`go.mod` 固定使用的版本。升级单独走依赖变更；先按该版本模块里的 `docs/ui/migration.md`、`styling.md`、`overlays.md` 核对 API 和默认行为，不用在线文档的更新版本猜签名。Windows、macOS 的 `Native UI contracts` 工作流在依赖文件、UI 或 UI 资源变化时执行（PR 和 `mygo` 分支推送）。本地等价检查（按当前 shell 设置 `CGO_ENABLED=0`）：

```text
go test -p 2 -parallel 2 -count=1 -timeout=60s ./desktop ./desktop/uikit ./desktop/chatview ./desktop/uikit/_gallery
go tool mygo vet ./desktop/uikit
```

- 用交互守住实际契约：配色变化保留设置滚动；选中项保持选中，原生键盘继续导航；上下文和 Git 浮层能打开，内容刷新不换浮层；模型编辑的 Add / Edit / Cancel、焦点归还、窄窗下拉可操作；可编辑下拉能输入、清空和选择。
- Kit 的静态检查必须通过。升级时也跑 `go tool mygo vet .` 审阅宿主报告；`desktop` 仍有逐步迁移的构建期主题快照等诊断，不能把它们当作开关重建整页的理由。
- 同一构建在目标桌面实测一次：鼠标停在刚选中的 tab、配色与滚动、Git 加载时是否透出正文、Escape 和点外部的焦点行为、Windows 缩放 / macOS 合成、系统减少动效。离屏测试不证明真实 GPU 合成、窗口焦点或原生文件对话框行为。
