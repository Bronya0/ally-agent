# 工具派生数据局部复用，折叠重置

2026-10-30 · tools · medium

相关文件：`desktop/tool_render_memo.go`

参数与 diff 派生行按控件局部状态复用，不做全局无界缓存；卡展开/收起须重置展开量。
