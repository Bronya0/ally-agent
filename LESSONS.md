2026-10-28 | ui | high | Loop 每帧重建，改只重绘 | desktop/uikit/motion.go | .ally/lessons/mygo-anim.md
2026-10-28 | ui | high | Draw 内请求动画仍重建整窗 | desktop/rail.go | .ally/lessons/mygo-petals.md
2026-10-28 | ui | medium | 位图动画用绘制级调度 | desktop/native_assets.go | .ally/lessons/mygo-avatar.md
2026-10-28 | ui | medium | 限高弹层只滚内容，按钮不收缩 | desktop/composer.go | .ally/lessons/mygo-popover.md
2026-10-28 | explorer | medium | 全文转字符串按版本缓存 | desktop/page_explorer.go | .ally/lessons/mygo-view-alloc.md
2026-10-28 | tools | low | 展开卡每帧格式化大 JSON | desktop/tool_cards.go | .ally/lessons/mygo-toolcard-json.md
2026-10-28 | models | medium | 拉取结果必须绑定下拉选项 | desktop/page_models.go | .ally/lessons/mygo-select.md
2026-10-28 | explorer | high | 根节点可选中会截获右键 | desktop/page_explorer.go | .ally/lessons/mygo-rightclick.md
2026-10-28 | chat | high | 压缩改历史须同步列表和占用 | desktop/compact.go | .ally/lessons/mygo-compact-ui.md
2026-10-28 | tools | medium | 未知工具不能默认标成 MCP | desktop/tool_details.go | .ally/lessons/mygo-tool-verb.md
2026-10-28 | ui | medium | 选中颜色在绘制前传入 | desktop/widgets.go | .ally/lessons/mygo-selected.md
2026-10-28 | attachments | medium | 小体积大图也要按像素缩放 | desktop/attachments.go | .ally/lessons/mygo-imgsize.md
2026-10-29 | theme | medium | 次级文字色不能用框架占位色 | desktop/theme.go | .ally/lessons/mygo-ink.md
2026-10-29 | build | medium | 脚本改 Go 文件须保留 LF | scripts/i18n.go | .ally/lessons/mygo-crlf.md
2026-10-29 | chat | medium | 恢复历史后设跟随到底 | desktop/page_chat.go | .ally/lessons/mygo-restore.md
2026-10-29 | ui | medium | 普通滚轮转横向须跟踪滚动 | desktop/widgets.go | .ally/lessons/mygo-wheel.md
2026-10-29 | ui | medium | 拖动事件别抢窗口拖拽 | desktop/header.go | .ally/lessons/mygo-interactive.md
2026-10-29 | ui | medium | 折叠按钮标签只画一次 | desktop/widgets.go | .ally/lessons/mygo-caret.md
2026-10-29 | attachments | medium | 忙碌时允许添加下一轮附件 | desktop/attachments.go | .ally/lessons/mygo-paste.md
2026-10-30 | chat | medium | 菜单触发器失去悬停不能卸载 | desktop/page_chat.go | .ally/lessons/mygo-hover-menu.md
2026-10-30 | ui | medium | 原生菜单裁字时用统一菜单 | desktop/uikit/menu.go | .ally/lessons/mygo-menu-clip.md
2026-10-30 | workspace | high | 附加根目录须随每轮授权发送 | desktop/composer.go | .ally/lessons/session-roots.md
2026-10-30 | ssh | high | 授权草稿按稳定 ID 和工作区提交 | desktop/page_ssh.go | .ally/lessons/ssh-auth-id.md
2026-10-31 | settings | medium | 输入换行只在存盘时归一化 | desktop/page_settings.go | .ally/lessons/mygo-render-bind.md
2026-10-30 | tools | high | 工具结果在入口解析一次 | desktop/tool_cards.go | .ally/lessons/result-json.md
2026-10-30 | preview | high | 预览换页或销毁须释放旧正文 | desktop/preview_documents.go | .ally/lessons/preview-body.md
2026-10-30 | ui | medium | 失焦暂停也不延长通知有效期 | desktop/notification_deadlines.go | .ally/lessons/toast-wall-time.md
2026-10-30 | preview | medium | 深色用显式变量，导出已渲染 SVG | desktop/mermaid_preview.go | .ally/lessons/mermaid-dark-export.md
2026-10-30 | tools | medium | 展示文案过长裁剪，不拒整次调用 | internal/app/app.go | .ally/lessons/display-bound.md
2026-10-30 | tools | medium | 工具派生数据局部复用，折叠重置 | desktop/tool_render_memo.go | .ally/lessons/tool-render-memo.md
2026-10-30 | context | high | 裁剪前后用同口径重算占用 | internal/app/biz_compact_fast.go | .ally/lessons/compact-tokens.md
2026-10-30 | ui | medium | 列内按钮默认不拉满宽度 | desktop/uikit/semantic.go | .ally/lessons/action-width.md
2026-10-30 | tools | medium | 字段格式化一次，区分分配和存活堆 | desktop/tool_resources.go | .ally/lessons/render-alloc.md
2026-11-13 | chat | medium | 跳转前不能清构建区间 | desktop/page_chat.go | .ally/lessons/chat-built-range.md
2026-10-30 | ui | medium | 说明标签不拉满，避免提示偏移 | desktop/page_settings.go | .ally/lessons/tooltip-anchor-width.md
2026-11-01 | tools | medium | Python stdin 源码显式声明 UTF-8 | internal/app/biz_prompt.go | .ally/lessons/py-stdin-src.md
2026-11-01 | chat | medium | 分页和绘制共用消息行清单 | desktop/transcript_rows.go | .ally/lessons/row-owner.md
2026-11-01 | tools | high | 渲染不重析工具参数和结果 | desktop/tool_cards.go | .ally/lessons/render-parse.md
2026-11-01 | schema | medium | 无引用时不重建 schema 树 | internal/tools/schemautil/schemautil.go | .ally/lessons/deref-copy.md
2026-11-01 | schema | high | 请求改 schema 前须私有副本 | internal/app/prov_adapter_responses.go | .ally/lessons/schema-share.md
2026-11-01 | tools | medium | 折叠即释放行和派生缓存 | desktop/tool_cards.go | .ally/lessons/collapse-alloc.md
2026-11-02 | models | medium | 思考强度要保存到模型条目 | desktop/composer.go | .ally/lessons/composer-reasoning.md
2026-11-02 | models | medium | 悬停菜单只建当前浮层 | desktop/composer.go | .ally/lessons/menu-tree.md
2026-11-02 | config | medium | 复述审查前核对后端归一化 | internal/app/biz_config_state.go | .ally/lessons/review-verify.md
2026-11-03 | tasks | medium | 回到最新要真改滚动位置 | desktop/page_tasks.go | .ally/lessons/log-scroll-track.md
2026-11-03 | tools | medium | 流式短卡别套固定高度 | desktop/tool_cards.go | .ally/lessons/stream-fixed-height.md
2026-11-02 | attachments | medium | 丢弃在途图片结果要标记补载 | desktop/attachments.go | .ally/lessons/image-restore.md
2026-11-02 | chat | medium | 分段清思考计数，同包合并发出 | desktop/events.go | .ally/lessons/thinking-phase.md
2026-11-03 | preview | medium | 异步协议加载拖慢切页 | desktop/preview_lifecycle.go | .ally/lessons/preview-loadurl.md
2026-11-03 | theme | high | 中文正文避免泛型字体回退 | desktop/theme.go | .ally/lessons/mono-generic-font.md
2026-11-03 | voice | medium | ASR 端点按模型选，音频用 data URI | internal/app/biz_voice.go | .ally/lessons/asr-route.md
2026-11-03 | ui | medium | 纯重绘帧不建无障碍树 | go.mod | .ally/lessons/access-frames.md
2026-11-03 | ui | medium | 复用无障碍数组须避免切片别名 | go.mod | .ally/lessons/access-buffer.md
2026-11-03 | chat | medium | 流式首字使行变非空也要升版本 | desktop/transcript_rows.go | .ally/lessons/history-memo.md
2026-11-03 | ui | medium | 悬停动效别触发整窗重建 | desktop/uikit/motion.go | .ally/lessons/hover-animate.md
2026-11-03 | tools | medium | 渲染不格式化整个 map | desktop/tool_details.go | .ally/lessons/fmt-map-render.md
2026-11-03 | ui | medium | 改键生成方式也要保持键值 | desktop/widgets.go | .ally/lessons/widget-key.md
2026-11-03 | protocol | medium | 避免同一请求反复编解码 | internal/app/prov_reasoning.go | .ally/lessons/request-json.md
2026-11-03 | stats | medium | 定时全量重写日统计会放大开销 | internal/app/biz_stats.go | .ally/lessons/stats-full-rewrite.md
2026-11-03 | voice | high | 听写只返回正文，不拼占位文案 | internal/app/biz_voice.go | .ally/lessons/voice-plain-text.md
2026-11-03 | voice | medium | 导入和前后端共用协议默认值 | desktop/voice_models_io.go | .ally/lessons/voice-defaults.md
2026-11-03 | settings | medium | 偏好改动也要纳入保存判断 | desktop/page_settings.go | .ally/lessons/prefs-dirty.md
2026-11-04 | memory | medium | 内存回收只低频按需触发 | desktop/memory_tidy.go | .ally/lessons/memory-tidy.md
2026-11-06 | chat | high | 新会话首帧前初始化并列 map | desktop/page_chat.go | .ally/lessons/md-options-maps.md
2026-11-05 | agents | high | 先持久化协作消息再确认 | internal/app/orch_blackboard.go | .ally/lessons/blackboard-history.md
2026-11-05 | agents | high | 子代理已完成必须有报告 | internal/app/orch_subagent.go | .ally/lessons/blackboard-report.md
2026-11-05 | agents | high | 行内标记未闭合不能吞后续消息 | internal/blackboard/protocol.go | .ally/lessons/blackboard-lexer.md
2026-11-05 | chat | medium | 旧消息持有字符串时别重用缓冲 | desktop/events.go | .ally/lessons/stream-builder.md
2026-11-05 | ui | medium | 按钮命中区和图标大小分开设 | desktop/uikit/button.go | .ally/lessons/icon-hitbox.md
2026-11-07 | ui | medium | Esc 后原位重入须能再展开 | desktop/uikit/README.md | .ally/lessons/menu-reentry.md
2026-11-07 | ui | medium | 菜单用触发器最终禁用状态 | desktop/uikit/menu_button.go | .ally/lessons/menu-lock.md
2026-11-07 | preview | medium | 复用换页校验 token 并清旧正文 | desktop/workspace_media.go | .ally/lessons/preview-reuse.md
2026-11-07 | plugins | high | 卸载等待旧存储写回，校验版本 | resources/plugin/pluginHost.mjs | .ally/lessons/plugin-retire.md
2026-11-07 | memory | medium | 已排队的计时回调也要验版本 | desktop/memory_tidy.go | .ally/lessons/timer-dispatch.md
2026-11-07 | chat | medium | 先确认真到底再恢复跟随 | desktop/page_chat.go | .ally/lessons/chat-wheel.md
2026-11-07 | chat | medium | 裁剪恢复卡片不能硬写成功 | desktop/compact.go | .ally/lessons/compact-outcome.md
2026-11-09 | models | medium | 下拉用后端规范值作选项和判断 | desktop/model_config.go | .ally/lessons/ui-enum-alias.md
2026-11-11 | logging | medium | GUI 诊断写应用日志而非 stderr | internal/app/infra_log.go | .ally/lessons/log-stderr.md
2026-11-12 | preview | medium | 低清缩略图预览须按原图解码 | desktop/image_preview.go | .ally/lessons/preview-size.md
2026-11-13 | chat | medium | 折叠留位要量元素位置并暂停跟随 | desktop/page_chat.go | .ally/lessons/hold-place.md
2026-11-13 | chat | medium | 拖滚动条到底也要恢复跟随 | desktop/page_chat.go | .ally/lessons/follow-resume.md
2026-11-13 | explorer | medium | 只展开的目录才按需读盘 | desktop/page_explorer.go | .ally/lessons/outline-children.md
2026-11-13 | explorer | medium | 自绘文件树需处理默认行样式 | desktop/page_explorer.go | .ally/lessons/outline-style.md
2026-11-13 | tools | medium | 访达启动的工具探测走统一入口 | internal/app/orch_validation.go | .ally/lessons/gui-path.md
2026-11-14 | tools | medium | 工具报错带错误码和下一步 | internal/app/app.go | .ally/lessons/tool-error.md
2026-11-14 | chat | medium | 提问控件键包含提问批次 ID | desktop/page_chat.go | .ally/lessons/ask-key.md
2026-11-14 | chat | medium | 侧栏切换后旧聊天滚动偏移失效 | desktop/page_chat.go | .ally/lessons/explorer-toggle.md
2026-11-16 | tools | medium | 缺 node 时可用 HBuilderX 自带版本 | internal/app/orch_validation.go | .ally/lessons/no-node.md
2026-11-18 | session | medium | 批删只移除后端确认成功的项 | desktop/rail.go | .ally/lessons/batch-forget.md
2026-11-18 | workspace | medium | 最后一个标签关闭才清共享沙箱 | desktop/header.go | .ally/lessons/temp-ws-shared.md
2026-11-20 | build | high | 删疑似死代码前先跨平台构建 | scripts/build-all.sh | .ally/lessons/deadcode-scan.md
2026-11-21 | tools | medium | 解码和文件错误别直接回裸 err | internal/app/app.go | .ally/lessons/tool-err-exit.md
2026-11-22 | context | high | 裁剪成功须成套刷新提示词快照 | internal/app/biz_context.go | .ally/lessons/compact-prefix.md
2026-11-22 | context | medium | 请求入口约束自动上下文总量 | internal/app/biz_context_budget.go | .ally/lessons/auto-context.md
2026-11-29 | build | medium | 交互 shell 凭据非交互进程不可见 | scripts/release.py | .ally/lessons/cred-env.md
2026-12-09 | ui | medium | 菜单提示别遮上一行，改副标题或右侧 | desktop/header.go | .ally/lessons/menu-tooltip.md
2026-12-09 | ui | medium | 固定菜单头尾，仅列表滚动 | desktop/widgets.go | .ally/lessons/menu-scroll.md
2026-12-11 | ui | medium | 按本机已装字体命名 → 只用系统自带与内置 Inter | desktop/theme.go | .ally/lessons/font-bundled-only.md
