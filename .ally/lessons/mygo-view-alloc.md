# 全文转字符串按版本缓存

2026-10-28 · explorer · medium

相关文件：`desktop/page_explorer.go`

视图里每帧调 Buffer.String 取全文：有动画时等于每帧复制整个文件。按 Version() 缓存。
