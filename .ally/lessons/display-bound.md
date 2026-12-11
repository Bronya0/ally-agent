# 展示文案过长裁剪，不拒整次调用

2026-10-30 · tools · medium

相关文件：`internal/app/app.go`

suggest/ask 展示文案用 maxLength 硬校验，超两字整次失败丢 chips；改为裁剪。
