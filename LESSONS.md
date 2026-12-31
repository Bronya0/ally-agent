# LESSONS — Ally Native (mygo)

一行一条：`[tag] YYYY-MM-DD <高危|中危> 触发条件 → 后果/正解。@文件`，整行 120 字符内。

[mygo-anim] 2026-10-28 高危 循环动画用 Element.Loop：每帧重建整个界面（60帧57次）。改 Draw+AnimationFrameRate。@desktop

[mygo-petals] 2026-10-28 高危 Draw 里再调 AnimationFrame 等于没改，装饰层仍每帧重建整窗。@desktop/rail.go

[mygo-avatar] 2026-10-28 中危 逐帧动画用 c.After 推进也是每秒十几次整窗重建；位图改 Draw+p.After。@desktop/native_assets.go

[mygo-popover] 2026-10-28 中危 弹层有高度上限时内容把按钮挤出框外甚至压成0高；明细 Scroll，按钮 Shrink(0)。@desktop/composer.go

[mygo-view-alloc] 2026-10-28 中危 视图里每帧调 Buffer.String 取全文：有动画时等于每帧复制整个文件。按 Version() 缓存。@desktop/page_explorer.go

[mygo-toolcard-json] 2026-10-28 低危 展开的工具卡每帧 json.MarshalIndent 一遍结果（大结果约0.5ms/帧）；暂留，真卡再加缓存。@desktop/tool_cards.go

[mygo-select] 2026-10-28 中危 取回的列表只写进 state 不给控件当选项，用户看到“拉取成功”却无处可选，以为下拉坏了。@desktop/page_models.go

[mygo-rightclick] 2026-10-28 高危 窗口根 Selectable() 会抢走全部右键，控件 RightClicked 永不触发；局部右键菜单的容器要 Unselectable()。@desktop/page_explorer.go

[mygo-compact-ui] 2026-10-28 高危 后端改写历史（压缩）时前端不跟着换消息列表：transcript 与底部占用跟真实历史分叉，还照旧落盘。@desktop/compact.go

[mygo-tool-verb] 2026-10-28 中危 toolActionVerb 未登记名字的兜底返回 "Called MCP"，read/grep 不折叠就全被叫成 MCP 调用。@desktop/tool_details.go

[mygo-selected] 2026-10-28 中危 flat()/iconButton 之后改 TextColor 无效（标签、图标已画）：选中态与主题色全失效。@desktop/widgets.go

[mygo-imgsize] 2026-10-28 中危 只按字节上限决定图片直传：PNG 截图几 kB 却有 3000px，模型白付 token；按像素边重编码，透明图先铺白。@desktop/attachments.go

[mygo-ink] 2026-10-29 中危 Theme.TextMuted 只给框架画占位；次要文字必须传 uikit.SecondaryInk，否则两者一起变淡。@desktop/theme.go

[mygo-crlf] 2026-10-29 中危 Python 脚本写 Go 文件默认转 CRLF，gofmt 会把整文件报未格式化；写时用 newline=""。@desktop

[mygo-restore] 2026-10-29 中危 从外部灌入历史后没设 FollowPending：Y=0 就是开头，恢复会话停在最旧消息。@desktop/page_chat.go

[mygo-wheel] 2026-10-29 中危 ScrollHorizontal 只吃 Shift+滚轮，纯横向容器普通滚轮无效；TrackScroll 后把 DY 转成 X。@desktop/widgets.go

[mygo-interactive] 2026-10-29 中危 Dragged() 会让元素变 interactive，放在 DragWindow 区会抢走窗口拖拽，只在按钮上采集。@desktop/uikit

[mygo-caret] 2026-10-29 中危 ButtonBase.Label 不画字、flat/cardFlat 画；同一文字再 ui.Text 一遍即“详情 详情 ⌄”，带箭头只用 disclosure()。@desktop/widgets.go

[mygo-paste] 2026-10-29 中危 运行中拦下附件粘贴/拖拽且不提示：用户以为输入框坏了；pending 附件属下一轮，应允许添加。@desktop/attachments.go

[mygo-hover-menu] 2026-10-30 中危 悬停才渲染的行里挂 popover：指针移到浮层行失焦、控件被删，菜单跟着消失点不到；改常驻+Opacity/Disabled。@desktop/page_chat.go

[mygo-menu-clip] 2026-10-30 中危 原生菜单末字裁切：应用菜单统一走 uikit.ContextMenu，测长中文和快捷键。@desktop/uikit/menu_button.go

[session-roots] 2026-10-30 高危 附加目录只改界面会被新轮配置清空；发布后显示并随 chatConfig 携带，每轮刷新授权。@desktop/composer.go

[ssh-auth-id] 2026-10-30 高危 SSH 授权草稿按节点 ID 为键，加载完成且工作区匹配才提交，失败回滚。@desktop/page_ssh.go

[mygo-render-bind] 2026-10-31 中危 渲染期重写输入框绑定变量会抹掉当帧换行，像按键失灵；只在存盘归一。@desktop/page_settings.go

[memory-render-json] 2026-10-30 高危 每帧解析工具结果并复制封装，64KB 单次约 132KB；入口解析一次，渲染只读结构体。@desktop/tool_cards.go

[preview-document-life] 2026-10-30 高危 预览销毁后 LoadHTML 仍留大正文；改可撤销协议 URL，换页/销毁删正文。@desktop/preview_documents.go

[toast-wall-time] 2026-10-30 中危 Toast 失焦/悬停暂停；全局提示按实际时间截止，过期队列不重播。@desktop/notification_deadlines.go

[mermaid-dark-export] 2026-10-30 中危 内置 dark 主题偏灰，改 base 加显式彩色变量；SVG 从已渲染 DOM 导出。@desktop/mermaid_preview.go

[display-bound] 2026-10-30 中危 suggest/ask 展示文案用 maxLength 硬校验，超两字整次失败丢 chips；改为裁剪。@internal/app/app.go

[tool-render-memo] 2026-10-30 中危 参数与 diff 派生行按控件局部状态复用，不做全局无界缓存；卡展开/收起须重置展开量。@desktop/tool_render_memo.go

[compact-token-basis] 2026-10-30 高危 本地裁剪使实测锚点失效，前后须同一估算口径；liveBreakdown 要同步重建。@internal/app/biz_compact_fast.go

[action-intrinsic-width] 2026-10-30 中危 Column 默认 stretch 会拉满未设宽按钮；actionParts 默认 AlignSelf(Start)。@desktop/uikit/semantic.go

[render-small-allocations] 2026-10-30 中危 字段名表收口静态表，字段值每帧只格式化一次；累计分配不等于存活堆。@desktop/tool_resources.go

[chat-built-range] 2026-11-13 中危 帧内先重置 st.built 再让搜索揭示/提示跳转读它，它们永远当行没建，跳转卡死。@desktop/page_chat.go

[tooltip-anchor-width] 2026-10-30 中危 Column 里 Text 可被拉成整行，Tooltip 按锚点定位会飘到页面中央；说明标签用 AlignSelf(Start)。@desktop/page_settings.go

[py-stdin-src] 2026-11-01 中危 把含中文的 py 脚本经 stdin 喂 python3.9：按块解码，中文跨块即报 Non-UTF-8；首行补 coding cookie。@internal/app

[transcript-row-owner] 2026-11-01 中危 谁画这条消息只能由 transcriptRows 一处定；渲染与分页各自判一次，空行就会照旧吃列间距。@desktop/transcript_rows.go

[render-parse] 2026-11-01 高危 渲染期每帧重新解析工具参数/结果，被帧数放大成 GC 压力；派生值挂 ui.Local memo，读同一份 JSON。@desktop/tool_cards.go

[deref-copy] 2026-11-01 中危 cloneMap 后 resolveNode 无条件重建全树，无 $ref 时白拷一遍；按 hasAnyRef 跳过。@internal/tools/schemautil

[schema-map-shared] 2026-11-01 高危 schemautil.Map 的返回值会被 responses 适配器写入 strict/description，禁止返回共享的冻结清单。@internal/app/prov_adapter_responses.go

[collapse-alloc] 2026-11-01 中危 折叠态仍分配行结构与派生缓存，长对话里每组常驻；折叠即释放。@desktop/tool_cards.go

[composer-reasoning] 2026-11-02 中危 输入框改的思考强度只写 Tab：会话快照无模型字段、重启从模型配置读→静默回退；改模型条目并保存。@desktop/composer.go

[menu-tree] 2026-11-02 中危 悬停浮层别改成点击折叠（用户要悬停）；一帧只建一个浮层+粘滞，行 hover 与池层 hover 分开判。@desktop/composer.go

[review-verify] 2026-11-02 中危 转述审查结论前先查后端归一化（空串已改 auto），否则误报已修的事。@internal/app/biz_config_state.go

[log-scroll-track] 2026-11-03 中危 输出窗口未 TrackScroll，“回到最新”只重取数据不改位置，看着像按钮坏了。@desktop/page_tasks.go

[stream-fixed-height] 2026-11-03 中危 流式态用固定高度 Box 包会自收缩的内容：短内容卡片偏高，完成时下方内容被上顶。@desktop/tool_cards.go

2026-11-02 中危 image-restore 在途结果丢弃须记补载；所有唤回统一 OnShow，不能只判缓存 nil。@desktop/attachments.go

2026-11-02 中危 thinking-phase 思考计数只在整轮清零会跨段累加；工具/正文结束即清零，正文与思考同包须合并发出。@desktop/events.go

[preview-loadurl] 2026-11-03 中危 文件预览走异步 LoadURL+协议处理器比 NavigateToString 慢，切换像卡死。@desktop/preview_lifecycle.go

[mono-generic-font] 2026-11-03 高危 字体用泛型 "" 或 "monospace"：中文每段重做字体匹配，79KB md 首屏 720ms。统一用 appFontFamily。@desktop/theme.go

[asr-route] 2026-11-03 中危 百炼 ASR 路由随模型而非模式：qwen3-asr→chat、qwen-audio/fun-asr→multimodal，音频只收 data URI。@internal/app/biz_voice.go

[access-tree-frames] 2026-11-03 中危 UIA 碰过一次窗口后 mygo 每帧新 make 约 160KB 节点数组，占当天分配 45%；只重绘的帧不建。@mygo ui/access.go

[access-tree-upstream] 2026-11-03 中危 那行 make 在 mygo main 仍未修；复用缓冲区可归零，但 darwin 的 s.access=*tree 留着同一 slice，须双缓冲。@go.mod

[history-memo] 2026-11-03 中危 历史块起点缓存须在“行由空变非空”时递增修订号，否则流式首 token 不进窗口（条数没变）。@desktop/transcript_rows.go

[hover-animate] 2026-11-03 中危 悬停淡入淡出别用 Animate：整帧重建并建无障碍树；改 HoverFade，减动效退回 Opacity。@desktop/uikit/motion.go

[fmt-map-render] 2026-11-03 中危 渲染期 fmt.Sprint(map) 先排序全部键再拼串，每帧一遍；先判类型取字段。@desktop/tool_details.go

[widget-key] 2026-11-03 中危 每行 key 用 Sprintf 每帧解析格式串；统一 widgetKey，输出须逐字节不变否则元素状态重置。@desktop/widgets.go

[request-json-thrice] 2026-11-03 中危 一次请求把同一份历史编三次：SDK 编码、传输层重写、工具 schema 哈希（可缓存）。@internal/app/prov_reasoning.go

[stats-full-rewrite] 2026-11-03 中危 统计每 5 秒把当天整份日文件重写一遍（marshal + 临时文件改名），记录越多越贵。@internal/app/biz_stats.go

[voice-ui-copy-leak] 2026-11-03 高危 弹窗占位文案从业务返回值拼，听写路径会写进输入框；返回值只给纯正文。@internal/app/biz_voice.go

[voice-defaults-dupe] 2026-11-03 中危 前后端各写一份字段默认值，与协议默认冲突会让合法配置导入被拒。@desktop/voice_models_io.go

[settings-prefs-dirty] 2026-11-03 中危 设置页 dirty check 只比 ConfigState，存 prefs 的字段离开页面即丢。@desktop/page_settings.go

[memory-tidy] 2026-11-04 中危 别在每帧或定时器里调 FreeOSMemory：STW 加缺页抖动；只低频用户动作触发，1 分钟节流。@desktop/memory_tidy.go

[md-options-maps] 2026-11-06 高危 给会话加并列 map 只随 MD 初始化就写：新建会话已建 MD，nil map 写入首帧 panic 崩进程。@desktop/page_chat.go

2026-11-05 中危 stream-builder 消息存 Builder.String() 后勿 Reset 复用，旧文字会被就地改写。@desktop/events.go
2026-11-05 中危 IconButton 的 size 同时决定方块和图标(0.62)，补命中区会连带放大图标；默认工厂现在保证 ≥22 DIP 命中区且不放大原图标，显式紧凑尺寸用 IconButtonSized。@desktop/uikit
2026-11-07 中危 menu-reentry MyGo 0.10.0 仍漏“Esc 后经空白折返再入”的子菜单重开；兼容层不能删。@desktop/uikit
2026-11-07 中危 menu-lock MenuBase 在样式前判 Disabled；必须按触发器最终禁用态关菜单，否则运行中仍能选模型。@desktop/uikit
2026-11-07 中危 preview-reuse 换页须换 token，事件和异步命令都校验；Reset 清旧正文，否则误操作新文件。@desktop/workspace_media.go
2026-11-07 高危 plugin-retire 异步卸载须返回 Promise；旧存储写回与安装/删除共锁并验版本，否则覆盖新数据。@desktop/pluginhost
2026-11-07 中危 timer-dispatch Stop 撤不回已排队的 UI 回调；须验 generation，否则旧回调清掉新计时器并提前释放。@desktop/memory_tidy.go
2026-11-07 中危 chat-wheel 滚轮缓动首帧位置未变，按贴底恢复 Follow 会取消滚动；只在实际下移到底恢复。@desktop/page_chat.go
2026-11-07 中危 compact-outcome 裁剪重建工具卡时硬写 success 会把失败或取消伪装成成功；复用状态判定并保留结果元数据。@desktop/compact.go
2026-11-09 中危 ui-enum-alias 下拉选项写别名或原始值而非后端规范值：编辑已有配置时字段消失、界面露出内部串。选项与判断统一用后端导出的常量。@desktop
2026-11-11 中危 stdlib log.Printf 不进 error-*.log（GUI 无 stderr），排障易误判有记录；诊断走 logAppError。@internal/app/infra_log.go
2026-11-12 中危 preview-copy-size 待发图只有 256px 芯片，预览拿缓存尺寸判断清晰度就永不补解码；按源解码，别放大。@desktop/image_preview.go
2026-11-13 中危 hold-place 折叠保持位置要量元素真实 Y，滚动偏移变化不代表内容移动；st.Follow 须同步置 false。@desktop/page_chat.go
2026-11-13 中危 follow-resume 只认滚轮意图：拖滚动条不恢复，流式增长又让滚轮永远到不了新底部；按实际下移或滚轮当时看到的底部恢复并补滚。@desktop/page_chat.go
2026-11-13 中危 outline-children Outline 每帧问所有可见行的 children，在里读盘会预读未展开的目录；按 Open 集合驱动。@desktop/page_explorer.go
2026-11-13 中危 outline-style Outline 行自带上下边距、8px 左距和 accent 选中填充；自绘缩进与箭头并用面板色盖住，否则整棵树变样。@desktop/page_explorer.go
2026-11-13 中危 gui-path 访达启动的 App 只有 launchd PATH；新增工具链探测须走 lookupValidationTool，否则永远静默跳过。@orch_validation.go
2026-11-14 中危 tool-error 报错只报目标、不给处理方式，模型就原地重试同一个调用；错误文案带编码+可执行下一步。@internal/app
2026-11-14 中危 ask-key 问题 id 由后端补成 q1/q2，两次提问重复；控件 key 与表单状态只用问题 id 就继承上次勾选和文字，须带 askID。@desktop/page_chat.go
2026-11-14 中危 explorer-toggle 文件树开关换了滚动列表的父级，旧像素偏移失效；须重置 Y 并按跟随回底。@desktop/page_chat.go
2026-11-16 中危 no-node 本机无 node/npm；node 类 CLI 用 HBuilderX 自带 plugins/node/node 兜底。@scripts
2026-11-18 中危 batch-forget 批量删除后无条件 forget 全部 id，后端拒删的运行中会话被清出内存；只 forget 成功的。@desktop/rail.go
2026-11-18 中危 temp-ws-shared 临时工作区目录随单个标签关闭即删，同沙箱其它会话文件树失效；只在最后一个标签关闭时删。@desktop/header.go
2026-11-20 高危 deadcode-scan 平台文件共享的符号在 Windows 上误报；删前必跑 GOOS=darwin/linux CGO_ENABLED=0 go build。@scripts
2026-11-21 中危 tool-err-exit 解码/磁盘失败直接 return 裸 err 或 %w：无错误码、模型拿不到下一步，还泄漏 Go 结构体名与 OS API；走 toolArgDecodeError 与 shared.PathError。@internal
2026-11-22 高危 compact-prefix 本地裁剪改写历史却保留旧前缀，新规则不生效；刷新须连同工具权限与目录缓存更新。@internal/app
2026-11-22 中危 auto-context 单项限长不能约束合计；请求入口守总预算，超限拒发，不能静默丢规则或清单。@internal/app
2026-11-29 中危 cred-env 凭据只在 ~/.zshrc 里给交互式 zsh，bash/launchd 进程读不到；排查先试 zsh -ic。@scripts
2026-12-09 中危 retained-ui MyGo v1.0 是保留模式：在视图体里改状态或读信号不每帧重跑，拖动/落点必须在指针回调里算并提交，否则永不生效。@desktop/page_explorer.go
2026-12-09 中危 menu-tooltip 菜单行挂无方向 tooltip 会盖住上一行，加上 hover 底色像两行同时选中；用 Subtitle 或 TooltipRight。@desktop/header.go
2026-12-09 中危 menu-scroll sticky 头尾仍让面板整块滚动，滚动条跨过头尾像放错位置；NoScroll + 列表内滚。@desktop/widgets.go
2026-12-12 中危 plan-appear 面板等计划到来才建：首帧按最终高度布局，Size 过渡无起点，只能瞬开；常挂 + style.Collapse 收放。@desktop/page_chat.go
2026-12-13 | menu | medium | 菜单搜索打不了字 → AttachTo 隔离首字母跳转 | desktop/composer.go | .ally/lessons/menu-search-typeahead.md
2026-12-16 | menu | medium | SelectionColor重置RowStyle→先SelectionColor | desktop/composer.go | .ally/lessons/list-row.md
[editor-tab-owner] 2026-12-19 高危 文件视图按目录绑定会串 Tab；用稳定槽位，异步回调校验分屏仍存活。@desktop/editor_scope.go

[session-tab-reuse] 2026-12-19 高危 无消息不等于空标签：草稿或待发附件尚无历史，复用会丢内容；普通切 Tab 保留视图，显式打开会话才切到聊天。@desktop/desktop.go

[mention-enter] 2026-12-19 中危 @ 文件搜索未返回时 Enter 落到发送会误发草稿；加载期拦截，切词清旧结果，补全后空格结束检索。@desktop/composer.go

[session-delete-order] 2026-12-19 高危 先删主记录再删旧快照，旧文件删失败会让历史复活；先删旧快照，失败保留主记录。@internal/app/biz_sessions.go

[session-opening-prefix] 2026-12-19 中危 开场白全换引用后轻量扫描看不到候选；只在快照前缀保留有界的首条合格用户消息。@internal/app/biz_session_projection.go

[esc-scope] 2026-12-19 高危 非聊天页 Esc 不应取消后台会话；聊天中先停主代理，释放再按才停子代理，长按不算第二次。@desktop/chat_polish.go

[file-toolbar-width] 2026-12-20 中危 分屏工具栏靠整行挤压会盖住分隔线、裁掉操作；保留边距，操作区内部横滚，关闭键固定。@desktop/page_explorer.go

[subagent-notice] 2026-12-20 中危 等主轮结束才画子代理通知会颠倒原因与回复；请求开始逐个显示，确认时原位更新，失败清临时行。@desktop/events.go

[subagent-compact-owner] 2026-12-20 高危 子代理微压缩不能复用主会话历史的写入入口；只替换子代理历史，保留任务和步数。@internal/app/orch_subagent_compact.go

[light-header-palette] 2026-12-20 中危 浅色顶栏统一成近白会抹平配色、选中 Tab 难辨；按主题混色，浅色工作区分隔线延到下沿，不改暗色。@desktop/theme.go

[composer-search-focus] 2026-12-20 中危 输入首字后到达的 Git/上下文统计不是搜索结果；底栏整段重建会卸载弹层，保留触发器，只刷新统计。@desktop/composer.go

[ssh-search-focus] 2026-12-20 中危 SSH 授权弹窗后台刷新不能重建搜索框和草稿；弹窗就绪后只换结果区，保留焦点与未保存授权。@desktop/events.go

[attachment-pixel-restore] 2026-12-20 中危 回滚到旧图片时像素恢复若读原图并缩放会卡 UI；后台预编码缩略图，回调只解码缩略图。@desktop/attachments.go

[desktop-config-overlay] 2026-12-20 高危 整份窗口缓存随请求发出会覆盖 API 新设置；只传 Tab 专属字段，后端用当前保存值，并保留旧会话冻结配置。@desktop/desktop.go

[uikit-popup-overflow] 2026-12-21 中危 自定义 Select/Combobox 弹层仅 MaxHeight 不会裁剪子项；共享 Popup 必须设 Overflow(Scroll)，测试长清单、上下弹出、滚动选择及窄窗口。@desktop/uikit/overlay.go

[paint-motion-preference] 2026-12-21 中危 自绘持续动画在挂载时缓存 ReduceMotion 会忽略运行中的系统偏好变化；Draw 中使用 Painter.ReduceMotion()，验证切换时动画停/恢复。@desktop/uikit/activity_rows.go

[uikit-theme-resolve] 2026-12-21 中危 Palette 是主题颜色标记，直接 Mix 会按黑色混合；先 Theme.Resolve，在动态样式或 Draw 中按当前主题计算。不要为颜色变化重建可选文本（会丢选区）。@desktop/uikit/dashboard_charts.go

[native-title-inset] 2026-12-21 中危 标题栏 inset 会随原生窗口状态改变；动态绑定高度和内边距，只刷新宿主 header，不卸载正文。macOS 全屏 inset 清零不表示需自绘窗口控制。@desktop/uikit/shell_chrome.go

[tab-pan-release] 2026-12-21 中危 拖动结束必须清 Panning，Released 单独保留至下次按下以抑制误选，不能把已结束手势当作仍在拖动。@desktop/uikit/tabs.go

[retained-scroll-benchmark] 2026-12-21 中危 保留式 UI 空闲帧可能零分配，仅测 Tick 不能证明虚拟化；轮换滚动窗口并验证末行可达、首行释放，比较活动分配。@tests/explorer/desktop/scale_test.go

[choice-selector] 2026-12-21 中危 每个下拉选项订阅完整文本会导致输入一次刷新所有选中样式；用原生 keyed Selector 只通知旧值和新值。@desktop/uikit/controls.go

[tree-prefix-access] 2026-12-21 中危 自定义 Tree Prefix 替换默认箭头后，原生行可能不报告展开状态；给目录行绑定真实 Expanded，保留父子层级和键盘行为。@desktop/uikit/tree_chrome.go

[workspace-index] 2026-12-21 中危 多工作区逐个筛会话会反复扫描全表并规范化路径；按 session revision 一次分组、稳定排序，保持空 workspace 与同路径语义。@desktop/rail.go

[agent-status-summary] 2026-12-21 中危 子代理卡头只依赖状态分组，不应订阅每条代理完整进度数据；身份变化或状态分组变化才使摘要重新计算。@desktop/subagent_panel.go

[composer-footer-scope] 2026-12-21 中危 上下文和 Git 统计刷新不应卸载无关思考强度、工作区和附加目录菜单；以实际控件输入区分结构更新。@desktop/composer.go

[attachment-cancel-queue] 2026-12-21 中危 仅拒绝迟到图片结果仍会让失效任务占用解码槽；隐藏、驱逐、替换、重试和退出要取消等待任务，同时保留 generation 与 job 计数直至收尾。@desktop/attachments.go

[preview-size-before-copy] 2026-12-21 中危 超限 Markdown 预览必须先查 Buffer.Len() 再决定是否复制源，并清掉旧的源缓存，否则拒绝预览仍分配完整文件。@desktop/workspace_preview.go

[search-projection-range] 2026-12-21 中危 长消息每个命中或每个渲染块线性扫描整篇 Markdown 会退化为二次开销；按可见区间定位，源序必须经检查，不确定则回退。纯文本快路径只接受可证明与解析器等价的小子集。@desktop/chat_search_markdown.go

[model-list-identity] 2026-12-21 中危 聚合中转的模型目录可能重复返回 ID；拉取后按去空白的完整 ID 去重、保留大小写及首次顺序，否则原生下拉出现重复键。@internal/app/biz_modellist.go

[voice-list-fallback] 2026-12-21 中危 语音模型目录的筛选参数可能不受支持；普通目录请求成功时要清先前筛选错误，没匹配的语音模型应返回空列表而不是旧 HTTP 错误。@internal/app/biz_voice.go

[snapshot-renderable-results] 2026-12-21 中危 工具结果投影不能无差别裁剪：suggest 的标准化 items 和符合工具上限的 render_html 生成内容是重开后的界面数据；读/命令等普通原始结果仍舍弃。验证首次保存、重新加载及再次保存。@internal/app/biz_session_projection.go

[producer-form-binding] 2026-12-21 中危 切换模型供应商要刷新依赖输入框，而不是只改普通 draft 字段；连接参数变更使目录及 Endpoint 检测失效，异步回包按版本拒绝旧结果。复合密码输入的 Changed 必须在原生值写回之后传播。@desktop/page_models.go

[command-draft-admission] 2026-12-21 高危 模型类斜杠指令和技能触发并不等于成功发送；先检查 run admission，失败保留输入与附件，本地纯导航指令仍可清空。@desktop/composer.go

[editor-delete-preflight] 2026-12-21 高危 删除前检查所有已打开受影响文件是否未保存或保存中，不能先删磁盘再提示用户处理草稿；等待确认期间状态可变，执行前再次检查。@desktop/page_explorer.go

[memory-directory-index] 2026-12-21 中危 全局记忆嵌套目录的新增/删除及原子编辑不会改变最外层目录 mtime；缓存索引追踪已遍历目录的 mtime，避免下一轮一直收到旧清单。@internal/tools/memory/runtime.go

[oauth-callback-response] 2026-12-21 中危 OAuth 回调写出结果后，强制关闭 HTTP server 可能在普通浏览器收到成功页前断开；正常登录回调使用 graceful shutdown 等 handler 返回。@internal/chatgpt/manager.go

[temp-cached-reopen] 2026-12-21 高危 已关闭临时工作区会话也可能留在内存缓存；最后一个 tab 关闭后旧 root 已删或等待异步删除，reopen 必须经新临时目录恢复流程且保留原草稿和附件。实体工作区缺失不重定向。@desktop/desktop.go

[update-cancel-handoff] 2026-12-21 中危 下载后解压和哈希校验也要响应取消；最终 ready 与 Cancel 必须互斥，不能报告取消成功同时保留一份已就绪更新。@internal/app/biz_update.go

[voice-catalog-scope] 2026-12-21 中危 语音模型目录请求不依赖当前手填模型名；连接变化才取消目录结果，模型名变化只应失效 Endpoint 验证。@desktop/voice_models.go

[fd-search-native-path-and-ranking] 2026-12-22 中危 fd 输出路径必须按原生平台规范化；POSIX 的反斜杠可属于文件名，直接替换为斜杠会合并不同文件。短词不能在前 1000 个无序命中后提前终止，应在超时前以有界 top-k 处理完整候选流。fd 目录排除需测试任意深度、大小写及 .gitignore 覆盖，VCS 元数据也不区分大小写。@internal/app/host_explorer_search.go

[credential-reorder-binding] 2026-12-22 中危 可编辑的 Key 列表增删或调序会改变 slice 元素地址和行身份；结构变更后重绑输入，拖拽只传不含密钥的 owner/generation/index，第一优先级变更使模型目录失效。@desktop/page_models.go


[delegate-report-retention] 2026-12-23 中危 展示记录淘汰不能删除尚未确认的子代理报告；分离待投递记录，确认接收或释放会话再回收。@internal/app/orch_subagent.go

[delegate-retry-question] 2026-12-23 中危 主代理请求重试期间子代理提问可能取消或过期；退避后、重新请求前校验临时输入，重建请求时保留有效报告及原重试预算。@internal/app/prov_model.go

[delegate-retry-notice] 2026-12-23 中危 底层重试或切换 Key 不等于新一轮模型尝试；只有明确丢弃、新尝试或最终取消/失败才移除未确认的通知。卡片与通知使用同一终态及停止原因。@desktop/events.go

[main-agent-step-accounting] 2026-12-23 中危 代理步数按本轮接受的有效主模型响应统计，不按模型请求次数（含重试、压缩等）或工具调用数统计；等待子代理时保存累计快照，正常收尾界面与模型 note 同源，旧历史无步数不填零。主代理步数仅统计、不设上限，仍保留超时、取消及子代理与计划任务的独立步数预算。@internal/app/app.go

[delegate-slot-resize] 2026-12-23 中危 子代理待处理数量与执行并发是不同约束：派发不因排队长度失败，执行槽由实例设置统一控制。在线调节容量不能更换仍有持有者的信号量；缩容只阻止新的执行准入。等待和取消必须归还所属槽位，既不能丢报告也不能抢占其他任务。@internal/app/orch_subagent_slots.go

[delegate-report-batch] 2026-12-23 高危 等待大量子代理结束后不能将所有完整报告无界拼接为一次主模型请求；仅超出估算上下文余量才分批，待回答提问优先，未确认报告保留原身份与全文，重试或跨轮补投不重复确认。@internal/app/orch_delegate.go

2026-12-29 | chat | medium | 取消压缩移除中间摘要后提问跳错 → 重建行索引 | desktop/compact.go | .ally/lessons/compact-row-shift.md
2026-12-29 | rail | low | 工作区折叠后悬停图标闪烁 → 保留标题与文件夹行，只更新列表 | desktop/rail.go | .ally/lessons/rail-hover.md
2026-12-29 | uikit | low | 125% 缩放短线粗细交替 → 绘制前统一物理厚度，保留逻辑步距 | desktop/uikit/chrome.go | .ally/lessons/stroke-scale.md
2026-12-31 | chat | low | 隐藏子代理记录拆组 → 保留组头，不计入成员 | desktop/transcript_rows.go | .ally/lessons/explore-gaps.md
