# 流式首字使行变非空也要升版本

2026-11-03 · chat · medium

相关文件：`desktop/transcript_rows.go`

历史块起点缓存须在“行由空变非空”时递增修订号，否则流式首 token 不进窗口（条数没变）。
