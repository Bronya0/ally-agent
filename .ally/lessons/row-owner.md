# 分页和绘制共用消息行清单

2026-11-01 · chat · medium

相关文件：`desktop/transcript_rows.go`

谁画这条消息只能由 transcriptRows 一处定；渲染与分页各自判一次，空行就会照旧吃列间距。
