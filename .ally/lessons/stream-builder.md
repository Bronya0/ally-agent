# 旧消息持有字符串时别重用缓冲

2026-11-05 · chat · medium

相关文件：`desktop/events.go`

消息存 Builder.String() 后勿 Reset 复用，旧文字会被就地改写。
