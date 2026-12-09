# 全量测试

运行 `python scripts/test.py`，对 `./...` 的全部包运行测试。脚本设置 `CGO_ENABLED=0`、`-count=1`，保留 Go 构建缓存，不复用测试结果缓存。

默认 `-p 2`、`GOMAXPROCS=2`、`-parallel 2`。需要更低占用时运行 `python scripts/test.py --jobs 1`；`--jobs` 同时控制包构建、CPU 和包内测试并行度。未显式设置 `GOMEMLIMIT` 时使用 `512MiB`，这是单进程 Go 运行时的软内存目标，不是整个命令的硬内存上限。

测试直接交给 Go 枚举、执行和汇总，包含子测试、Example 和 Fuzz 种子；失败返回非零退出码。TestMain 和 t.TempDir 继续负责环境与临时文件隔离。最后一行报告包含构建和链接的总耗时。

日常改动只执行必要的对应检查，不默认运行全套。MyGo UI 检查为 `go tool mygo vet .`，不要与全套测试并行运行。较重的性能和资源管理器检查分别位于 `tests/performance/run.py` 和 `tests/explorer/run.py`，按需单独执行。

## MyGo 升级回归

`go.mod` 固定使用的版本。升级单独走依赖变更；先按该版本模块里的 `docs/ui/migration.md`、`styling.md`、`overlays.md` 核对 API 和默认行为，不用在线文档的更新版本猜签名。Windows、macOS 的 `Native UI contracts` 工作流在依赖文件、UI 或 UI 资源变化时执行（PR 和 `mygo` 分支推送）。本地等价检查（按当前 shell 设置 `CGO_ENABLED=0`）：

```text
go test -p 2 -parallel 2 -count=1 -timeout=60s ./desktop ./desktop/uikit ./desktop/chatview ./desktop/uikit/_gallery
go tool mygo vet ./desktop/uikit
```

- 用交互守住实际契约：配色变化保留设置滚动；选中项保持选中，原生键盘继续导航；上下文和 Git 浮层能打开，内容刷新不换浮层；模型编辑的 Add / Edit / Cancel、焦点归还、窄窗下拉可操作；可编辑下拉能输入、清空和选择。
- Kit 的静态检查必须通过。升级时也跑 `go tool mygo vet .` 审阅宿主报告；`desktop` 仍有逐步迁移的构建期主题快照等诊断，不能把它们当作开关重建整页的理由。
- 同一构建在目标桌面实测一次：鼠标停在刚选中的 tab、配色与滚动、Git 加载时是否透出正文、Escape 和点外部的焦点行为、Windows 缩放 / macOS 合成、系统减少动效。离屏测试不证明真实 GPU 合成、窗口焦点或原生文件对话框行为。
