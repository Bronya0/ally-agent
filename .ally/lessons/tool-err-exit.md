# 解码和文件错误别直接回裸 err

2026-11-21 · tools · medium

相关文件：`internal/app/app.go`

原位置：`internal`

解码/磁盘失败直接 return 裸 err 或 %w：无错误码、模型拿不到下一步，还泄漏 Go 结构体名与 OS API；走 toolArgDecodeError 与 shared.PathError。
