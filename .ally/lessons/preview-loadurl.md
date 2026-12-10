# 异步协议加载拖慢切页

2026-11-03 · preview · medium

相关文件：`desktop/preview_lifecycle.go`

文件预览走异步 LoadURL+协议处理器比 NavigateToString 慢，切换像卡死。
