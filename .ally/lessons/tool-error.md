# 工具报错带错误码和下一步

2026-11-14 · tools · medium

相关文件：`internal/app/app.go`

原位置：`internal/app`

报错只报目标、不给处理方式，模型就原地重试同一个调用；错误文案带编码+可执行下一步。
