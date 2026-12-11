# 脚本改 Go 文件须保留 LF

2026-10-29 · build · medium

相关文件：`scripts/i18n.go`

原位置：`desktop`

Python 脚本写 Go 文件默认转 CRLF，gofmt 会把整文件报未格式化；写时用 newline=""。
