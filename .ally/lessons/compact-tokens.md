# 裁剪前后用同口径重算占用

2026-10-30 · context · high

相关文件：`internal/app/biz_compact_fast.go`

本地裁剪使实测锚点失效，前后须同一估算口径；liveBreakdown 要同步重建。
